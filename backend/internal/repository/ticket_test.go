package repository

import (
	"context"
	"regexp"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/jmoiron/sqlx"
)

func TestTicketListIncludesWorkflowSnapshotReviewer(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	repo := NewTicketRepo(sqlx.NewDb(db, "sqlmock"))
	reviewerID := uint64(7)
	createdAt := time.Date(2026, 6, 22, 8, 0, 0, 0, time.UTC)
	updatedAt := createdAt

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT COUNT(*) FROM tickets t LEFT JOIN users u ON u.id = t.submitter_id WHERE 1=1 AND (t.submitter_id = ? OR EXISTS (
			SELECT 1
			FROM ticket_workflow_snapshots tws
			WHERE tws.ticket_id = t.id
			  AND (
			    JSON_CONTAINS(tws.approval_user_ids, ?)
			    OR JSON_CONTAINS(tws.admin_user_ids, ?)
			    OR (t.status = ? AND JSON_CONTAINS(tws.executor_user_ids, ?))
			  )
		))`)).
		WithArgs(reviewerID, "7", "7", model.TicketStatusPendingExecution, "7").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))

	mock.ExpectQuery(`(?s)SELECT t\.id,t\.ticket_no.*LEFT JOIN users reviewer.*LEFT JOIN users executor.*LEFT JOIN users revoker.*LEFT JOIN db_connections dbc.*WHERE 1=1 AND \(t\.submitter_id = \?.*ORDER BY CASE WHEN t\.status IN \(\?, \?, \?\) THEN 0 ELSE 1 END, t\.created_at DESC LIMIT \? OFFSET \?`).
		WithArgs(
			reviewerID,
			"7",
			"7",
			model.TicketStatusPendingExecution,
			"7",
			model.TicketStatusPendingReview,
			model.TicketStatusPendingExecution,
			model.TicketStatusNeedsAdminAttention,
			20,
			0,
		).
		WillReturnRows(ticketListRows().AddRow(
			uint64(1),
			"TK-1",
			"Query Access",
			nil,
			model.TicketTypeQueryAccess,
			uint64(4),
			"prod",
			"app",
			nil,
			model.TicketStatusPendingReview,
			uint64(2),
			"submitter",
			uint64(7),
			"reviewer",
			uint64(8),
			"executor",
			uint64(9),
			"revoker",
			nil,
			nil,
			nil,
			createdAt,
			updatedAt,
		))

	tickets, total, err := repo.List(context.Background(), TicketListFilter{VisibleToUserID: &reviewerID}, 20, 0)
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if total != 1 {
		t.Fatalf("total = %d, want 1", total)
	}
	if len(tickets) != 1 || tickets[0].ID != 1 || tickets[0].SubmitterName != "submitter" || tickets[0].DBConnectionName == nil || *tickets[0].DBConnectionName != "prod" || tickets[0].ReviewerName == nil || *tickets[0].ReviewerName != "reviewer" || tickets[0].ExecutorName == nil || *tickets[0].ExecutorName != "executor" || tickets[0].RevokedByName == nil || *tickets[0].RevokedByName != "revoker" {
		t.Fatalf("tickets = %#v, want ticket 1", tickets)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock expectations not met: %v", err)
	}
}

func TestExecutionPrecheckFailureAtomicallyFailsItsChangePlan(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := NewTicketRepo(sqlx.NewDb(db, "sqlmock"))
	gate := ChangePlanExecutionGate{PlanID: 9, StageID: 4, ItemID: 10}
	mock.ExpectBegin()
	mock.ExpectExec(`UPDATE change_plan_items SET execution_precheck_status='failed'`).WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), uint64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT position FROM change_plan_stages`).WithArgs(uint64(4), uint64(9)).WillReturnRows(sqlmock.NewRows([]string{"position"}).AddRow(2))
	mock.ExpectQuery(`SELECT id,plan_no,status FROM change_plans.*FOR UPDATE`).WithArgs(uint64(9)).WillReturnRows(sqlmock.NewRows([]string{"id", "plan_no", "status"}).AddRow(9, "CP-009", model.ChangePlanStatusActive))
	mock.ExpectQuery(`SELECT t.id,t.ticket_no,t.status.*FOR UPDATE`).WithArgs(uint64(9)).WillReturnRows(sqlmock.NewRows([]string{"id", "ticket_no", "status"}))
	mock.ExpectExec(`UPDATE change_plan_items i JOIN change_plan_stages`).WithArgs("execution_precheck_failed", "line 8: table missing", sqlmock.AnyArg(), uint64(10), uint64(9)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE change_plans SET status=\?`).WithArgs(model.ChangePlanStatusFailed, "execution_precheck_failed", "line 8: table missing", sqlmock.AnyArg(), uint64(9)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE change_plan_stages SET status=\?`).WithArgs(model.ChangePlanStatusFailed, sqlmock.AnyArg(), uint64(9)).WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec(`INSERT INTO audit_logs.*'change_plan'`).WithArgs("change_plan_failed", uint64(9), sqlmock.AnyArg(), sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	result, err := repo.BlockChangePlanExecutionPrecheck(context.Background(), gate, "line 8: table missing")
	if err != nil || result == nil || result.TargetStatus != model.ChangePlanStatusFailed {
		t.Fatalf("BlockChangePlanExecutionPrecheck() = %#v, %v", result, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestPlatformOperationDailyCountsCombinesTicketsAndQueryHistory(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	repo := NewTicketRepo(sqlx.NewDb(db, "sqlmock"))
	start := time.Date(2026, 8, 9, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 9, 8, 0, 0, 0, 0, time.UTC)
	mock.ExpectQuery("SELECT DATE_FORMAT\\(created_at, '.+'\\) AS date_key, ticket_type AS operation_type, COUNT\\(\\*\\) AS count").
		WithArgs(
			start, end,
			model.TicketTypeDDL,
			model.TicketTypeDML,
			model.TicketTypeRedisCommand,
			model.TicketTypeSQLExport,
			model.TicketTypeQueryAccess,
			model.TicketTypeSensitiveQueryAccess,
			start, end,
		).
		WillReturnRows(sqlmock.NewRows([]string{"date_key", "operation_type", "count"}).
			AddRow("2026-09-06", "ddl", 3).
			AddRow("2026-09-06", "query", 12))

	counts, err := repo.PlatformOperationDailyCounts(context.Background(), start, end)
	if err != nil {
		t.Fatalf("PlatformOperationDailyCounts() error = %v", err)
	}
	if len(counts) != 2 || counts[0].Type != "ddl" || counts[1].Count != 12 {
		t.Fatalf("counts = %#v", counts)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock expectations not met: %v", err)
	}
}

func TestTicketListFiltersByTicketNoTitleAndSubmitter(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	repo := NewTicketRepo(sqlx.NewDb(db, "sqlmock"))
	ticketNo := "TK-2026"
	title := "Export"
	submitter := "alice"
	createdAt := time.Date(2026, 6, 24, 8, 0, 0, 0, time.UTC)
	updatedAt := createdAt

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT COUNT(*) FROM tickets t LEFT JOIN users u ON u.id = t.submitter_id WHERE 1=1 AND t.ticket_no LIKE ? AND t.title LIKE ? AND u.username LIKE ?`)).
		WithArgs("%TK-2026%", "%Export%", "%alice%").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))

	mock.ExpectQuery(`(?s)SELECT t\.id,t\.ticket_no.*LEFT JOIN users reviewer.*LEFT JOIN users executor.*LEFT JOIN users revoker.*LEFT JOIN db_connections dbc.*WHERE 1=1 AND t\.ticket_no LIKE \? AND t\.title LIKE \? AND u\.username LIKE \? ORDER BY CASE WHEN t\.status IN \(\?, \?, \?\) THEN 0 ELSE 1 END, t\.created_at DESC LIMIT \? OFFSET \?`).
		WithArgs(
			"%TK-2026%",
			"%Export%",
			"%alice%",
			model.TicketStatusPendingReview,
			model.TicketStatusPendingExecution,
			model.TicketStatusNeedsAdminAttention,
			20,
			0,
		).
		WillReturnRows(ticketListRows().AddRow(
			uint64(10),
			"TK-20260624-080000000-ABCDEF",
			"Export data",
			nil,
			model.TicketTypeSQLExport,
			nil,
			nil,
			nil,
			nil,
			model.TicketStatusPendingReview,
			uint64(2),
			"alice",
			nil,
			nil,
			nil,
			nil,
			nil,
			nil,
			nil,
			nil,
			nil,
			createdAt,
			updatedAt,
		))

	tickets, total, err := repo.List(context.Background(), TicketListFilter{TicketNo: &ticketNo, Title: &title, Submitter: &submitter}, 20, 0)
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if total != 1 {
		t.Fatalf("total = %d, want 1", total)
	}
	if len(tickets) != 1 || tickets[0].ID != 10 {
		t.Fatalf("tickets = %#v, want ticket 10", tickets)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock expectations not met: %v", err)
	}
}

func TestTicketGetByTicketNo(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	repo := NewTicketRepo(sqlx.NewDb(db, "sqlmock"))
	createdAt := time.Date(2026, 6, 22, 8, 0, 0, 0, time.UTC)
	updatedAt := createdAt

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT * FROM tickets WHERE ticket_no = ?`)).
		WithArgs("TK-20260622-080000000-ABCDEF").
		WillReturnRows(ticketRows().AddRow(
			uint64(9),
			"TK-20260622-080000000-ABCDEF",
			"DDL",
			nil,
			"ALTER TABLE orders ADD COLUMN note VARCHAR(255);",
			model.TicketTypeDDL,
			nil,
			uint64(1),
			"orders",
			model.TicketStatusPendingReview,
			uint64(2),
			nil,
			nil,
			nil,
			nil,
			nil,
			nil,
			nil,
			nil,
			nil,
			nil,
			nil,
			createdAt,
			updatedAt,
		))

	ticket, err := repo.GetByTicketNo(context.Background(), "TK-20260622-080000000-ABCDEF")
	if err != nil {
		t.Fatalf("GetByTicketNo() error = %v", err)
	}
	if ticket == nil || ticket.ID != 9 {
		t.Fatalf("ticket = %#v, want ticket 9", ticket)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock expectations not met: %v", err)
	}
}

// Instance and database filters let reviewers find every ticket that touched a
// given cluster or schema; the count must join db_connections so totals match.
func TestTicketListFiltersByDBConnectionAndDatabase(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	repo := NewTicketRepo(sqlx.NewDb(db, "sqlmock"))
	connection := "mainapp"
	database := "app_db"

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT COUNT(*) FROM tickets t LEFT JOIN users u ON u.id = t.submitter_id LEFT JOIN db_connections dbc ON dbc.id = t.db_connection_id WHERE 1=1 AND dbc.name LIKE ? AND t.database_name LIKE ?`)).
		WithArgs("%mainapp%", "%app_db%").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery(`(?s)SELECT t\.id,t\.ticket_no.*LEFT JOIN db_connections dbc.*WHERE 1=1 AND dbc\.name LIKE \? AND t\.database_name LIKE \? ORDER BY`).
		WithArgs("%mainapp%", "%app_db%", model.TicketStatusPendingReview, model.TicketStatusPendingExecution, model.TicketStatusNeedsAdminAttention, 20, 0).
		WillReturnRows(ticketListRows())

	if _, _, err := repo.List(context.Background(), TicketListFilter{DBConnection: &connection, Database: &database}, 20, 0); err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("ExpectationsWereMet() error = %v", err)
	}
}

// The dashboard's ticket lists are defined by several statuses at once ("failed, stopped or interrupted"),
// and "view all" has to open the ticket list on exactly those tickets. One status still works as before.
func TestTicketListFiltersBySeveralStatuses(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()
	repo := NewTicketRepo(sqlx.NewDb(db, "sqlmock"))

	mock.ExpectQuery(`(?s)SELECT COUNT\(\*\) FROM tickets t .*WHERE 1=1 AND t\.status IN \(\?, \?, \?\)`).
		WithArgs(model.TicketStatusFailed, model.TicketStatusStopped, model.TicketStatusInterrupted).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery(`(?s)SELECT t\.id,t\.ticket_no.*WHERE 1=1 AND t\.status IN \(\?, \?, \?\) ORDER BY`).
		WithArgs(model.TicketStatusFailed, model.TicketStatusStopped, model.TicketStatusInterrupted,
			model.TicketStatusPendingReview, model.TicketStatusPendingExecution, model.TicketStatusNeedsAdminAttention, 20, 0).
		WillReturnRows(ticketListRows())
	statuses := []model.TicketStatus{model.TicketStatusFailed, model.TicketStatusStopped, model.TicketStatusInterrupted}
	if _, _, err := repo.List(context.Background(), TicketListFilter{Statuses: statuses}, 20, 0); err != nil {
		t.Fatalf("List() error = %v", err)
	}

	mock.ExpectQuery(`(?s)SELECT COUNT\(\*\) FROM tickets t .*WHERE 1=1 AND t\.status IN \(\?\)`).
		WithArgs(model.TicketStatusFailed).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery(`(?s)SELECT t\.id,t\.ticket_no.*WHERE 1=1 AND t\.status IN \(\?\) ORDER BY`).
		WithArgs(model.TicketStatusFailed, model.TicketStatusPendingReview, model.TicketStatusPendingExecution, model.TicketStatusNeedsAdminAttention, 20, 0).
		WillReturnRows(ticketListRows())
	if _, _, err := repo.List(context.Background(), TicketListFilter{Statuses: statuses[:1]}, 20, 0); err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("ExpectationsWereMet() error = %v", err)
	}
}

func TestActiveTicketsBySubmitterExcludesApproved(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	repo := NewTicketRepo(sqlx.NewDb(db, "sqlmock"))
	submitterID := uint64(9)

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT * FROM tickets WHERE submitter_id = ? AND status IN (?, ?, ?, ?) ORDER BY updated_at DESC LIMIT ?`)).
		WithArgs(
			submitterID,
			model.TicketStatusPendingReview,
			model.TicketStatusPendingExecution,
			model.TicketStatusExecuting,
			model.TicketStatusNeedsAdminAttention,
			6,
		).
		WillReturnRows(ticketRows())

	tickets, err := repo.ActiveTicketsBySubmitter(context.Background(), submitterID, 6)
	if err != nil {
		t.Fatalf("ActiveTicketsBySubmitter() error = %v", err)
	}
	if len(tickets) != 0 {
		t.Fatalf("tickets = %#v, want none", tickets)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock expectations not met: %v", err)
	}
}

