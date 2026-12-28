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
	"time"

	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/onlineddl"
	"github.com/dbre-maestro/maestro/internal/repository"
	"github.com/go-chi/chi/v5"
)

const executionPlanPresetStandard = "standard"

// ensureTicketExecutionPlan stores, once, how the platform suggests running each statement of a MySQL DDL
// ticket. It runs when the ticket becomes pending execution and again lazily when the plan is read, so
// tickets approved before this feature existed get a plan too.
func (h *TicketHandler) ensureTicketExecutionPlan(ctx context.Context, ticket *model.Ticket) error {
	if ticket == nil || ticket.TicketType != model.TicketTypeDDL || ticket.DBConnectionID == nil || h.dbConns == nil {
		return nil
	}
	if ticket.SourceChangePlanItemID != nil {
		// Change Plan child tickets are driven by the plan's own stages and gate; they keep running natively.
		return nil
	}
	conn, err := h.dbConns.GetByID(ctx, *ticket.DBConnectionID)
	if err != nil {
		return err
	}
	if !onlineDDLSupportsConnection(conn) {
		return nil
	}
	existing, err := h.tickets.ListExecutionPlans(ctx, ticket.ID)
	if err != nil || len(existing) > 0 {
		return err
	}
	if err := h.ensureTicketExecutionRows(ctx, ticket); err != nil {
		return err
	}
	executions, err := h.tickets.ListExecutions(ctx, ticket.ID)
	if err != nil || len(executions) == 0 {
		return err
	}
	reviewResults, err := h.tickets.ListReviewResults(ctx, ticket.ID)
	if err != nil {
		return err
	}

	threshold := int64(defaultRebuildRowThreshold)
	probeRuleDisabled := false
	if h.sqlReviewRules != nil {
		if rules, ruleErr := h.sqlReviewRules.ListForEngine(ctx, model.SQLReviewEngineMySQL); ruleErr == nil {
			config := newReviewRuleConfig(rules)
			threshold = config.thresholdOr("ddl_table_rebuild", defaultRebuildRowThreshold)
			probeRuleDisabled = !config.enabled["ddl_table_rebuild"]
		}
	}
	ghostAvailable, ptoscAvailable := false, false
	if h.settings != nil {
		platformSettings, settingsErr := h.settings.Get(ctx)
		if settingsErr != nil {
			return settingsErr
		}
		ghostAvailable, ptoscAvailable = platformSettings.DDLGhostEnabled, platformSettings.DDLPTOSCEnabled
	}
	if ghostAvailable || ptoscAvailable {
		// What the target cannot run is not suggested. An unreadable target rules nothing out; the dry-run decides.
		if readiness := h.readOnlineDDLTargetReadiness(ctx, conn); readiness.Checked {
			ghostAvailable = ghostAvailable && readiness.GhostReady
			ptoscAvailable = ptoscAvailable && readiness.PTOSCReady
		}
	}

	// The size of each target table is recorded with the plan (best effort): cards and the page show it
	// without querying the target database again.
	selectedDatabase := ""
	if ticket.DatabaseName != nil {
		selectedDatabase = *ticket.DatabaseName
	}
	targets := map[uint64]onlineddl.Statement{}
	for _, execution := range executions {
		if statement, parseErr := onlineddl.ParseApprovedAlter(execution.SQLStmt, selectedDatabase); parseErr == nil {
			targets[execution.ID] = statement
		}
	}
	sizes := h.readPlanTableSizes(ctx, conn, targets)
	emptyMaxValueSplits := h.readEmptyMaxValueSplits(ctx, conn, executions, targets)

	now := time.Now()
	plans := make([]model.TicketExecutionPlan, 0, len(executions))
	for _, execution := range executions {
		issues, rows := executionPlanInputs(reviewResults, execution.Seq)
		plan := buildExecutionPlanItem(execution, onlineddl.PlanInput{
			SQL: execution.SQLStmt, Issues: issues, Rows: rows, Threshold: threshold,
			GhostAvailable: ghostAvailable, PTOSCAvailable: ptoscAvailable, ProbeRuleDisabled: probeRuleDisabled,
			MaxValueSplitEmpty: emptyMaxValueSplits[execution.ID],
		}, now)
		if target, ok := targets[execution.ID]; ok {
			plan.Reasons = withPlanTableSize(plan.Reasons, target.Table, sizes[planTableKey(target.Database, target.Table)])
		}
		plans = append(plans, plan)
	}
	return h.tickets.EnsureExecutionPlans(ctx, ticket.ID, plans)
}

