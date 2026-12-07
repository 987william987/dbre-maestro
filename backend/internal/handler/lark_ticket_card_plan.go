package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/notification"
	"github.com/dbre-maestro/maestro/internal/onlineddl"
)

const (
	larkTicketActionConfirmPlan = "ticket_plan_confirm"
	// larkPlanCardStatements is how many statements a card lists; the rest are counted with a link to the platform.
	larkPlanCardStatements = 8
)

// larkPlanCardView is the execution plan of a ticket as an execution-stage card shows it.
type larkPlanCardView struct {
	lines        []string
	total        int
	needsManual  int
	needsConfirm int
	confirming   int
	// signature changes whenever anything the card shows about the plan changes, so cards are re-rendered.
	signature string
}

func (v larkPlanCardView) ready() bool {
	return v.needsManual+v.needsConfirm+v.confirming == 0
}

var larkPlanStatusLabels = map[string]string{
	onlineddl.PlanStatusConfirmed:    "已確認",
	onlineddl.PlanStatusNeedsConfirm: "需確認",
	onlineddl.PlanStatusConfirming:   "Dry-run 中",
	onlineddl.PlanStatusNeedsManual:  "需人工",
}

func larkPlanModeLabel(mode string) string {
	switch mode {
	case onlineddl.ModeNative:
		return "原生"
	case "":
		return "未選擇"
	}
	return mode
}

// buildLarkPlanCardView turns plan items into the lines and counts a card shows.
func buildLarkPlanCardView(plans []model.TicketExecutionPlan, executions []model.TicketExecution) larkPlanCardView {
	view := larkPlanCardView{total: len(plans)}
	byExecution := map[uint64]model.TicketExecution{}
	for _, execution := range executions {
		byExecution[execution.ID] = execution
	}
	var signature strings.Builder
	for i, plan := range plans {
		switch plan.Status {
		case onlineddl.PlanStatusNeedsManual:
			view.needsManual++
		case onlineddl.PlanStatusNeedsConfirm:
			view.needsConfirm++
		case onlineddl.PlanStatusConfirming:
			view.confirming++
		}
		fmt.Fprintf(&signature, "%d:%s:%s;", plan.ExecutionID, plan.Mode, plan.Status)
		if i >= larkPlanCardStatements {
			continue
		}
		execution := byExecution[plan.ExecutionID]
		sqlText := strings.Join(strings.Fields(execution.SQLStmt), " ")
		view.lines = append(view.lines, fmt.Sprintf("%d. %s｜**%s**　`%s`", execution.Seq, larkPlanModeLabel(plan.Mode), larkPlanStatusLabels[plan.Status], larkCardCodeBlock(sqlText, 60)))
	}
	sum := sha256.Sum256([]byte(signature.String()))
	view.signature = hex.EncodeToString(sum[:])[:8]
	return view
}

// markdown renders the plan block: what each statement will run with, and what the executor has to do next.
func (v larkPlanCardView) markdown() string {
	var b strings.Builder
	b.WriteString("**執行計畫**\n")
	b.WriteString(strings.Join(v.lines, "\n"))
	if hidden := v.total - len(v.lines); hidden > 0 {
		fmt.Fprintf(&b, "\n…另有 %d 句，請到平台查看。", hidden)
	}
	switch {
	case v.needsManual > 0:
		fmt.Fprintf(&b, "\n\n有 %d 句需要人工選擇執行方式，卡片上無法選擇：請點上方連結到平台，在語句列選好方式並儲存後，再回來執行。", v.needsManual)
	case v.confirming > 0:
		fmt.Fprintf(&b, "\n\n有 %d 句正在跑 Dry-run（每個工具最長 5 分鐘），完成後這張卡片會自動更新。", v.confirming)
	case v.needsConfirm > 0:
		fmt.Fprintf(&b, "\n\n有 %d 句等待確認：按「確認計畫」後才能執行（外部工具會先跑 Dry-run）。要改執行方式請到平台。", v.needsConfirm)
	default:
		b.WriteString("\n\n計畫已全部確認，按「Execute」會依計畫逐句執行。")
	}
	return b.String()
}

// larkExecutionPlanView loads the plan view of a ticket; ok is false when the ticket has no plan.
func (h *TicketHandler) larkExecutionPlanView(ctx context.Context, ticket *model.Ticket) (larkPlanCardView, bool) {
	if h == nil || h.tickets == nil || ticket == nil || ticket.TicketType != model.TicketTypeDDL || ticket.Status != model.TicketStatusPendingExecution {
		return larkPlanCardView{}, false
	}
	plans, err := h.tickets.ListExecutionPlans(ctx, ticket.ID)
	if err != nil || len(plans) == 0 {
		return larkPlanCardView{}, false
	}
	executions, err := h.tickets.ListExecutions(ctx, ticket.ID)
	if err != nil {
		return larkPlanCardView{}, false
	}
	return buildLarkPlanCardView(plans, executions), true
}

// applyLarkExecutionPlan adds the plan to an execution-stage card and makes its buttons follow the plan:
// Execute only when every item is confirmed, "確認計畫" while suggestions wait for confirmation.
func (h *TicketHandler) applyLarkExecutionPlan(ctx context.Context, ticket *model.Ticket, card *notification.Card, cardStage string, handled bool) {
	if card == nil || handled || normalizeLarkTicketCardStage(cardStage) != larkTicketCardStageExecution {
		return
	}
	view, ok := h.larkExecutionPlanView(ctx, ticket)
	if !ok {
		return
	}
	applyLarkPlanToCard(card, view)
}

func applyLarkPlanToCard(card *notification.Card, view larkPlanCardView) {
	card.MarkdownBlocks = append(card.MarkdownBlocks, view.markdown())
	if view.ready() {
		return
	}
	actions := make([]notification.CardAction, 0, len(card.Actions))
	for _, action := range card.Actions {
		if action.Action != larkTicketActionExecute {
			actions = append(actions, action)
			continue
		}
		if view.needsConfirm > 0 && view.confirming == 0 {
			actions = append(actions, notification.CardAction{Action: larkTicketActionConfirmPlan, Text: "確認計畫", Type: "primary", Value: cloneLarkCardActionValue(action.Value)})
		}
	}
	card.Actions = actions
}

// larkExecutionCardRenderState extends the render state of a pending execution card with the plan
// signature, so a plan change (a confirmation, a finished dry-run) updates the cards already sent.
func (h *TicketHandler) larkExecutionCardRenderState(ctx context.Context, ticket *model.Ticket, stage, renderState string) string {
	if stage != larkTicketCardStageExecution {
		return renderState
	}
	switch renderState {
	case "pending_execution":
		if view, ok := h.larkExecutionPlanView(ctx, ticket); ok {
			return renderState + ":" + view.signature
		}
	case "executing", "failed":
		// Progress of a running tool and retries change what the card shows without a status change.
		if view, ok := h.larkExecutionRunView(ctx, ticket, stage); ok {
			return renderState + ":" + view.signature
		}
	}
	return renderState
}
