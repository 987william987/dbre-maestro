package handler

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/onlineddl"
)

// The plan is built from what the SQL review stored. If the issues or row count of another statement
// leaked in, a statement could be sent to an external tool (or run natively) for the wrong reason.
func TestExecutionPlanInputsReadsOnlyTheStatementsOwnReview(t *testing.T) {
	rowCount := int64(42)
	results := []model.TicketReviewResult{
		{Seq: 1, Issues: model.ReviewIssues{{Code: onlineddl.IssueCodeInstant, Text: "x"}}},
		{Seq: 2, Issues: model.ReviewIssues{
			{Text: "plain message without a code"},
			{Code: onlineddl.IssueCodeRebuildInplace, Params: map[string]any{"lock": "NONE", "detail": "rebuild", "rows": float64(7000000)}},
		}},
		{Seq: 2, Issues: model.ReviewIssues{{Code: onlineddl.IssueCodeColumnChangeSafe}}},
		{Seq: 3, Tables: model.TicketReviewTables{{TableName: "t", RowCount: &rowCount}}},
	}
	issues, rows := executionPlanInputs(results, 2)
	if len(issues) != 2 || issues[0].Code != onlineddl.IssueCodeRebuildInplace || issues[1].Code != onlineddl.IssueCodeColumnChangeSafe {
		t.Fatalf("issues = %+v, want the two coded issues of statement 2", issues)
	}
	if rows == nil || *rows != 7000000 {
		t.Fatalf("rows = %v, want 7000000 from the rebuild issue", rows)
	}
	if _, rows := executionPlanInputs(results, 3); rows == nil || *rows != 42 {
		t.Fatalf("rows = %v, want 42 from the review table stats", rows)
	}
	if issues, rows := executionPlanInputs(results, 9); issues != nil || rows != nil {
		t.Fatalf("unknown statement got issues=%v rows=%v", issues, rows)
	}
}

// What gets stored decides what the executor sees and what whole-ticket execution will run.
func TestBuildExecutionPlanItem(t *testing.T) {
	now := time.Now()
	large := int64(6_000_000)
	execution := model.TicketExecution{ID: 9, TicketID: 3, Seq: 1, SQLStmt: "ALTER TABLE t ADD INDEX i (c)"}
	input := onlineddl.PlanInput{
		SQL:    execution.SQLStmt,
		Issues: []onlineddl.PlanIssue{{Code: onlineddl.IssueCodeRebuildInplace, Params: map[string]any{"lock": "NONE", "detail": "no_rebuild", "advice": "over_threshold"}}},
		Rows:   &large, Threshold: 5_000_000, GhostAvailable: true, PTOSCAvailable: true,
	}

	t.Run("external tool item waits for confirmation and carries standard parameters", func(t *testing.T) {
		plan := buildExecutionPlanItem(execution, input, now)
		if plan.Mode != onlineddl.ModeGhost || plan.Status != onlineddl.PlanStatusNeedsConfirm || plan.ConfirmedAt != nil || plan.Preset != executionPlanPresetStandard {
			t.Fatalf("plan = %+v", plan)
		}
		var parameters onlineddl.Parameters
		if err := json.Unmarshal(plan.Parameters, &parameters); err != nil || parameters.Validate(onlineddl.ModeGhost) != nil {
			t.Fatalf("parameters %s are not valid gh-ost parameters: %v", plan.Parameters, err)
		}
		var reasons model.TicketExecutionPlanReasons
		if err := json.Unmarshal(plan.Reasons, &reasons); err != nil || reasons.Reason != onlineddl.PlanReasonAddIndex || len(reasons.Fallbacks) != 1 || reasons.Fallbacks[0] != onlineddl.ModePTOSC {
			t.Fatalf("reasons = %s", plan.Reasons)
		}
		if len(plan.SQLSHA256) != 64 || plan.ExecutionID != 9 || plan.TicketID != 3 {
			t.Fatalf("plan identity = %+v", plan)
		}
	})

	t.Run("native item confirmed by the platform has no confirmer and no tool parameters", func(t *testing.T) {
		small := int64(10)
		native := input
		native.Rows = &small
		plan := buildExecutionPlanItem(execution, native, now)
		if plan.Mode != onlineddl.ModeNative || plan.Status != onlineddl.PlanStatusConfirmed || plan.ConfirmedAt == nil || plan.ConfirmedBy != nil || len(plan.Parameters) != 0 {
			t.Fatalf("plan = %+v", plan)
		}
	})

	t.Run("needs manual item has no mode", func(t *testing.T) {
		manual := input
		manual.Issues = nil
		plan := buildExecutionPlanItem(execution, manual, now)
		if plan.Mode != "" || plan.Status != onlineddl.PlanStatusNeedsManual || plan.ConfirmedAt != nil {
			t.Fatalf("plan = %+v", plan)
		}
	})
}

