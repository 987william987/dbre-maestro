package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
	"github.com/dbre-maestro/maestro/internal/sqlparse"
	tidbast "github.com/pingcap/tidb/pkg/parser/ast"
)

// ADD/DROP COLUMN, even with ALGORITHM=INSTANT, recalculates the persistent statistics of every
// partition x index while holding the exclusive MDL at commit; the table is blocked for as long as that
// takes. The time is dominated by sampled pages read from storage, so running ANALYZE TABLE first warms
// those pages, and the last ANALYZE duration estimates how long the DDL will block the table.
const (
	ddlStatsWarmupMaxRounds = 5
	// Stop once a round is less than 20% faster than the previous one.
	ddlStatsWarmupMinGain = 0.2
	// No new ANALYZE round starts after this much time; a round already running is not interrupted.
	ddlStatsWarmupBudget = 30 * time.Second

	ddlStatsWarmupStopMaxRounds = "max_rounds"
	ddlStatsWarmupStopNoGain    = "no_gain"
	ddlStatsWarmupStopBudget    = "time_budget"
	ddlStatsWarmupStopError     = "error"
)

type ddlStatsWarmupTable struct {
	Database         string  `json:"database"`
	Table            string  `json:"table"`
	RoundsMs         []int64 `json:"rounds_ms"`
	EstimatedBlockMs int64   `json:"estimated_block_ms"`
	StopReason       string  `json:"stop_reason"`
	Error            string  `json:"error,omitempty"`
}

type ddlStatsWarmupResult struct {
	// Total warm-up time; only set for the warm-up that runs right before execution.
	WarmupMs int64                 `json:"warmup_ms,omitempty"`
	Tables   []ddlStatsWarmupTable `json:"tables"`
}

type ddlStatsQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// ddlStatsRebuildTables returns the tables of ALTER TABLE statements that add or drop columns; gh-ost /
// pt-osc handle index changes, so only column changes are warmed up.
func ddlStatsRebuildTables(statements []string, selectedDatabase string) []ddlPrecheckTable {
	tables := make([]ddlPrecheckTable, 0)
	seen := map[string]bool{}
	for _, statement := range statements {
		parsed, err := sqlparse.ParseSQL(sqlparse.DialectMySQL, statement)
		if err != nil || parsed == nil {
			continue
		}
		for _, stmt := range parsed.Statements {
			alter, ok := stmt.AST.(*tidbast.AlterTableStmt)
			if !ok || alter.Table == nil || !alterAddsOrDropsColumns(alter) {
				continue
			}
			database := alter.Table.Schema.O
			if database == "" {
				database = selectedDatabase
			}
			key := strings.ToLower(database + "." + alter.Table.Name.O)
			if database == "" || seen[key] {
				continue
			}
			seen[key] = true
			tables = append(tables, ddlPrecheckTable{Database: database, Table: alter.Table.Name.O})
		}
	}
	return tables
}

// warmUpDDLStats runs ANALYZE TABLE on each table until it stops getting meaningfully faster, the round
// limit is reached, or the shared time budget is spent.
func warmUpDDLStats(ctx context.Context, db ddlStatsQuerier, tables []ddlPrecheckTable, now func() time.Time) ddlStatsWarmupResult {
	start := now()
	result := ddlStatsWarmupResult{Tables: make([]ddlStatsWarmupTable, 0, len(tables))}
	for _, table := range tables {
		entry := ddlStatsWarmupTable{Database: table.Database, Table: table.Table, RoundsMs: []int64{}}
		for round := 1; ; round++ {
			if round > ddlStatsWarmupMaxRounds {
				entry.StopReason = ddlStatsWarmupStopMaxRounds
				break
			}
			if now().Sub(start) >= ddlStatsWarmupBudget {
				entry.StopReason = ddlStatsWarmupStopBudget
				break
			}
			roundStart := now()
			if err := analyzeTable(ctx, db, table); err != nil {
				entry.StopReason, entry.Error = ddlStatsWarmupStopError, err.Error()
				break
			}
			elapsed := now().Sub(roundStart).Milliseconds()
			entry.RoundsMs = append(entry.RoundsMs, elapsed)
			entry.EstimatedBlockMs = elapsed
			if n := len(entry.RoundsMs); n > 1 {
				previous := entry.RoundsMs[n-2]
				if previous <= 0 || float64(previous-elapsed)/float64(previous) < ddlStatsWarmupMinGain {
					entry.StopReason = ddlStatsWarmupStopNoGain
					break
				}
			}
		}
		result.Tables = append(result.Tables, entry)
	}
	return result
}

// analyzeTable runs ANALYZE TABLE and reports a failure MySQL returns as a result row (Msg_type=error).
func analyzeTable(ctx context.Context, db ddlStatsQuerier, table ddlPrecheckTable) error {
	rows, err := db.QueryContext(ctx, "ANALYZE TABLE "+quoteMySQLIdentifier(table.Database)+"."+quoteMySQLIdentifier(table.Table))
	if err != nil {
		return err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return err
	}
	for rows.Next() {
		values := make([]sql.NullString, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			return err
		}
		// Columns: Table, Op, Msg_type, Msg_text.
		if len(values) >= 4 && strings.EqualFold(values[2].String, "error") {
			return fmt.Errorf("analyze %s.%s: %s", table.Database, table.Table, values[3].String)
		}
	}
	return rows.Err()
}

