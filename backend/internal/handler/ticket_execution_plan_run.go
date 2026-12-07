package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/onlineddl"
	"github.com/dbre-maestro/maestro/internal/repository"
)

// executionPlanDryRunValidity is how long a dry-run backs an external tool choice. It is checked only when
// execution starts; a run that already started is never interrupted because time passed.
const executionPlanDryRunValidity = 24 * time.Hour

type executionPlanProblem struct {
	status  int
	code    string
	message string
}

// executionPlanForRun returns the plan a whole-ticket run must follow, or why the run cannot start yet.
// Tickets without a plan (DML, Redis, other databases) return no items and run as before.
func (h *TicketHandler) executionPlanForRun(ctx context.Context, ticket *model.Ticket) ([]model.TicketExecutionPlan, *executionPlanProblem) {
	if ticket == nil || ticket.TicketType != model.TicketTypeDDL {
		return nil, nil
	}
	h.ensureTicketExecutionPlanBestEffort(ctx, ticket)
	if err := h.tickets.ResetStaleExecutionPlanDryRuns(ctx, ticket.ID, executionPlanStaleDryRunSeconds); err != nil {
		return nil, &executionPlanProblem{http.StatusInternalServerError, "plan_load_failed", "Could not load the execution plan because of a server error." + planRetryHint}
	}
	plans, err := h.tickets.ListExecutionPlans(ctx, ticket.ID)
	if err != nil {
		return nil, &executionPlanProblem{http.StatusInternalServerError, "plan_load_failed", "Could not load the execution plan because of a server error." + planRetryHint}
	}
	if len(plans) == 0 {
		return nil, nil
	}
	executions, err := h.tickets.ListExecutions(ctx, ticket.ID)
	if err != nil {
		return nil, &executionPlanProblem{http.StatusInternalServerError, "statement_load_failed", "Could not load the statements because of a server error." + planRetryHint}
	}
	if problem := executionPlanStartProblem(plans, executions, time.Now()); problem != nil {
		if problem.code == "dry_run_expired" {
			if err := h.tickets.ExpireExecutionPlanDryRuns(ctx, ticket.ID, int(executionPlanDryRunValidity.Seconds())); err != nil {
				return nil, &executionPlanProblem{http.StatusInternalServerError, "plan_load_failed", "Could not update the execution plan because of a server error." + planRetryHint}
			}
		}
		return nil, problem
	}
	return plans, nil
}

