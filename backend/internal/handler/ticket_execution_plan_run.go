package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/onlineddl"
	"github.com/dbre-maestro/maestro/internal/repository"
	"github.com/go-chi/chi/v5"
)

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
	if problem := executionPlanStartProblem(plans, executions); problem != nil {
		return nil, problem
	}
	return plans, nil
}

// executionPlanStartProblem checks that every statement has a confirmed plan item that still matches the
// approved SQL. External tools are dry-run later, when their statement's turn comes.
func executionPlanStartProblem(plans []model.TicketExecutionPlan, executions []model.TicketExecution) *executionPlanProblem {
	seqByExecution := map[uint64]int{}
	hashByExecution := map[uint64]string{}
	for _, execution := range executions {
		sum := sha256.Sum256([]byte(execution.SQLStmt))
		seqByExecution[execution.ID], hashByExecution[execution.ID] = execution.Seq, hex.EncodeToString(sum[:])
	}
	var needsManual, needsConfirm, confirming []string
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
	return executionPlanItemProblem(*plan, *execution, requestedMode)
}

// executionPlanItemProblem checks one statement against its plan item: the item must be confirmed (by the
// platform or by a person) and the statement must run in the mode the plan holds. An external tool is
// dry-run right before the statement runs.
func executionPlanItemProblem(plan model.TicketExecutionPlan, execution model.TicketExecution, requestedMode string) *executionPlanProblem {
	seq := fmt.Sprintf("#%d", execution.Seq)
	sum := sha256.Sum256([]byte(execution.SQLStmt))
	if hex.EncodeToString(sum[:]) != plan.SQLSHA256 {
		return &executionPlanProblem{http.StatusConflict, "plan_outdated", fmt.Sprintf("The plan of statement %s no longer matches the approved SQL. Reject this ticket and submit the SQL again to get a new plan.", seq)}
	}
	switch plan.Status {
	case onlineddl.PlanStatusNeedsManual:
		return &executionPlanProblem{http.StatusUnprocessableEntity, "plan_item_needs_decision", fmt.Sprintf("Statement %s cannot run yet: the platform could not choose a mode for it. Choose a mode on its row and save it, then execute.", seq)}
	case onlineddl.PlanStatusNeedsConfirm:
		return &executionPlanProblem{http.StatusUnprocessableEntity, "plan_item_not_confirmed", fmt.Sprintf("Statement %s cannot run yet: its plan waits for confirmation. Press \"Confirm plan\" first (an external tool is dry-run right before its statement runs), then execute.", seq)}
	case onlineddl.PlanStatusConfirming:
		return &executionPlanProblem{http.StatusConflict, "dry_run_in_progress", fmt.Sprintf("A dry-run is still running for statement %s. Wait for it to finish (up to 5 minutes per tool), reload, then execute.", seq)}
	}
	if strings.TrimSpace(requestedMode) == "" {
		requestedMode = onlineddl.ModeNative
	}
	if requestedMode != plan.Mode {
		return &executionPlanProblem{http.StatusConflict, "plan_mode_mismatch", fmt.Sprintf("Statement %s is planned to run with %s, not %s. To use another mode, choose it on the row and save it to the plan, then execute.", seq, plan.Mode, requestedMode)}
	}
	return nil
}

// statementHasExecutionPlan reports whether a statement is governed by the ticket's execution plan.
func (h *TicketHandler) statementHasExecutionPlan(ctx context.Context, ticket *model.Ticket, execution *model.TicketExecution) bool {
	plan, err := h.tickets.GetExecutionPlan(ctx, ticket.ID, execution.ID)
	return err == nil && plan != nil
}