// executionPlanInputs collects what the SQL review recorded for one statement: every coded issue across
// the review phases, and the table row count the rebuild rule used.
func executionPlanInputs(reviewResults []model.TicketReviewResult, seq int) ([]onlineddl.PlanIssue, *int64) {
	var issues []onlineddl.PlanIssue
	var rows *int64
	for _, result := range reviewResults {
		if result.Seq != seq {
			continue
		}
		for _, issue := range result.Issues {
			if issue.Code == "" {
				continue
			}
			issues = append(issues, onlineddl.PlanIssue{Code: issue.Code, Params: issue.Params})
			if rows == nil {
				rows = issueRowCount(issue.Params)
			}
		}
		if rows == nil {
			for _, table := range result.Tables {
				if table.RowCount != nil {
					count := *table.RowCount
					rows = &count
					break
				}
			}
		}
	}
	return issues, rows
}

// issueRowCount reads the "rows" parameter of a rebuild issue; JSON decoding yields float64.
func issueRowCount(params map[string]any) *int64 {
	var count int64
	switch value := params["rows"].(type) {
	case float64:
		count = int64(value)
	case int64:
		count = value
	case int:
		count = int64(value)
	case json.Number:
		parsed, err := value.Int64()
		if err != nil {
			return nil
		}
		count = parsed
	default:
		return nil
	}
	return &count
}

func buildExecutionPlanItem(execution model.TicketExecution, input onlineddl.PlanInput, now time.Time) model.TicketExecutionPlan {
	suggestion := onlineddl.SuggestPlan(input)
	sum := sha256.Sum256([]byte(execution.SQLStmt))
	plan := model.TicketExecutionPlan{
		TicketID:    execution.TicketID,
		ExecutionID: execution.ID,
		SQLSHA256:   hex.EncodeToString(sum[:]),
		Mode:        suggestion.Mode,
		Category:    suggestion.Category,
		Status:      suggestion.Status,
		Source:      model.TicketExecutionPlanSourceSuggested,
	}
	reasons, _ := json.Marshal(model.TicketExecutionPlanReasons{
		Reason: suggestion.Reason, Detail: suggestion.Detail, Rows: input.Rows, Threshold: input.Threshold,
	})
	plan.Reasons = reasons
	if suggestion.Mode == onlineddl.ModeGhost || suggestion.Mode == onlineddl.ModePTOSC {
		parameters, _ := json.Marshal(onlineddl.DefaultParameters(suggestion.Mode))
		plan.Parameters = parameters
		plan.Preset = executionPlanPresetStandard
	}
	if suggestion.Status == onlineddl.PlanStatusConfirmed {
		// Confirmed by the platform: confirmed_by stays NULL.
		plan.ConfirmedAt = &now
	}
	return plan
}

// ensureTicketExecutionPlanBestEffort keeps a plan failure from blocking the approval that triggered it;
// the plan is built again the next time it is read.
func (h *TicketHandler) ensureTicketExecutionPlanBestEffort(ctx context.Context, ticket *model.Ticket) {
	if err := h.ensureTicketExecutionPlan(ctx, ticket); err != nil {
		slog.Warn("build ticket execution plan failed", "ticket_id", ticket.ID, "err", err)
	}
}

// GetExecutionPlan returns the plan items of a DDL ticket. Tickets without a plan (other ticket types,
// other databases, tickets not yet approved) return an empty list.
func (h *TicketHandler) GetExecutionPlan(w http.ResponseWriter, r *http.Request) {
	ticket, resolved := h.resolveTicketRef(w, r)
	if !resolved || ticket == nil {
		if resolved {
			planError(w, http.StatusNotFound, "ticket_not_found", "Ticket not found. Check the ticket number, or reload the ticket list.")
		}
		return
	}
	allowed, err := h.canViewTicket(r.Context(), ticket, middleware.UserIDFromCtx(r.Context()))
	if err != nil {
		planError(w, http.StatusInternalServerError, "authorization_check_failed", "Could not check whether you may view this ticket because of a server error."+planRetryHint)
		return
	}
	if !allowed {
		h.forbidTicketAccess(w, r, ticket, "execution_plan", "not_visible")
		return
	}
	if ticket.Status == model.TicketStatusPendingExecution {
		h.ensureTicketExecutionPlanBestEffort(r.Context(), ticket)
	}
	if err := h.tickets.ResetStaleExecutionPlanDryRuns(r.Context(), ticket.ID, executionPlanStaleDryRunSeconds); err != nil {
		slog.Warn("reset stale execution plan dry-runs failed", "ticket_id", ticket.ID, "err", err)
	}
	plans, err := h.tickets.ListExecutionPlans(r.Context(), ticket.ID)
	if err != nil {
		planError(w, http.StatusInternalServerError, "plan_load_failed", "Could not load the execution plan because of a server error."+planRetryHint)
		return
	}
	if plans == nil {
		plans = []model.TicketExecutionPlan{}
	}
	jsonOK(w, map[string]any{"items": plans})
}

