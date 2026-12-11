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
// The summary card stays one sentence long; which statements need attention is left to the expanded card.
func TestApplyLarkPlanToCardButtonsFollowThePlan(t *testing.T) {
	cases := []struct {
		name     string
		view     larkPlanCardView
		actions  string
		contains string
	}{
		{"all confirmed and native keeps Execute and adds nothing", planView(onlineddl.PlanStatusConfirmed, onlineddl.PlanStatusConfirmed),
			"ticket_execute,ticket_reject,ticket_view_details", ""},
		{"waiting for confirmation offers Confirm plan instead of Execute", planView(onlineddl.PlanStatusConfirmed, onlineddl.PlanStatusNeedsConfirm),
			"ticket_plan_confirm,ticket_reject,ticket_view_details", "有 1 句等待確認，按「確認計畫」後才能執行；外部工具會在輪到該句時先跑 Dry-run"},
		{"needs a decision removes Execute and sends the executor to the platform", planView(onlineddl.PlanStatusConfirmed, onlineddl.PlanStatusNeedsManual),
			"ticket_reject,ticket_view_details", "有 1 句需要人工選擇執行方式"},
		{"needs a decision and confirmation still lets the suggestions be confirmed", planView(onlineddl.PlanStatusNeedsConfirm, onlineddl.PlanStatusNeedsManual),
			"ticket_plan_confirm,ticket_reject,ticket_view_details", "到平台選好方式並儲存"},
		{"running dry-run offers neither Execute nor Confirm", planView(onlineddl.PlanStatusConfirming, onlineddl.PlanStatusNeedsConfirm),
			"ticket_reject,ticket_view_details", "正在跑 Dry-run"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			card := &notification.Card{Actions: executionCardActions()}
			applyLarkPlanToCard(card, tc.view, false)
			if got := strings.Join(cardActionNames(card), ","); got != tc.actions {
				t.Fatalf("actions = %s, want %s", got, tc.actions)
			}
			if tc.contains == "" {
				if len(card.MarkdownBlocks) != 0 {
					t.Fatalf("a ready native plan must add nothing to the summary card: %q", card.MarkdownBlocks)
				}
				return
			}
			if len(card.MarkdownBlocks) != 1 || !strings.Contains(card.MarkdownBlocks[0], tc.contains) {
				t.Fatalf("plan block %q does not contain %q", card.MarkdownBlocks, tc.contains)
			}
			if strings.Contains(card.MarkdownBlocks[0], "ALTER TABLE") {
				t.Fatalf("the summary card must not list statements: %q", card.MarkdownBlocks[0])
			}
		})
	}
}

