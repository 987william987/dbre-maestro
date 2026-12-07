package handler

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"testing"
	"time"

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
func TestExecutionPlanStartProblem(t *testing.T) {
	now := time.Now()
	first := model.TicketExecution{ID: 11, Seq: 1, SQLStmt: "ALTER TABLE t ADD COLUMN a INT"}
	second := model.TicketExecution{ID: 12, Seq: 2, SQLStmt: "ALTER TABLE t ADD INDEX i (a)"}
	executions := []model.TicketExecution{first, second}
	recent, old := now.Add(-time.Hour), now.Add(-25*time.Hour)

	tool := func(dryRunAt *time.Time) model.TicketExecutionPlan {
		plan := planFor(second, onlineddl.ModeGhost, onlineddl.PlanStatusConfirmed)
		plan.DryRunAt = dryRunAt
		return plan
	}
	cases := []struct {
		name       string
		plans      []model.TicketExecutionPlan
		wantCode   string
		wantStatus int
		wantText   []string
	}{
		{name: "all confirmed with a recent dry-run may start",
			plans: []model.TicketExecutionPlan{planFor(first, onlineddl.ModeNative, onlineddl.PlanStatusConfirmed), tool(&recent)}},
		{name: "needs manual and needs confirm are both named",
			plans:    []model.TicketExecutionPlan{planFor(first, "", onlineddl.PlanStatusNeedsManual), planFor(second, onlineddl.ModeNative, onlineddl.PlanStatusNeedsConfirm)},
			wantCode: "plan_not_confirmed", wantStatus: http.StatusUnprocessableEntity, wantText: []string{"#1 needs a mode", "#2 waits for confirmation", `press "Confirm plan"`}},
		{name: "running dry-run asks to wait",
			plans:    []model.TicketExecutionPlan{planFor(first, onlineddl.ModeNative, onlineddl.PlanStatusConfirmed), planFor(second, onlineddl.ModeGhost, onlineddl.PlanStatusConfirming)},
			wantCode: "dry_run_in_progress", wantStatus: http.StatusConflict, wantText: []string{"#2", "Wait for it to finish"}},
		{name: "dry-run older than 24 hours must be confirmed again",
			plans:    []model.TicketExecutionPlan{planFor(first, onlineddl.ModeNative, onlineddl.PlanStatusConfirmed), tool(&old)},
			wantCode: "dry_run_expired", wantStatus: http.StatusUnprocessableEntity, wantText: []string{"#2", "confirm the plan again"}},
		{name: "confirmed tool item without any dry-run is treated as expired",
			plans:    []model.TicketExecutionPlan{planFor(first, onlineddl.ModeNative, onlineddl.PlanStatusConfirmed), tool(nil)},
			wantCode: "dry_run_expired", wantStatus: http.StatusUnprocessableEntity},
		{name: "plan that no longer matches the approved SQL cannot run",
			plans: []model.TicketExecutionPlan{{ExecutionID: first.ID, SQLSHA256: strings.Repeat("0", 64), Mode: onlineddl.ModeNative, Status: onlineddl.PlanStatusConfirmed},
				tool(&recent)},
			wantCode: "plan_outdated", wantStatus: http.StatusConflict, wantText: []string{"#1", "submit the SQL again"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			problem := executionPlanStartProblem(tc.plans, executions, now)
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
	for _, code := range []string{"plan_not_confirmed", "dry_run_in_progress", "dry_run_expired", "plan_outdated", "schedule_requires_native_plan", "precheck_warning"} {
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
	now := time.Now()
	execution := model.TicketExecution{ID: 11, Seq: 2, SQLStmt: "ALTER TABLE t MODIFY c VARCHAR(10) NOT NULL"}
	recent, old := now.Add(-time.Hour), now.Add(-25*time.Hour)
	withDryRun := func(plan model.TicketExecutionPlan, at *time.Time) model.TicketExecutionPlan {
		plan.DryRunAt = at
		return plan
	}
	cases := []struct {
		name     string
		plan     model.TicketExecutionPlan
		mode     string
		wantCode string
		wantText string
	}{
		{name: "confirmed by the platform runs", plan: planFor(execution, onlineddl.ModeNative, onlineddl.PlanStatusConfirmed), mode: "native"},
		{name: "empty mode means native", plan: planFor(execution, onlineddl.ModeNative, onlineddl.PlanStatusConfirmed), mode: ""},
		{name: "waiting for confirmation is blocked", plan: planFor(execution, onlineddl.ModeNative, onlineddl.PlanStatusNeedsConfirm), mode: "native",
			wantCode: "plan_item_not_confirmed", wantText: "Confirm plan"},
		{name: "needs a decision is blocked", plan: planFor(execution, "", onlineddl.PlanStatusNeedsManual), mode: "native",
			wantCode: "plan_item_needs_decision", wantText: "Choose a mode"},
		{name: "running dry-run is blocked", plan: planFor(execution, onlineddl.ModeGhost, onlineddl.PlanStatusConfirming), mode: "gh-ost",
			wantCode: "dry_run_in_progress", wantText: "Wait for it to finish"},
		{name: "a mode the plan does not hold is blocked", plan: planFor(execution, onlineddl.ModeNative, onlineddl.PlanStatusConfirmed), mode: "gh-ost",
			wantCode: "plan_mode_mismatch", wantText: "save it to the plan"},
		{name: "confirmed tool with a recent dry-run runs", plan: withDryRun(planFor(execution, onlineddl.ModePTOSC, onlineddl.PlanStatusConfirmed), &recent), mode: "pt-osc"},
		{name: "confirmed tool with an old dry-run is blocked", plan: withDryRun(planFor(execution, onlineddl.ModePTOSC, onlineddl.PlanStatusConfirmed), &old), mode: "pt-osc",
			wantCode: "dry_run_expired", wantText: "confirm the plan again"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			problem := executionPlanItemProblem(tc.plan, execution, tc.mode, now)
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