// DDLStatsWarmup lets the executor warm a table's statistics pages and see how long an ADD/DROP COLUMN is
// expected to block it; repeating it shows the estimate dropping as more pages are cached.
func (h *TicketHandler) DDLStatsWarmup(w http.ResponseWriter, r *http.Request) {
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
		jsonErr(w, http.StatusUnprocessableEntity, "only ddl tickets support statistics warm-up")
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
		h.forbidTicketAccess(w, r, ticket, "ddl_stats_warmup", "not_executor")
		return
	}
	if err := h.ensureTicketExecutionRows(r.Context(), ticket); err != nil {
		jsonErr(w, http.StatusInternalServerError, "prepare statement executions failed")
		return
	}
	executions, err := h.tickets.ListExecutions(r.Context(), ticket.ID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "load statement executions failed")
		return
	}
	statements := make([]string, 0, len(executions))
	for _, execution := range executions {
		if (request.ExecutionID != 0 && execution.ID == request.ExecutionID) || (request.ExecutionID == 0 && execution.Status == "pending") {
			statements = append(statements, execution.SQLStmt)
		}
	}
	databaseName := ""
	if ticket.DatabaseName != nil {
		databaseName = strings.TrimSpace(*ticket.DatabaseName)
	}
	tables := ddlStatsRebuildTables(statements, databaseName)
	if len(tables) == 0 {
		jsonOK(w, ddlStatsWarmupResult{Tables: []ddlStatsWarmupTable{}})
		return
	}
	db, cleanup, resolvedConn, err := h.openTicketSQLDBWithConnection(r.Context(), *ticket.DBConnectionID, model.DBCredentialRoleReadwrite, ticket.DatabaseName)
	if err != nil {
		writeWarmupTargetError(w, err, "open database connection failed")
		return
	}
	defer cleanup()
	if resolvedConn.DBType != "mysql" {
		jsonErr(w, http.StatusUnprocessableEntity, "only mysql ddl tickets support statistics warm-up")
		return
	}
	conn, err := db.Conn(r.Context())
	if err != nil {
		writeWarmupTargetError(w, err, "open database connection failed")
		return
	}
	defer conn.Close()
	// Same guard as the DDL itself: an ANALYZE that cannot get its lock fails fast instead of queueing.
	if _, err := conn.ExecContext(r.Context(), fmt.Sprintf("SET SESSION lock_wait_timeout = %d", h.ddlNativeLockWaitTimeoutSeconds(r.Context()))); err != nil {
		writeWarmupTargetError(w, err, "set lock_wait_timeout failed")
		return
	}
	result := warmUpDDLStats(r.Context(), conn, tables, time.Now)
	h.audit.Log(r.Context(), repository.AuditEntry{
		ActorID:      &userID,
		ActorName:    middleware.UsernameFromCtx(r.Context()),
		ActionType:   "ticket_ddl_stats_warmup",
		ResourceType: "ticket",
		ResourceID:   &ticket.ID,
		Details:      h.ticketAuditDetails(r.Context(), ticket, map[string]any{"trigger": "manual", "tables": result.Tables}),
		IPAddress:    clientIP(r),
	})
	jsonOK(w, result)
}

// warmUpBeforeNativeDDL warms statistics right before an ADD/DROP COLUMN runs on the same connection, so
// the pages are still cached when the DDL commits. A failed warm-up never blocks the DDL.
func (h *TicketHandler) warmUpBeforeNativeDDL(ctx context.Context, conn ddlStatsQuerier, ticket *model.Ticket, execRow model.TicketExecution, executorID uint64) {
	databaseName := ""
	if ticket.DatabaseName != nil {
		databaseName = strings.TrimSpace(*ticket.DatabaseName)
	}
	tables := ddlStatsRebuildTables([]string{execRow.SQLStmt}, databaseName)
	if len(tables) == 0 {
		return
	}
	startedAt := time.Now()
	result := warmUpDDLStats(ctx, conn, tables, time.Now)
	result.WarmupMs = time.Since(startedAt).Milliseconds()
	warmupMs := result.WarmupMs
	slog.Info("ddl statistics warm-up complete", "ticket_id", ticket.ID, "execution_id", execRow.ID, "warmup_ms", warmupMs, "tables", result.Tables)
	if detail, err := json.Marshal(result); err == nil && h.tickets != nil {
		if err := h.tickets.MarkExecutionStatsWarmup(ctx, execRow.ID, detail); err != nil {
			slog.Warn("record ddl statistics warm-up time failed", "ticket_id", ticket.ID, "execution_id", execRow.ID, "err", err)
		}
	}
	if h.audit == nil {
		return
	}
	actorID := executorID
	h.audit.Log(ctx, repository.AuditEntry{
		ActorID:      &actorID,
		ActorName:    h.auditActorName(ctx, &actorID, ""),
		ActionType:   "ticket_ddl_stats_warmup",
		ResourceType: "ticket",
		ResourceID:   &ticket.ID,
		Details:      h.ticketAuditDetails(ctx, ticket, map[string]any{"trigger": "execution", "execution_id": execRow.ID, "seq": execRow.Seq, "warmup_ms": warmupMs, "tables": result.Tables}),
	})
}

// writeWarmupTargetError answers a warm-up that could not reach or use the ticket's database.
func writeWarmupTargetError(w http.ResponseWriter, err error, fallback string) {
	if status, message, ok := targetRefusal(err); ok {
		jsonErr(w, status, message)
		return
	}
	if writeConnectFailure(w, nil, model.DBCredentialRoleReadwrite, err) {
		return
	}
	slog.Warn("ddl statistics warm-up failed", "step", fallback, "err", err)
	jsonErr(w, http.StatusInternalServerError, fallback)
}
