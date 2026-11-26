package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
	"github.com/dbre-maestro/maestro/internal/sqlparse"
	"github.com/go-sql-driver/mysql"
	tidbast "github.com/pingcap/tidb/pkg/parser/ast"
)

// Native DDL pre-flight check: before a native MySQL DDL is sent, report sessions that hold (or wait
// for) a metadata lock on the target tables and transactions open longer than the configured threshold.
// It is advisory only. The executor may still run the DDL; lock_wait_timeout remains the hard guard
// because a new transaction can start between this check and the ALTER.

const (
	ddlPrecheckStatusClear       = "clear"
	ddlPrecheckStatusWarning     = "warning"
	ddlPrecheckStatusUnavailable = "unavailable"

	ddlPrecheckCheckMetadataLocks    = "metadata_locks"
	ddlPrecheckCheckLongTransactions = "long_transactions"

	ddlPrecheckReasonUnsupportedDBType      = "unsupported_db_type"
	ddlPrecheckReasonPerformanceSchemaOff   = "performance_schema_disabled"
	ddlPrecheckReasonMDLInstrumentOff       = "mdl_instrument_disabled"
	ddlPrecheckReasonPermissionDenied       = "permission_denied"
	ddlPrecheckReasonQueryFailed            = "query_failed"
	ddlPrecheckReasonConnectionFailed       = "connection_failed"
	ddlPrecheckReasonTargetTablesUnresolved = "target_tables_unresolved"

	ddlPrecheckRowLimit = 50
	ddlPrecheckTimeout  = 10 * time.Second
)

type ddlPrecheckTable struct {
	Database string `json:"database"`
	Table    string `json:"table"`
}

type ddlPrecheckLockHolder struct {
	ThreadID    uint64 `json:"thread_id"`
	User        string `json:"user"`
	Host        string `json:"host"`
	Command     string `json:"command"`
	TimeSeconds int64  `json:"time_seconds"`
	Info        string `json:"info"`
	Database    string `json:"database"`
	Table       string `json:"table"`
	LockType    string `json:"lock_type"`
	LockStatus  string `json:"lock_status"`
}

type ddlPrecheckLongTransaction struct {
	ThreadID    uint64 `json:"thread_id"`
	AgeSeconds  int64  `json:"age_seconds"`
	State       string `json:"state"`
	User        string `json:"user"`
	Host        string `json:"host"`
	Database    string `json:"database"`
	Command     string `json:"command"`
	TimeSeconds int64  `json:"time_seconds"`
	Info        string `json:"info"`
}

type ddlPrecheckUnavailable struct {
	Check  string `json:"check"`
	Reason string `json:"reason"`
	Detail string `json:"detail,omitempty"`
}

type ddlPrecheckResult struct {
	Status                          string                       `json:"status"`
	CheckedTables                   []ddlPrecheckTable           `json:"checked_tables"`
	LongTransactionThresholdSeconds int                          `json:"long_transaction_threshold_seconds"`
	LockHolders                     []ddlPrecheckLockHolder      `json:"lock_holders"`
	LongTransactions                []ddlPrecheckLongTransaction `json:"long_transactions"`
	Unavailable                     []ddlPrecheckUnavailable     `json:"unavailable"`
}

