package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/notification"
	"github.com/dbre-maestro/maestro/internal/onlineddl"
)

const (
	larkTicketActionStmtPause  = "ticket_stmt_pause"
	larkTicketActionStmtResume = "ticket_stmt_resume"
	larkTicketActionStmtCancel = "ticket_stmt_cancel"
	larkTicketActionStmtRetry  = "ticket_stmt_retry_lock_wait"
	// larkTicketActionStmtRetryDryRun retries a statement whose dry-run failed (never sent to the database).
	larkTicketActionStmtRetryDryRun = "ticket_stmt_retry"
	larkTicketActionRefresh         = "ticket_refresh"
	larkRunCardProgressInterval     = 30 * time.Second
	larkRunCardProgressMaxWatch     = 48 * time.Hour
	larkRunCardStatementErrorLen    = 160
)

func isLarkStatementAction(action string) bool {
	switch action {
	case larkTicketActionStmtPause, larkTicketActionStmtResume, larkTicketActionStmtCancel, larkTicketActionStmtRetry, larkTicketActionStmtRetryDryRun:
		return true
	}
	return false
}

// larkRunCardView is what an execution-stage card shows once a DDL ticket is running or has failed:
// every statement with its state, the progress of the external tool, and the controls that apply.
type larkRunCardView struct {
	// lines holds only the statements that are running, failed or stopped; finished and waiting ones are
	// counted in the first line instead of listed.
	lines     []string
	total     int
	completed int
	hidden    int
	actions   []notification.CardAction
	signature string
}

var larkStatementStatusLabels = map[string]string{
	"pending":   "等待",
	"running":   "執行中",
	"completed": "完成",
	"failed":    "失敗",
	"stopped":   "已停止",
}