// dryRunBeforeStatement runs the dry-run of a statement planned for gh-ost / pt-osc right before it runs,
// with the tool the plan holds; the tool is never swapped. On failure the statement is marked failed as not
// sent, with the tool output and the next step, and the plan item waits for a person (another mode, or a
// retry once the cause is fixed). Native statements pass without a dry-run.
func (h *TicketHandler) dryRunBeforeStatement(ctx context.Context, ticket *model.Ticket, execution model.TicketExecution, actor uint64) (bool, string) {
	plan, err := h.tickets.GetExecutionPlan(ctx, ticket.ID, execution.ID)
	if err != nil || plan == nil || (plan.Mode != onlineddl.ModeGhost && plan.Mode != onlineddl.ModePTOSC) {
		return true, ""
	}
	fail := func(message, output string, busy bool) (bool, string) {
		text := message
		if output != "" {
			text += "\n" + output
		}
		_ = h.tickets.MarkExecutionFailedWithOutcome(ctx, execution.ID, nil, text, model.TicketExecutionInterruptionDryRunFailed, ticketExecutionOutcomeNotSent)
		h.refreshTicketStatusFromExecutions(ctx, ticket.ID)
		h.publishTicketUpdateByID(ctx, ticket.ID, ticket, &actor)
		h.queueLarkTicketCardSync(ticket.ID)
		return false, text
	}
	started, err := h.tickets.StartExecutionPlanDryRun(ctx, plan.ID, plan.Version)
	if err != nil || !started {
		return fail(fmt.Sprintf("The %s dry-run of statement #%d could not start because its plan changed or another dry-run is running for it. The statement was not run. Reload the ticket and retry the statement.", plan.Mode, execution.Seq), "", false)
	}
	h.publishTicketUpdateByID(ctx, ticket.ID, ticket, &actor)
	h.queueLarkTicketCardSync(ticket.ID)

	parameters := onlineddl.DefaultParameters(plan.Mode)
	if len(plan.Parameters) > 0 {
		_ = json.Unmarshal(plan.Parameters, &parameters)
	}
	var result onlineDDLDryRunResult
	var runErr error
	if h.onlineDDL == nil {
		runErr = onlineddl.ErrToolUnavailable
	} else {
		var raw any
		raw, runErr = h.onlineDDL.DryRun(ctx, ticket, &execution, actor, plan.Mode, parameters)
		result, _ = raw.(onlineDDLDryRunResult)
	}
	busy := errors.Is(runErr, onlineddl.ErrConflict)
	passed := runErr == nil && result.Success
	attempt := executionPlanDryRunAttempt{Mode: plan.Mode, Success: passed, ErrorCode: result.ErrorCode}
	if runErr != nil {
		attempt.ErrorCode = runErr.Error()
	}
	attempt.Output = truncate(strings.TrimSpace(result.Stderr+"\n"+result.Stdout), 4000)
	message := executionPlanDryRunMessage(plan.Mode, passed, busy)
	if len(result.CleanedTables) > 0 {
		message += " The temporary tables this dry-run left behind were removed: " + strings.Join(result.CleanedTables, ", ") + "."
	}
	if len(result.BlockingTables) > 0 {
		message += " These tables existed before the dry-run and were left untouched (they may come from an earlier execution); a DBA should check and remove them: " + strings.Join(result.BlockingTables, ", ") + "."
	}
	stored, _ := json.Marshal(map[string]any{"attempts": []executionPlanDryRunAttempt{attempt}, "busy": busy, "message": message})
	status := onlineddl.PlanStatusConfirmed
	if !passed && !busy {
		status = onlineddl.PlanStatusNeedsManual
	}
	if err := h.tickets.FinishExecutionPlanDryRun(ctx, plan.ID, status, stored); err != nil {
		slog.Warn("store execution plan dry-run failed", "ticket_id", ticket.ID, "execution_id", execution.ID, "err", err)
	}
	if passed {
		h.publishTicketUpdateByID(ctx, ticket.ID, ticket, &actor)
		h.queueLarkTicketCardSync(ticket.ID)
		return true, ""
	}
	output := attempt.Output
	if runes := []rune(output); len(runes) > 1200 {
		output = "…" + string(runes[len(runes)-1200:])
	}
	return fail(fmt.Sprintf("Statement #%d was not run: %s", execution.Seq, message), output, busy)
}