// executionPlanStaleDryRunSeconds is how long an item may stay in confirming before it is considered
// abandoned (the app restarted mid dry-run). A dry-run itself is capped at 5 minutes per tool.
const executionPlanStaleDryRunSeconds = 15 * 60

type executionPlanDryRunAttempt struct {
	Mode      string `json:"mode"`
	Success   bool   `json:"success"`
	ErrorCode string `json:"error_code,omitempty"`
	Output    string `json:"output,omitempty"`
}

// executionPlanAccess loads the ticket for a plan change and checks the caller may change it: while the
// ticket waits for execution, an executor of the ticket; once statements have run, also the DBA / admin
// groups, who take over tickets that run without executors. Whether a given item may still change is
// decided per statement (executionPlanItemLocked).
func (h *TicketHandler) executionPlanAccess(w http.ResponseWriter, r *http.Request, action string) (*model.Ticket, uint64, bool) {
	ticket, resolved := h.resolveTicketRef(w, r)
	if !resolved || ticket == nil {
		if resolved {
			planError(w, http.StatusNotFound, "ticket_not_found", "Ticket not found. Check the ticket number, or reload the ticket list.")
		}
		return nil, 0, false
	}
	actor := middleware.UserIDFromCtx(r.Context())
	allowed, err := h.canChangeExecutionPlan(r.Context(), ticket, actor)
	if err != nil {
		planError(w, http.StatusInternalServerError, "authorization_check_failed", "Could not check whether you may execute this ticket because of a server error."+planRetryHint)
		return nil, 0, false
	}
	if !allowed {
		h.forbidExecutionPlanChange(w, r, ticket, action)
		return nil, 0, false
	}
	return ticket, actor, true
}

func (h *TicketHandler) canChangeExecutionPlan(ctx context.Context, ticket *model.Ticket, actor uint64) (bool, error) {
	if ticket.Status == model.TicketStatusPendingExecution {
		return h.canExecuteTicket(ctx, ticket, actor)
	}
	// After execution started, the DBA / admin groups may take over too (a ticket run automatically has no
	// executor), so the check is the one for stopping a running ticket. Changing the plan or retrying
	// executes statements, though, so the workflow separation still applies: a DBA who submitted (or
	// approved) the ticket may not run it this way unless the workflow safety exceptions allow it.
	if allowed, err := h.workflowSeparationAllows(ctx, ticket, actor); err != nil || !allowed {
		return false, err
	}
	probe := *ticket
	probe.Status = model.TicketStatusExecuting
	return h.canStopTicket(ctx, &probe, actor)
}

// executionPlanItemLocked says why the plan of one statement can no longer change, or "" when it can.
// Run statement by statement, every statement that has not run yet stays open. A whole-ticket run follows
// the plan as it was when it started; only a statement whose dry-run failed (and which was therefore never
// sent to the database) opens up again so another mode can be chosen before it is retried.
func executionPlanItemLocked(ticket *model.Ticket, execution *model.TicketExecution) string {
	dryRunFailed := execution.Status == "failed" && execution.InterruptionReason != nil && *execution.InterruptionReason == model.TicketExecutionInterruptionDryRunFailed
	runMode := ""
	if ticket.ExecutionRunMode != nil {
		runMode = *ticket.ExecutionRunMode
	}
	switch {
	case ticket.Status == model.TicketStatusPendingExecution:
		return ""
	case runMode == model.TicketExecutionRunModeManualStatement && (ticket.Status == model.TicketStatusExecuting || ticket.Status == model.TicketStatusFailed) &&
		(execution.Status == "pending" || dryRunFailed):
		return ""
	case runMode == model.TicketExecutionRunModePlanBatch && ticket.Status == model.TicketStatusFailed && dryRunFailed:
		return ""
	case execution.Status != "pending" && !dryRunFailed:
		return fmt.Sprintf("Statement #%d has already run (%s), so its plan can no longer change.", execution.Seq, execution.Status)
	}
	return fmt.Sprintf("The plan is locked while the ticket runs as a whole (ticket status %s). It opens again for a statement whose dry-run failed; otherwise wait for the run to finish.", ticket.Status)
}

