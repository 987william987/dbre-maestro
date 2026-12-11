package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jmoiron/sqlx"
	"net/http"
	"strings"
	"testing"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/onlineddl"
	"github.com/dbre-maestro/maestro/internal/repository"
)

func planFor(execution model.TicketExecution, mode, status string) model.TicketExecutionPlan {
	sum := sha256.Sum256([]byte(execution.SQLStmt))
	return model.TicketExecutionPlan{ExecutionID: execution.ID, SQLSHA256: hex.EncodeToString(sum[:]), Mode: mode, Status: status}
}

// Whole-ticket execution runs unattended once it starts, so it may only start when every statement has a
// decision someone (or the platform) stands behind. Each refusal must name the statements and the next step.
// An external tool needs no dry-run before the start: it is dry-run when its statement's turn comes.
func TestExecutionPlanStartProblem(t *testing.T) {
	first := model.TicketExecution{ID: 11, Seq: 1, SQLStmt: "ALTER TABLE t ADD COLUMN a INT"}
	second := model.TicketExecution{ID: 12, Seq: 2, SQLStmt: "ALTER TABLE t ADD INDEX i (a)"}
	executions := []model.TicketExecution{first, second}
	tool := planFor(second, onlineddl.ModeGhost, onlineddl.PlanStatusConfirmed)
	cases := []struct {
		name       string
		plans      []model.TicketExecutionPlan
		wantCode   string
		wantStatus int
		wantText   []string
	}{
		{name: "all confirmed may start, a tool statement without any dry-run included",
			plans: []model.TicketExecutionPlan{planFor(first, onlineddl.ModeNative, onlineddl.PlanStatusConfirmed), tool}},
		{name: "needs manual and needs confirm are both named",
			plans:    []model.TicketExecutionPlan{planFor(first, "", onlineddl.PlanStatusNeedsManual), planFor(second, onlineddl.ModeNative, onlineddl.PlanStatusNeedsConfirm)},
			wantCode: "plan_not_confirmed", wantStatus: http.StatusUnprocessableEntity, wantText: []string{"#1 needs a mode", "#2 waits for confirmation", `press "Confirm plan"`}},
		{name: "running dry-run asks to wait",
			plans:    []model.TicketExecutionPlan{planFor(first, onlineddl.ModeNative, onlineddl.PlanStatusConfirmed), planFor(second, onlineddl.ModeGhost, onlineddl.PlanStatusConfirming)},
			wantCode: "dry_run_in_progress", wantStatus: http.StatusConflict, wantText: []string{"#2", "Wait for it to finish"}},
		{name: "plan that no longer matches the approved SQL cannot run",
			plans: []model.TicketExecutionPlan{{ExecutionID: first.ID, SQLSHA256: strings.Repeat("0", 64), Mode: onlineddl.ModeNative, Status: onlineddl.PlanStatusConfirmed},
				tool},
			wantCode: "plan_outdated", wantStatus: http.StatusConflict, wantText: []string{"#1", "submit the SQL again"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			problem := executionPlanStartProblem(tc.plans, executions)
			if tc.wantCode == "" {
				if problem != nil {
					t.Fatalf("unexpected problem %+v", problem)
				}
				return
			}
			if problem == nil || problem.code != tc.wantCode || problem.status != tc.wantStatus {
				t.Fatalf("problem = %+v, want code %s status %d", problem, tc.wantCode, tc.wantStatus)
			}
			for _, text := range tc.wantText {
				if !strings.Contains(problem.message, text) {
					t.Fatalf("message %q does not contain %q", problem.message, text)
				}
			}
		})
	}
}

// Nobody watches a scheduled run, so a plan that hands a statement to gh-ost / pt-osc must not be schedulable.
func TestExecutionPlanScheduleProblem(t *testing.T) {
	native := model.TicketExecutionPlan{Mode: onlineddl.ModeNative, Status: onlineddl.PlanStatusConfirmed}
	tool := model.TicketExecutionPlan{Mode: onlineddl.ModePTOSC, Status: onlineddl.PlanStatusConfirmed}
	if problem := executionPlanScheduleProblem([]model.TicketExecutionPlan{native, native}); problem != nil {
		t.Fatalf("native plan must be schedulable, got %+v", problem)
	}
	if problem := executionPlanScheduleProblem(nil); problem != nil {
		t.Fatalf("tickets without a plan keep the previous scheduling behaviour, got %+v", problem)
	}
	problem := executionPlanScheduleProblem([]model.TicketExecutionPlan{native, tool})
	if problem == nil || problem.code != "schedule_requires_native_plan" || !strings.Contains(problem.message, "Execute it now") {
		t.Fatalf("problem = %+v", problem)
	}
}