// executionPlanStartProblem checks that every statement has a confirmed plan item that still matches the
// approved SQL and, for external tools, a dry-run that is recent enough.
func executionPlanStartProblem(plans []model.TicketExecutionPlan, executions []model.TicketExecution, now time.Time) *executionPlanProblem {
	seqByExecution := map[uint64]int{}
	hashByExecution := map[uint64]string{}
	for _, execution := range executions {
		sum := sha256.Sum256([]byte(execution.SQLStmt))
		seqByExecution[execution.ID], hashByExecution[execution.ID] = execution.Seq, hex.EncodeToString(sum[:])
	}
	var needsManual, needsConfirm, confirming, expired []string
	for _, plan := range plans {
		seq := fmt.Sprintf("#%d", seqByExecution[plan.ExecutionID])
		if hash, ok := hashByExecution[plan.ExecutionID]; !ok || hash != plan.SQLSHA256 {
			return &executionPlanProblem{http.StatusConflict, "plan_outdated", fmt.Sprintf("The plan of statement %s no longer matches the approved SQL, so the ticket cannot run by its plan. Reject this ticket and submit the SQL again to get a new plan.", seq)}
		}
		switch plan.Status {
		case onlineddl.PlanStatusNeedsManual:
			needsManual = append(needsManual, seq)
		case onlineddl.PlanStatusNeedsConfirm:
			needsConfirm = append(needsConfirm, seq)
		case onlineddl.PlanStatusConfirming:
			confirming = append(confirming, seq)
		case onlineddl.PlanStatusConfirmed:
			if (plan.Mode == onlineddl.ModeGhost || plan.Mode == onlineddl.ModePTOSC) && (plan.DryRunAt == nil || now.Sub(*plan.DryRunAt) > executionPlanDryRunValidity) {
				expired = append(expired, seq)
			}
		}
	}
	switch {
	case len(confirming) > 0:
		return &executionPlanProblem{http.StatusConflict, "dry_run_in_progress", fmt.Sprintf("A dry-run is still running for statement %s. Wait for it to finish (up to 5 minutes per tool), reload the plan, then execute.", strings.Join(confirming, ", "))}
	case len(needsManual) > 0 || len(needsConfirm) > 0:
		var parts []string
		if len(needsManual) > 0 {
			parts = append(parts, fmt.Sprintf("statement %s needs a mode chosen and saved by you (the platform could not choose one)", strings.Join(needsManual, ", ")))
		}
		if len(needsConfirm) > 0 {
			parts = append(parts, fmt.Sprintf("statement %s waits for confirmation", strings.Join(needsConfirm, ", ")))
		}
		return &executionPlanProblem{http.StatusUnprocessableEntity, "plan_not_confirmed", "The ticket cannot run yet: " + strings.Join(parts, "; ") + ". Choose and save a mode where needed, press \"Confirm plan\" for the statements that wait for confirmation, then execute."}
	case len(expired) > 0:
		return &executionPlanProblem{http.StatusUnprocessableEntity, "dry_run_expired", fmt.Sprintf("The dry-run of statement %s is older than 24 hours, so it no longer backs the plan. These statements were moved back to waiting for confirmation; confirm the plan again (this re-runs the dry-run), then execute.", strings.Join(expired, ", "))}
	}
	return nil
}

// executionPlanScheduleProblem keeps statements that need an external tool out of scheduled runs: nobody
// is watching at the scheduled time, so only fully confirmed native plans may be scheduled.
func executionPlanScheduleProblem(plans []model.TicketExecutionPlan) *executionPlanProblem {
	for _, plan := range plans {
		if plan.Mode != onlineddl.ModeNative {
			return &executionPlanProblem{http.StatusUnprocessableEntity, "schedule_requires_native_plan", "This ticket cannot be scheduled because its plan uses gh-ost / pt-osc for at least one statement, and scheduled runs only execute native statements. Execute it now and watch the tool, or change those statements to native first."}
		}
	}
	return nil
}

func executionPlanAuditSnapshot(plans []model.TicketExecutionPlan) map[string]any {
	if len(plans) == 0 {
		return nil
	}
	items := make([]map[string]any, 0, len(plans))
	for _, plan := range plans {
		items = append(items, map[string]any{"execution_id": plan.ExecutionID, "mode": plan.Mode, "preset": plan.Preset, "source": plan.Source, "category": plan.Category, "confirmed_by": plan.ConfirmedBy})
	}
	return map[string]any{"execution_plan": items}
}

// queuePlannedOnlineDDL hands one statement to the external tool its plan item names. On failure the
// statement is marked failed with the reason, which stops the whole run.
func (h *TicketHandler) queuePlannedOnlineDDL(ctx context.Context, ticket *model.Ticket, execution *model.TicketExecution, executorID uint64, plan model.TicketExecutionPlan) error {
	parameters := onlineddl.DefaultParameters(plan.Mode)
	var err error
	if len(plan.Parameters) > 0 {
		err = json.Unmarshal(plan.Parameters, &parameters)
	}
	queued := false
	if err == nil {
		queued, err = h.queueOnlineDDL(ctx, ticket, execution, executorID, plan.Mode, parameters)
	}
	if err == nil && !queued {
		err = onlineddl.ErrToolUnavailable
	}
	if err != nil {
		code := onlineDDLQueueErrorCode(err)
		_ = h.tickets.MarkExecutionFailedWithOutcome(ctx, execution.ID, nil, code, code, ticketExecutionOutcomeNotSent)
	}
	return err
}