func TestRecentTicketsBySubmitterPrioritizesOpenWorkflowStatuses(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	repo := NewTicketRepo(sqlx.NewDb(db, "sqlmock"))
	submitterID := uint64(9)

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT * FROM tickets WHERE submitter_id = ? ORDER BY CASE WHEN status IN (?, ?, ?, ?) THEN 0 ELSE 1 END, updated_at DESC LIMIT ?`)).
		WithArgs(
			submitterID,
			model.TicketStatusPendingReview,
			model.TicketStatusPendingExecution,
			model.TicketStatusExecuting,
			model.TicketStatusNeedsAdminAttention,
			6,
		).
		WillReturnRows(ticketRows())

	tickets, err := repo.RecentTicketsBySubmitter(context.Background(), submitterID, 6)
	if err != nil {
		t.Fatalf("RecentTicketsBySubmitter() error = %v", err)
	}
	if len(tickets) != 0 {
		t.Fatalf("tickets = %#v, want none", tickets)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock expectations not met: %v", err)
	}
}

func TestTicketUpdateStatusStoresWithdrawReason(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	repo := NewTicketRepo(sqlx.NewDb(db, "sqlmock"))
	reason := "需求改變，先撤回"

	mock.ExpectExec(regexp.QuoteMeta(`UPDATE tickets SET status = ?, updated_at = ?, rejection_reason = ?, withdrawn_at = ? WHERE id = ? AND status = ?`)).
		WithArgs(model.TicketStatusWithdrawn, sqlmock.AnyArg(), reason, sqlmock.AnyArg(), uint64(12), model.TicketStatusPendingReview).
		WillReturnResult(sqlmock.NewResult(0, 1))

	ok, err := repo.UpdateStatus(context.Background(), 12, model.TicketStatusPendingReview, model.TicketStatusWithdrawn, nil, nil, &reason)
	if err != nil {
		t.Fatalf("UpdateStatus() error = %v", err)
	}
	if !ok {
		t.Fatal("UpdateStatus() ok = false, want true")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock expectations not met: %v", err)
	}
}

func TestTicketSetExecutorIfEmptyDoesNotOverwriteExistingExecutor(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	repo := NewTicketRepo(sqlx.NewDb(db, "sqlmock"))

	mock.ExpectExec(regexp.QuoteMeta(`UPDATE tickets SET executor_id = COALESCE(executor_id, ?), updated_at = ? WHERE id = ?`)).
		WithArgs(uint64(7), sqlmock.AnyArg(), uint64(12)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	if err := repo.SetExecutorIfEmpty(context.Background(), 12, 7); err != nil {
		t.Fatalf("SetExecutorIfEmpty() error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock expectations not met: %v", err)
	}
}

func TestTicketStartExecutionStoresRunMode(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	repo := NewTicketRepo(sqlx.NewDb(db, "sqlmock"))
	dmlExecutionMode := model.TicketDMLExecutionModeWholeTicket

	mock.ExpectExec(regexp.QuoteMeta(`UPDATE tickets SET status = 'executing', executor_id = ?, execution_requested_at = COALESCE(execution_requested_at, ?), execution_run_mode = ?, dml_execution_mode = COALESCE(?, dml_execution_mode), started_at = ?, updated_at = ?
         WHERE id = ? AND status = 'pending_execution'`)).
		WithArgs(uint64(7), sqlmock.AnyArg(), model.TicketExecutionRunModeBatch, model.TicketDMLExecutionModeWholeTicket, sqlmock.AnyArg(), sqlmock.AnyArg(), uint64(12)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	ok, err := repo.StartExecution(context.Background(), 12, 7, model.TicketExecutionRunModeBatch, &dmlExecutionMode)
	if err != nil {
		t.Fatalf("StartExecution() error = %v", err)
	}
	if !ok {
		t.Fatal("StartExecution() ok = false, want true")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock expectations not met: %v", err)
	}
}

func TestTicketClaimManualStatementExecutionRejectsFullTicketRunMode(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	repo := NewTicketRepo(sqlx.NewDb(db, "sqlmock"))

	mock.ExpectExec(regexp.QuoteMeta(`UPDATE tickets
		 SET status = CASE WHEN status = 'pending_execution' THEN 'executing' ELSE status END,
		     executor_id = COALESCE(executor_id, ?),
		     execution_requested_at = COALESCE(execution_requested_at, ?),
		     execution_run_mode = CASE WHEN execution_run_mode IS NULL OR execution_run_mode = '' THEN ? ELSE execution_run_mode END,
		     started_at = COALESCE(started_at, ?),
		     updated_at = ?
		 WHERE id = ?
		   AND status IN ('pending_execution', 'executing')
		   AND (execution_run_mode IS NULL OR execution_run_mode = '' OR execution_run_mode = ?)`)).
		WithArgs(uint64(7), sqlmock.AnyArg(), model.TicketExecutionRunModeManualStatement, sqlmock.AnyArg(), sqlmock.AnyArg(), uint64(12), model.TicketExecutionRunModeManualStatement).
		WillReturnResult(sqlmock.NewResult(0, 0))

	ok, err := repo.ClaimManualStatementExecution(context.Background(), 12, 7)
	if err != nil {
		t.Fatalf("ClaimManualStatementExecution() error = %v", err)
	}
	if ok {
		t.Fatal("ClaimManualStatementExecution() ok = true, want false when full-ticket run mode already owns execution")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock expectations not met: %v", err)
	}
}

func TestTicketRecoverExecutingTicketsKeepsPartialManualTicketResumable(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	repo := NewTicketRepo(sqlx.NewDb(db, "sqlmock"))
	ticketID := uint64(42)

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM tickets WHERE status = ? FOR UPDATE`)).
		WithArgs(model.TicketStatusExecuting).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(ticketID))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT * FROM tickets WHERE id = ? FOR UPDATE`)).
		WithArgs(ticketID).
		WillReturnRows(sqlmock.NewRows([]string{"id", "execution_run_mode"}).AddRow(ticketID, model.TicketExecutionRunModeManualStatement))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT * FROM ticket_executions WHERE ticket_id = ? ORDER BY seq`)).
		WithArgs(ticketID).
		WillReturnRows(ticketExecutionRows().
			AddRow(uint64(101), ticketID, 1, "ALTER TABLE a ADD COLUMN c INT", "completed", int64(0), nil, time.Now(), time.Now(), int64(12), time.Now(), "mysql_thread_id", uint64(123), nil, "completed").
			AddRow(uint64(102), ticketID, 2, "ALTER TABLE b ADD COLUMN c INT", "pending", nil, nil, nil, nil, nil, nil, nil, nil, nil, nil))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE tickets SET status = ?, updated_at = ? WHERE id = ?`)).
		WithArgs(model.TicketStatusExecuting, sqlmock.AnyArg(), ticketID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	recoveries, err := repo.RecoverExecutingTickets(context.Background())
	if err != nil {
		t.Fatalf("RecoverExecutingTickets() error = %v", err)
	}
	if len(recoveries) != 1 {
		t.Fatalf("recoveries len = %d, want 1", len(recoveries))
	}
	if recoveries[0].Status != model.TicketStatusExecuting {
		t.Fatalf("status = %s, want executing", recoveries[0].Status)
	}
	if len(recoveries[0].FailedExecutionIDs) != 0 {
		t.Fatalf("failed execution IDs = %#v, want empty", recoveries[0].FailedExecutionIDs)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock expectations not met: %v", err)
	}
}

func TestTicketRecoverExecutingTicketsFailsRunningStatements(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	repo := NewTicketRepo(sqlx.NewDb(db, "sqlmock"))
	ticketID := uint64(43)
	executionID := uint64(201)
	sentToDBAt := time.Now()

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM tickets WHERE status = ? FOR UPDATE`)).
		WithArgs(model.TicketStatusExecuting).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(ticketID))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT * FROM tickets WHERE id = ? FOR UPDATE`)).
		WithArgs(ticketID).
		WillReturnRows(sqlmock.NewRows([]string{"id", "execution_run_mode"}).AddRow(ticketID, model.TicketExecutionRunModeBatch))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT * FROM ticket_executions WHERE ticket_id = ? ORDER BY seq`)).
		WithArgs(ticketID).
		WillReturnRows(ticketExecutionRows().
			AddRow(executionID, ticketID, 1, "ALTER TABLE a ADD COLUMN c INT", "running", nil, nil, time.Now(), nil, nil, sentToDBAt, "postgres_pid", uint64(4567), nil, "sent_to_db"))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE ticket_executions
					 SET status = 'failed',
					     error_msg = ?,
					     completed_at = ?,
					     duration_ms = NULL,
					     interruption_reason = ?,
					     outcome_confidence = ?
					 WHERE id = ?`)).
		WithArgs("service restarted during execution; database outcome unknown; last known postgres_pid=4567", sqlmock.AnyArg(), "service_restart", "outcome_unknown", executionID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE tickets SET status = ?, completed_at = ?, updated_at = ? WHERE id = ?`)).
		WithArgs(model.TicketStatusFailed, sqlmock.AnyArg(), sqlmock.AnyArg(), ticketID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	recoveries, err := repo.RecoverExecutingTickets(context.Background())
	if err != nil {
		t.Fatalf("RecoverExecutingTickets() error = %v", err)
	}
	if len(recoveries) != 1 {
		t.Fatalf("recoveries len = %d, want 1", len(recoveries))
	}
	if recoveries[0].Status != model.TicketStatusFailed {
		t.Fatalf("status = %s, want failed", recoveries[0].Status)
	}
	if len(recoveries[0].FailedExecutionIDs) != 1 || recoveries[0].FailedExecutionIDs[0] != executionID {
		t.Fatalf("failed execution IDs = %#v, want [%d]", recoveries[0].FailedExecutionIDs, executionID)
	}
	if len(recoveries[0].FailedExecutions) != 1 {
		t.Fatalf("failed execution details = %#v, want one detail", recoveries[0].FailedExecutions)
	}
	detail := recoveries[0].FailedExecutions[0]
	if detail.DBProcessType == nil || *detail.DBProcessType != "postgres_pid" || detail.DBProcessID == nil || *detail.DBProcessID != 4567 {
		t.Fatalf("failed execution runtime detail = %#v, want postgres pid 4567", detail)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock expectations not met: %v", err)
	}
}

