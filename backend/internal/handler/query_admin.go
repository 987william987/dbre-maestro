package handler

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/pool"
	"github.com/dbre-maestro/maestro/internal/repository"
	"github.com/dbre-maestro/maestro/internal/sqlreview"
	"github.com/jackc/pgx/v5/stdlib"
)

type adminQueryRequest struct {
	DBConnectionID   uint64 `json:"db_connection_id"`
	SQL              string `json:"sql"`
	Database         string `json:"database"`
	Schema           string `json:"schema"`
	RedisDBIndex     *int   `json:"redis_db_index"`
	QueryExecutionID string `json:"query_execution_id"`
}

func (h *QueryHandler) ActivateAdminMode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DBConnectionID uint64 `json:"db_connection_id"`
	}
	if err := bindJSON(r, &req); err != nil || req.DBConnectionID == 0 {
		jsonErr(w, http.StatusBadRequest, "db_connection_id is required")
		return
	}
	conn, ok := h.adminConnection(w, r, req.DBConnectionID)
	if !ok {
		return
	}
	h.logAdminAudit(r, conn, "sql_editor_admin_mode_enabled", true, "", 0, 0)
	jsonOK(w, map[string]any{"enabled": true, "endpoint": fmt.Sprintf("%s:%d", conn.EffectiveReadwriteHost(), conn.EffectiveReadwritePort()), "credential_role": model.DBCredentialRoleReadwrite})
}

func (h *QueryHandler) ExecuteAdmin(w http.ResponseWriter, r *http.Request) {
	var req adminQueryRequest
	if err := bindJSON(r, &req); err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	req.SQL = strings.TrimSpace(req.SQL)
	if req.DBConnectionID == 0 || req.SQL == "" {
		jsonErr(w, http.StatusUnprocessableEntity, "db_connection_id and sql are required")
		return
	}
	conn, ok := h.adminConnection(w, r, req.DBConnectionID)
	if !ok {
		return
	}
	if statements := splitSQLStatementsForLimit(req.SQL); len(statements) != 1 {
		h.logAdminAudit(r, conn, "sql_editor_admin_execute_failed", false, req.SQL, 0, 0)
		jsonErr(w, http.StatusUnprocessableEntity, "admin mode requires exactly one statement")
		return
	}
	start := time.Now()
	resolved, password, err := h.dbConns.ResolveCredential(conn, model.DBCredentialRoleReadwrite)
	if err != nil {
		h.logAdminAudit(r, conn, "sql_editor_admin_execute_failed", false, req.SQL, time.Since(start).Milliseconds(), 0)
		jsonErr(w, http.StatusUnprocessableEntity, "readwrite credential is not configured")
		return
	}
	// Admin console statements (e.g. OPTIMIZE TABLE, ALTER TABLE) can legitimately
	// run far longer than the SQL Editor's app timeout, so this uses its own,
	// separately configured timeout (sql_editor_admin_app_timeout_seconds)
	// rather than sharing sql_editor_app_timeout_seconds with regular Execute.
	// A stuck MySQL/Postgres statement can also be ended early via
	// POST /query/cancel (see the registration below).
	userID := middleware.UserIDFromCtx(r.Context())
	adminTimeout := h.loadSQLEditorAdminAppTimeout(r.Context())
	ctx, cancel := context.WithTimeout(r.Context(), adminTimeout)
	defer cancel()
	response, err := h.runAdminStatement(ctx, resolved, password, req, userID, adminTimeout)
	duration := time.Since(start).Milliseconds()
	if err != nil {
		h.logAdminAudit(r, conn, "sql_editor_admin_execute_failed", false, req.SQL, duration, 0)
		writeQueryExecutionError(w, err, "admin command", adminTimeout)
		return
	}
	response["duration_ms"] = duration
	h.logAdminAudit(r, conn, "sql_editor_admin_execute", true, req.SQL, duration, response["affected_rows"].(int64))
	jsonOK(w, response)
}

func (h *QueryHandler) adminConnection(w http.ResponseWriter, r *http.Request, id uint64) (*model.DBConnection, bool) {
	conn, err := h.dbConns.GetByID(r.Context(), id)
	if err != nil || conn == nil {
		jsonErr(w, http.StatusNotFound, "db connection not found")
		return nil, false
	}
	ok, err := h.userCanAccessConnection(r.Context(), middleware.UserIDFromCtx(r.Context()), id)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "db scope check failed")
		return nil, false
	}
	if !ok {
		jsonErr(w, http.StatusForbidden, "access to this connection is not allowed")
		return nil, false
	}
	return conn, true
}