// The dry-run order decides which tool ends up running the statement. Stopping at the first success keeps
// gh-ost as the default; trying pt-osc only after gh-ost failed is what lets tables with triggers or
// foreign keys still get a tool; and a busy connection must not be mistaken for "no tool works".
func TestRunExecutionPlanDryRuns(t *testing.T) {
	t.Run("first tool succeeds and the fallback is not tried", func(t *testing.T) {
		var tried []string
		outcome := runExecutionPlanDryRuns([]string{onlineddl.ModeGhost, onlineddl.ModePTOSC}, func(mode string) (onlineDDLDryRunResult, error) {
			tried = append(tried, mode)
			return onlineDDLDryRunResult{Success: true}, nil
		})
		if outcome.Mode != onlineddl.ModeGhost || len(tried) != 1 || outcome.Busy {
			t.Fatalf("outcome = %+v tried = %v", outcome, tried)
		}
	})
	t.Run("gh-ost fails and pt-osc takes over", func(t *testing.T) {
		outcome := runExecutionPlanDryRuns([]string{onlineddl.ModeGhost, onlineddl.ModePTOSC}, func(mode string) (onlineDDLDryRunResult, error) {
			if mode == onlineddl.ModeGhost {
				return onlineDDLDryRunResult{Success: false, ErrorCode: "exit status 1", Stderr: "FATAL triggers exist"}, nil
			}
			return onlineDDLDryRunResult{Success: true}, nil
		})
		if outcome.Mode != onlineddl.ModePTOSC || len(outcome.Attempts) != 2 || outcome.Attempts[0].Success || outcome.Attempts[0].Output != "FATAL triggers exist" {
			t.Fatalf("outcome = %+v", outcome)
		}
	})
	t.Run("both tools fail and both reasons are kept for the executor", func(t *testing.T) {
		outcome := runExecutionPlanDryRuns([]string{onlineddl.ModeGhost, onlineddl.ModePTOSC}, func(mode string) (onlineDDLDryRunResult, error) {
			if mode == onlineddl.ModeGhost {
				return onlineDDLDryRunResult{}, onlineddl.ErrToolUnavailable
			}
			return onlineDDLDryRunResult{Success: false, ErrorCode: "exit status 2"}, nil
		})
		if outcome.Mode != "" || outcome.Busy || len(outcome.Attempts) != 2 ||
			outcome.Attempts[0].ErrorCode != onlineddl.ErrToolUnavailable.Error() || outcome.Attempts[1].ErrorCode != "exit status 2" {
			t.Fatalf("outcome = %+v", outcome)
		}
	})
	t.Run("busy connection stops without trying the fallback", func(t *testing.T) {
		var tried []string
		outcome := runExecutionPlanDryRuns([]string{onlineddl.ModeGhost, onlineddl.ModePTOSC}, func(mode string) (onlineDDLDryRunResult, error) {
			tried = append(tried, mode)
			return onlineDDLDryRunResult{}, onlineddl.ErrConflict
		})
		if !outcome.Busy || outcome.Mode != "" || len(tried) != 1 {
			t.Fatalf("outcome = %+v tried = %v", outcome, tried)
		}
	})
}

// An executor who picked a tool by hand must get exactly that tool or an error, never a silent swap.
func TestExecutionPlanDryRunModes(t *testing.T) {
	reasons, _ := json.Marshal(model.TicketExecutionPlanReasons{Reason: onlineddl.PlanReasonAddIndex, Fallbacks: []string{onlineddl.ModePTOSC}})
	suggested := model.TicketExecutionPlan{Mode: onlineddl.ModeGhost, Source: model.TicketExecutionPlanSourceSuggested, Reasons: reasons}
	if modes := executionPlanDryRunModes(suggested); len(modes) != 2 || modes[0] != onlineddl.ModeGhost || modes[1] != onlineddl.ModePTOSC {
		t.Fatalf("suggested modes = %v", modes)
	}
	manual := suggested
	manual.Source = model.TicketExecutionPlanSourceManual
	if modes := executionPlanDryRunModes(manual); len(modes) != 1 || modes[0] != onlineddl.ModeGhost {
		t.Fatalf("manual modes = %v", modes)
	}
}

// Every dry-run outcome must tell the executor what happened and what to do next; a bare status would
// leave them guessing whether to wait, retry or pick another tool.
func TestExecutionPlanDryRunMessage(t *testing.T) {
	cases := []struct {
		name    string
		outcome executionPlanDryRunOutcome
		want    string
	}{
		{"chosen tool passed", executionPlanDryRunOutcome{Mode: onlineddl.ModeGhost}, "gh-ost dry-run passed"},
		{"switched to the fallback", executionPlanDryRunOutcome{Mode: onlineddl.ModePTOSC}, "switched to pt-osc"},
		{"connection busy", executionPlanDryRunOutcome{Busy: true}, "Confirm the plan again after that run has finished"},
		{"all failed", executionPlanDryRunOutcome{}, "choose another mode"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := executionPlanDryRunMessage(tc.outcome, onlineddl.ModeGhost); !strings.Contains(got, tc.want) {
				t.Fatalf("message = %q, want it to contain %q", got, tc.want)
			}
		})
	}
}