func (h *TicketHandler) writeExecutionPlan(w http.ResponseWriter, r *http.Request, ticketID uint64, extra map[string]any) {
	plans, err := h.tickets.ListExecutionPlans(r.Context(), ticketID)
	if err != nil {
		planError(w, http.StatusInternalServerError, "plan_load_failed", "Could not load the execution plan because of a server error."+planRetryHint)
		return
	}
	if plans == nil {
		plans = []model.TicketExecutionPlan{}
	}
	body := map[string]any{"items": plans}
	for key, value := range extra {
		body[key] = value
	}
	jsonOK(w, body)
}

// UpdateExecutionPlanItem lets an executor pick the mode and parameters of one statement. Saving the choice
// is the confirmation; an external tool is dry-run right before its statement runs.
func (h *TicketHandler) UpdateExecutionPlanItem(w http.ResponseWriter, r *http.Request) {
	executionID, err := strconv.ParseUint(chi.URLParam(r, "executionID"), 10, 64)
	if err != nil || executionID == 0 {
		planError(w, http.StatusBadRequest, "invalid_execution_id", "The statement id in the URL is not a valid number. Reload the ticket and pick the statement again.")
		return
	}
	var req struct {
		Mode       string                `json:"mode"`
		Parameters *onlineddl.Parameters `json:"parameters"`
		Preset     string                `json:"preset"`
		Version    int                   `json:"version"`
	}
	if bindJSON(r, &req) != nil {
		planError(w, http.StatusUnprocessableEntity, "invalid_request_body", "The request body is not valid JSON. Send mode, version and, for gh-ost / pt-osc, optional parameters and preset.")
		return
	}
	ticket, actor, ok := h.executionPlanAccess(w, r, "execution_plan_update")
	if !ok {
		return
	}
	h.ensureTicketExecutionPlanBestEffort(r.Context(), ticket)
	plan, err := h.tickets.GetExecutionPlan(r.Context(), ticket.ID, executionID)
	if err != nil {
		planError(w, http.StatusInternalServerError, "plan_load_failed", "Could not load the execution plan because of a server error."+planRetryHint)
		return
	}
	execution, err := h.tickets.GetExecution(r.Context(), ticket.ID, executionID)
	if err != nil {
		planError(w, http.StatusInternalServerError, "statement_load_failed", "Could not load the statement because of a server error."+planRetryHint)
		return
	}
	if plan == nil || execution == nil {
		planError(w, http.StatusNotFound, "plan_item_not_found", "This statement has no execution plan. Plans exist only for MySQL DDL tickets that are pending execution; reload the ticket to check its type and status.")
		return
	}
	sum := sha256.Sum256([]byte(execution.SQLStmt))
	if hex.EncodeToString(sum[:]) != plan.SQLSHA256 {
		planError(w, http.StatusConflict, "plan_outdated", "The plan no longer matches the approved SQL of this statement, so it cannot be used. Reject this ticket and submit the SQL again to get a new plan.")
		return
	}
	if locked := executionPlanItemLocked(ticket, execution); locked != "" {
		planError(w, http.StatusConflict, "plan_locked", locked)
		return
	}

	var parameters []byte
	preset := ""
	switch req.Mode {
	case onlineddl.ModeNative:
	case onlineddl.ModeGhost, onlineddl.ModePTOSC:
		if h.settings == nil {
			planError(w, http.StatusUnprocessableEntity, "mode_disabled", planModeDisabledMessage(req.Mode))
			return
		}
		platformSettings, settingsErr := h.settings.Get(r.Context())
		if settingsErr != nil {
			planError(w, http.StatusInternalServerError, "settings_load_failed", "Could not read the platform settings because of a server error."+planRetryHint)
			return
		}
		if (req.Mode == onlineddl.ModeGhost && !platformSettings.DDLGhostEnabled) || (req.Mode == onlineddl.ModePTOSC && !platformSettings.DDLPTOSCEnabled) {
			planError(w, http.StatusUnprocessableEntity, "mode_disabled", planModeDisabledMessage(req.Mode))
			return
		}
		if _, parseErr := onlineddl.ParseToolAlter(execution.SQLStmt, nullableStringValue(ticket.DatabaseName)); errors.Is(parseErr, onlineddl.ErrPartitionNativeOnly) {
			planError(w, http.StatusUnprocessableEntity, "partition_native_only", "This statement works on existing partitions (for example DROP, TRUNCATE or ADD PARTITION). gh-ost / pt-osc would report success without removing or changing the data, so it can only run natively. Choose native for it.")
			return
		} else if parseErr != nil {
			planError(w, http.StatusUnprocessableEntity, "unsupported_statement", fmt.Sprintf("%s can only run a single-table ALTER TABLE; this statement is something else. Choose native for it.", req.Mode))
			return
		}
		if req.Mode == onlineddl.ModePTOSC && ticket.DBConnectionID != nil && h.dbConns != nil {
			// The pt-osc dry-run cannot catch a database that refuses triggers, so it is refused here, with the reason.
			if conn, connErr := h.dbConns.GetByID(r.Context(), *ticket.DBConnectionID); connErr == nil && conn != nil {
				if readiness := h.readOnlineDDLTargetReadiness(r.Context(), conn); readiness.Checked && !readiness.PTOSCReady {
					planError(w, http.StatusUnprocessableEntity, "ptosc_triggers_not_allowed", ptoscTriggersNotAllowedMessage)
					return
				}
			}
		}
		chosen := onlineddl.DefaultParameters(req.Mode)
		preset = executionPlanPresetStandard
		if req.Parameters != nil {
			chosen = *req.Parameters
			preset = strings.TrimSpace(req.Preset)
			if preset == "" {
				preset = "custom"
			}
		}
		if validateErr := chosen.Validate(req.Mode); validateErr != nil {
			planError(w, http.StatusUnprocessableEntity, "invalid_parameters", planInvalidParametersMessage(req.Mode))
			return
		}
		parameters, _ = json.Marshal(chosen)
	default:
		planError(w, http.StatusUnprocessableEntity, "invalid_mode", fmt.Sprintf("Unknown execution mode %q. Use native, gh-ost or pt-osc.", req.Mode))
		return
	}

	updated, err := h.tickets.UpdateExecutionPlanChoice(r.Context(), plan.ID, req.Version, req.Mode, parameters, preset)
	if err != nil {
		planError(w, http.StatusInternalServerError, "plan_update_failed", "Could not save the plan change because of a server error; nothing was changed."+planRetryHint)
		return
	}
	if !updated {
		if current, _ := h.tickets.GetExecutionPlan(r.Context(), ticket.ID, executionID); current != nil && current.Status == onlineddl.PlanStatusConfirming {
			planError(w, http.StatusConflict, "dry_run_in_progress", "A dry-run is running for this statement, so its plan cannot be changed right now. Wait for it to finish (up to 5 minutes per tool), reload the plan, then change it.")
			return
		}
		planError(w, http.StatusConflict, "stale_version", "The plan of this statement changed after you loaded it (someone else edited it, or a dry-run finished). Nothing was saved. Reload the plan and apply your change again.")
		return
	}
	if h.audit != nil {
		_ = h.audit.Log(r.Context(), repository.AuditEntry{
			ActorID: &actor, ActorName: h.auditActorName(r.Context(), &actor, ""), ActionType: "ticket_execution_plan_update",
			ResourceType: "ticket", ResourceID: &ticket.ID,
			Details: map[string]any{
				"execution_id": executionID,
				"before":       map[string]any{"mode": plan.Mode, "preset": plan.Preset, "parameters": plan.Parameters, "status": plan.Status},
				"after":        map[string]any{"mode": req.Mode, "preset": preset, "parameters": model.NullableJSON(parameters)},
			},
		})
	}
	// The executor just decided how this statement runs, so the choice needs no second confirmation.
	if err := h.confirmChosenPlanItem(r.Context(), ticket, executionID, actor); err != nil {
		planError(w, http.StatusInternalServerError, "plan_confirm_failed", "The choice was saved, but it could not be confirmed because of a server error. Reload the plan and press \"Confirm plan\".")
		return
	}
	h.publishTicketUpdateByID(r.Context(), ticket.ID, ticket, &actor)
	h.queueLarkTicketCardSync(ticket.ID)
	h.writeExecutionPlan(w, r, ticket.ID, nil)
}