// A plan-driven run with a failed statement and statements still pending must show as failed, not as
// executing: nothing is running any more and the executor has to act.
func TestAggregateTicketStatusForPlanBatch(t *testing.T) {
	mode := model.TicketExecutionRunModePlanBatch
	cases := []struct {
		name                                       string
		total, pending, running, completed, failed int
		want                                       model.TicketStatus
	}{
		{"tool running", 3, 1, 1, 1, 0, model.TicketStatusExecuting},
		{"one failed with others pending", 3, 1, 0, 1, 1, model.TicketStatusFailed},
		{"all done", 3, 0, 0, 3, 0, model.TicketStatusCompleted},
		{"between statements", 3, 2, 0, 1, 0, model.TicketStatusExecuting},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := repository.AggregateTicketStatusFromCounts(tc.total, tc.pending, tc.running, tc.completed, tc.failed, &mode); got != tc.want {
				t.Fatalf("status = %s, want %s", got, tc.want)
			}
		})
	}
}

// Strict mode is what makes a narrowing ALTER fail instead of silently changing data, so every ALTER TABLE
// must be recognised, including one behind a comment; other statements keep the session mode untouched.
func TestIsAlterTableStatement(t *testing.T) {
	cases := map[string]bool{
		"ALTER TABLE t MODIFY c INT":                 true,
		"  alter   table `db`.`t` add column c int":  true,
		"/* ticket 1 */ ALTER TABLE t DROP COLUMN c": true,
		"-- note\nALTER TABLE t ADD INDEX i (c)":     true,
		"CREATE TABLE t (id INT)":                    false,
		"ALTER DATABASE d CHARACTER SET utf8mb4":     false,
		"CREATE INDEX i ON t (c)":                    false,
		"/* only a comment":                          false,
	}
	for sqlText, want := range cases {
		if got := isAlterTableStatement(sqlText); got != want {
			t.Errorf("isAlterTableStatement(%q) = %v, want %v", sqlText, got, want)
		}
	}
}

// A skipped scheduled run is only reported through a notification, so every reason code needs a readable
// explanation; an unknown code must still produce a sentence rather than an empty reason.
func TestScheduledSkipReasonCoversEveryPlanProblem(t *testing.T) {
	for _, code := range []string{"plan_not_confirmed", "dry_run_in_progress", "plan_outdated", "schedule_requires_native_plan", "precheck_warning"} {
		if reason := scheduledSkipReason(code); reason == "" || reason == scheduledSkipReason("unknown_code") {
			t.Errorf("code %s has no specific reason: %q", code, reason)
		}
	}
	if scheduledSkipReason("unknown_code") == "" {
		t.Error("unknown code must fall back to a generic reason")
	}
}

// The statement row shows this text as the error. It must carry what the tool or platform reported and a
// next step; a bare "tool_process_failed" leaves the executor with nothing to act on.
func TestOnlineDDLFailureMessage(t *testing.T) {
	withDetail := onlineDDLFailureMessage("gh-ost", "tool_process_failed", "dial tcp 10.0.0.5:3306: connect: connection refused")
	for _, want := range []string{"gh-ost failed (tool_process_failed)", "connection refused", "dry-run"} {
		if !strings.Contains(withDetail, want) {
			t.Errorf("message %q does not contain %q", withDetail, want)
		}
	}
	bare := onlineDDLFailureMessage("pt-osc", "tool_process_failed", "tool_process_failed")
	if strings.Count(bare, "tool_process_failed") != 1 || !strings.Contains(bare, "target database is reachable") {
		t.Errorf("a code-only failure must not repeat the code as its detail and must say what to check: %q", bare)
	}
	if got := onlineDDLFailureMessage("gh-ost", "cancelled_with_artifacts", ""); !strings.Contains(got, "Clean them up") {
		t.Errorf("leftover objects must be called out: %q", got)
	}
	if got := onlineDDLFailureMessage("gh-ost", "outcome_unknown", ""); !strings.Contains(got, "Compare the table definition") {
		t.Errorf("an unknown outcome must tell the executor to verify the table: %q", got)
	}
}