// The expanded card shows the SQL once. Each statement carries the mode it will run in, and one that still
// needs someone stands out with its status and the reason; a second copy of the statements would only make
// the card longer. Cards already sent are updated when the signature changes, so it must follow the plan.
func TestLarkPlanCardExpandedShowsSQLOnceWithThePlan(t *testing.T) {
	executions := []model.TicketExecution{
		{ID: 1, Seq: 1, SQLStmt: "ALTER TABLE t ADD COLUMN c INT"},
		{ID: 2, Seq: 2, SQLStmt: "ALTER TABLE t MODIFY v BIGINT"},
		{ID: 3, Seq: 3, SQLStmt: "ALTER TABLE t ADD UNIQUE KEY uk (v)"},
	}
	waiting := buildLarkPlanCardView([]model.TicketExecutionPlan{
		{ExecutionID: 1, Mode: onlineddl.ModeNative, Status: onlineddl.PlanStatusConfirmed},
		{ExecutionID: 2, Mode: onlineddl.ModeGhost, Status: onlineddl.PlanStatusNeedsConfirm, Reasons: model.NullableJSON(`{"reason":"blocks_writes"}`)},
		{ExecutionID: 3, Mode: "", Status: onlineddl.PlanStatusNeedsManual, Reasons: model.NullableJSON(`{"reason":"unique_key_change"}`)},
	}, executions)
	if waiting.total != 3 || waiting.needsConfirm != 1 || waiting.needsManual != 1 || waiting.ready() {
		t.Fatalf("view = %+v", waiting)
	}

	card := &notification.Card{
		Actions:        executionCardActions(),
		MarkdownBlocks: []string{"**說明**\ntest", larkTicketSQLBlockPrefix + "```sql\nALTER TABLE t ADD COLUMN c INT;\nALTER TABLE t MODIFY v BIGINT;\n```"},
	}
	applyLarkPlanToCard(card, waiting, true)
	if len(card.MarkdownBlocks) != 3 || card.MarkdownBlocks[0] != "**說明**\ntest" {
		t.Fatalf("blocks = %q, want the description, the annotated SQL and the summary sentence", card.MarkdownBlocks)
	}
	listing := card.MarkdownBlocks[1]
	for _, want := range []string{
		"**SQL 與執行計畫**",
		"**第 1 句**｜原生\n```sql\nALTER TABLE t ADD COLUMN c INT\n```",
		"<font color='red'>**第 2 句｜gh-ost｜需確認**</font>　原生執行會整段擋住寫入\n```sql\nALTER TABLE t MODIFY v BIGINT\n```",
		"<font color='red'>**第 3 句｜未選擇｜需人工**</font>　新增唯一鍵或主鍵",
	} {
		if !strings.Contains(listing, want) {
			t.Errorf("listing %q does not contain %q", listing, want)
		}
	}
	for _, sql := range []string{"ADD COLUMN c INT", "MODIFY v BIGINT", "ADD UNIQUE KEY uk"} {
		if strings.Count(strings.Join(card.MarkdownBlocks, "\n"), sql) != 1 {
			t.Errorf("%q must appear exactly once on the expanded card: %q", sql, card.MarkdownBlocks)
		}
	}
	if !strings.Contains(card.MarkdownBlocks[2], "有 1 句需要人工選擇執行方式") {
		t.Errorf("the summary sentence stays below the listing: %q", card.MarkdownBlocks[2])
	}

	confirmed := buildLarkPlanCardView([]model.TicketExecutionPlan{
		{ExecutionID: 1, Mode: onlineddl.ModeNative, Status: onlineddl.PlanStatusConfirmed},
		{ExecutionID: 2, Mode: onlineddl.ModeGhost, Status: onlineddl.PlanStatusConfirmed},
	}, executions)
	if !confirmed.ready() || confirmed.signature == waiting.signature || confirmed.summary() != "**執行計畫**：已全部確認，第 2 句用 gh-ost，其餘用原生執行。" {
		t.Fatalf("a confirmed plan must be ready, change the signature and name the tool statements: %+v %q", confirmed, confirmed.summary())
	}
	if listing := confirmed.sqlWithPlan(); strings.Contains(listing, "<font") || !strings.Contains(listing, "**第 2 句**｜gh-ost") {
		t.Errorf("confirmed statements show their mode without a red mark: %q", listing)
	}
}