func TestPlatformExecutionRiskStatsScansSnakeCaseColumns(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	repo := NewTicketRepo(sqlx.NewDb(db, "sqlmock"))
	mock.ExpectQuery(`(?s)SELECT.*recent_failed.*FROM ticket_executions.*WHERE completed_at >= \?`).
		WithArgs(sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{
			"recent_failed",
			"manually_stopped",
			"service_shutdown",
			"outcome_unknown",
			"not_sent",
			"db_explicit_error",
		}).AddRow(6, 1, 2, 3, 4, 5))
	mock.ExpectQuery(`(?s)SELECT.*outcome_confidence.*FROM ticket_executions.*GROUP BY`).
		WithArgs(sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"key_name", "count"}).AddRow("outcome_unknown", 3))
	mock.ExpectQuery(`(?s)SELECT.*interruption_reason.*FROM ticket_executions.*GROUP BY`).
		WithArgs(sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"key_name", "count"}).AddRow("service_shutdown", 2))

	stats, err := repo.PlatformExecutionRiskStats(context.Background())
	if err != nil {
		t.Fatalf("PlatformExecutionRiskStats() error = %v", err)
	}
	if stats.RecentFailed != 6 || stats.ManuallyStopped != 1 || stats.ServiceShutdown != 2 || stats.OutcomeUnknown != 3 || stats.NotSent != 4 || stats.DBExplicitError != 5 {
		t.Fatalf("stats = %#v, want snake_case columns scanned into execution risk fields", stats)
	}
	if len(stats.ByOutcome) != 1 || stats.ByOutcome[0].Key != "outcome_unknown" {
		t.Fatalf("ByOutcome = %#v, want outcome_unknown", stats.ByOutcome)
	}
	if len(stats.ByInterruption) != 1 || stats.ByInterruption[0].Key != "service_shutdown" {
		t.Fatalf("ByInterruption = %#v, want service_shutdown", stats.ByInterruption)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock expectations not met: %v", err)
	}
}