// runPlannedToolStatementSafely runs one statement planned for gh-ost / pt-osc on its own: the dry-run, then
// the tool. Used when statements are run one by one and when a failed statement is retried.
func (h *TicketHandler) runPlannedToolStatementSafely(ticket *model.Ticket, execution model.TicketExecution, actor uint64, parameters onlineddl.Parameters) {
	defer h.recoverTicketExecutionPanic(ticket, actor, ticketExecutionRunOptions{}, &execution)
	ctx := context.Background()
	if passed, _ := h.dryRunBeforeStatement(ctx, ticket, execution, actor); !passed {
		return
	}
	if h.stoppedBeforeToolStart(ctx, ticket.ID, execution, actor) {
		return
	}
	plan, err := h.tickets.GetExecutionPlan(ctx, ticket.ID, execution.ID)
	if err != nil || plan == nil {
		return
	}
	if parameters.SchemaVersion == "" {
		parameters = onlineddl.DefaultParameters(plan.Mode)
		if len(plan.Parameters) > 0 {
			_ = json.Unmarshal(plan.Parameters, &parameters)
		}
	}
	queued, queueErr := h.queueOnlineDDL(ctx, ticket, &execution, actor, plan.Mode, parameters)
	if queueErr != nil || !queued {
		if queueErr == nil {
			queueErr = onlineddl.ErrToolUnavailable
		}
		code := onlineDDLQueueErrorCode(queueErr)
		_ = h.tickets.MarkExecutionFailedWithOutcome(ctx, execution.ID, nil, onlineDDLFailureMessage(plan.Mode, code, queueErr.Error()), code, ticketExecutionOutcomeNotSent)
		h.refreshTicketStatusFromExecutions(ctx, ticket.ID)
	}
	h.publishTicketUpdateByID(ctx, ticket.ID, ticket, &actor)
	h.queueLarkTicketCardSync(ticket.ID)
}