// buildLarkRunCardView counts the finished statements and lists only the ones that are running or failed.
func buildLarkRunCardView(ticket *model.Ticket, executions []model.TicketExecution, runs []model.OnlineDDLRun, plans []model.TicketExecutionPlan, lockWaitMaxRetries int, baseValue map[string]any) larkRunCardView {
	view := larkRunCardView{total: len(executions)}
	runByExecution := map[uint64]model.OnlineDDLRun{}
	for _, run := range runs {
		runByExecution[run.ExecutionID] = run
	}
	modeByExecution := map[uint64]string{}
	for _, plan := range plans {
		modeByExecution[plan.ExecutionID] = plan.Mode
	}

	var signature strings.Builder
	valueFor := func(execution model.TicketExecution, run *model.OnlineDDLRun) map[string]any {
		value := cloneLarkCardActionValue(baseValue)
		value["execution_id"] = execution.ID
		if run != nil {
			value["run_version"] = run.Version
		}
		return value
	}
	for _, execution := range executions {
		run, hasRun := runByExecution[execution.ID]
		mode := modeByExecution[execution.ID]
		if hasRun {
			mode = run.Mode
		}
		if mode == "" {
			mode = onlineddl.ModeNative
		}
		status := larkStatementStatusLabels[execution.Status]
		if status == "" {
			status = execution.Status
		}
		detail := ""
		fmt.Fprintf(&signature, "%d:%s:%d;", execution.ID, execution.Status, execution.LockWaitRetryCount)
		if hasRun && execution.Status == "running" {
			switch run.Status {
			case onlineddl.StatusPaused:
				status = "已暫停"
			case onlineddl.StatusCancelRequested:
				status = "取消中"
			case onlineddl.StatusQueued:
				status = "排隊中"
			}
			bucket := -1
			if run.ProgressPercent != nil {
				detail += fmt.Sprintf(" %.1f%%", *run.ProgressPercent)
				bucket = int(*run.ProgressPercent) / 5
			}
			if run.Phase != nil && strings.TrimSpace(*run.Phase) != "" {
				detail += "　階段 " + strings.TrimSpace(*run.Phase)
			}
			if run.ETADisplay != nil && strings.TrimSpace(*run.ETADisplay) != "" {
				detail += "　預計剩餘 " + strings.TrimSpace(*run.ETADisplay)
			}
			throttle := ""
			if run.ThrottleReason != nil && strings.TrimSpace(*run.ThrottleReason) != "" {
				throttle = strings.TrimSpace(*run.ThrottleReason)
				detail += "　節流：" + truncate(throttle, 60)
			}
			fmt.Fprintf(&signature, "run:%s:%s:%d:%s;", run.Status, nullableStringValue(run.Phase), bucket, throttle)

			value := valueFor(execution, &run)
			cancel := notification.CardAction{Action: larkTicketActionStmtCancel, Text: "取消", Type: "danger", Value: value,
				Confirm: &notification.CardConfirm{Title: fmt.Sprintf("取消語句 #%d 的 %s？", execution.Seq, run.Mode), Text: "取消後工單會停止，剩下的語句不會執行；工具可能在目標庫留下暫存表等物件需要清理。若工具已在切換階段，這一句仍可能完成。"}}
			switch run.Status {
			case onlineddl.StatusRunning:
				view.actions = append(view.actions, notification.CardAction{Action: larkTicketActionStmtPause, Text: "暫停", Type: "default", Value: value}, cancel)
			case onlineddl.StatusPaused:
				view.actions = append(view.actions, notification.CardAction{Action: larkTicketActionStmtResume, Text: "恢復", Type: "primary", Value: value}, cancel)
			}
		}
		retryable := ticket.Status == model.TicketStatusFailed && execution.Status == "failed" && execution.InterruptionReason != nil &&
			*execution.InterruptionReason == model.TicketExecutionInterruptionLockWaitTimeout && execution.LockWaitRetryCount < lockWaitMaxRetries
		if retryable {
			view.actions = append(view.actions, notification.CardAction{Action: larkTicketActionStmtRetry, Type: "primary", Value: valueFor(execution, nil),
				Text: fmt.Sprintf("重試 #%d（%d/%d）", execution.Seq, execution.LockWaitRetryCount, lockWaitMaxRetries)})
		}
		// A failed dry-run sent nothing to the database: retrying runs the dry-run again (the cause may be
		// gone, e.g. the statement it depended on has run). Changing the mode is done on the platform.
		dryRunFailed := execution.Status == "failed" && execution.InterruptionReason != nil && *execution.InterruptionReason == model.TicketExecutionInterruptionDryRunFailed
		if dryRunFailed && (ticket.Status == model.TicketStatusFailed || ticket.Status == model.TicketStatusExecuting) {
			view.actions = append(view.actions, notification.CardAction{Action: larkTicketActionStmtRetryDryRun, Type: "primary", Value: valueFor(execution, nil),
				Text: fmt.Sprintf("重試 #%d", execution.Seq)})
		}
		if execution.Status == "completed" {
			view.completed++
		}
		if execution.Status == "completed" || execution.Status == "pending" {
			continue
		}
		if len(view.lines) >= larkPlanCardStatements {
			view.hidden++
			continue
		}
		sqlText := strings.Join(strings.Fields(execution.SQLStmt), " ")
		line := fmt.Sprintf("第 %d 句｜%s｜**%s**%s\n`%s`", execution.Seq, larkPlanModeLabel(mode), status, detail, larkCardCodeBlock(sqlText, 80))
		if execution.Status == "failed" || execution.Status == "stopped" {
			line = fmt.Sprintf("<font color='red'>**第 %d 句｜%s｜%s**</font>\n`%s`", execution.Seq, larkPlanModeLabel(mode), status, larkCardCodeBlock(sqlText, 80))
		}
		if execution.Status == "failed" && execution.ErrorMsg != nil && strings.TrimSpace(*execution.ErrorMsg) != "" {
			line += "\n錯誤：" + escapeLarkCardText(truncate(strings.TrimSpace(*execution.ErrorMsg), larkRunCardStatementErrorLen))
		}
		view.lines = append(view.lines, line)
	}
	if ticket.Status == model.TicketStatusExecuting {
		view.actions = append(view.actions, notification.CardAction{Action: larkTicketActionRefresh, Text: "重新整理", Type: "default", Value: cloneLarkCardActionValue(baseValue)})
	}
	sum := sha256.Sum256([]byte(signature.String()))
	view.signature = hex.EncodeToString(sum[:])[:8]
	return view
}