func TestTicketDashboardSummaryAggregatesOneGroupedQuery(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()
	repo := NewTicketRepo(sqlx.NewDb(db, "sqlmock"))
	mock.ExpectQuery(`SELECT ticket_type, status, COUNT\(\*\) AS count FROM tickets WHERE submitter_id = \? GROUP BY ticket_type, status`).
		WithArgs(uint64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"ticket_type", "status", "count"}).
			AddRow("ddl", "completed", 3).
			AddRow("ddl", "failed", 1).
			AddRow("dml", "completed", 2))

	summary, err := repo.TicketDashboardSummary(context.Background(), ptrUint64(7))
	if err != nil {
		t.Fatalf("TicketDashboardSummary() error = %v", err)
	}
	if summary.Total != 6 || len(summary.ByType) != 2 || summary.ByType[0] != (WorkflowDashboardCount{Key: "ddl", Count: 4}) {
		t.Fatalf("summary = %#v, want total 6 and ddl count 4", summary)
	}
	if len(summary.ByStatus) != 2 || summary.ByStatus[0] != (WorkflowDashboardCount{Key: "completed", Count: 5}) {
		t.Fatalf("ByStatus = %#v, want completed count 5", summary.ByStatus)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock expectations not met: %v", err)
	}
}

func ptrUint64(value uint64) *uint64 { return &value }