// RetryStatement retries a statement whose dry-run failed: it was never sent to the database, so trying again
// is safe once the cause is fixed (for example a statement it depended on has run) or another mode was chosen
// on the platform. The dry-run runs again first. A ticket run by plan then continues with the statements after
// it; a ticket run statement by statement runs only this one. Executors of the ticket and the DBA / admin
// groups may retry, so a ticket that ran without executors can be taken over.
func (h *TicketHandler) RetryStatement(w http.ResponseWriter, r *http.Request) {
	executionID, err := strconv.ParseUint(chi.URLParam(r, "executionID"), 10, 64)
	if err != nil || executionID == 0 {
		planError(w, http.StatusBadRequest, "invalid_execution_id", "The statement id in the URL is not a valid number. Reload the ticket and pick the statement again.")
		return
	}
	ticket, actor, ok := h.executionPlanAccess(w, r, "retry_statement")
	if !ok {
		return
	}
	execution, err := h.tickets.GetExecution(r.Context(), ticket.ID, executionID)
	if err != nil {
		planError(w, http.StatusInternalServerError, "statement_load_failed", "Could not load the statement because of a server error."+planRetryHint)
		return
	}
	if execution == nil {
		planError(w, http.StatusNotFound, "statement_not_found", "This statement does not belong to the ticket. Reload the ticket and pick the statement again.")
		return
	}
	if execution.Status != "failed" || execution.InterruptionReason == nil || *execution.InterruptionReason != model.TicketExecutionInterruptionDryRunFailed {
		planError(w, http.StatusConflict, "statement_not_retryable", fmt.Sprintf("Statement #%d did not stop on a failed dry-run, so it cannot be retried this way. Only a statement that was never sent to the database can be retried here; for a lock wait timeout use its own retry.", execution.Seq))
		return
	}
	plan, err := h.tickets.GetExecutionPlan(r.Context(), ticket.ID, executionID)
	if err != nil || plan == nil {
		planError(w, http.StatusInternalServerError, "plan_load_failed", "Could not load the execution plan because of a server error."+planRetryHint)
		return
	}
	switch plan.Status {
	case onlineddl.PlanStatusConfirming:
		planError(w, http.StatusConflict, "dry_run_in_progress", "A dry-run is already running for this statement. Wait for it to finish, then reload the ticket.")
		return
	case onlineddl.PlanStatusNeedsManual:
		if plan.Mode == "" {
			planError(w, http.StatusUnprocessableEntity, "plan_item_needs_decision", fmt.Sprintf("Statement #%d has no execution mode. Choose one on the platform and save it, then retry.", execution.Seq))
			return
		}
		// Retrying keeps the current choice: confirm it again so the dry-run runs once more.
		if err := h.tickets.ReconfirmExecutionPlanItem(r.Context(), ticket.ID, executionID, actor); err != nil {
			planError(w, http.StatusInternalServerError, "plan_confirm_failed", "Could not confirm the plan of this statement because of a server error."+planRetryHint)
			return
		}
	case onlineddl.PlanStatusNeedsConfirm:
		if _, err := h.tickets.ConfirmExecutionPlanItem(r.Context(), plan.ID, plan.Version, &actor); err != nil {
			planError(w, http.StatusInternalServerError, "plan_confirm_failed", "Could not confirm the plan of this statement because of a server error."+planRetryHint)
			return
		}
	}
	reopened, err := h.tickets.ReopenDryRunFailedExecution(r.Context(), ticket.ID, executionID)
	if err != nil {
		planError(w, http.StatusInternalServerError, "retry_failed", "Could not retry the statement because of a server error."+planRetryHint)
		return
	}
	if !reopened {
		planError(w, http.StatusConflict, "statement_not_retryable", "The ticket or the statement changed in the meantime (another statement may be running). Reload the ticket and try again.")
		return
	}
	if h.audit != nil {
		_ = h.audit.Log(r.Context(), repository.AuditEntry{
			ActorID: &actor, ActorName: h.auditActorName(r.Context(), &actor, ""), ActionType: "ticket_statement_retry",
			ResourceType: "ticket", ResourceID: &ticket.ID,
			Details: h.ticketAuditDetails(r.Context(), ticket, map[string]any{"execution_id": executionID, "seq": execution.Seq, "mode": plan.Mode, "reason": model.TicketExecutionInterruptionDryRunFailed}),
		})
	}
	h.queueLarkTicketCardSync(ticket.ID)
	ticket.Status = model.TicketStatusExecuting
	execution.Status = "pending"
	if ticket.ExecutionRunMode != nil && *ticket.ExecutionRunMode == model.TicketExecutionRunModePlanBatch {
		go h.runTicketExecutionSafely(ticket, actor, ticketExecutionRunOptions{})
	} else if plan.Mode == onlineddl.ModeGhost || plan.Mode == onlineddl.ModePTOSC {
		go h.runPlannedToolStatementSafely(ticket, *execution, actor, onlineddl.Parameters{})
	} else {
		go h.runTicketStatementExecutionSafely(ticket, *execution, actor, true)
	}
	h.publishTicketUpdateByID(r.Context(), ticket.ID, ticket, &actor)
	updated, _ := h.tickets.GetByID(r.Context(), ticket.ID)
	jsonOK(w, updated)
}

// stoppedBeforeToolStart is checked after a dry-run passes and right before the statement is handed to
// gh-ost / pt-osc. A dry-run takes up to 5 minutes, and Stop during it finds no running statement: it only
// changes the ticket status. Without this check the tool started on the real table anyway once the dry-run
// passed. When the ticket is no longer executing, the statement is marked stopped (never sent to the
// database) and true is returned; the caller must not start the tool.
func (h *TicketHandler) stoppedBeforeToolStart(ctx context.Context, ticketID uint64, execution model.TicketExecution, actor uint64) bool {
	current, err := h.tickets.GetByID(ctx, ticketID)
	if err != nil || current == nil {
		// Without the current state the safe choice is not to start a tool that rewrites a table.
		_ = h.tickets.MarkExecutionStopped(ctx, execution.ID, fmt.Sprintf("Statement #%d was not run: the ticket state could not be read after its dry-run, so the tool was not started. Nothing was sent to the database; reload the ticket and retry.", execution.Seq))
		return true
	}
	if current.Status == model.TicketStatusExecuting {
		return false
	}
	_ = h.tickets.MarkExecutionStopped(ctx, execution.ID, fmt.Sprintf("Statement #%d was not run: the ticket was stopped while its dry-run ran, so the tool was not started. Nothing was sent to the database.", execution.Seq))
	h.publishTicketUpdateByID(ctx, ticketID, current, &actor)
	h.queueLarkTicketCardSync(ticketID)
	return true
}
