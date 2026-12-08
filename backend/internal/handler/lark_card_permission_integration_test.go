//go:build integration

package handler

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	dbcore "github.com/dbre-maestro/maestro/internal/db"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/onlineddl"
	"github.com/dbre-maestro/maestro/internal/repository"
	_ "github.com/go-sql-driver/mysql"
	"github.com/jmoiron/sqlx"
)

// cardPermissionToolService stands in for the gh-ost / pt-osc coordinator and counts what reaches it.
type cardPermissionToolService struct {
	run   *model.OnlineDDLRun
	calls []string
}

func (s *cardPermissionToolService) DryRun(context.Context, *model.Ticket, *model.TicketExecution, uint64, string, onlineddl.Parameters) (any, error) {
	s.calls = append(s.calls, "dry-run")
	return onlineDDLDryRunResult{Success: true}, nil
}
func (s *cardPermissionToolService) Get(context.Context, uint64, uint64) (*model.OnlineDDLRun, error) {
	s.calls = append(s.calls, "get")
	return s.run, nil
}
func (s *cardPermissionToolService) Pause(_ context.Context, run *model.OnlineDDLRun, _, _ uint64) (*model.OnlineDDLRun, error) {
	s.calls = append(s.calls, "pause")
	return run, nil
}
func (s *cardPermissionToolService) Resume(_ context.Context, run *model.OnlineDDLRun, _, _ uint64) (*model.OnlineDDLRun, error) {
	s.calls = append(s.calls, "resume")
	return run, nil
}
func (s *cardPermissionToolService) Cancel(_ context.Context, run *model.OnlineDDLRun, _, _ uint64) (*model.OnlineDDLRun, error) {
	s.calls = append(s.calls, "cancel")
	return run, nil
}
func (s *cardPermissionToolService) Tune(_ context.Context, run *model.OnlineDDLRun, _, _ uint64, _ onlineddl.RuntimeTuning) (*model.OnlineDDLRun, error) {
	s.calls = append(s.calls, "tune")
	return run, nil
}