func TestAggregateTicketStatusFromCountsRespectsExecutionRunMode(t *testing.T) {
	t.Parallel()

	manual := model.TicketExecutionRunModeManualStatement
	batch := model.TicketExecutionRunModeBatch
	workflowAuto := model.TicketExecutionRunModeWorkflowAuto
	wholeTicket := model.TicketExecutionRunModeWholeTicket

	cases := []struct {
		name      string
		total     int
		pending   int
		running   int
		completed int
		failed    int
		runMode   *string
		want      model.TicketStatus
	}{
		{
			name:      "manual statement keeps executing when some statements are still pending",
			total:     3,
			pending:   1,
			running:   0,
			completed: 1,
			failed:    1,
			runMode:   &manual,
			want:      model.TicketStatusExecuting,
		},
		{
			name:      "manual statement fails when all statements are terminal and one failed",
			total:     3,
			pending:   0,
			running:   0,
			completed: 2,
			failed:    1,
			runMode:   &manual,
			want:      model.TicketStatusFailed,
		},
		{
			name:      "batch fails when any statement failed",
			total:     3,
			pending:   1,
			running:   0,
			completed: 1,
			failed:    1,
			runMode:   &batch,
			want:      model.TicketStatusFailed,
		},
		{
			name:      "batch stays executing while statements are still pending and none failed",
			total:     3,
			pending:   1,
			running:   0,
			completed: 2,
			failed:    0,
			runMode:   &batch,
			want:      model.TicketStatusExecuting,
		},
		{
			name:      "workflow auto fails when any statement failed",
			total:     3,
			pending:   1,
			running:   0,
			completed: 1,
			failed:    1,
			runMode:   &workflowAuto,
			want:      model.TicketStatusFailed,
		},
		{
			name:      "whole ticket fails when any statement failed or stopped",
			total:     3,
			pending:   1,
			running:   0,
			completed: 1,
			failed:    1,
			runMode:   &wholeTicket,
			want:      model.TicketStatusFailed,
		},
		{
			name:      "whole ticket stays executing while later statements are still pending and no failure exists",
			total:     3,
			pending:   1,
			running:   0,
			completed: 2,
			failed:    0,
			runMode:   &wholeTicket,
			want:      model.TicketStatusExecuting,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := AggregateTicketStatusFromCounts(tc.total, tc.pending, tc.running, tc.completed, tc.failed, tc.runMode)
			if got != tc.want {
				t.Fatalf("AggregateTicketStatusFromCounts() = %s, want %s", got, tc.want)
			}
		})
	}
}