// Running statements one by one must not be a way around the plan: a statement that waits for a person
// stays blocked, while one the platform confirmed on its own runs without an extra step.
func TestExecutionPlanItemProblem(t *testing.T) {
	execution := model.TicketExecution{ID: 11, Seq: 2, SQLStmt: "ALTER TABLE t MODIFY c VARCHAR(10) NOT NULL"}
	cases := []struct {
		name     string
		plan     model.TicketExecutionPlan
		mode     string
		wantCode string
		wantText string
	}{
		{name: "confirmed by the platform runs", plan: planFor(execution, onlineddl.ModeNative, onlineddl.PlanStatusConfirmed), mode: "native"},
		{name: "empty mode means native", plan: planFor(execution, onlineddl.ModeNative, onlineddl.PlanStatusConfirmed), mode: ""},
		{name: "a confirmed tool runs; its dry-run comes right before", plan: planFor(execution, onlineddl.ModePTOSC, onlineddl.PlanStatusConfirmed), mode: "pt-osc"},
		{name: "waiting for confirmation is blocked", plan: planFor(execution, onlineddl.ModeNative, onlineddl.PlanStatusNeedsConfirm), mode: "native",
			wantCode: "plan_item_not_confirmed", wantText: "Confirm plan"},
		{name: "needs a decision is blocked", plan: planFor(execution, "", onlineddl.PlanStatusNeedsManual), mode: "native",
			wantCode: "plan_item_needs_decision", wantText: "Choose a mode"},
		{name: "running dry-run is blocked", plan: planFor(execution, onlineddl.ModeGhost, onlineddl.PlanStatusConfirming), mode: "gh-ost",
			wantCode: "dry_run_in_progress", wantText: "Wait for it to finish"},
		{name: "a mode the plan does not hold is blocked", plan: planFor(execution, onlineddl.ModeNative, onlineddl.PlanStatusConfirmed), mode: "gh-ost",
			wantCode: "plan_mode_mismatch", wantText: "save it to the plan"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			problem := executionPlanItemProblem(tc.plan, execution, tc.mode)
			if tc.wantCode == "" {
				if problem != nil {
					t.Fatalf("unexpected problem %+v", problem)
				}
				return
			}
			if problem == nil || problem.code != tc.wantCode || !strings.Contains(problem.message, tc.wantText) || !strings.Contains(problem.message, "#2") {
				t.Fatalf("problem = %+v, want code %s mentioning #2 and %q", problem, tc.wantCode, tc.wantText)
			}
		})
	}
}

// When automatic execution refuses to run, this is the only explanation the submitter gets: it must name
// every blocking statement and say why, and a fully confirmed plan must not be blocked at all.
func TestWorkflowAutoPlanBlock(t *testing.T) {
	seq := map[uint64]int{11: 1, 12: 2, 13: 3}
	confirmed := model.TicketExecutionPlan{ExecutionID: 11, Mode: onlineddl.ModeNative, Status: onlineddl.PlanStatusConfirmed}
	if block := workflowAutoPlanBlock([]model.TicketExecutionPlan{confirmed}, seq); block != nil {
		t.Fatalf("a confirmed plan must run, got %+v", block)
	}

	needsChoice := model.TicketExecutionPlan{ExecutionID: 12, Status: onlineddl.PlanStatusNeedsManual,
		Reasons: model.NullableJSON(`{"reason":"unique_key_change","detail":"over_threshold"}`)}
	dryRunFailed := model.TicketExecutionPlan{ExecutionID: 13, Mode: onlineddl.ModeGhost, Status: onlineddl.PlanStatusNeedsManual,
		DryRunResult: model.NullableJSON(`{"attempts":[{"mode":"gh-ost","success":false},{"mode":"pt-osc","success":false}]}`)}
	block := workflowAutoPlanBlock([]model.TicketExecutionPlan{confirmed, needsChoice, dryRunFailed}, seq)
	if block == nil || block.executionID != 12 || block.code != "plan_needs_person" {
		t.Fatalf("block = %+v, want it recorded on the first blocking statement", block)
	}
	for _, want := range []string{"no statement was run", "statement #2 needs a mode chosen by a person (unique_key_change: over_threshold)", "statement #3 failed the dry-run of gh-ost and pt-osc"} {
		if !strings.Contains(block.message, want) {
			t.Errorf("message %q does not contain %q", block.message, want)
		}
	}
	for _, want := range []string{"語句 #2 需要人工選擇執行方式", "語句 #3 的 gh-ost、pt-osc Dry-run 失敗"} {
		if !strings.Contains(block.notice, want) {
			t.Errorf("notice %q does not contain %q", block.notice, want)
		}
	}
}