func (v larkRunCardView) markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "**執行進度**：已完成 %d／%d 句", v.completed, v.total)
	if len(v.lines) > 0 {
		b.WriteString("\n" + strings.Join(v.lines, "\n"))
	}
	if v.hidden > 0 {
		fmt.Fprintf(&b, "\n…另有 %d 句執行中或失敗，請到平台查看。", v.hidden)
	}
	return b.String()
}

// larkExecutionRunView loads the progress view of a DDL ticket that is running or has failed.
func (h *TicketHandler) larkExecutionRunView(ctx context.Context, ticket *model.Ticket, cardStage string) (larkRunCardView, bool) {
	if h == nil || h.tickets == nil || ticket == nil || ticket.TicketType != model.TicketTypeDDL ||
		(ticket.Status != model.TicketStatusExecuting && ticket.Status != model.TicketStatusFailed) {
		return larkRunCardView{}, false
	}
	executions, err := h.tickets.ListExecutions(ctx, ticket.ID)
	if err != nil || len(executions) == 0 {
		return larkRunCardView{}, false
	}
	var runs []model.OnlineDDLRun
	if lister, ok := h.onlineDDL.(ticketOnlineDDLRunLister); ok {
		runs, _ = lister.ListByTicket(ctx, ticket.ID)
	}
	plans, _ := h.tickets.ListExecutionPlans(ctx, ticket.ID)
	return buildLarkRunCardView(ticket, executions, runs, plans, h.ddlNativeLockWaitMaxRetries(ctx), larkTicketCardActionValue(ticket, cardStage, false)), true
}

// applyLarkExecutionRun adds the execution progress and its controls to an execution-stage card.
func (h *TicketHandler) applyLarkExecutionRun(ctx context.Context, ticket *model.Ticket, card *notification.Card, cardStage string) {
	if card == nil || normalizeLarkTicketCardStage(cardStage) != larkTicketCardStageExecution {
		return
	}
	view, ok := h.larkExecutionRunView(ctx, ticket, cardStage)
	if !ok {
		return
	}
	card.MarkdownBlocks = append(card.MarkdownBlocks, view.markdown())
	card.Actions = append(view.actions, card.Actions...)
}

// applyLarkExecutionState makes an execution-stage card reflect the ticket: the plan while it waits for
// execution, the progress once it runs. Every place that renders such a card goes through here.
// expanded is true for the "查看詳情" card, which has room for the statements that need attention.
func (h *TicketHandler) applyLarkExecutionState(ctx context.Context, ticket *model.Ticket, card *notification.Card, cardStage string, handled, expanded bool) {
	h.applyLarkExecutionPlan(ctx, ticket, card, cardStage, handled, expanded)
	h.applyLarkExecutionRun(ctx, ticket, card, cardStage)
}

// watchLarkTicketCardProgress keeps the cards of a ticket up to date while an external tool runs on one of
// its statements. Cards are only patched when what they show changes (state, phase, 5% progress steps).
func (h *TicketHandler) watchLarkTicketCardProgress(ticketID, executionID uint64) {
	if h == nil || h.notifRepo == nil || h.lark == nil || h.onlineDDL == nil {
		return
	}
	ticker := time.NewTicker(larkRunCardProgressInterval)
	defer ticker.Stop()
	deadline := time.Now().Add(larkRunCardProgressMaxWatch)
	for range ticker.C {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		run, err := h.onlineDDL.Get(ctx, ticketID, executionID)
		cancel()
		h.syncLarkTicketCardsByID(context.Background(), ticketID)
		active := err == nil && run != nil && (run.Status == onlineddl.StatusQueued || run.Status == onlineddl.StatusRunning ||
			run.Status == onlineddl.StatusPaused || run.Status == onlineddl.StatusCancelRequested)
		if !active || time.Now().After(deadline) {
			return
		}
	}
}
