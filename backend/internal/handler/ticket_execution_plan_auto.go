package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/onlineddl"
	"github.com/dbre-maestro/maestro/internal/repository"
)

// Automatic execution has nobody watching, so the platform waits and retries on its own a few times
// before giving up. Variables so tests can shorten the wait.
var (
	workflowAutoRetryInterval   = time.Minute
	workflowAutoPrecheckRetries = 3
)

// workflowAutoBlock is why an approved ticket was not run automatically.
type workflowAutoBlock struct {
	// executionID is the statement the reason is recorded on when the ticket has to fail.
	executionID uint64
	code        string
	// message is stored as the statement error (same language as other execution errors).
	message string
	// notice is the sentence used in notifications.
	notice string
}

// ticketHasExecutionPlan reports whether whole-ticket execution of this ticket follows a plan.
func (h *TicketHandler) ticketHasExecutionPlan(ctx context.Context, ticket *model.Ticket) bool {
	if ticket == nil || ticket.TicketType != model.TicketTypeDDL {
		return false
	}
	h.ensureTicketExecutionPlanBestEffort(ctx, ticket)
	plans, err := h.tickets.ListExecutionPlans(ctx, ticket.ID)
	return err == nil && len(plans) > 0
}

func (h *TicketHandler) runWorkflowAutoExecutionByPlanSafely(ticket *model.Ticket, actorID *uint64, resolution *model.WorkflowResolution, notification string) {
	opts := ticketExecutionRunOptions{Automated: true, ReviewerID: optionalUint64Value(actorID), WorkflowRuleID: resolution.RuleID, WorkflowRuleName: resolution.RuleName}
	defer h.recoverTicketExecutionPanic(ticket, 0, opts, nil)
	h.runWorkflowAutoExecutionByPlan(context.Background(), ticket, actorID, resolution, notification, opts)
}

// runWorkflowAutoExecutionByPlan runs an approved DDL ticket by its plan without a person: it confirms the
// plan itself (external tools are dry-run first, gh-ost then pt-osc), waits a little for a locked table,
// then executes. It stops before running anything when a statement needs a person or the table stays locked.
func (h *TicketHandler) runWorkflowAutoExecutionByPlan(ctx context.Context, ticket *model.Ticket, actorID *uint64, resolution *model.WorkflowResolution, notification string, opts ticketExecutionRunOptions) {
	block, err := h.confirmPlanForAutoExecution(ctx, ticket)
	precheck := ""
	if err == nil && block == nil {
		block, precheck = h.waitForClearAutoPrecheck(ctx, ticket)
	}
	if err != nil {
		slog.Warn("workflow auto execution could not prepare the plan", "ticket_id", ticket.ID, "err", err)
		block = &workflowAutoBlock{code: "plan_prepare_failed",
			message: "Automatic execution did not start and no statement was run: the execution plan could not be prepared because of a server error. Execute the ticket manually, or submit it again.",
			notice:  "平台準備執行計畫時發生錯誤"}
	}
	if block != nil {
		h.stopWorkflowAutoExecution(ctx, ticket, actorID, resolution, block)
		return
	}
	if err := h.beginWorkflowAutoRun(ctx, ticket, actorID, resolution, notification, model.TicketExecutionRunModePlanBatch, map[string]any{"precheck": precheck}); err != nil {
		slog.Warn("workflow auto execution start failed", "ticket_id", ticket.ID, "err", err)
	}
}

// confirmPlanForAutoExecution confirms every item the platform can confirm on its own and returns a block
// when one still needs a person. All dry-runs finish here, before the first statement runs, so a ticket
// never stops half-way because a later statement turned out to be impossible.
func (h *TicketHandler) confirmPlanForAutoExecution(ctx context.Context, ticket *model.Ticket) (*workflowAutoBlock, error) {
	if err := h.tickets.ResetStaleExecutionPlanDryRuns(ctx, ticket.ID, executionPlanStaleDryRunSeconds); err != nil {
		return nil, err
	}
	plans, err := h.tickets.ListExecutionPlans(ctx, ticket.ID)
	if err != nil {
		return nil, err
	}
	var dryRuns []model.TicketExecutionPlan
	for _, plan := range plans {
		if plan.Status != onlineddl.PlanStatusNeedsConfirm {
			continue
		}
		if plan.Mode == onlineddl.ModeNative {
			if _, err := h.tickets.ConfirmExecutionPlanNative(ctx, plan.ID, plan.Version, nil); err != nil {
				return nil, err
			}
			continue
		}
		started, err := h.tickets.StartExecutionPlanDryRun(ctx, plan.ID, plan.Version)
		if err != nil {
			return nil, err
		}
		if started {
			dryRuns = append(dryRuns, plan)
		}
	}
	if len(dryRuns) > 0 {
		// Actor 0: nobody started these dry-runs, the platform did.
		h.runExecutionPlanConfirmations(ctx, ticket, dryRuns, nil, 0)
	}

	plans, err = h.tickets.ListExecutionPlans(ctx, ticket.ID)
	if err != nil {
		return nil, err
	}
	executions, err := h.tickets.ListExecutions(ctx, ticket.ID)
	if err != nil {
		return nil, err
	}
	seqByExecution := map[uint64]int{}
	for _, execution := range executions {
		seqByExecution[execution.ID] = execution.Seq
	}
	return workflowAutoPlanBlock(plans, seqByExecution), nil
}

