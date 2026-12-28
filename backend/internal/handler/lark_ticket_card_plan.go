package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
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

// larkPlanStatement is one statement of the ticket with its plan, for the expanded card.
type larkPlanStatement struct {
	seq    int
	sql    string
	mode   string
	status string
	reason string
	// size describes the target table ("t_order：12.3 GB，約 17,793,146 列"); empty when unknown.
	size string
}

// larkPlanCardView is the execution plan of a ticket as an execution-stage card shows it. The summary card
// carries one sentence. The expanded card shows the SQL once, statement by statement, each with the mode it
// will run in; a statement that still needs someone is marked in red with the reason.
type larkPlanCardView struct {
	statements []larkPlanStatement
	// tools names the confirmed statements that run with an external tool, e.g. "第 2 句用 gh-ost".
	tools        []string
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

// larkPlanReasonLabels says, in the language of the cards, why a statement got its suggestion.
var larkPlanReasonLabels = map[string]string{
	onlineddl.PlanReasonNotProbed:                   "平台無法判斷這一句的執行方式",
	onlineddl.PlanReasonUniqueKeyChange:             "新增唯一鍵或主鍵，原生與外部工具各有風險",
	onlineddl.PlanReasonNarrowingChange:             "欄位變更可能遺失或改變現有資料",
	onlineddl.PlanReasonAddIndex:                    "大表新增索引",
	onlineddl.PlanReasonInplaceRebuild:              "原生執行會重建整張表",
	onlineddl.PlanReasonInstantLimit:                "INSTANT 次數已達上限，原生會重建整張表",
	onlineddl.PlanReasonBlocksWrites:                "原生執行會整段擋住寫入",
	onlineddl.PlanReasonUnclassified:                "平台沒有這類變更的建議方式",
	onlineddl.PlanReasonPartition:                   "分區維護只能以原生方式執行",
	onlineddl.PlanReasonPartitionRebuild:            "重新切分分區會搬動整張表的資料，原生執行期間擋住寫入",
	onlineddl.PlanReasonPartitionSplitEmptyMaxValue: "只切開空的 MAXVALUE 分區，不搬動資料",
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

// larkPlanItemReason explains why one plan item needs attention.
func larkPlanItemReason(plan model.TicketExecutionPlan) string {
	var dryRun struct {
		Attempts []executionPlanDryRunAttempt `json:"attempts"`
		Busy     bool                         `json:"busy"`
	}
	_ = json.Unmarshal(plan.DryRunResult, &dryRun)
	if plan.Status != onlineddl.PlanStatusConfirming {
		if dryRun.Busy {
			return "同一個資料庫實例正有其他 gh-ost／pt-osc 在執行，Dry-run 尚未開始"
		}
		if plan.Status == onlineddl.PlanStatusNeedsManual && len(dryRun.Attempts) > 0 {
			tools := make([]string, 0, len(dryRun.Attempts))
			for _, attempt := range dryRun.Attempts {
				tools = append(tools, attempt.Mode)
			}
			return strings.Join(tools, "、") + " 的 Dry-run 失敗，請到平台查看工具輸出"
		}
	}
	var reasons model.TicketExecutionPlanReasons
	_ = json.Unmarshal(plan.Reasons, &reasons)
	return larkPlanReasonLabels[reasons.Reason]
}

// buildLarkPlanCardView turns plan items into what a card shows.
func buildLarkPlanCardView(plans []model.TicketExecutionPlan, executions []model.TicketExecution) larkPlanCardView {
	view := larkPlanCardView{total: len(plans)}
	byExecution := map[uint64]model.TicketExecution{}
	for _, execution := range executions {
		byExecution[execution.ID] = execution
	}
	var signature strings.Builder
	for _, plan := range plans {
		execution := byExecution[plan.ExecutionID]
		fmt.Fprintf(&signature, "%d:%s:%s;", plan.ExecutionID, plan.Mode, plan.Status)
		statement := larkPlanStatement{seq: execution.Seq, sql: strings.TrimSpace(execution.SQLStmt), mode: plan.Mode, status: plan.Status, size: larkPlanTableSize(plan)}
		if plan.Status != onlineddl.PlanStatusConfirmed {
			statement.reason = larkPlanItemReason(plan)
		}
		view.statements = append(view.statements, statement)
		switch plan.Status {
		case onlineddl.PlanStatusNeedsManual:
			view.needsManual++
		case onlineddl.PlanStatusNeedsConfirm:
			view.needsConfirm++
		case onlineddl.PlanStatusConfirming:
			view.confirming++
		default:
			if plan.Mode == onlineddl.ModeGhost || plan.Mode == onlineddl.ModePTOSC {
				view.tools = append(view.tools, fmt.Sprintf("第 %d 句用 %s", execution.Seq, plan.Mode))
			}
		}
	}
	sum := sha256.Sum256([]byte(signature.String()))
	view.signature = hex.EncodeToString(sum[:])[:8]
	return view
}

// summary is the single sentence the summary card shows about the plan; empty when the whole ticket runs
// natively and is ready, because then there is nothing to say.
func (v larkPlanCardView) summary() string {
	switch {
	case v.needsManual > 0:
		return fmt.Sprintf("**執行計畫**：有 %d 句需要人工選擇執行方式，卡片上無法選擇。點「查看詳情」看是哪幾句，再到平台選好方式並儲存，之後才能執行。", v.needsManual)
	case v.confirming > 0:
		return fmt.Sprintf("**執行計畫**：有 %d 句正在跑 Dry-run（每個工具最長 5 分鐘），完成後這張卡片會自動更新。", v.confirming)
	case v.needsConfirm > 0:
		return fmt.Sprintf("**執行計畫**：有 %d 句等待確認，按「確認計畫」後才能執行；外部工具會在輪到該句時先跑 Dry-run。點「查看詳情」看細節，要改執行方式請到平台。", v.needsConfirm)
	case len(v.tools) > 0:
		return "**執行計畫**：已全部確認，" + strings.Join(v.tools, "、") + "，其餘用原生執行。"
	}
	return ""
}

// Lark rejects a card whose content exceeds about 30KB, counted in bytes, so the SQL listing is budgeted
// in bytes too (a Chinese comment takes 3 bytes per character). 12KB for the SQL leaves room for the
// fields, the description (up to 1,000 characters) and the progress section.
const (
	larkPlanSQLBudgetBytes  = 12000
	larkPlanStatementSQLMax = 2000 // characters shown of one statement
)

// sqlWithPlan renders the SQL of the ticket once, statement by statement, with the mode each statement will
// run in. A statement that still needs someone is marked in red with its status and the reason; a confirmed
// one only shows its mode.
func (v larkPlanCardView) sqlWithPlan() string {
	var b strings.Builder
	b.WriteString("**SQL 與執行計畫**")
	used, shown := 0, 0
	for _, statement := range v.statements {
		sqlText := larkCardCodeBlock(statement.sql, larkPlanStatementSQLMax)
		if shown > 0 && used+len(sqlText) > larkPlanSQLBudgetBytes {
			break
		}
		used += len(sqlText)
		shown++
		// One header line per statement: which statement, how it runs, the target table and its size, and,
		// for a statement that still needs someone, why.
		mode := larkPlanModeLabel(statement.mode)
		if statement.status == onlineddl.PlanStatusConfirmed {
			fmt.Fprintf(&b, "\n**第 %d 句**｜%s", statement.seq, mode)
		} else {
			fmt.Fprintf(&b, "\n<font color='red'>**第 %d 句｜%s｜%s**</font>", statement.seq, mode, larkPlanStatusLabels[statement.status])
		}
		if statement.size != "" {
			b.WriteString("｜" + statement.size)
		}
		if statement.reason != "" {
			b.WriteString("　" + statement.reason)
		}
		b.WriteString("\n```sql\n" + sqlText + "\n```")
	}
	if hidden := len(v.statements) - shown; hidden > 0 {
		fmt.Fprintf(&b, "\n…另有 %d 句未顯示，請到平台查看完整內容。", hidden)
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
func (h *TicketHandler) applyLarkExecutionPlan(ctx context.Context, ticket *model.Ticket, card *notification.Card, cardStage string, handled, expanded bool) {
	if card == nil || handled || normalizeLarkTicketCardStage(cardStage) != larkTicketCardStageExecution {
		return
	}
	view, ok := h.larkExecutionPlanView(ctx, ticket)
	if !ok {
		return
	}
	applyLarkPlanToCard(card, view, expanded)
}

func applyLarkPlanToCard(card *notification.Card, view larkPlanCardView, expanded bool) {
	if expanded {
		// The expanded card already shows the SQL; the plan is written onto that same listing instead of
		// repeating the statements in a second section.
		replaced := false
		for i, block := range card.MarkdownBlocks {
			if strings.HasPrefix(block, larkTicketSQLBlockPrefix) {
				card.MarkdownBlocks[i] = view.sqlWithPlan()
				replaced = true
				break
			}
		}
		if !replaced {
			card.MarkdownBlocks = append(card.MarkdownBlocks, view.sqlWithPlan())
		}
	}
	if text := view.summary(); text != "" {
		card.MarkdownBlocks = append(card.MarkdownBlocks, text)
	}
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

// larkPlanTableSize says how big the table a statement changes was when the plan was made, so the executor
// can judge the change from the card. The row count is the database's estimate.
func larkPlanTableSize(plan model.TicketExecutionPlan) string {
	var reasons model.TicketExecutionPlanReasons
	if json.Unmarshal(plan.Reasons, &reasons) != nil || reasons.Table == "" || reasons.TableBytes == nil || reasons.TableRows == nil {
		return ""
	}
	return fmt.Sprintf("%s：%s，約 %s 列", escapeLarkCardText(reasons.Table), formatPlanBytes(*reasons.TableBytes), formatPlanCount(*reasons.TableRows))
}

func formatPlanBytes(bytes int64) string {
	units := []string{"B", "KB", "MB", "GB", "TB"}
	value, unit := float64(bytes), 0
	for value >= 1024 && unit < len(units)-1 {
		value /= 1024
		unit++
	}
	if unit == 0 {
		return fmt.Sprintf("%d B", bytes)
	}
	return fmt.Sprintf("%.1f %s", value, units[unit])
}

// formatPlanCount writes a count with thousands separators.
func formatPlanCount(n int64) string {
	digits := strconv.FormatInt(n, 10)
	var b strings.Builder
	for i, r := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	return b.String()
}