// cancelPlanBatchRunningTool turns "stop the ticket" into a cancel of the external tool that is running
// for a plan-driven ticket. It reports false when no tool is running, so the caller stops the ticket itself.
func (h *TicketHandler) cancelPlanBatchRunningTool(ctx context.Context, ticket *model.Ticket, actor uint64) (bool, error) {
	if ticket == nil || h.onlineDDL == nil || ticket.ExecutionRunMode == nil || *ticket.ExecutionRunMode != model.TicketExecutionRunModePlanBatch {
		return false, nil
	}
	executions, err := h.tickets.ListExecutions(ctx, ticket.ID)
	if err != nil {
		return false, err
	}
	for i := range executions {
		if executions[i].Status != "running" {
			continue
		}
		run, err := h.onlineDDL.Get(ctx, ticket.ID, executions[i].ID)
		if err != nil {
			return false, err
		}
		if run == nil {
			return false, nil // a native statement is running
		}
		if run.Status == onlineddl.StatusCancelRequested {
			return true, nil
		}
		_, err = h.onlineDDL.Cancel(ctx, run, actor, run.Version)
		return err == nil, err
	}
	return false, nil
}

// stopPlanBatchAfterCancelledToolCompleted ends a plan-driven run whose cancelled tool had already applied
// its statement. The remaining statements stay unexecuted.
func (h *TicketHandler) stopPlanBatchAfterCancelledToolCompleted(ctx context.Context, ticket *model.Ticket, run *model.OnlineDDLRun) {
	h.finishTicket(ctx, ticket.ID, model.TicketStatusStopped, "")
	if h.audit != nil {
		actor := run.ExecutorID
		_ = h.audit.Log(ctx, repository.AuditEntry{
			ActorID: &actor, ActorName: h.auditActorName(ctx, &actor, ""), ActionType: "ticket_execute_stopped_after_cancel",
			ResourceType: "ticket", ResourceID: &ticket.ID,
			Details: map[string]any{"execution_id": run.ExecutionID, "run_id": run.ID, "mode": run.Mode},
		})
	}
	h.dispatchTicketNotification(ctx, ticket, ticketEventExecutionFailed, &run.ExecutorID,
		"已要求取消，但該句在取消前已由 "+run.Mode+" 完成並生效。工單已停止，剩餘語句不會執行；如仍需執行，請重新提交工單。")
	h.publishTicketUpdateByID(ctx, ticket.ID, ticket, &run.ExecutorID)
}

func (h *TicketHandler) runPlanBatchLockWaitRetrySafely(ticket *model.Ticket, execRow model.TicketExecution, executorID uint64) {
	defer h.recoverTicketExecutionPanic(ticket, executorID, ticketExecutionRunOptions{}, &execRow)
	result := h.runTicketStatementExecution(ticket, execRow, executorID, true)
	if result.errMsg != nil {
		return
	}
	// The retried statement succeeded: continue with the remaining statements of the plan.
	h.runTicketExecutionWithOptions(ticket, executorID, ticketExecutionRunOptions{})
}

// nativeAlterStrictModeSQL adds STRICT_ALL_TABLES to whatever sql_mode the session already has.
const nativeAlterStrictModeSQL = "SET SESSION sql_mode = CONCAT_WS(',', NULLIF(@@SESSION.sql_mode, ''), 'STRICT_ALL_TABLES')"

// isAlterTableStatement reports whether a statement is an ALTER TABLE, skipping leading comments.
func isAlterTableStatement(sqlText string) bool {
	fields := strings.Fields(strings.ToUpper(stripLeadingSQLComments(sqlText)))
	return len(fields) >= 2 && fields[0] == "ALTER" && fields[1] == "TABLE"
}