// workflowAutoPlanBlock names the statements that keep a plan from running unattended.
func workflowAutoPlanBlock(plans []model.TicketExecutionPlan, seqByExecution map[uint64]int) *workflowAutoBlock {
	var block *workflowAutoBlock
	var parts, notices []string
	for _, plan := range plans {
		if plan.Status == onlineddl.PlanStatusConfirmed {
			continue
		}
		if block == nil {
			block = &workflowAutoBlock{executionID: plan.ExecutionID, code: "plan_needs_person"}
		}
		seq := seqByExecution[plan.ExecutionID]
		why, whyNotice := workflowAutoItemReason(plan)
		parts = append(parts, fmt.Sprintf("statement #%d %s", seq, why))
		notices = append(notices, fmt.Sprintf("語句 #%d %s", seq, whyNotice))
	}
	if block == nil {
		return nil
	}
	block.message = "Automatic execution did not start and no statement was run: " + strings.Join(parts, "; ") + "."
	block.notice = strings.Join(notices, "；")
	return block
}

func workflowAutoItemReason(plan model.TicketExecutionPlan) (string, string) {
	var reasons model.TicketExecutionPlanReasons
	_ = json.Unmarshal(plan.Reasons, &reasons)
	var dryRun struct {
		Attempts []executionPlanDryRunAttempt `json:"attempts"`
		Busy     bool                         `json:"busy"`
	}
	_ = json.Unmarshal(plan.DryRunResult, &dryRun)
	switch {
	case dryRun.Busy:
		return "could not be dry-run because another gh-ost / pt-osc run is using the database instance", "無法跑 Dry-run（同一個資料庫實例正有其他 gh-ost／pt-osc 在執行）"
	case len(dryRun.Attempts) > 0:
		tools := make([]string, 0, len(dryRun.Attempts))
		for _, attempt := range dryRun.Attempts {
			tools = append(tools, attempt.Mode)
		}
		return "failed the dry-run of " + strings.Join(tools, " and "), "的 " + strings.Join(tools, "、") + " Dry-run 失敗"
	}
	detail := reasons.Reason
	if reasons.Detail != "" {
		detail += ": " + reasons.Detail
	}
	return "needs a mode chosen by a person (" + detail + ")", "需要人工選擇執行方式（" + detail + "）"
}

// waitForClearAutoPrecheck re-checks a locked table once a minute, a few times. A check that cannot run
// (no performance_schema, connection problem) does not block: lock_wait_timeout still protects the table.
// The second value records what the check found, for the audit log.
func (h *TicketHandler) waitForClearAutoPrecheck(ctx context.Context, ticket *model.Ticket) (*workflowAutoBlock, string) {
	for attempt := 0; ; attempt++ {
		result, _, err := h.computeDDLPrecheck(ctx, ticket, 0, ddlPrecheckTimeout)
		if err != nil {
			return nil, "not_checked"
		}
		if result.Status != ddlPrecheckStatusWarning {
			if result.Status == ddlPrecheckStatusClear {
				return nil, "clear"
			}
			return nil, "not_checked"
		}
		if attempt >= workflowAutoPrecheckRetries {
			return &workflowAutoBlock{code: "precheck_warning",
				message: fmt.Sprintf("Automatic execution did not start and no statement was run: the target tables still had a metadata lock holder or a long transaction after %d re-checks, one per minute.", workflowAutoPrecheckRetries),
				notice:  fmt.Sprintf("目標表有 MDL 持有者或長交易，每分鐘重新檢查 %d 次後仍未解除", workflowAutoPrecheckRetries)}, "warning"
		}
		time.Sleep(workflowAutoRetryInterval)
	}
}