const defaultAdminQueryTimeout = 5 * time.Minute

func (h *QueryHandler) loadSQLEditorAdminAppTimeout(ctx context.Context) time.Duration {
	if h.settings == nil {
		return defaultAdminQueryTimeout
	}
	platformSettings, err := h.settings.Get(ctx)
	if err != nil || platformSettings == nil || platformSettings.SQLEditorAdminAppTimeoutSeconds <= 0 {
		return defaultAdminQueryTimeout
	}
	return time.Duration(platformSettings.SQLEditorAdminAppTimeoutSeconds) * time.Second
}

func (h *QueryHandler) readwriteCancelDBOpener(conn *model.DBConnection) sqlCancelDBOpener {
	return func(ctx context.Context) (*sql.DB, string, func(), error) {
		resolvedConn, password, err := h.dbConns.ResolveCredential(conn, model.DBCredentialRoleReadwrite)
		if err != nil {
			return nil, model.DBCredentialRoleReadwrite, func() {}, err
		}
		driver, dsn := pool.BuildDSN(resolvedConn, password)
		db, err := pool.Open(driver, dsn, pool.ProfileExec)
		if err != nil {
			return nil, model.DBCredentialRoleReadwrite, func() {}, err
		}
		return db, model.DBCredentialRoleReadwrite, func() { db.Close() }, nil
	}
}

func currentPostgresBackendPID(pinned *sql.Conn) uint64 {
	var backendPID uint64
	if err := pinned.Raw(func(driverConn any) error {
		stdlibConn, ok := driverConn.(*stdlib.Conn)
		if !ok {
			return nil
		}
		backendPID = uint64(stdlibConn.Conn().PgConn().PID())
		return nil
	}); err != nil {
		slog.Warn("sql editor admin postgres backend pid lookup failed", "err", err)
		return 0
	}
	return backendPID
}

