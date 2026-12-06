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
			wantCode: "plan_not_confirmed", wantStatus: http.StatusUnprocessableEntity, wantText: []string{"#1 needs a mode", "#2 waits for confirmation", "confirm the plan"}},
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
