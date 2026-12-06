package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/onlineddl"
)

const executionPlanPresetStandard = "standard"

// ensureTicketExecutionPlan stores, once, how the platform suggests running each statement of a MySQL DDL
// ticket. It runs when the ticket becomes pending execution and again lazily when the plan is read, so
// tickets approved before this feature existed get a plan too.
func (h *TicketHandler) ensureTicketExecutionPlan(ctx context.Context, ticket *model.Ticket) error {
	if ticket == nil || ticket.TicketType != model.TicketTypeDDL || ticket.DBConnectionID == nil || h.dbConns == nil {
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
	if h.sqlReviewRules != nil {
		if rules, ruleErr := h.sqlReviewRules.List(ctx); ruleErr == nil {
			threshold = newReviewRuleConfig(rules).thresholdOr("ddl_table_rebuild", defaultRebuildRowThreshold)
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
			GhostAvailable: ghostAvailable, PTOSCAvailable: ptoscAvailable,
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
			jsonErr(w, http.StatusNotFound, "ticket not found")
		}
		return
	}
	allowed, err := h.canViewTicket(r.Context(), ticket, middleware.UserIDFromCtx(r.Context()))
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "ticket authorization failed")
		return
	}
	if !allowed {
		h.forbidTicketAccess(w, r, ticket, "execution_plan", "not_visible")
		return
	}
	if ticket.Status == model.TicketStatusPendingExecution {
		h.ensureTicketExecutionPlanBestEffort(r.Context(), ticket)
	}
	plans, err := h.tickets.ListExecutionPlans(r.Context(), ticket.ID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "load execution plan failed")
		return
	}
	if plans == nil {
		plans = []model.TicketExecutionPlan{}
	}
	jsonOK(w, map[string]any{"items": plans})
}