func (h *QueryHandler) runAdminStatement(ctx context.Context, conn *model.DBConnection, password string, req adminQueryRequest, userID uint64, adminTimeout time.Duration) (map[string]any, error) {
	if conn.DBType == "redis" {
		cmd, args, err := sqlreview.ParseRedisCommand(req.SQL)
		if err != nil {
			return nil, err
		}
		dbIndex := 0
		if req.RedisDBIndex != nil {
			dbIndex = *req.RedisDBIndex
		}
		values := make([]any, 0, len(args)+1)
		values = append(values, cmd)
		for _, arg := range args {
			values = append(values, arg)
		}
		value, err := pool.RedisGlobal().DoInDB(ctx, pool.RedisConnOptions{ConnID: conn.ID, Host: conn.Host, Port: conn.Port, Username: conn.Username, Password: password, DB: dbIndex, SSLMode: conn.SSLMode}, values...)
		if err != nil {
			return nil, err
		}
		result := redisResultToQueryResult(value)
		return map[string]any{"columns": result.Columns, "rows": result.Rows, "row_count": len(result.Rows), "affected_rows": int64(0), "command": cmd}, nil
	}
	statement, err := adminPostgresStatement(conn.DBType, req.SQL)
	if err != nil {
		return nil, err
	}
	resolvedConn := *conn
	postgresConnectCommand := false
	if conn.DBType == "postgres" || conn.DBType == "postgresql" {
		database := strings.TrimSpace(req.Database)
		if connectedDatabase, ok, parseErr := postgresDatabaseFromConnect(req.SQL); parseErr != nil {
			return nil, parseErr
		} else if ok {
			database = connectedDatabase
			postgresConnectCommand = true
		}
		if database != "" {
			resolvedConn.DatabaseName = &database
		}
	}
	driver, dsn := pool.BuildDSN(&resolvedConn, password)
	db, err := pool.Open(driver, dsn, pool.ProfileExec)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	pinned, err := db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer pinned.Close()
	if req.Database != "" && conn.DBType == "mysql" {
		if _, err := pinned.ExecContext(ctx, "USE "+quoteMySQLIdentifier(req.Database)); err != nil {
			return nil, err
		}
	}
	if req.Schema != "" && !postgresConnectCommand && (conn.DBType == "postgres" || conn.DBType == "postgresql") {
		if _, err := pinned.ExecContext(ctx, fmt.Sprintf(`SET search_path TO "%s"`, strings.ReplaceAll(req.Schema, `"`, `""`))); err != nil {
			return nil, err
		}
	}
	if err := setAdminSessionTimeout(ctx, pinned, conn.DBType, adminTimeout); err != nil {
		return nil, err
	}

	// Register MySQL/Postgres statements so a stuck admin command (e.g.
	// OPTIMIZE TABLE, a long VACUUM) can be killed via POST /query/cancel
	// before the admin app timeout would otherwise end it.
	// Mirrors executeSingleSQLStatement / executeSinglePostgresStatement
	// in query.go.
	execCtx := ctx
	queryExecutionID := strings.TrimSpace(req.QueryExecutionID)
	var threadID, backendPID uint64
	switch conn.DBType {
	case "mysql":
		threadID = currentMySQLConnectionID(ctx, pinned)
	case "postgres", "postgresql":
		backendPID = currentPostgresBackendPID(pinned)
	}
	if threadID > 0 || backendPID > 0 {
		active := activeSQLQuery{
			UserID:         userID,
			ConnectionID:   conn.ID,
			DBType:         conn.DBType,
			MySQLThreadID:  threadID,
			PostgresPID:    backendPID,
			Statement:      statement,
			Conn:           conn,
			CancelDBOpener: h.readwriteCancelDBOpener(conn),
			RegisteredAt:   time.Now(),
		}
		if queryExecutionID != "" && h.activeQueries != nil {
			var cancel context.CancelFunc
			execCtx, cancel = context.WithCancel(ctx)
			active.Cancel = cancel
			if canceled := h.activeQueries.register(queryExecutionID, active); canceled {
				cancel()
				return nil, context.Canceled
			}
			defer func() {
				h.activeQueries.remove(queryExecutionID)
				cancel()
			}()
		}
		// Runs before the deregistration above and before pinned is closed, so the thread is still ours.
		defer killAdminStatementAfterTimeout(ctx, h.activeQueries, queryExecutionID, active, cancelActiveSQLQuery)
	}

	if adminStatementReturnsRows(statement) {
		rows, err := pinned.QueryContext(execCtx, statement)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		columns, err := rows.Columns()
		if err != nil {
			return nil, err
		}
		columnTypes, _ := rows.ColumnTypes()
		databaseTypes := make([]string, len(columns))
		for i := range columns {
			if i < len(columnTypes) {
				databaseTypes[i] = columnTypes[i].DatabaseTypeName()
			}
		}
		items := make([][]any, 0)
		for rows.Next() {
			values := make([]any, len(columns))
			pointers := make([]any, len(columns))
			for i := range values {
				pointers[i] = &values[i]
			}
			if err := rows.Scan(pointers...); err != nil {
				return nil, err
			}
			for i, value := range values {
				values[i] = queryResultCellValueForDatabaseType(value, databaseTypes[i])
			}
			items = append(items, values)
		}
		return map[string]any{"columns": columns, "rows": items, "row_count": len(items), "affected_rows": int64(0), "command": "QUERY"}, rows.Err()
	}
	result, err := pinned.ExecContext(execCtx, statement)
	if err != nil {
		return nil, err
	}
	affected, _ := result.RowsAffected()
	return map[string]any{"columns": []string{}, "rows": [][]any{}, "row_count": 0, "affected_rows": affected, "command": strings.ToUpper(strings.Fields(statement)[0])}, nil
}

// setAdminSessionTimeout applies the admin app timeout on the database side too, so when the
// app context expires the database ends the statement itself instead of leaving it running.
// Mirrors the SQL Editor session settings in query.go, using the admin timeout value.
func setAdminSessionTimeout(ctx context.Context, conn *sql.Conn, dbType string, timeout time.Duration) error {
	switch dbType {
	case "mysql":
		_, err := conn.ExecContext(ctx, fmt.Sprintf("SET SESSION max_execution_time = %d", timeout.Milliseconds()))
		return err
	case "postgres", "postgresql":
		_, err := conn.ExecContext(ctx, fmt.Sprintf("SET statement_timeout = %d", timeout.Milliseconds()))
		return err
	}
	return nil
}

// killAdminStatementAfterTimeout kills the database statement once the admin app timeout fires.
// Cancelling the Go context only drops the client side, and MySQL max_execution_time does not
// cover DML/DDL, so without this the statement keeps running after the request returned 408.
func killAdminStatementAfterTimeout(ctx context.Context, registry *activeSQLQueryRegistry, queryExecutionID string, query activeSQLQuery, kill func(context.Context, activeSQLQuery) error) {
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return
	}
	if queryExecutionID != "" && registry != nil {
		// A user stop already took the entry and killed the statement.
		if _, ok := registry.cancelAny(queryExecutionID); !ok {
			return
		}
	}
	if err := kill(context.Background(), query); err != nil {
		slog.Warn("sql editor admin statement kill after timeout failed", "connection_id", query.ConnectionID, "err", err)
	}
}