// confirmChosenPlanItem confirms the item an executor just saved.
func (h *TicketHandler) confirmChosenPlanItem(ctx context.Context, ticket *model.Ticket, executionID, actor uint64) error {
	plan, err := h.tickets.GetExecutionPlan(ctx, ticket.ID, executionID)
	if err != nil || plan == nil || plan.Status != onlineddl.PlanStatusNeedsConfirm {
		return err
	}
	_, err = h.tickets.ConfirmExecutionPlanItem(ctx, plan.ID, plan.Version, &actor)
	return err
}

// ConfirmExecutionPlan confirms the plan items waiting for confirmation. External tools are dry-run later,
// right before their statement runs, so a statement that depends on an earlier one of the same ticket is
// checked against the table as it will be. Items that still need a person to pick a mode are skipped.
func (h *TicketHandler) ConfirmExecutionPlan(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ExecutionIDs []uint64 `json:"execution_ids"`
	}
	if r.ContentLength != 0 && bindJSON(r, &req) != nil {
		planError(w, http.StatusUnprocessableEntity, "invalid_request_body", "The request body is not valid JSON. Send an empty body to confirm every item, or execution_ids to confirm some of them.")
		return
	}
	ticket, actor, ok := h.executionPlanAccess(w, r, "execution_plan_confirm")
	if !ok {
		return
	}
	h.ensureTicketExecutionPlanBestEffort(r.Context(), ticket)
	if err := h.tickets.ResetStaleExecutionPlanDryRuns(r.Context(), ticket.ID, executionPlanStaleDryRunSeconds); err != nil {
		planError(w, http.StatusInternalServerError, "plan_load_failed", "Could not load the execution plan because of a server error."+planRetryHint)
		return
	}
	plans, err := h.tickets.ListExecutionPlans(r.Context(), ticket.ID)
	if err != nil {
		planError(w, http.StatusInternalServerError, "plan_load_failed", "Could not load the execution plan because of a server error."+planRetryHint)
		return
	}
	executions, err := h.tickets.ListExecutions(r.Context(), ticket.ID)
	if err != nil {
		planError(w, http.StatusInternalServerError, "statement_load_failed", "Could not load the statements because of a server error."+planRetryHint)
		return
	}
	executionByID := map[uint64]model.TicketExecution{}
	for _, execution := range executions {
		executionByID[execution.ID] = execution
	}
	selected := map[uint64]bool{}
	for _, id := range req.ExecutionIDs {
		selected[id] = true
	}

	skipped := []uint64{}
	confirmed := []uint64{}
	for _, plan := range plans {
		if len(selected) > 0 && !selected[plan.ExecutionID] {
			continue
		}
		execution := executionByID[plan.ExecutionID]
		if executionPlanItemLocked(ticket, &execution) != "" {
			continue // already run, or frozen by a whole-ticket run
		}
		switch plan.Status {
		case onlineddl.PlanStatusNeedsManual:
			skipped = append(skipped, plan.ExecutionID)
		case onlineddl.PlanStatusNeedsConfirm:
			done, confirmErr := h.tickets.ConfirmExecutionPlanItem(r.Context(), plan.ID, plan.Version, &actor)
			if confirmErr != nil {
				planError(w, http.StatusInternalServerError, "plan_confirm_failed", "Could not confirm the plan because of a server error. Some items may already be confirmed; reload the plan to see its current state, then confirm again.")
				return
			}
			if done {
				confirmed = append(confirmed, plan.ExecutionID)
			}
		}
	}
	if h.audit != nil {
		_ = h.audit.Log(r.Context(), repository.AuditEntry{
			ActorID: &actor, ActorName: h.auditActorName(r.Context(), &actor, ""), ActionType: "ticket_execution_plan_confirm",
			ResourceType: "ticket", ResourceID: &ticket.ID,
			Details: map[string]any{"confirmed": confirmed, "skipped_needs_manual": skipped},
		})
	}
	extra := map[string]any{"skipped_execution_ids": skipped}
	if len(skipped) > 0 {
		extra["message"] = fmt.Sprintf("%d statement(s) were not confirmed because the platform could not choose a mode for them. Pick a mode for each of them, then confirm again.", len(skipped))
	}
	h.publishTicketUpdateByID(r.Context(), ticket.ID, ticket, &actor)
	h.queueLarkTicketCardSync(ticket.ID)
	h.writeExecutionPlan(w, r, ticket.ID, extra)
}

