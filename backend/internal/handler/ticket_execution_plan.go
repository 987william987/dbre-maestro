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
		if rules, ruleErr := h.sqlReviewRules.List(ctx); ruleErr == nil {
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
	if ghostAvailable {
		// Unreadable binlog variables do not rule gh-ost out; its dry-run decides.
		if checked, ready := h.readGhostBinlogReady(ctx, conn); checked && !ready {
			ghostAvailable = false
		}
	}

	now := time.Now()
	plans := make([]model.TicketExecutionPlan, 0, len(executions))
	for _, execution := range executions {
		issues, rows := executionPlanInputs(reviewResults, execution.Seq)
		plans = append(plans, buildExecutionPlanItem(execution, onlineddl.PlanInput{
			SQL: execution.SQLStmt, Issues: issues, Rows: rows, Threshold: threshold,
			GhostAvailable: ghostAvailable, PTOSCAvailable: ptoscAvailable, ProbeRuleDisabled: probeRuleDisabled,
		}, now))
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
		Reason: suggestion.Reason, Detail: suggestion.Detail, Rows: input.Rows, Threshold: input.Threshold, Fallbacks: suggestion.Fallbacks,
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

type executionPlanDryRunOutcome struct {
	// Mode is the tool whose dry-run succeeded; empty when none did.
	Mode string
	// Busy is true when another tool run holds the target connection; the item can be confirmed again later.
	Busy     bool
	Attempts []executionPlanDryRunAttempt
}

// runExecutionPlanDryRuns tries the tools in order and stops at the first dry-run that succeeds, so a
// statement gh-ost cannot handle (foreign keys, triggers...) falls back to pt-osc before a person is asked.
func runExecutionPlanDryRuns(modes []string, run func(mode string) (onlineDDLDryRunResult, error)) executionPlanDryRunOutcome {
	outcome := executionPlanDryRunOutcome{}
	for _, mode := range modes {
		result, err := run(mode)
		if errors.Is(err, onlineddl.ErrConflict) {
			outcome.Busy = true
			outcome.Attempts = append(outcome.Attempts, executionPlanDryRunAttempt{Mode: mode, ErrorCode: err.Error()})
			return outcome
		}
		attempt := executionPlanDryRunAttempt{Mode: mode, Success: err == nil && result.Success, ErrorCode: result.ErrorCode}
		if err != nil {
			attempt.ErrorCode = err.Error()
		}
		attempt.Output = truncate(strings.TrimSpace(result.Stderr+"\n"+result.Stdout), 4000)
		outcome.Attempts = append(outcome.Attempts, attempt)
		if attempt.Success {
			outcome.Mode = mode
			return outcome
		}
	}
	return outcome
}

// executionPlanDryRunModes lists the tools to try for an item: the chosen one, then, for a suggestion the
// executor has not changed, the fallbacks the suggestion named. A manual choice is never swapped.
func executionPlanDryRunModes(plan model.TicketExecutionPlan) []string {
	modes := []string{plan.Mode}
	if plan.Source != model.TicketExecutionPlanSourceSuggested {
		return modes
	}
	var reasons model.TicketExecutionPlanReasons
	if json.Unmarshal(plan.Reasons, &reasons) == nil {
		for _, fallback := range reasons.Fallbacks {
			if fallback != plan.Mode && (fallback == onlineddl.ModeGhost || fallback == onlineddl.ModePTOSC) {
				modes = append(modes, fallback)
			}
		}
	}
	return modes
}

// executionPlanAccess loads the ticket for a plan change and checks the caller may execute it. Plans can
// only be changed while the ticket waits for execution; once a run started the plan is frozen.
func (h *TicketHandler) executionPlanAccess(w http.ResponseWriter, r *http.Request, action string) (*model.Ticket, uint64, bool) {
	ticket, resolved := h.resolveTicketRef(w, r)
	if !resolved || ticket == nil {
		if resolved {
			planError(w, http.StatusNotFound, "ticket_not_found", "Ticket not found. Check the ticket number, or reload the ticket list.")
		}
		return nil, 0, false
	}
	actor := middleware.UserIDFromCtx(r.Context())
	allowed, err := h.canExecuteTicket(r.Context(), ticket, actor)
	if err != nil {
		planError(w, http.StatusInternalServerError, "authorization_check_failed", "Could not check whether you may execute this ticket because of a server error."+planRetryHint)
		return nil, 0, false
	}
	if !allowed {
		h.forbidExecutionPlanChange(w, r, ticket, action)
		return nil, 0, false
	}
	if ticket.Status != model.TicketStatusPendingExecution {
		planError(w, http.StatusConflict, "plan_locked", fmt.Sprintf("The execution plan can only be changed while the ticket is pending execution; this ticket is %s. A plan is locked once execution starts. To run the remaining work differently, submit a new ticket.", ticket.Status))
		return nil, 0, false
	}
	return ticket, actor, true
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
// is the confirmation: native is confirmed at once, an external tool after a dry-run started here passes.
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
		if _, parseErr := onlineddl.ParseApprovedAlter(execution.SQLStmt, nullableStringValue(ticket.DatabaseName)); parseErr != nil {
			planError(w, http.StatusUnprocessableEntity, "unsupported_statement", fmt.Sprintf("%s can only run a single-table ALTER TABLE; this statement is something else. Choose native for it.", req.Mode))
			return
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
	// The executor just decided how this statement runs, so the choice needs no second confirmation:
	// native is confirmed at once, an external tool as soon as its dry-run passes.
	if err := h.confirmChosenPlanItem(r.Context(), ticket, executionID, actor); err != nil {
		planError(w, http.StatusInternalServerError, "plan_confirm_failed", "The choice was saved, but it could not be confirmed because of a server error. Reload the plan and press \"Confirm plan\".")
		return
	}
	h.publishTicketUpdateByID(r.Context(), ticket.ID, ticket, &actor)
	h.queueLarkTicketCardSync(ticket.ID)
	h.writeExecutionPlan(w, r, ticket.ID, nil)
}

// confirmChosenPlanItem confirms the item an executor just saved: a native choice immediately, an external
// tool by starting its dry-run in the background (the item shows as confirming until it finishes).
func (h *TicketHandler) confirmChosenPlanItem(ctx context.Context, ticket *model.Ticket, executionID, actor uint64) error {
	plan, err := h.tickets.GetExecutionPlan(ctx, ticket.ID, executionID)
	if err != nil || plan == nil || plan.Status != onlineddl.PlanStatusNeedsConfirm {
		return err
	}
	if plan.Mode == onlineddl.ModeNative {
		_, err = h.tickets.ConfirmExecutionPlanNative(ctx, plan.ID, plan.Version, &actor)
		return err
	}
	started, err := h.tickets.StartExecutionPlanDryRun(ctx, plan.ID, plan.Version)
	if err != nil || !started {
		return err
	}
	go h.runExecutionPlanConfirmations(context.WithoutCancel(ctx), ticket, []model.TicketExecutionPlan{*plan}, &actor, actor)
	return nil
}

// ConfirmExecutionPlan confirms the plan items waiting for confirmation: native items at once, external
// tool items after a dry-run that runs in the background (the response shows them as confirming). Items
// that still need a person to pick a mode are skipped and reported back.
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
	selected := map[uint64]bool{}
	for _, id := range req.ExecutionIDs {
		selected[id] = true
	}

	skipped := []uint64{}
	confirmedNative := []uint64{}
	var dryRuns []model.TicketExecutionPlan
	for _, plan := range plans {
		if len(selected) > 0 && !selected[plan.ExecutionID] {
			continue
		}
		switch {
		case plan.Status == onlineddl.PlanStatusNeedsManual:
			skipped = append(skipped, plan.ExecutionID)
		case plan.Status != onlineddl.PlanStatusNeedsConfirm:
			// confirmed or already confirming
		case plan.Mode == onlineddl.ModeNative:
			done, confirmErr := h.tickets.ConfirmExecutionPlanNative(r.Context(), plan.ID, plan.Version, &actor)
			if confirmErr != nil {
				planError(w, http.StatusInternalServerError, "plan_confirm_failed", "Could not confirm the plan because of a server error. Some items may already be confirmed; reload the plan to see its current state, then confirm again.")
				return
			}
			if done {
				confirmedNative = append(confirmedNative, plan.ExecutionID)
			}
		default:
			started, startErr := h.tickets.StartExecutionPlanDryRun(r.Context(), plan.ID, plan.Version)
			if startErr != nil {
				planError(w, http.StatusInternalServerError, "plan_confirm_failed", "Could not confirm the plan because of a server error. Some items may already be confirmed; reload the plan to see its current state, then confirm again.")
				return
			}
			if started {
				dryRuns = append(dryRuns, plan)
			}
		}
	}
	if len(dryRuns) > 0 {
		// The dry-runs outlive the request: each takes up to 5 minutes per tool.
		go h.runExecutionPlanConfirmations(context.WithoutCancel(r.Context()), ticket, dryRuns, &actor, actor)
	}
	if h.audit != nil {
		dryRunIDs := make([]uint64, 0, len(dryRuns))
		for _, plan := range dryRuns {
			dryRunIDs = append(dryRunIDs, plan.ExecutionID)
		}
		_ = h.audit.Log(r.Context(), repository.AuditEntry{
			ActorID: &actor, ActorName: h.auditActorName(r.Context(), &actor, ""), ActionType: "ticket_execution_plan_confirm",
			ResourceType: "ticket", ResourceID: &ticket.ID,
			Details: map[string]any{"confirmed_native": confirmedNative, "dry_run_started": dryRunIDs, "skipped_needs_manual": skipped},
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

// runExecutionPlanConfirmations dry-runs the external tool items one after another and stores each result.
// confirmedBy is nil when the platform confirms on its own (auto execution); actor is the user the tool runs
// are attributed to.
func (h *TicketHandler) runExecutionPlanConfirmations(ctx context.Context, ticket *model.Ticket, plans []model.TicketExecutionPlan, confirmedBy *uint64, actor uint64) {
	defer func() {
		if recovered := recover(); recovered != nil {
			slog.Error("execution plan dry-run panicked", "ticket_id", ticket.ID, "panic", recovered)
		}
	}()
	for _, plan := range plans {
		status, mode, parameters := onlineddl.PlanStatusNeedsManual, plan.Mode, []byte(plan.Parameters)
		outcome := executionPlanDryRunOutcome{}
		execution, err := h.tickets.GetExecution(ctx, ticket.ID, plan.ExecutionID)
		switch {
		case err != nil || execution == nil || h.onlineDDL == nil:
			outcome.Attempts = []executionPlanDryRunAttempt{{Mode: plan.Mode, ErrorCode: onlineddl.ErrToolUnavailable.Error()}}
		default:
			outcome = runExecutionPlanDryRuns(executionPlanDryRunModes(plan), func(tool string) (onlineDDLDryRunResult, error) {
				toolParameters := onlineddl.DefaultParameters(tool)
				if tool == plan.Mode && len(plan.Parameters) > 0 {
					if json.Unmarshal(plan.Parameters, &toolParameters) != nil {
						return onlineDDLDryRunResult{}, onlineddl.ErrInvalidParameters
					}
				}
				result, runErr := h.onlineDDL.DryRun(ctx, ticket, execution, actor, tool, toolParameters)
				if runErr != nil {
					return onlineDDLDryRunResult{}, runErr
				}
				typed, _ := result.(onlineDDLDryRunResult)
				return typed, nil
			})
		}
		var confirmer *uint64
		switch {
		case outcome.Mode != "":
			status, confirmer = onlineddl.PlanStatusConfirmed, confirmedBy
			if outcome.Mode != plan.Mode {
				mode = outcome.Mode
				parameters, _ = json.Marshal(onlineddl.DefaultParameters(outcome.Mode))
			}
		case outcome.Busy:
			status = onlineddl.PlanStatusNeedsConfirm
		}
		dryRunResult, _ := json.Marshal(map[string]any{"attempts": outcome.Attempts, "busy": outcome.Busy, "message": executionPlanDryRunMessage(outcome, plan.Mode)})
		if err := h.tickets.FinishExecutionPlanDryRun(ctx, plan.ID, status, mode, parameters, dryRunResult, confirmer); err != nil {
			slog.Warn("store execution plan dry-run failed", "ticket_id", ticket.ID, "execution_id", plan.ExecutionID, "err", err)
		}
		// Open ticket pages reload, so the executor sees the dry-run result without refreshing.
		h.publishTicketUpdateByID(ctx, ticket.ID, ticket, confirmedBy)
	}
	if len(plans) > 0 {
		h.queueLarkTicketCardSync(ticket.ID)
	}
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
func executionPlanDryRunMessage(outcome executionPlanDryRunOutcome, chosenMode string) string {
	switch {
	case outcome.Mode != "" && outcome.Mode != chosenMode:
		return fmt.Sprintf("The %s dry-run failed, so the plan was switched to %s, whose dry-run passed. Review the %s output if you want to know why.", chosenMode, outcome.Mode, chosenMode)
	case outcome.Mode != "":
		return fmt.Sprintf("The %s dry-run passed.", outcome.Mode)
	case outcome.Busy:
		return "Another gh-ost / pt-osc run is using this database instance, so the dry-run did not start. Confirm the plan again after that run has finished."
	}
	return "Every dry-run failed, so this statement cannot run with this choice. Read the tool output of each attempt, then fix the cause and save the choice again, or choose another mode."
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
	planError(w, http.StatusForbidden, "not_executor", "Only the executors assigned to this ticket by its workflow rule can change or confirm the execution plan, and by default not the person who submitted or reviewed it. Ask one of the executors listed on the ticket, or ask an administrator to add you to the executor group.")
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