func adminPostgresStatement(dbType, statement string) (string, error) {
	if dbType != "postgres" && dbType != "postgresql" {
		return statement, nil
	}
	command := strings.ToLower(strings.TrimSpace(statement))
	if !strings.HasPrefix(command, `\`) {
		return statement, nil
	}
	switch command {
	case `\l`, `\list`:
		return `SELECT datname AS "Name", pg_catalog.pg_get_userbyid(datdba) AS "Owner", pg_catalog.pg_encoding_to_char(encoding) AS "Encoding", datcollate AS "Collate", datctype AS "Ctype" FROM pg_catalog.pg_database ORDER BY datname`, nil
	case `\dt`:
		return `SELECT schemaname AS "Schema", tablename AS "Name", tableowner AS "Owner" FROM pg_catalog.pg_tables WHERE schemaname NOT IN ('pg_catalog', 'information_schema') ORDER BY schemaname, tablename`, nil
	case `\dn`:
		return `SELECT nspname AS "Name", pg_catalog.pg_get_userbyid(nspowner) AS "Owner" FROM pg_catalog.pg_namespace WHERE nspname !~ '^pg_' AND nspname <> 'information_schema' ORDER BY nspname`, nil
	case `\du`:
		return `SELECT rolname AS "Role name", rolcanlogin AS "Login", rolsuper AS "Superuser", rolcreatedb AS "Create DB", rolcreaterole AS "Create role" FROM pg_catalog.pg_roles ORDER BY rolname`, nil
	case `\conninfo`:
		return `SELECT current_database() AS "Database", current_user AS "User", inet_server_addr() AS "Host", inet_server_port() AS "Port"`, nil
	default:
		if _, ok, err := postgresDatabaseFromConnect(statement); ok || err != nil {
			return `SELECT current_database() AS "Database"`, err
		}
		return "", fmt.Errorf("unsupported psql meta-command %q; supported commands: \\c, \\connect, \\conninfo, \\l, \\list, \\dt, \\dn, \\du", strings.Fields(command)[0])
	}
}

func postgresDatabaseFromConnect(statement string) (string, bool, error) {
	fields := strings.Fields(strings.TrimSpace(statement))
	if len(fields) == 0 || (strings.ToLower(fields[0]) != `\c` && strings.ToLower(fields[0]) != `\connect`) {
		return "", false, nil
	}
	if len(fields) != 2 {
		return "", true, fmt.Errorf("psql connect requires exactly one database name")
	}
	database := strings.Trim(fields[1], `"`)
	if database == "" {
		return "", true, fmt.Errorf("psql connect requires a database name")
	}
	return database, true, nil
}

func adminStatementReturnsRows(statement string) bool {
	upper := strings.ToUpper(strings.TrimSpace(statement))
	fields := strings.Fields(upper)
	if len(fields) == 0 {
		return false
	}
	switch fields[0] {
	case "SELECT", "SHOW", "EXPLAIN", "DESC", "DESCRIBE", "WITH":
		return true
	case "INSERT", "UPDATE", "DELETE":
		for _, field := range fields[1:] {
			if field == "RETURNING" {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func (h *QueryHandler) logAdminAudit(r *http.Request, conn *model.DBConnection, action string, success bool, statement string, duration, affected int64) {
	userID := middleware.UserIDFromCtx(r.Context())
	details := map[string]any{"success": success, "credential_role": "readwrite", "endpoint": fmt.Sprintf("%s:%d", conn.EffectiveReadwriteHost(), conn.EffectiveReadwritePort())}
	if statement != "" {
		details["sql"] = adminAuditStatement(statement)
		details["duration_ms"] = duration
		details["affected_rows"] = affected
	}
	_ = h.audit.Log(context.WithoutCancel(r.Context()), repository.AuditEntry{ActorID: &userID, ActorName: middleware.UsernameFromCtx(r.Context()), ActionType: action, ResourceType: "db_connection", ResourceID: &conn.ID, Details: details, IPAddress: clientIP(r)})
}

func adminAuditStatement(statement string) string {
	upper := strings.ToUpper(statement)
	if strings.Contains(upper, "IDENTIFIED BY") || strings.Contains(upper, "PASSWORD") {
		return "[REDACTED SENSITIVE ADMIN STATEMENT]"
	}
	return truncate(statement, 500)
}