const planRetryHint = " Try again; if it keeps failing, contact the platform administrator."

// planError answers with a machine readable code and a message that says what happened and what to do next.
func planError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"code": code, "error": message})
}

func planModeDisabledMessage(mode string) string {
	return fmt.Sprintf("%s is not enabled on this platform. Ask an administrator to enable it in Settings, or choose another mode.", mode)
}

func planInvalidParametersMessage(mode string) string {
	if mode == onlineddl.ModePTOSC {
		return "The pt-osc parameters are not valid. Set exactly one of chunk_size (100-100000) or chunk_time (0.1-10), keep the other values within their allowed ranges, or omit parameters to use the standard preset."
	}
	return "The gh-ost parameters are not valid. Allowed ranges: chunk_size 100-100000, dml_batch_size 1-100, nice_ratio 0-100, max_lag_millis 100-60000, cut_over_lock_timeout_seconds 1-60, max_load_threads_running 1-10000 and critical_load_threads_running greater than max_load. Fix the values, or omit parameters to use the standard preset."
}

// executionPlanDryRunMessage tells the executor what a dry-run outcome means and what to do next.
func executionPlanDryRunMessage(mode string, passed, busy bool) string {
	switch {
	case passed:
		return fmt.Sprintf("The %s dry-run passed.", mode)
	case busy:
		return "Another gh-ost / pt-osc run is using this database instance, so the dry-run did not start and the statement was not run. Retry the statement after that run has finished."
	}
	return fmt.Sprintf("The %s dry-run failed, so the statement was not run. Read the tool output, fix the cause and retry the statement, or choose another mode on the platform and retry.", mode)
}

