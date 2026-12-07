package handler

import (
	"strings"
	"testing"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/notification"
	"github.com/dbre-maestro/maestro/internal/onlineddl"
)

func executionCardActions() []notification.CardAction {
	value := map[string]any{"ticket_id": uint64(3), "ticket_no": "TK-3", "card_stage": larkTicketCardStageExecution, "handled": false}
	return []notification.CardAction{
		{Action: larkTicketActionExecute, Text: "Execute", Type: "primary", Value: value},
		{Action: larkTicketActionReject, Text: "Reject", Type: "danger", Value: value},
		{Action: larkTicketActionViewDetails, Text: "查看詳情", Type: "default", Value: value},
	}
}

func cardActionNames(card *notification.Card) []string {
	names := make([]string, 0, len(card.Actions))
	for _, action := range card.Actions {
		names = append(names, action.Action)
	}
	return names
}

func planView(statuses ...string) larkPlanCardView {
	plans := make([]model.TicketExecutionPlan, 0, len(statuses))
	executions := make([]model.TicketExecution, 0, len(statuses))
	for i, status := range statuses {
		id := uint64(i + 1)
		mode := onlineddl.ModeNative
		if status == onlineddl.PlanStatusNeedsManual {
			mode = ""
		}
		plans = append(plans, model.TicketExecutionPlan{ExecutionID: id, Mode: mode, Status: status})
		executions = append(executions, model.TicketExecution{ID: id, Seq: i + 1, SQLStmt: "ALTER TABLE t\n  ADD COLUMN c INT"})
	}
	return buildLarkPlanCardView(plans, executions)
}

// The card is where an executor acts without opening the platform, so its buttons must follow the plan:
// Execute only when everything is confirmed, never a way to run a statement that still needs a decision.
func TestApplyLarkPlanToCardButtonsFollowThePlan(t *testing.T) {
	cases := []struct {
		name     string
		view     larkPlanCardView
		actions  string
		contains string
	}{
		{"all confirmed keeps Execute", planView(onlineddl.PlanStatusConfirmed, onlineddl.PlanStatusConfirmed),
			"ticket_execute,ticket_reject,ticket_view_details", "計畫已全部確認"},
		{"waiting for confirmation offers Confirm plan instead of Execute", planView(onlineddl.PlanStatusConfirmed, onlineddl.PlanStatusNeedsConfirm),
			"ticket_plan_confirm,ticket_reject,ticket_view_details", "有 1 句等待確認"},
		{"needs a decision removes Execute and sends the executor to the platform", planView(onlineddl.PlanStatusConfirmed, onlineddl.PlanStatusNeedsManual),
			"ticket_reject,ticket_view_details", "有 1 句需要人工選擇執行方式"},
		{"needs a decision and confirmation still lets the suggestions be confirmed", planView(onlineddl.PlanStatusNeedsConfirm, onlineddl.PlanStatusNeedsManual),
			"ticket_plan_confirm,ticket_reject,ticket_view_details", "請點上方連結到平台"},
		{"running dry-run offers neither Execute nor Confirm", planView(onlineddl.PlanStatusConfirming, onlineddl.PlanStatusNeedsConfirm),
			"ticket_reject,ticket_view_details", "正在跑 Dry-run"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			card := &notification.Card{Actions: executionCardActions()}
			applyLarkPlanToCard(card, tc.view)
			if got := strings.Join(cardActionNames(card), ","); got != tc.actions {
				t.Fatalf("actions = %s, want %s", got, tc.actions)
			}
			if len(card.MarkdownBlocks) != 1 || !strings.Contains(card.MarkdownBlocks[0], tc.contains) {
				t.Fatalf("plan block %q does not contain %q", card.MarkdownBlocks, tc.contains)
			}
		})
	}
}

// Cards already sent are only updated when their render state changes, so the signature must change with
// anything the card shows and stay the same otherwise. Long tickets must not blow up the card either.
func TestBuildLarkPlanCardView(t *testing.T) {
	waiting := planView(onlineddl.PlanStatusConfirmed, onlineddl.PlanStatusNeedsConfirm)
	if waiting.total != 2 || waiting.needsConfirm != 1 || waiting.ready() {
		t.Fatalf("view = %+v", waiting)
	}
	if !strings.Contains(waiting.lines[1], "2. 原生｜**需確認**") || !strings.Contains(waiting.lines[1], "`ALTER TABLE t ADD COLUMN c INT`") {
		t.Fatalf("line = %q, want the statement number, mode, status and the SQL on one line", waiting.lines[1])
	}
	if again := planView(onlineddl.PlanStatusConfirmed, onlineddl.PlanStatusNeedsConfirm); again.signature != waiting.signature {
		t.Fatalf("the same plan must keep its signature: %s vs %s", again.signature, waiting.signature)
	}
	if confirmed := planView(onlineddl.PlanStatusConfirmed, onlineddl.PlanStatusConfirmed); confirmed.signature == waiting.signature || !confirmed.ready() {
		t.Fatalf("a confirmed plan must have another signature and be ready: %+v", confirmed)
	}

	statuses := make([]string, 12)
	for i := range statuses {
		statuses[i] = onlineddl.PlanStatusConfirmed
	}
	long := planView(statuses...)
	if len(long.lines) != larkPlanCardStatements || !strings.Contains(long.markdown(), "另有 4 句，請到平台查看") {
		t.Fatalf("a long plan must list %d statements and count the rest: %d lines, %q", larkPlanCardStatements, len(long.lines), long.markdown())
	}
}