func stripLeadingSQLComments(sqlText string) string {
	text := strings.TrimSpace(sqlText)
	for {
		switch {
		case strings.HasPrefix(text, "/*"):
			end := strings.Index(text, "*/")
			if end < 0 {
				return ""
			}
			text = strings.TrimSpace(text[end+2:])
		case strings.HasPrefix(text, "--"), strings.HasPrefix(text, "#"):
			end := strings.IndexByte(text, '\n')
			if end < 0 {
				return ""
			}
			text = strings.TrimSpace(text[end+1:])
		default:
			return text
		}
	}
}

// scheduledRunPlan returns the plan a scheduled run follows, or why the run must not start: the plan is
// not fully confirmed any more, it now needs an external tool, or the pre-flight check found a lock holder
// or long transaction on the target tables. An unavailable pre-flight check does not block the run; the
// native lock_wait_timeout still protects the table.
func (h *TicketHandler) scheduledRunPlan(ctx context.Context, ticket *model.Ticket) ([]model.TicketExecutionPlan, *executionPlanProblem) {
	plans, problem := h.executionPlanForRun(ctx, ticket)
	if problem == nil {
		problem = executionPlanScheduleProblem(plans)
	}
	if problem != nil || len(plans) == 0 {
		return nil, problem
	}
	result, _, err := h.computeDDLPrecheck(ctx, ticket, 0, ddlPrecheckTimeout)
	if err == nil && result.Status == ddlPrecheckStatusWarning {
		return nil, &executionPlanProblem{http.StatusConflict, "precheck_warning", "The pre-flight check found a metadata lock holder or a long transaction on the target tables."}
	}
	return plans, nil
}

// scheduledSkipReasons explains, in the language of the notifications, why a scheduled run did not start.
var scheduledSkipReasons = map[string]string{
	"plan_not_confirmed":            "執行計畫尚未全部確認（有語句需要選擇方式或等待確認）",
	"dry_run_in_progress":           "執行計畫的 Dry-run 仍在進行中",
	"dry_run_expired":               "外部工具的 Dry-run 已超過 24 小時，需要重新確認計畫",
	"plan_outdated":                 "執行計畫與已審批的 SQL 不符，需要重新提交工單",
	"schedule_requires_native_plan": "執行計畫含 gh-ost／pt-osc 語句，定時執行只會執行 Native 語句",
	"precheck_warning":              "執行前檢查發現目標表有 MDL 持有者或長交易",
}

func scheduledSkipReason(code string) string {
	if reason, ok := scheduledSkipReasons[code]; ok {
		return reason
	}
	return "無法載入執行計畫"
}

// skipScheduledRun cancels the schedule of a ticket that may not run unattended and tells the executors
// why and what to do. Without clearing the schedule the scheduler would retry every 30 seconds.
func (h *TicketHandler) skipScheduledRun(ctx context.Context, ticket *model.Ticket, executorID uint64, problem *executionPlanProblem) {
	if err := h.tickets.ClearScheduled(ctx, ticket.ID); err != nil {
		slog.Warn("clear ticket schedule failed", "ticket_id", ticket.ID, "err", err)
		return
	}
	reason := scheduledSkipReason(problem.code)
	if h.audit != nil {
		_ = h.audit.Log(ctx, repository.AuditEntry{
			ActorID: &executorID, ActorName: "scheduler", ActionType: "ticket_schedule_skipped",
			ResourceType: "ticket", ResourceID: &ticket.ID,
			Details: h.ticketAuditDetails(ctx, ticket, map[string]any{"code": problem.code, "reason": reason, "scheduled_at": ticket.ScheduledAt}),
		})
	}
	h.dispatchTicketNotification(ctx, ticket, ticketEventPendingExecution, &executorID,
		"定時執行未開始："+reason+"。工單仍在待執行，定時已取消；請到工單處理後手動執行，或重新設定定時。")
	h.publishTicketUpdateByID(ctx, ticket.ID, ticket, &executorID)
}