// Lark rejects a card above about 30KB (bytes). A ticket with many long statements, Chinese comments
// included, must stay well below that: the listing keeps to its byte budget and says how many statements
// were left out, while an ordinary long ticket is shown in full.
func TestLarkPlanCardSQLListingStaysWithinTheBudget(t *testing.T) {
	build := func(count int, comment string) string {
		var plans []model.TicketExecutionPlan
		var executions []model.TicketExecution
		for i := 1; i <= count; i++ {
			plans = append(plans, model.TicketExecutionPlan{ExecutionID: uint64(i), Mode: onlineddl.ModeGhost, Status: onlineddl.PlanStatusConfirmed})
			executions = append(executions, model.TicketExecution{ID: uint64(i), Seq: i, SQLStmt: "ALTER TABLE t MODIFY v BIGINT COMMENT '" + comment + "'"})
		}
		return buildLarkPlanCardView(plans, executions).sqlWithPlan()
	}

	// 20 statements of about 340 characters: 6.8KB, shown in full (the old 3,000-character limit cut it off).
	full := build(20, strings.Repeat("x", 300))
	if strings.Count(full, "```sql") != 20 || strings.Contains(full, "句未顯示") {
		t.Fatalf("an ordinary long ticket must be shown in full: %d statements", strings.Count(full, "```sql"))
	}

	// 40 statements with Chinese comments: about 37KB of SQL, far over what a card can hold.
	long := build(40, strings.Repeat("註", 300))
	shown := strings.Count(long, "```sql")
	if shown == 0 || shown >= 40 || len(long) > larkPlanSQLBudgetBytes+shown*200+300 {
		t.Fatalf("listing shows %d statements in %d bytes", shown, len(long))
	}
	if len(long) > 20000 {
		t.Fatalf("listing is %d bytes; with the fields and description the card would approach Lark's 30KB limit", len(long))
	}
	if !strings.Contains(long, "句未顯示，請到平台查看完整內容") {
		t.Fatalf("the listing must say that statements were left out: %q", long[len(long)-90:])
	}
}

// Whoever executes from the card must see how big the table is before pressing Execute: the size and the
// row estimate recorded with the plan appear under each statement. A plan without a recorded size (made
// before this existed, or the target could not be read) shows nothing rather than zeros.
func TestLarkPlanCardShowsTargetTableSize(t *testing.T) {
	executions := []model.TicketExecution{
		{ID: 1, Seq: 1, SQLStmt: "ALTER TABLE t_order ADD COLUMN c INT"},
		{ID: 2, Seq: 2, SQLStmt: "ALTER TABLE t_small ADD COLUMN c INT"},
	}
	view := buildLarkPlanCardView([]model.TicketExecutionPlan{
		{ExecutionID: 1, Mode: onlineddl.ModeGhost, Status: onlineddl.PlanStatusNeedsConfirm,
			Reasons: model.NullableJSON(`{"reason":"blocks_writes","table":"t_order","table_bytes":13207024435,"table_rows":17793146}`)},
		{ExecutionID: 2, Mode: onlineddl.ModeNative, Status: onlineddl.PlanStatusConfirmed, Reasons: model.NullableJSON(`{"reason":"instant","table":"t_small"}`)},
	}, executions)
	listing := view.sqlWithPlan()
	// Statement, mode, table size and the reason share one line so three statements do not take six lines.
	if !strings.Contains(listing, "<font color='red'>**第 1 句｜gh-ost｜需確認**</font>｜t_order：12.3 GB，約 17,793,146 列　原生執行會整段擋住寫入\n```sql\nALTER TABLE t_order ADD COLUMN c INT") {
		t.Errorf("the size must follow the statement header on the same line: %q", listing)
	}
	if !strings.Contains(listing, "**第 2 句**｜原生\n```sql") || strings.Count(listing, "約 ") != 1 {
		t.Errorf("a statement without a recorded size shows no size: %q", listing)
	}
	if strings.Contains(view.summary(), "t_order") {
		t.Errorf("the summary card stays one sentence: %q", view.summary())
	}
}

func TestFormatPlanBytesAndCount(t *testing.T) {
	for bytes, want := range map[int64]string{512: "512 B", 16384: "16.0 KB", 5 * 1024 * 1024: "5.0 MB", 13207024435: "12.3 GB"} {
		if got := formatPlanBytes(bytes); got != want {
			t.Errorf("formatPlanBytes(%d) = %q, want %q", bytes, got, want)
		}
	}
	for n, want := range map[int64]string{0: "0", 999: "999", 1000: "1,000", 17793146: "17,793,146"} {
		if got := formatPlanCount(n); got != want {
			t.Errorf("formatPlanCount(%d) = %q, want %q", n, got, want)
		}
	}
}