// forbidExecutionPlanChange rejects a caller who may not execute the ticket, with the same audit record and
// rate limit as other forbidden ticket actions, and says who can do it instead.
func (h *TicketHandler) forbidExecutionPlanChange(w http.ResponseWriter, r *http.Request, ticket *model.Ticket, action string) {
	key := fmt.Sprintf("%d:%s", middleware.UserIDFromCtx(r.Context()), clientIP(r))
	if h.forbiddenLimiter != nil && !h.forbiddenLimiter.Allow(key, time.Now()) {
		h.logForbiddenTicketAccess(r, ticket, action, "rate_limited")
		planError(w, http.StatusTooManyRequests, "too_many_forbidden_attempts", "Too many rejected requests in a short time. Wait a minute before trying again.")
		return
	}
	h.logForbiddenTicketAccess(r, ticket, action, "not_executor")
	planError(w, http.StatusForbidden, "not_executor", "Only the executors assigned to this ticket by its workflow rule (and, once it has started, the DBA and admin groups) can change the execution plan or retry a statement, and by default not the person who submitted or reviewed it. Ask one of them, or ask an administrator to add you to the workflow safety exceptions.")
}

// ticketDetailExecutionPlan returns the plan items shown on the ticket page: always a list, empty for
// tickets without a plan. A ticket waiting for execution gets its plan built here if it has none yet.
func (h *TicketHandler) ticketDetailExecutionPlan(ctx context.Context, ticket *model.Ticket) []model.TicketExecutionPlan {
	empty := []model.TicketExecutionPlan{}
	if ticket == nil || ticket.TicketType != model.TicketTypeDDL {
		return empty
	}
	if ticket.Status == model.TicketStatusPendingExecution {
		h.ensureTicketExecutionPlanBestEffort(ctx, ticket)
		if err := h.tickets.ResetStaleExecutionPlanDryRuns(ctx, ticket.ID, executionPlanStaleDryRunSeconds); err != nil {
			slog.Warn("reset stale execution plan dry-runs failed", "ticket_id", ticket.ID, "err", err)
		}
	}
	plans, err := h.tickets.ListExecutionPlans(ctx, ticket.ID)
	if err != nil {
		slog.Warn("load ticket execution plan failed", "ticket_id", ticket.ID, "err", err)
		return empty
	}
	if plans == nil {
		return empty
	}
	return plans
}

// planTableSize is what information_schema knows about a table: data plus index bytes and the row estimate.
type planTableSize struct {
	Bytes int64
	Rows  int64
}

func planTableKey(database, table string) string {
	return database + "." + table
}