// executionPlanStatementProblem says why one statement cannot be run on its own yet. Statements without a
// plan item (other ticket types, Change Plan tickets) are not restricted.
func (h *TicketHandler) executionPlanStatementProblem(ctx context.Context, ticket *model.Ticket, execution *model.TicketExecution, requestedMode string) *executionPlanProblem {
	if ticket == nil || execution == nil || ticket.TicketType != model.TicketTypeDDL {
		return nil
	}
	h.ensureTicketExecutionPlanBestEffort(ctx, ticket)
	plan, err := h.tickets.GetExecutionPlan(ctx, ticket.ID, execution.ID)
	if err != nil {
		return &executionPlanProblem{http.StatusInternalServerError, "plan_load_failed", "Could not load the execution plan because of a server error." + planRetryHint}
	}
	if plan == nil {
		return nil
	}
	problem := executionPlanItemProblem(*plan, *execution, requestedMode, time.Now())
	if problem != nil && problem.code == "dry_run_expired" {
		if err := h.tickets.ExpireExecutionPlanDryRuns(ctx, ticket.ID, int(executionPlanDryRunValidity.Seconds())); err != nil {
			return &executionPlanProblem{http.StatusInternalServerError, "plan_load_failed", "Could not update the execution plan because of a server error." + planRetryHint}
		}
	}
	return problem
}

// executionPlanItemProblem checks one statement against its plan item: the item must be confirmed (by the
// platform or by a person), the statement must run in the mode the plan holds, and an external tool needs
// a recent dry-run.
func executionPlanItemProblem(plan model.TicketExecutionPlan, execution model.TicketExecution, requestedMode string, now time.Time) *executionPlanProblem {
	seq := fmt.Sprintf("#%d", execution.Seq)
	sum := sha256.Sum256([]byte(execution.SQLStmt))
	if hex.EncodeToString(sum[:]) != plan.SQLSHA256 {
		return &executionPlanProblem{http.StatusConflict, "plan_outdated", fmt.Sprintf("The plan of statement %s no longer matches the approved SQL. Reject this ticket and submit the SQL again to get a new plan.", seq)}
	}
	switch plan.Status {
	case onlineddl.PlanStatusNeedsManual:
		return &executionPlanProblem{http.StatusUnprocessableEntity, "plan_item_needs_decision", fmt.Sprintf("Statement %s cannot run yet: the platform could not choose a mode for it. Choose a mode on its row and save it; a native choice can then be executed at once, an external tool after its dry-run passes.", seq)}
	case onlineddl.PlanStatusNeedsConfirm:
		return &executionPlanProblem{http.StatusUnprocessableEntity, "plan_item_not_confirmed", fmt.Sprintf("Statement %s cannot run yet: its plan waits for confirmation. Press \"Confirm plan\" first (an external tool is dry-run at that point), then execute.", seq)}
	case onlineddl.PlanStatusConfirming:
		return &executionPlanProblem{http.StatusConflict, "dry_run_in_progress", fmt.Sprintf("A dry-run is still running for statement %s. Wait for it to finish (up to 5 minutes per tool), reload, then execute.", seq)}
	}
	if strings.TrimSpace(requestedMode) == "" {
		requestedMode = onlineddl.ModeNative
	}
	if requestedMode != plan.Mode {
		return &executionPlanProblem{http.StatusConflict, "plan_mode_mismatch", fmt.Sprintf("Statement %s is planned to run with %s, not %s. To use another mode, choose it on the row and save it to the plan (an external tool is dry-run at that point), then execute.", seq, plan.Mode, requestedMode)}
	}
	if (plan.Mode == onlineddl.ModeGhost || plan.Mode == onlineddl.ModePTOSC) && (plan.DryRunAt == nil || now.Sub(*plan.DryRunAt) > executionPlanDryRunValidity) {
		return &executionPlanProblem{http.StatusUnprocessableEntity, "dry_run_expired", fmt.Sprintf("The dry-run of statement %s is older than 24 hours, so it no longer backs the plan. The statement was moved back to waiting for confirmation; confirm the plan again (this re-runs the dry-run), then execute.", seq)}
	}
	return nil
}
