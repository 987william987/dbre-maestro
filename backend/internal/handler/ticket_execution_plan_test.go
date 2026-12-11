package handler

import (
	"context"
	"encoding/json"
	"github.com/DATA-DOG/go-sqlmock"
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

	t.Run("suggested external tool is confirmed by the platform and carries standard parameters", func(t *testing.T) {
		plan := buildExecutionPlanItem(execution, input, now)
		if plan.Mode != onlineddl.ModeGhost || plan.Status != onlineddl.PlanStatusConfirmed || plan.ConfirmedAt == nil || plan.ConfirmedBy != nil || plan.Preset != executionPlanPresetStandard {
			t.Fatalf("plan = %+v", plan)
		}
		var parameters onlineddl.Parameters
		if err := json.Unmarshal(plan.Parameters, &parameters); err != nil || parameters.Validate(onlineddl.ModeGhost) != nil {
			t.Fatalf("parameters %s are not valid gh-ost parameters: %v", plan.Parameters, err)
		}
		var reasons model.TicketExecutionPlanReasons
		if err := json.Unmarshal(plan.Reasons, &reasons); err != nil || reasons.Reason != onlineddl.PlanReasonAddIndex {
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

// Every dry-run outcome must tell the executor what happened to the statement and what to do next.
func TestExecutionPlanDryRunMessage(t *testing.T) {
	cases := []struct {
		passed, busy bool
		want         string
	}{
		{true, false, "gh-ost dry-run passed"},
		{false, true, "Retry the statement after that run has finished"},
		{false, false, "choose another mode on the platform and retry"},
	}
	for _, tc := range cases {
		if got := executionPlanDryRunMessage(onlineddl.ModeGhost, tc.passed, tc.busy); !strings.Contains(got, tc.want) {
			t.Errorf("message = %q, want it to contain %q", got, tc.want)
		}
	}
}

// The table size is read once, when the plan is made, and kept with the plan item, so cards never have to
// query the target database. A table that cannot be read leaves the plan without a size, never with zeros.
func TestPlanTableSizeIsRecordedWithThePlan(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectQuery("FROM information_schema.TABLES WHERE TABLE_SCHEMA = \\? AND TABLE_NAME = \\?").
		WithArgs("shop", "t_order").
		WillReturnRows(sqlmock.NewRows([]string{"size", "rows"}).AddRow(int64(13207024435), int64(17793146)))
	// Two statements on the same table are read once.
	sizes := queryPlanTableSizes(context.Background(), db, map[uint64]onlineddl.Statement{
		1: {Database: "shop", Table: "t_order"}, 2: {Database: "shop", Table: "t_order"},
	})
	if got := sizes[planTableKey("shop", "t_order")]; got.Bytes != 13207024435 || got.Rows != 17793146 {
		t.Fatalf("sizes = %+v", sizes)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}

	var reasons model.TicketExecutionPlanReasons
	stored := withPlanTableSize(model.NullableJSON(`{"reason":"add_index","rows":17793146,"threshold":5000000}`), "t_order", sizes[planTableKey("shop", "t_order")])
	if err := json.Unmarshal(stored, &reasons); err != nil || reasons.Reason != "add_index" || reasons.Table != "t_order" || reasons.TableBytes == nil || *reasons.TableBytes != 13207024435 || reasons.TableRows == nil || *reasons.TableRows != 17793146 {
		t.Fatalf("reasons = %s (%+v)", stored, reasons)
	}
	unknown := withPlanTableSize(model.NullableJSON(`{"reason":"instant"}`), "t_new", planTableSize{})
	if err := json.Unmarshal(unknown, &reasons); err != nil || strings.Contains(string(unknown), "table_bytes") || !strings.Contains(string(unknown), `"table":"t_new"`) {
		t.Fatalf("an unreadable table must carry no size: %s", unknown)
	}
}
