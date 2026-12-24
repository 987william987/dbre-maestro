package handler

import (
	"context"
	"database/sql"
	"encoding/json"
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
	"github.com/jackc/pgx/v5"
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
		if errors.Is(err, context.DeadlineExceeded) {
			// The statement was asked to stop, but its outcome is not known: a DDL in its final phase can no
			// longer be interrupted and still completes. Say so instead of reporting a plain failure.
			// The code lets the UI show this in the viewer's language; timeout_seconds fills in the number.
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusRequestTimeout)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": adminStatementTimeoutCode, "error": adminTimeoutMessage(adminTimeout), "timeout_seconds": int(adminTimeout.Seconds()),
			})
			return
		}
		writeQueryExecutionError(w, conn, model.DBCredentialRoleReadwrite, err, "admin command", adminTimeout)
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

	return executeAdminStatement(execCtx, pinned, conn.DBType, statement)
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

// killAdminStatementAfterTimeout kills the database statement when the request ended before the statement
// did: the admin app timeout fired, or the request was cut off (a load balancer or proxy idle timeout, a
// closed browser tab). Cancelling the Go context only drops the client side, and MySQL max_execution_time
// does not cover DML/DDL, so without this the statement keeps running with nobody watching it: on testnet a
// proxy cut the request at 60s, just before the app timeout, and the ALTER finished after the user was told
// it failed. A user stop needs no kill here: POST /query/cancel kills the statement itself and takes the
// registry entry, which is checked below.
func killAdminStatementAfterTimeout(ctx context.Context, registry *activeSQLQueryRegistry, queryExecutionID string, query activeSQLQuery, kill func(context.Context, activeSQLQuery) error) {
	if ctx.Err() == nil {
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

// executeAdminStatement runs one statement the way the mysql / psql clients do: whatever the server sends
// back decides the display. Result sets are shown as tables (every one a procedure returns); a statement
// that returns no result set reports the rows it affected. Guessing from the leading keyword dropped the
// rows of statements such as CALL.
func executeAdminStatement(ctx context.Context, pinned *sql.Conn, dbType, statement string) (map[string]any, error) {
	command := strings.ToUpper(strings.Fields(statement)[0])
	var sets []adminResultSet
	var affected int64
	var err error
	if dbType == "postgres" || dbType == "postgresql" {
		sets, affected, err = executePostgresAdminStatement(ctx, pinned, statement)
	} else {
		sets, affected, err = executeMySQLAdminStatement(ctx, pinned, statement)
	}
	if err != nil {
		return nil, err
	}
	if len(sets) == 0 {
		return map[string]any{"columns": []string{}, "rows": [][]any{}, "row_count": 0, "affected_rows": affected, "command": command}, nil
	}
	result := map[string]any{"columns": sets[0].Columns, "rows": sets[0].Rows, "row_count": len(sets[0].Rows), "affected_rows": int64(0), "command": "QUERY"}
	if len(sets) > 1 {
		result["result_sets"] = sets
	}
	return result, nil
}

type adminResultSet struct {
	Columns  []string `json:"columns"`
	Rows     [][]any  `json:"rows"`
	RowCount int      `json:"row_count"`
}

// executeMySQLAdminStatement reads every result set the server returns. With none, ROW_COUNT() on the same
// connection gives the affected rows the mysql client would print.
func executeMySQLAdminStatement(ctx context.Context, pinned *sql.Conn, statement string) ([]adminResultSet, int64, error) {
	rows, err := pinned.QueryContext(ctx, statement)
	if err != nil {
		return nil, 0, err
	}
	var sets []adminResultSet
	for {
		columns, err := rows.Columns()
		if err != nil {
			rows.Close()
			return nil, 0, err
		}
		if len(columns) > 0 {
			set, err := readAdminResultSet(rows, columns)
			if err != nil {
				rows.Close()
				return nil, 0, err
			}
			sets = append(sets, set)
		}
		if !rows.NextResultSet() {
			break
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, 0, err
	}
	if err := rows.Close(); err != nil {
		return nil, 0, err
	}
	if len(sets) > 0 {
		return sets, 0, nil
	}
	var affected int64
	if err := pinned.QueryRowContext(ctx, "SELECT ROW_COUNT()").Scan(&affected); err != nil {
		return nil, 0, err
	}
	if affected < 0 {
		affected = 0
	}
	return nil, affected, nil
}

func readAdminResultSet(rows *sql.Rows, columns []string) (adminResultSet, error) {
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
			return adminResultSet{}, err
		}
		for i, value := range values {
			values[i] = queryResultCellValueForDatabaseType(value, databaseTypes[i])
		}
		items = append(items, values)
	}
	return adminResultSet{Columns: columns, Rows: items, RowCount: len(items)}, rows.Err()
}

// executePostgresAdminStatement uses the pgx connection directly: database/sql hides the command tag, which
// is where PostgreSQL reports affected rows. The simple protocol returns values as text, as psql shows them.
func executePostgresAdminStatement(ctx context.Context, pinned *sql.Conn, statement string) ([]adminResultSet, int64, error) {
	var sets []adminResultSet
	var affected int64
	err := pinned.Raw(func(driverConn any) error {
		conn, ok := driverConn.(*stdlib.Conn)
		if !ok {
			return fmt.Errorf("unexpected postgres driver connection %T", driverConn)
		}
		rows, err := conn.Conn().Query(ctx, statement, pgx.QueryExecModeSimpleProtocol)
		if err != nil {
			return err
		}
		defer rows.Close()
		fields := rows.FieldDescriptions()
		items := make([][]any, 0)
		for rows.Next() {
			raw := rows.RawValues()
			values := make([]any, len(raw))
			for i, value := range raw {
				if value != nil {
					values[i] = string(value)
				}
			}
			items = append(items, values)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(fields) > 0 {
			columns := make([]string, len(fields))
			for i, field := range fields {
				columns[i] = field.Name
			}
			sets = append(sets, adminResultSet{Columns: columns, Rows: items, RowCount: len(items)})
			return nil
		}
		affected = rows.CommandTag().RowsAffected()
		return nil
	})
	return sets, affected, err
}

const adminStatementTimeoutCode = "admin_statement_timeout"

// adminTimeoutMessage tells the user what happened to a statement that hit the admin timeout and what to do
// next. The result is uncertain on purpose: the kill may arrive after a DDL can no longer be interrupted.
func adminTimeoutMessage(timeout time.Duration) string {
	return fmt.Sprintf("admin command timed out after %s and the database was asked to stop it. "+
		"The result is not certain: a statement that changes a table (ALTER, OPTIMIZE...) may still have completed. "+
		"Check the table or data before running it again. For a long-running DDL, submit a DDL ticket instead.", timeout)
}