// Lark card callbacks do not pass through the HTTP router, so the route middleware that requires
// tickets.execute never runs for them. Every card action therefore depends on the check inside its handler.
// This test calls the card dispatcher exactly as a callback does, as a user who is linked to the platform
// but is not an executor of the ticket, and requires that nothing happens: no status change, no statement
// started, no call to the tool. A user who is an executor then proves the same calls are not rejected for
// some unrelated reason.
func TestLarkCardActionPermissionsIntegration(t *testing.T) {
	if os.Getenv("CHANGE_PLAN_INTEGRATION") != "1" {
		t.Skip("run through make test-change-plan-integration")
	}
	dsn := os.Getenv("CHANGE_PLAN_IT_DSN")
	migrations, err := filepath.Abs("../../migrations")
	if err != nil {
		t.Fatal(err)
	}
	if err := dbcore.RunMigrations(dsn, migrations); err != nil {
		t.Fatalf("migrate fixture: %v", err)
	}
	db, err := sqlx.Connect("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()

	userID := func(name, group string) uint64 {
		result, err := db.Exec(`INSERT INTO users(username,email,password,is_setup) VALUES (?,?,?,1)`, name, name+"@example.test", "unused")
		if err != nil {
			t.Fatal(err)
		}
		id, _ := result.LastInsertId()
		if _, err := db.Exec(`INSERT INTO auth_group_memberships(user_id,auth_group,granted_by) VALUES (?,?,?)`, id, group, id); err != nil {
			t.Fatal(err)
		}
		return uint64(id)
	}
	submitter, executor, outsider := userID("card_submitter", "admin"), userID("card_executor", "dba"), userID("card_outsider", "data_owner")

	key := []byte("01234567890123456789012345678901")
	dbConns := repository.NewDBConnectionRepo(db, key)
	database := "app"
	connection, err := dbConns.Create(ctx, &model.DBConnection{Name: "card-permission-target", DBType: "postgres", Host: "unused", Port: 5432, DatabaseName: &database, Username: "unused", SSLMode: "disable", CreatedBy: submitter}, "unused", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []uint64{submitter, executor, outsider} {
		if _, err := db.ExecContext(ctx, `INSERT INTO user_db_connections(user_id,db_connection_id,granted_by) VALUES (?,?,?)`, id, connection.ID, submitter); err != nil {
			t.Fatal(err)
		}
	}

	tickets := repository.NewTicketRepo(db)
	users := repository.NewUserRepo(db, key)
	tool := &cardPermissionToolService{}
	h := NewTicketHandler(tickets, nil, nil, repository.NewAuditRepo(db), repository.NewSettingsRepo(db, nil), dbConns, users, repository.NewAuthGroupRepo(db), nil, nil, nil, repository.NewSQLReviewRuleRepo(db), nil, nil, repository.NewNotificationRepo(db), nil, "")
	h.onlineDDL = tool

	created, err := h.createDDLOrDMLTicket(ctx, createDDLOrDMLTicketCommand{Title: "card permission", SQLContent: "CREATE TABLE public.card_permission (id bigint PRIMARY KEY)", TicketType: model.TicketTypeDDL, DBConnectionID: &connection.ID, DatabaseName: database, SubmitterID: submitter, ActorName: "card_submitter", IPAddress: "integration"})
	if err != nil {
		t.Fatalf("create ticket: %v", err)
	}
	ticket := created.Ticket
	setState := func(ticketStatus, executionStatus string) uint64 {
		t.Helper()
		if _, err := db.ExecContext(ctx, `UPDATE tickets SET status = ?, execution_run_mode = NULL, executor_id = NULL WHERE id = ?`, ticketStatus, ticket.ID); err != nil {
			t.Fatal(err)
		}
		current, err := tickets.GetByID(ctx, ticket.ID)
		if err != nil || current == nil {
			t.Fatalf("load ticket: %v", err)
		}
		if err := h.ensureTicketExecutionRows(ctx, current); err != nil {
			t.Fatalf("prepare statements: %v", err)
		}
		if _, err := db.ExecContext(ctx, `UPDATE ticket_executions SET status = ?, error_msg = NULL, interruption_reason = NULL, lock_wait_retry_count = 0 WHERE ticket_id = ?`, executionStatus, ticket.ID); err != nil {
			t.Fatal(err)
		}
		executions, err := tickets.ListExecutions(ctx, ticket.ID)
		if err != nil || len(executions) != 1 {
			t.Fatalf("executions = %v, %v", executions, err)
		}
		return executions[0].ID
	}
	assertState := func(label, ticketStatus, executionStatus string) {
		t.Helper()
		current, err := tickets.GetByID(ctx, ticket.ID)
		if err != nil || current == nil || string(current.Status) != ticketStatus {
			t.Fatalf("%s: ticket status = %v (err %v), want %s", label, current, err, ticketStatus)
		}
		executions, _ := tickets.ListExecutions(ctx, ticket.ID)
		if len(executions) != 1 || executions[0].Status != executionStatus {
			t.Fatalf("%s: statements = %+v, want one %s statement", label, executions, executionStatus)
		}
	}
	action := func(name string, executionID uint64) larkCardActionRequest {
		return larkCardActionRequest{Action: name, Ticket: ticket.TicketNo, CardStage: larkTicketCardStageExecution, ExecutionID: executionID, RunVersion: 1}
	}
	requireRejected := func(label string, err error) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s: a user who is not an executor was allowed", label)
		}
		message := err.Error()
		if !strings.Contains(message, "forbidden") && !strings.Contains(message, "Only the executors") {
			t.Fatalf("%s: rejected for another reason than permission: %s", label, message)
		}
	}

	// Waiting for execution: execute, execute after a pre-flight warning, and confirm the plan.
	executionID := setState("pending_execution", "pending")
	for _, name := range []string{larkTicketActionExecute, larkTicketActionExecuteConfirmed, larkTicketActionConfirmPlan} {
		_, err := h.executeLarkTicketAction(ctx, action(name, executionID), outsider, "card_outsider")
		requireRejected(name, err)
		assertState(name, "pending_execution", "pending")
	}

	// A tool is running: pause, resume, cancel.
	tool.run = &model.OnlineDDLRun{ID: 1, TicketID: ticket.ID, ExecutionID: executionID, ExecutorID: executor, Mode: onlineddl.ModeGhost, Status: onlineddl.StatusRunning, Version: 1}
	setState("executing", "running")
	for _, name := range []string{larkTicketActionStmtPause, larkTicketActionStmtResume, larkTicketActionStmtCancel} {
		_, err := h.executeLarkTicketAction(ctx, action(name, executionID), outsider, "card_outsider")
		requireRejected(name, err)
		assertState(name, "executing", "running")
	}
	if len(tool.calls) != 0 {
		t.Fatalf("the tool was reached by a user who is not an executor: %v", tool.calls)
	}

	// A statement failed on a lock wait timeout: retry.
	setState("failed", "failed")
	if _, err := db.ExecContext(ctx, `UPDATE ticket_executions SET interruption_reason = ? WHERE ticket_id = ?`, model.TicketExecutionInterruptionLockWaitTimeout, ticket.ID); err != nil {
		t.Fatal(err)
	}
	_, err = h.executeLarkTicketAction(ctx, action(larkTicketActionStmtRetry, executionID), outsider, "card_outsider")
	requireRejected(larkTicketActionStmtRetry, err)
	assertState(larkTicketActionStmtRetry, "failed", "failed")

	// A statement stopped by a failed dry-run: retry.
	if _, err := db.ExecContext(ctx, `UPDATE ticket_executions SET interruption_reason = ? WHERE ticket_id = ?`, model.TicketExecutionInterruptionDryRunFailed, ticket.ID); err != nil {
		t.Fatal(err)
	}
	_, err = h.executeLarkTicketAction(ctx, action(larkTicketActionStmtRetryDryRun, executionID), outsider, "card_outsider")
	requireRejected(larkTicketActionStmtRetryDryRun, err)
	assertState(larkTicketActionStmtRetryDryRun, "failed", "failed")

	// Control: the same dispatcher lets an executor of the ticket through.
	setState("pending_execution", "pending")
	if _, err := h.executeLarkTicketAction(ctx, action(larkTicketActionConfirmPlan, executionID), executor, "card_executor"); err != nil {
		t.Fatalf("an executor must be able to confirm the plan from a card: %v", err)
	}
	setState("executing", "running")
	if _, err := h.executeLarkTicketAction(ctx, action(larkTicketActionStmtPause, executionID), executor, "card_executor"); err != nil {
		t.Fatalf("an executor must be able to pause the tool from a card: %v", err)
	}
	if got := strings.Join(tool.calls, ","); got != "get,pause" {
		t.Fatalf("tool calls by the executor = %s, want get,pause", got)
	}
}