// Run statement by statement, every statement that has not run stays open for another mode. A whole-ticket
// run follows the plan it started with; only a statement whose dry-run failed (nothing was sent to the
// database) opens again so a person can choose another mode before retrying.
func TestExecutionPlanItemLocked(t *testing.T) {
	manual, planBatch := model.TicketExecutionRunModeManualStatement, model.TicketExecutionRunModePlanBatch
	dryRunFailed := model.TicketExecutionInterruptionDryRunFailed
	lockWait := model.TicketExecutionInterruptionLockWaitTimeout
	pending := model.TicketExecution{Seq: 4, Status: "pending"}
	failedDryRun := model.TicketExecution{Seq: 4, Status: "failed", InterruptionReason: &dryRunFailed}
	failedLock := model.TicketExecution{Seq: 4, Status: "failed", InterruptionReason: &lockWait}
	done := model.TicketExecution{Seq: 4, Status: "completed"}
	ticket := func(status model.TicketStatus, mode *string) *model.Ticket {
		return &model.Ticket{Status: status, ExecutionRunMode: mode}
	}
	cases := []struct {
		name      string
		ticket    *model.Ticket
		execution model.TicketExecution
		open      bool
	}{
		{"waiting for execution", ticket(model.TicketStatusPendingExecution, nil), pending, true},
		{"statement by statement, a statement not run yet", ticket(model.TicketStatusExecuting, &manual), pending, true},
		{"statement by statement, a failed dry-run", ticket(model.TicketStatusExecuting, &manual), failedDryRun, true},
		{"statement by statement, a statement that already ran", ticket(model.TicketStatusExecuting, &manual), done, false},
		{"whole-ticket run in progress", ticket(model.TicketStatusExecuting, &planBatch), pending, false},
		{"whole-ticket run stopped on a failed dry-run", ticket(model.TicketStatusFailed, &planBatch), failedDryRun, true},
		{"whole-ticket run stopped on a lock wait timeout", ticket(model.TicketStatusFailed, &planBatch), failedLock, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			execution := tc.execution
			if got := executionPlanItemLocked(tc.ticket, &execution) == ""; got != tc.open {
				t.Fatalf("open = %v, want %v (%q)", got, tc.open, executionPlanItemLocked(tc.ticket, &execution))
			}
		})
	}
}

// Only tables a failed dry-run created are dropped; one that was there before may belong to an earlier
// execution and must stay for a DBA, even though it makes the dry-run fail.
func TestDryRunArtifactTables(t *testing.T) {
	if got := strings.Join(dryRunArtifactTables(onlineddl.ModeGhost, "t_order"), ","); got != "_t_order_gho,_t_order_ghc" {
		t.Fatalf("gh-ost tables = %s", got)
	}
	if got := strings.Join(dryRunArtifactTables(onlineddl.ModePTOSC, "t_order"), ","); got != "_t_order_new,__t_order_new" {
		t.Fatalf("pt-osc tables = %s", got)
	}
	if dryRunArtifactTables(onlineddl.ModeNative, "t") != nil {
		t.Fatal("native leaves no tool tables")
	}
}

// A failed gh-ost dry-run leaves _gho / _ghc behind and the next dry-run then fails on them, so the platform
// removes what this dry-run created. A table that existed before the dry-run may hold an earlier execution's
// work and must never be dropped, even if it is the reason the dry-run failed.
func TestRemoveDryRunArtifactsDropsOnlyTablesTheDryRunCreated(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	names := dryRunArtifactTables(onlineddl.ModeGhost, "t_order")
	before := map[string]bool{"_t_order_ghc": true}
	mock.ExpectQuery("SELECT TABLE_NAME FROM information_schema.TABLES").
		WithArgs("shop", "_t_order_gho", "_t_order_ghc").
		WillReturnRows(sqlmock.NewRows([]string{"TABLE_NAME"}).AddRow("_t_order_gho").AddRow("_t_order_ghc"))
	mock.ExpectExec("DROP TABLE IF EXISTS `shop`.`_t_order_gho`").WillReturnResult(sqlmock.NewResult(0, 0))

	removed := removeDryRunArtifacts(context.Background(), db, "shop", names, before)
	if strings.Join(removed, ",") != "_t_order_gho" {
		t.Fatalf("removed = %v, want only the table the dry-run created", removed)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("the pre-existing _t_order_ghc must not be dropped: %v", err)
	}
}