// readPlanTableSizes reads the size of the tables a ticket alters. It never fails the plan: without a
// connection or within 5 seconds, the plan simply carries no size.
func (h *TicketHandler) readPlanTableSizes(ctx context.Context, conn *model.DBConnection, targets map[uint64]onlineddl.Statement) map[string]planTableSize {
	sizes := map[string]planTableSize{}
	if len(targets) == 0 || h.dbConns == nil {
		return sizes
	}
	resolved, password, err := h.dbConns.ResolveCredential(conn, model.DBCredentialRoleReadwrite)
	if err != nil {
		return sizes
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	db, cleanup, err := openResolvedSQLDB(ctx, resolved, password)
	if err != nil {
		return sizes
	}
	defer cleanup()
	return queryPlanTableSizes(ctx, db, targets)
}

// readEmptyMaxValueSplits finds the statements that only split a table's MAXVALUE partition while that
// partition is empty: those add partitions without moving a row, so they run natively. Anything it cannot
// confirm on the target (unreachable, partition not MAXVALUE, rows present) is left out and goes to a tool.
func (h *TicketHandler) readEmptyMaxValueSplits(ctx context.Context, conn *model.DBConnection, executions []model.TicketExecution, targets map[uint64]onlineddl.Statement) map[uint64]bool {
	candidates := map[uint64]string{}
	for _, execution := range executions {
		if partition, ok := onlineddl.MaxValueSplitPartition(execution.SQLStmt); ok {
			if target, known := targets[execution.ID]; known && target.Database != "" && target.Table != "" {
				candidates[execution.ID] = partition
			}
		}
	}
	found := map[uint64]bool{}
	if len(candidates) == 0 || h.dbConns == nil {
		return found
	}
	resolved, password, err := h.dbConns.ResolveCredential(conn, model.DBCredentialRoleReadwrite)
	if err != nil {
		return found
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	db, cleanup, err := openResolvedSQLDB(ctx, resolved, password)
	if err != nil {
		return found
	}
	defer cleanup()
	for executionID, partition := range candidates {
		target := targets[executionID]
		found[executionID] = partitionIsEmptyMaxValue(ctx, db, target.Database, target.Table, partition)
	}
	return found
}

// partitionIsEmptyMaxValue checks the partition itself: TABLE_ROWS is an estimate and can read 0 for a
// partition that holds rows.
func partitionIsEmptyMaxValue(ctx context.Context, db tableQuerier, database, table, partition string) bool {
	rows, err := db.QueryContext(ctx, `SELECT PARTITION_DESCRIPTION FROM information_schema.PARTITIONS
		WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ? AND PARTITION_NAME = ?`, database, table, partition)
	if err != nil {
		return false
	}
	description := ""
	if rows.Next() {
		_ = rows.Scan(&description)
	}
	rows.Close()
	if !strings.EqualFold(strings.TrimSpace(description), "MAXVALUE") {
		return false
	}
	holds, err := db.QueryContext(ctx, fmt.Sprintf("SELECT 1 FROM %s.%s PARTITION (%s) LIMIT 1", quoteMySQLIdentifier(database), quoteMySQLIdentifier(table), quoteMySQLIdentifier(partition)))
	if err != nil {
		return false
	}
	defer holds.Close()
	return !holds.Next() && holds.Err() == nil
}

func queryPlanTableSizes(ctx context.Context, db tableQuerier, targets map[uint64]onlineddl.Statement) map[string]planTableSize {
	sizes := map[string]planTableSize{}
	seen := map[string]bool{}
	for _, target := range targets {
		key := planTableKey(target.Database, target.Table)
		if seen[key] || target.Database == "" || target.Table == "" {
			continue
		}
		seen[key] = true
		rows, err := db.QueryContext(ctx,
			`SELECT COALESCE(DATA_LENGTH, 0) + COALESCE(INDEX_LENGTH, 0), COALESCE(TABLE_ROWS, 0)
			   FROM information_schema.TABLES WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ?`, target.Database, target.Table)
		if err != nil {
			continue
		}
		if rows.Next() {
			var size planTableSize
			if rows.Scan(&size.Bytes, &size.Rows) == nil {
				sizes[key] = size
			}
		}
		rows.Close()
	}
	return sizes
}

// withPlanTableSize adds the table and, when known, its size to the stored reasons of a plan item.
func withPlanTableSize(reasons model.NullableJSON, table string, size planTableSize) model.NullableJSON {
	var decoded model.TicketExecutionPlanReasons
	if len(reasons) > 0 && json.Unmarshal(reasons, &decoded) != nil {
		return reasons
	}
	decoded.Table = table
	if size.Bytes > 0 || size.Rows > 0 {
		decoded.TableBytes, decoded.TableRows = &size.Bytes, &size.Rows
	}
	encoded, err := json.Marshal(decoded)
	if err != nil {
		return reasons
	}
	return encoded
}