func ticketRows() *sqlmock.Rows {
	return sqlmock.NewRows([]string{
		"id",
		"ticket_no",
		"title",
		"description",
		"sql_content",
		"ticket_type",
		"contains_sensitive",
		"db_connection_id",
		"database_name",
		"status",
		"submitter_id",
		"reviewer_id",
		"executor_id",
		"review_comment",
		"rejection_reason",
		"scheduled_at",
		"started_at",
		"completed_at",
		"approved_duration_minutes",
		"approved_until",
		"revoked_at",
		"revoked_by",
		"created_at",
		"updated_at",
	})
}

func ticketListRows() *sqlmock.Rows {
	return sqlmock.NewRows([]string{
		"id", "ticket_no", "title", "description", "ticket_type",
		"db_connection_id", "db_connection_name", "database_name", "schema_name", "status",
		"submitter_id", "submitter_name", "reviewer_id", "reviewer_name",
		"executor_id", "executor_name", "revoked_by", "revoked_by_name",
		"source_change_plan_item_id", "source_change_plan_id", "source_change_plan_no",
		"created_at", "updated_at",
	})
}

func ticketExecutionRows() *sqlmock.Rows {
	return sqlmock.NewRows([]string{
		"id",
		"ticket_id",
		"seq",
		"sql_stmt",
		"status",
		"rows_affected",
		"error_msg",
		"started_at",
		"completed_at",
		"duration_ms",
		"sent_to_db_at",
		"db_process_type",
		"db_process_id",
		"interruption_reason",
		"outcome_confidence",
	})
}