// pt-osc keeps the copy in sync with triggers. With binary logging on, an account without SUPER may only
// create them when log_bin_trust_function_creators is ON. The pt-osc dry-run creates no trigger, so on a
// database without that setting the tool passed its dry-run and then failed seconds into the real run,
// leaving its new table behind. The platform must know before suggesting or accepting pt-osc.
func TestPTOSCTriggersAllowed(t *testing.T) {
	noSuper, super := func() bool { return false }, func() bool { return true }
	cases := []struct {
		name   string
		values map[string]string
		super  func() bool
		want   bool
	}{
		{"binlog on, trust off, no SUPER: triggers refused", map[string]string{"log_bin": "ON", "log_bin_trust_function_creators": "OFF"}, noSuper, false},
		{"binlog on, trust on", map[string]string{"log_bin": "ON", "log_bin_trust_function_creators": "ON"}, noSuper, true},
		{"binlog on, trust off, SUPER", map[string]string{"log_bin": "ON", "log_bin_trust_function_creators": "OFF"}, super, true},
		{"binlog off", map[string]string{"log_bin": "OFF", "log_bin_trust_function_creators": "OFF"}, noSuper, true},
		{"numeric values as some versions report them", map[string]string{"log_bin": "1", "log_bin_trust_function_creators": "1"}, noSuper, true},
	}
	for _, tc := range cases {
		if got := ptoscTriggersAllowed(tc.values, tc.super); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
	for _, want := range []string{"log_bin_trust_function_creators", "Use gh-ost or native", "ask a DBA"} {
		if !strings.Contains(ptoscTriggersNotAllowedMessage, want) {
			t.Errorf("the refusal must give the reason and the next step: missing %q", want)
		}
	}
}

// One read of the target answers for both tools; a target that cannot be read rules nothing out.
func TestQueryOnlineDDLTargetReadiness(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectQuery("SHOW VARIABLES WHERE Variable_name IN").WillReturnRows(sqlmock.NewRows([]string{"Variable_name", "Value"}).
		AddRow("log_bin", "ON").AddRow("binlog_format", "ROW").AddRow("binlog_row_image", "FULL").AddRow("log_bin_trust_function_creators", "OFF"))
	mock.ExpectQuery("SHOW GRANTS").WillReturnRows(sqlmock.NewRows([]string{"Grants"}).
		AddRow("GRANT SELECT, INSERT, ALTER, TRIGGER ON *.* TO `db_migrator`@`%`"))
	got := queryOnlineDDLTargetReadiness(context.Background(), db)
	if !got.Checked || !got.GhostReady || got.PTOSCReady {
		t.Fatalf("Aurora with binlog on and the trust setting off: gh-ost ready, pt-osc not; got %+v", got)
	}

	mock.ExpectQuery("SHOW VARIABLES WHERE Variable_name IN").WillReturnError(context.DeadlineExceeded)
	if got := queryOnlineDDLTargetReadiness(context.Background(), db); got.Checked {
		t.Fatalf("an unreadable target must be reported as not checked: %+v", got)
	}
}

// PostgreSQL reports an expired lock_timeout as SQLSTATE 55P03. Only that is a lock wait timeout: the
// statement changed nothing and may be retried. Other errors (a cancelled statement, a real DDL error) are not.
func TestIsPostgresLockTimeout(t *testing.T) {
	if !isPostgresLockTimeout(fmt.Errorf("exec: %w", &pgconn.PgError{Code: "55P03", Message: "canceling statement due to lock timeout"})) {
		t.Error("55P03 must be recognised, also when wrapped")
	}
	for _, code := range []string{"57014", "23505", "42P07"} {
		if isPostgresLockTimeout(&pgconn.PgError{Code: code}) {
			t.Errorf("%s is not a lock timeout", code)
		}
	}
	if isPostgresLockTimeout(errors.New("lock timeout")) {
		t.Error("a plain error is not a PostgreSQL lock timeout")
	}
}

// A failed CREATE INDEX CONCURRENTLY leaves an INVALID index that still costs writes and blocks a retry by
// name. The message must name it and give both ways out; without one there is nothing to say.
func TestPostgresInvalidIndexMessage(t *testing.T) {
	if postgresInvalidIndexMessage(nil) != "" {
		t.Error("no invalid index, no message")
	}
	message := postgresInvalidIndexMessage([]string{"public.uk_orders_status"})
	for _, want := range []string{"INVALID index", "public.uk_orders_status", "DROP INDEX CONCURRENTLY public.uk_orders_status", "REINDEX INDEX CONCURRENTLY public.uk_orders_status", "Submit a DDL ticket"} {
		if !strings.Contains(message, want) {
			t.Errorf("message %q does not contain %q", message, want)
		}
	}
}

// After a ticket starts, changing a statement's plan or retrying it executes statements, so the workflow
// separation must hold there too: by default the submitter may not run their own ticket and the reviewer
// may not run what they approved, even as a DBA. Retrying used the "may stop" check alone, which lets any
// DBA through, so a DBA who submitted the ticket could run it. Who may anyway is set in the workflow safety
// exceptions (self_execute for the submitter, multi_step for the reviewer).
func TestChangingThePlanAfterStartKeepsTheWorkflowSeparation(t *testing.T) {
	db, _, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sqlxDB := sqlx.NewDb(db, "sqlmock")
	handler := &TicketHandler{users: repository.NewUserRepo(sqlxDB), settings: repository.NewSettingsRepo(sqlxDB, nil), tickets: repository.NewTicketRepo(sqlxDB)}

	submitter, reviewer, otherDBA := uint64(7), uint64(8), uint64(9)
	planBatch := model.TicketExecutionRunModePlanBatch
	ticket := &model.Ticket{ID: 1, TicketType: model.TicketTypeDDL, Status: model.TicketStatusFailed, ExecutionRunMode: &planBatch,
		SubmitterID: submitter, ReviewerID: &reviewer}

	// Every actor is a DBA (not an all-permissions admin); the exceptions are what each case configures.
	request := func(selfExecute, multiStep []model.AuthGroup) context.Context {
		ctx := withAccessCache(context.WithValue(context.Background(), middleware.CtxPermissions, []string{permissionTicketExecute}))
		cache := accessCacheFrom(ctx)
		for _, id := range []uint64{submitter, reviewer, otherDBA} {
			cache.allPermissions[id] = false
			cache.authGroups[id] = []model.AuthGroup{model.AuthGroupDBA}
		}
		cache.bypass[workflowBypassSelfExecute] = accessCacheBypass{groups: selfExecute}
		cache.bypass[workflowBypassMultiStep] = accessCacheBypass{groups: multiStep}
		cache.bypass[workflowBypassSelfReview] = accessCacheBypass{}
		// The workflow rule names no executor: only the DBA group can take over, as on an automatic run.
		cache.snapshots[ticket.ID] = &model.TicketWorkflowSnapshot{TicketID: ticket.ID}
		return ctx
	}
	none := []model.AuthGroup{}
	dbaException := []model.AuthGroup{model.AuthGroupDBA}
	cases := []struct {
		name                   string
		actor                  uint64
		selfExecute, multiStep []model.AuthGroup
		want                   bool
	}{
		{"a DBA who submitted the ticket is refused by default", submitter, none, none, false},
		{"a DBA who approved the ticket is refused by default", reviewer, none, none, false},
		{"another DBA may take the ticket over", otherDBA, none, none, true},
		{"the submitter may when the self-execute exception lists the DBA group", submitter, dbaException, none, true},
		{"the reviewer may when the multi-step exception lists the DBA group", reviewer, none, dbaException, true},
	}
	for _, tc := range cases {
		allowed, err := handler.canChangeExecutionPlan(request(tc.selfExecute, tc.multiStep), ticket, tc.actor)
		if err != nil || allowed != tc.want {
			t.Errorf("%s: allowed=%v err=%v, want %v", tc.name, allowed, err, tc.want)
		}
	}
}