// stopWorkflowAutoExecution ends an automatic execution that must not run. With executors on the workflow
// rule the ticket stays pending for them. Without any, nobody could ever execute it, so it fails with the
// reason on the statement and the submitter and administrators are told what to do.
func (h *TicketHandler) stopWorkflowAutoExecution(ctx context.Context, ticket *model.Ticket, actorID *uint64, resolution *model.WorkflowResolution, block *workflowAutoBlock) {
	hasExecutors := resolution != nil && len(resolution.ExecutorUserIDs) > 0
	details := map[string]any{"automated": true, "code": block.code, "reason": block.message, "has_executors": hasExecutors}
	if resolution != nil {
		details["workflow_rule_name"] = resolution.RuleName
	}
	if hasExecutors {
		h.audit.Log(ctx, repository.AuditEntry{ActorID: actorID, ActorName: "workflow automation", ActionType: "workflow_auto_execute_skipped", ResourceType: "ticket", ResourceID: &ticket.ID, Details: h.ticketAuditDetails(ctx, ticket, details)})
		h.dispatchTicketNotification(ctx, ticket, ticketEventPendingExecution, actorID,
			"審批後自動執行未開始，沒有任何語句被執行："+block.notice+"。工單仍在待執行，請執行人到工單處理後手動執行。")
		h.publishTicketUpdateByID(ctx, ticket.ID, ticket, actorID)
		return
	}

	if latest, err := h.tickets.GetByID(ctx, ticket.ID); err != nil || latest == nil || latest.Status != model.TicketStatusPendingExecution {
		return // someone acted on the ticket in the meantime
	}
	message := block.message + " This workflow rule has no executors, so nobody can run the ticket by hand: adjust the SQL (for example split or rewrite the statement) and submit a new ticket, or ask an administrator to add an executor group to the workflow rule."
	executionID := block.executionID
	if executionID == 0 {
		if executions, err := h.tickets.ListExecutions(ctx, ticket.ID); err == nil && len(executions) > 0 {
			executionID = executions[0].ID
		}
	}
	if executionID != 0 {
		_ = h.tickets.MarkExecutionFailedWithOutcome(ctx, executionID, nil, message, block.code, ticketExecutionOutcomeNotSent)
	}
	h.finishTicket(ctx, ticket.ID, model.TicketStatusFailed, "")
	h.audit.Log(ctx, repository.AuditEntry{ActorID: actorID, ActorName: "workflow automation", ActionType: "workflow_auto_execute_failed", ResourceType: "ticket", ResourceID: &ticket.ID, Details: h.ticketAuditDetails(ctx, ticket, details)})
	h.dispatchTicketNotification(ctx, ticket, ticketEventExecutionFailed, actorID,
		"審批後自動執行未開始，沒有任何語句被執行："+block.notice+"。這條工作流程規則沒有設定執行人，工單已標記為失敗；請調整 SQL 後重新提交，或請管理員在規則上加入執行人群組。")
	h.publishTicketUpdateByID(ctx, ticket.ID, ticket, actorID)
}

// autoRetryLockWait retries a native statement that failed only because it could not get its metadata lock,
// once a minute, up to the configured limit. Such a failure changed nothing, so retrying is safe.
func (h *TicketHandler) autoRetryLockWait(ctx context.Context, ticket *model.Ticket, execRow model.TicketExecution, executorID uint64, result ticketStatementExecutionResult) ticketStatementExecutionResult {
	maxRetries := h.ddlNativeLockWaitMaxRetries(ctx)
	for result.errMsg != nil && result.interruptionReason == model.TicketExecutionInterruptionLockWaitTimeout {
		current, err := h.tickets.GetExecution(ctx, ticket.ID, execRow.ID)
		if err != nil || current == nil || current.LockWaitRetryCount >= maxRetries {
			return result
		}
		time.Sleep(workflowAutoRetryInterval)
		if latest, err := h.tickets.GetByID(ctx, ticket.ID); err != nil || latest == nil || latest.Status == model.TicketStatusStopped {
			return result
		}
		ok, err := h.tickets.RetryLockWaitTimeoutExecution(ctx, ticket.ID, execRow.ID, maxRetries)
		if err != nil || !ok {
			return result
		}
		h.audit.Log(ctx, repository.AuditEntry{ActorName: "workflow automation", ActionType: "ticket_statement_lock_wait_retry", ResourceType: "ticket", ResourceID: &ticket.ID,
			Details: h.ticketAuditDetails(ctx, ticket, map[string]any{"automated": true, "execution_id": execRow.ID, "seq": execRow.Seq, "retry_count": current.LockWaitRetryCount + 1, "max_retries": maxRetries})})
		retry := *current
		retry.Status = "pending"
		retry.LockWaitRetryCount = current.LockWaitRetryCount + 1
		result = h.runTicketStatementExecution(ticket, retry, executorID, false)
	}
	return result
}