// A lock wait timeout retry must reopen the ticket and re-queue the statement atomically; otherwise a
// double click or a concurrently running statement could run the same DDL twice.
func TestTicketRetryLockWaitTimeoutExecutionReopensTicketAndRequeuesStatement(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()
	repo := NewTicketRepo(sqlx.NewDb(db, "sqlmock"))

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE tickets
		 SET status = 'executing',`)).
		WithArgs(model.TicketExecutionRunModeManualStatement, sqlmock.AnyArg(), uint64(12), model.TicketTypeDDL, uint64(12)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE ticket_executions
		 SET status = 'pending',
		     lock_wait_retry_count = lock_wait_retry_count + 1`)).
		WithArgs(uint64(101), uint64(12), model.TicketExecutionInterruptionLockWaitTimeout, 3).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	ok, err := repo.RetryLockWaitTimeoutExecution(context.Background(), 12, 101, 3)
	if err != nil || !ok {
		t.Fatalf("RetryLockWaitTimeoutExecution() = %v, %v; want true, nil", ok, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock expectations not met: %v", err)
	}
}

// Once the retry limit is reached (or the failure was not a lock wait timeout) the statement must not
// be re-queued, and the ticket reopen must be rolled back so the ticket stays failed.
func TestTicketRetryLockWaitTimeoutExecutionRollsBackWhenStatementNotRetryable(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()
	repo := NewTicketRepo(sqlx.NewDb(db, "sqlmock"))

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE tickets
		 SET status = 'executing',`)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE ticket_executions
		 SET status = 'pending',`)).
		WithArgs(uint64(101), uint64(12), model.TicketExecutionInterruptionLockWaitTimeout, 3).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectRollback()

	ok, err := repo.RetryLockWaitTimeoutExecution(context.Background(), 12, 101, 3)
	if err != nil || ok {
		t.Fatalf("RetryLockWaitTimeoutExecution() = %v, %v; want false, nil", ok, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock expectations not met: %v", err)
	}
}