// DDLPrecheck runs the pre-flight check for one pending statement (execution_id) or, without it, for
// every pending statement of the ticket (used before a full-ticket execution).
func (h *TicketHandler) DDLPrecheck(w http.ResponseWriter, r *http.Request) {
	ticket, resolved := h.resolveTicketRef(w, r)
	if !resolved {
		return
	}
	if ticket == nil {
		jsonErr(w, http.StatusNotFound, "ticket not found")
		return
	}
	var request struct {
		ExecutionID uint64 `json:"execution_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil && !errors.Is(err, io.EOF) {
		jsonErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if ticket.TicketType != model.TicketTypeDDL || ticket.DBConnectionID == nil {
		jsonErr(w, http.StatusUnprocessableEntity, "only ddl tickets support precheck")
		return
	}
	userID := middleware.UserIDFromCtx(r.Context())
	allowed, err := h.canExecuteTicket(r.Context(), ticket, userID)
	if err == nil && !allowed {
		allowed, err = h.canRetryTicketLockWait(r.Context(), ticket, userID)
	}
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "ticket execution check failed")
		return
	}
	if !allowed {
		h.forbidTicketAccess(w, r, ticket, "ddl_precheck", "not_executor")
		return
	}
	result, threshold, err := h.computeDDLPrecheck(r.Context(), ticket, request.ExecutionID, ddlPrecheckTimeout)
	switch {
	case errors.Is(err, errDDLPrecheckExecutionNotFound):
		jsonErr(w, http.StatusNotFound, err.Error())
		return
	case errors.Is(err, errDDLPrecheckUnsupportedDB):
		jsonErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	case err != nil:
		jsonErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if result.Status != ddlPrecheckStatusClear {
		h.auditDDLPrecheckWarning(r.Context(), ticket, userID, middleware.UsernameFromCtx(r.Context()), clientIP(r), result, threshold, request.ExecutionID)
	}
	jsonOK(w, result)
}

var (
	errDDLPrecheckExecutionNotFound = errors.New("statement execution not found")
	errDDLPrecheckUnsupportedDB     = errors.New("only mysql ddl tickets support precheck")
)

// computeDDLPrecheck checks one statement (executionID != 0) or every pending statement of a DDL ticket.
// The web dialog and the Lark card share it; the caller checks the executor permission first.
func (h *TicketHandler) computeDDLPrecheck(ctx context.Context, ticket *model.Ticket, executionID uint64, timeout time.Duration) (ddlPrecheckResult, int, error) {
	if err := h.ensureTicketExecutionRows(ctx, ticket); err != nil {
		return ddlPrecheckResult{}, 0, errors.New("prepare statement executions failed")
	}
	executions, err := h.tickets.ListExecutions(ctx, ticket.ID)
	if err != nil {
		return ddlPrecheckResult{}, 0, errors.New("load statement executions failed")
	}
	statements := make([]string, 0, len(executions))
	for _, execution := range executions {
		if executionID != 0 {
			if execution.ID == executionID {
				statements = append(statements, execution.SQLStmt)
			}
			continue
		}
		if execution.Status == "pending" {
			statements = append(statements, execution.SQLStmt)
		}
	}
	if executionID != 0 && len(statements) == 0 {
		return ddlPrecheckResult{}, 0, errDDLPrecheckExecutionNotFound
	}

	databaseName := ""
	if ticket.DatabaseName != nil {
		databaseName = strings.TrimSpace(*ticket.DatabaseName)
	}
	tables, unresolved := ddlPrecheckTargetTables(statements, databaseName)
	threshold := h.ddlNativePrecheckLongTrxSeconds(ctx)

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	db, cleanup, resolvedConn, err := h.openTicketSQLDBWithConnection(ctx, *ticket.DBConnectionID, model.DBCredentialRoleReadwrite, ticket.DatabaseName)
	if err != nil {
		result := ddlPrecheckResult{
			CheckedTables:                   tables,
			LongTransactionThresholdSeconds: threshold,
			Unavailable: []ddlPrecheckUnavailable{
				{Check: ddlPrecheckCheckMetadataLocks, Reason: ddlPrecheckReasonConnectionFailed, Detail: err.Error()},
				{Check: ddlPrecheckCheckLongTransactions, Reason: ddlPrecheckReasonConnectionFailed, Detail: err.Error()},
			},
		}
		finalizeDDLPrecheckResult(&result)
		return result, threshold, nil
	}
	defer cleanup()
	if resolvedConn.DBType != "mysql" && resolvedConn.DBType != "mariadb" {
		return ddlPrecheckResult{}, threshold, errDDLPrecheckUnsupportedDB
	}
	return runDDLPrecheck(ctx, db, resolvedConn.DBType, tables, unresolved, threshold), threshold, nil
}

// auditDDLPrecheckWarning records that an executor saw a non-clear pre-flight check.
func (h *TicketHandler) auditDDLPrecheckWarning(ctx context.Context, ticket *model.Ticket, userID uint64, username, ip string, result ddlPrecheckResult, threshold int, executionID uint64) {
	details := map[string]any{
		"status":              result.Status,
		"lock_holder_count":   len(result.LockHolders),
		"long_trx_count":      len(result.LongTransactions),
		"long_trx_threshold":  threshold,
		"unavailable_reasons": result.Unavailable,
	}
	if executionID != 0 {
		details["execution_id"] = executionID
	}
	h.audit.Log(ctx, repository.AuditEntry{
		ActorID:      &userID,
		ActorName:    username,
		ActionType:   "ticket_ddl_precheck_warning",
		ResourceType: "ticket",
		ResourceID:   &ticket.ID,
		Details:      h.ticketAuditDetails(ctx, ticket, details),
		IPAddress:    ip,
	})
}

func (h *TicketHandler) ddlNativePrecheckLongTrxSeconds(ctx context.Context) int {
	if h.settings != nil {
		if settings, err := h.settings.Get(ctx); err == nil && settings != nil && settings.DDLNativePrecheckLongTrxSeconds > 0 {
			return settings.DDLNativePrecheckLongTrxSeconds
		}
	}
	return model.DefaultDDLNativePrecheckLongTrxSeconds
}

// ddlPrecheckTargetTables returns the distinct tables the statements change. unresolved is true when
// any statement's target could not be determined, so the lock check cannot claim full coverage.
func ddlPrecheckTargetTables(statements []string, selectedDatabase string) ([]ddlPrecheckTable, bool) {
	tables := make([]ddlPrecheckTable, 0, len(statements))
	seen := map[string]struct{}{}
	unresolved := false
	add := func(database, table string) {
		database, table = strings.TrimSpace(database), strings.TrimSpace(table)
		if database == "" || table == "" {
			unresolved = true
			return
		}
		key := strings.ToLower(database + "." + table)
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		tables = append(tables, ddlPrecheckTable{Database: database, Table: table})
	}
	for _, statement := range statements {
		parsed, err := sqlparse.ParseSQL(sqlparse.DialectMySQL, statement)
		if err != nil || parsed == nil || len(parsed.Statements) == 0 {
			unresolved = true
			continue
		}
		for _, stmt := range parsed.Statements {
			var indexTable *tidbast.TableName
			switch node := stmt.AST.(type) {
			case *tidbast.CreateIndexStmt:
				indexTable = node.Table
			case *tidbast.DropIndexStmt:
				indexTable = node.Table
			}
			if indexTable != nil {
				database := indexTable.Schema.O
				if database == "" {
					database = selectedDatabase
				}
				add(database, indexTable.Name.O)
				continue
			}
			targets := mysqlReviewTableTargets(stmt, selectedDatabase)
			if len(targets) == 0 {
				unresolved = true
				continue
			}
			for _, target := range targets {
				add(target.database, target.table)
			}
		}
	}
	return tables, unresolved
}

func runDDLPrecheck(ctx context.Context, db *sql.DB, dbType string, tables []ddlPrecheckTable, unresolved bool, thresholdSeconds int) ddlPrecheckResult {
	result := ddlPrecheckResult{
		CheckedTables:                   tables,
		LongTransactionThresholdSeconds: thresholdSeconds,
		LockHolders:                     []ddlPrecheckLockHolder{},
		LongTransactions:                []ddlPrecheckLongTransaction{},
		Unavailable:                     []ddlPrecheckUnavailable{},
	}
	if holders, unavailable := checkDDLMetadataLockHolders(ctx, db, dbType, tables); unavailable != nil {
		result.Unavailable = append(result.Unavailable, *unavailable)
	} else {
		result.LockHolders = holders
		if unresolved {
			result.Unavailable = append(result.Unavailable, ddlPrecheckUnavailable{Check: ddlPrecheckCheckMetadataLocks, Reason: ddlPrecheckReasonTargetTablesUnresolved})
		}
	}
	if transactions, unavailable := checkDDLLongTransactions(ctx, db, thresholdSeconds); unavailable != nil {
		result.Unavailable = append(result.Unavailable, *unavailable)
	} else {
		result.LongTransactions = transactions
	}
	finalizeDDLPrecheckResult(&result)
	return result
}

// finalizeDDLPrecheckResult reports a warning whenever something was found, even if another check could
// not run; "unavailable" only means nothing was found and at least one check is missing.
func finalizeDDLPrecheckResult(result *ddlPrecheckResult) {
	if result.LockHolders == nil {
		result.LockHolders = []ddlPrecheckLockHolder{}
	}
	if result.LongTransactions == nil {
		result.LongTransactions = []ddlPrecheckLongTransaction{}
	}
	if result.Unavailable == nil {
		result.Unavailable = []ddlPrecheckUnavailable{}
	}
	if result.CheckedTables == nil {
		result.CheckedTables = []ddlPrecheckTable{}
	}
	switch {
	case len(result.LockHolders) > 0 || len(result.LongTransactions) > 0:
		result.Status = ddlPrecheckStatusWarning
	case len(result.Unavailable) > 0:
		result.Status = ddlPrecheckStatusUnavailable
	default:
		result.Status = ddlPrecheckStatusClear
	}
}

func checkDDLMetadataLockHolders(ctx context.Context, db *sql.DB, dbType string, tables []ddlPrecheckTable) ([]ddlPrecheckLockHolder, *ddlPrecheckUnavailable) {
	unavailable := func(reason string, err error) *ddlPrecheckUnavailable {
		item := &ddlPrecheckUnavailable{Check: ddlPrecheckCheckMetadataLocks, Reason: reason}
		if err != nil {
			item.Detail = err.Error()
		}
		return item
	}
	if dbType == "mariadb" {
		return nil, unavailable(ddlPrecheckReasonUnsupportedDBType, nil)
	}
	if len(tables) == 0 {
		return nil, unavailable(ddlPrecheckReasonTargetTablesUnresolved, nil)
	}
	// With performance_schema or the MDL instrument off, metadata_locks is silently empty; checking
	// them first keeps an empty result from being reported as "no lock holders".
	var performanceSchema int
	if err := db.QueryRowContext(ctx, "SELECT @@performance_schema").Scan(&performanceSchema); err != nil {
		return nil, unavailable(ddlPrecheckQueryErrorReason(err), err)
	}
	if performanceSchema == 0 {
		return nil, unavailable(ddlPrecheckReasonPerformanceSchemaOff, nil)
	}
	var enabled string
	err := db.QueryRowContext(ctx, "SELECT ENABLED FROM performance_schema.setup_instruments WHERE NAME = 'wait/lock/metadata/sql/mdl'").Scan(&enabled)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !strings.EqualFold(enabled, "YES")) {
		return nil, unavailable(ddlPrecheckReasonMDLInstrumentOff, nil)
	}
	if err != nil {
		return nil, unavailable(ddlPrecheckQueryErrorReason(err), err)
	}

	conditions := make([]string, 0, len(tables))
	args := make([]any, 0, len(tables)*2+1)
	for _, table := range tables {
		conditions = append(conditions, "(ml.OBJECT_SCHEMA = ? AND ml.OBJECT_NAME = ?)")
		args = append(args, table.Database, table.Table)
	}
	args = append(args, ddlPrecheckRowLimit)
	rows, err := db.QueryContext(ctx, `SELECT t.PROCESSLIST_ID, COALESCE(t.PROCESSLIST_USER, ''), COALESCE(t.PROCESSLIST_HOST, ''),
		       COALESCE(t.PROCESSLIST_COMMAND, ''), COALESCE(t.PROCESSLIST_TIME, 0), COALESCE(t.PROCESSLIST_INFO, ''),
		       ml.OBJECT_SCHEMA, ml.OBJECT_NAME, ml.LOCK_TYPE, ml.LOCK_STATUS
		FROM performance_schema.metadata_locks ml
		JOIN performance_schema.threads t ON t.THREAD_ID = ml.OWNER_THREAD_ID
		WHERE ml.OBJECT_TYPE = 'TABLE'
		  AND (`+strings.Join(conditions, " OR ")+`)
		  AND t.PROCESSLIST_ID IS NOT NULL
		  AND t.PROCESSLIST_ID <> CONNECTION_ID()
		ORDER BY t.PROCESSLIST_TIME DESC
		LIMIT ?`, args...)
	if err != nil {
		return nil, unavailable(ddlPrecheckQueryErrorReason(err), err)
	}
	defer rows.Close()
	holders := []ddlPrecheckLockHolder{}
	for rows.Next() {
		var holder ddlPrecheckLockHolder
		if err := rows.Scan(&holder.ThreadID, &holder.User, &holder.Host, &holder.Command, &holder.TimeSeconds, &holder.Info, &holder.Database, &holder.Table, &holder.LockType, &holder.LockStatus); err != nil {
			return nil, unavailable(ddlPrecheckReasonQueryFailed, err)
		}
		holder.Info = truncateDDLPrecheckInfo(holder.Info)
		holders = append(holders, holder)
	}
	if err := rows.Err(); err != nil {
		return nil, unavailable(ddlPrecheckQueryErrorReason(err), err)
	}
	return holders, nil
}

func checkDDLLongTransactions(ctx context.Context, db *sql.DB, thresholdSeconds int) ([]ddlPrecheckLongTransaction, *ddlPrecheckUnavailable) {
	rows, err := db.QueryContext(ctx, `SELECT trx.trx_mysql_thread_id, TIMESTAMPDIFF(SECOND, trx.trx_started, NOW()), COALESCE(trx.trx_state, ''),
		       COALESCE(p.USER, ''), COALESCE(p.HOST, ''), COALESCE(p.DB, ''), COALESCE(p.COMMAND, ''), COALESCE(p.TIME, 0), COALESCE(p.INFO, '')
		FROM information_schema.innodb_trx trx
		LEFT JOIN information_schema.processlist p ON p.ID = trx.trx_mysql_thread_id
		WHERE trx.trx_started <= NOW() - INTERVAL ? SECOND
		  AND trx.trx_mysql_thread_id <> CONNECTION_ID()
		ORDER BY trx.trx_started
		LIMIT ?`, thresholdSeconds, ddlPrecheckRowLimit)
	if err != nil {
		return nil, &ddlPrecheckUnavailable{Check: ddlPrecheckCheckLongTransactions, Reason: ddlPrecheckQueryErrorReason(err), Detail: err.Error()}
	}
	defer rows.Close()
	transactions := []ddlPrecheckLongTransaction{}
	for rows.Next() {
		var trx ddlPrecheckLongTransaction
		if err := rows.Scan(&trx.ThreadID, &trx.AgeSeconds, &trx.State, &trx.User, &trx.Host, &trx.Database, &trx.Command, &trx.TimeSeconds, &trx.Info); err != nil {
			return nil, &ddlPrecheckUnavailable{Check: ddlPrecheckCheckLongTransactions, Reason: ddlPrecheckReasonQueryFailed, Detail: err.Error()}
		}
		trx.Info = truncateDDLPrecheckInfo(trx.Info)
		transactions = append(transactions, trx)
	}
	if err := rows.Err(); err != nil {
		return nil, &ddlPrecheckUnavailable{Check: ddlPrecheckCheckLongTransactions, Reason: ddlPrecheckQueryErrorReason(err), Detail: err.Error()}
	}
	return transactions, nil
}

// ddlPrecheckQueryErrorReason maps MySQL access errors (missing PROCESS or performance_schema SELECT)
// to permission_denied so the UI can tell the DBA which grant is missing.
func ddlPrecheckQueryErrorReason(err error) string {
	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) {
		switch mysqlErr.Number {
		case 1044, 1045, 1142, 1143, 1227:
			return ddlPrecheckReasonPermissionDenied
		}
	}
	return ddlPrecheckReasonQueryFailed
}

func truncateDDLPrecheckInfo(info string) string {
	const limit = 500
	runes := []rune(info)
	if len(runes) <= limit {
		return info
	}
	return string(runes[:limit]) + "…"
}