// A ticket that is running another statement, belongs to a change plan, or is not DDL must not be reopened.
func TestTicketRetryLockWaitTimeoutExecutionSkipsTicketThatCannotReopen(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()
	repo := NewTicketRepo(sqlx.NewDb(db, "sqlmock"))

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(`AND source_change_plan_item_id IS NULL
		   AND NOT EXISTS (SELECT 1 FROM ticket_executions WHERE ticket_id = ? AND status = 'running')`)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectRollback()

	ok, err := repo.RetryLockWaitTimeoutExecution(context.Background(), 12, 101, 3)
	if err != nil || ok {
		t.Fatalf("RetryLockWaitTimeoutExecution() = %v, %v; want false, nil", ok, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("mock expectations not met: %v", err)
	}
}

// A ticket whose execution has ended records when, whatever the way it ended: the detail page shows that time,
// and an interrupted ticket used to have none. A ticket that can still run must not get an end time.
func TestSetExecutionAggregateStatusRecordsEndTime(t *testing.T) {
	ended := []model.TicketStatus{model.TicketStatusCompleted, model.TicketStatusFailed, model.TicketStatusStopped, model.TicketStatusInterrupted}
	for _, status := range ended {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatalf("sqlmock.New: %v", err)
		}
		repo := NewTicketRepo(sqlx.NewDb(db, "sqlmock"))
		mock.ExpectExec(`UPDATE tickets SET status = \?, completed_at = \?, updated_at = \? WHERE id = \?`).
			WithArgs(status, sqlmock.AnyArg(), sqlmock.AnyArg(), uint64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		if err := repo.SetExecutionAggregateStatus(context.Background(), 7, status); err != nil {
			t.Fatalf("SetExecutionAggregateStatus(%s) error = %v", status, err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("%s: %v", status, err)
		}
		db.Close()
	}

	for _, status := range []model.TicketStatus{model.TicketStatusExecuting, model.TicketStatusPendingExecution} {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatalf("sqlmock.New: %v", err)
		}
		repo := NewTicketRepo(sqlx.NewDb(db, "sqlmock"))
		mock.ExpectExec(`UPDATE tickets SET status = \?, updated_at = \? WHERE id = \?`).
			WithArgs(status, sqlmock.AnyArg(), uint64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		if err := repo.SetExecutionAggregateStatus(context.Background(), 7, status); err != nil {
			t.Fatalf("SetExecutionAggregateStatus(%s) error = %v", status, err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("%s: %v", status, err)
		}
		db.Close()
	}
}
