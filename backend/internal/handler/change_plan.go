package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
	"github.com/dbre-maestro/maestro/internal/sqlparse"
	"github.com/go-chi/chi/v5"
)

const (
	changePlanMaxStages      = 20
	changePlanMaxItems       = 100
	changePlanMaxItemSQLSize = 256 * 1024
	changePlanMaxTotalSQL    = 1024 * 1024
)

type changePlanStore interface {
	Create(context.Context, repository.ChangePlanCreateInput) (*model.ChangePlan, error)
	GetOwnedByID(context.Context, uint64, uint64) (*model.ChangePlan, error)
	GetByID(context.Context, uint64) (*model.ChangePlan, error)
	List(context.Context, repository.ChangePlanListFilter, uint, uint) ([]model.ChangePlan, uint64, error)
	UpdateDraft(context.Context, uint64, uint64, repository.ChangePlanCreateInput) (bool, error)
	Submit(context.Context, uint64, uint64, string) (bool, error)
	SubmitWithTickets(context.Context, uint64, uint64, string, []repository.ChangePlanTicketInput) (bool, []model.Ticket, error)
	RetryNeedsAdminAttention(context.Context, uint64, uint64) (bool, error)
	Terminalize(context.Context, repository.ChangePlanTerminalizeInput) (*repository.ChangePlanTerminalizeResult, error)
}

type ChangePlanHandler struct {
	plans          changePlanStore
	canAccess      func(context.Context, uint64, uint64) (bool, error)
	getConnection  func(context.Context, uint64) (*model.DBConnection, error)
	listRules      func(context.Context) ([]model.SQLReviewRule, error)
	audit          func(context.Context, repository.AuditEntry) error
	users          *repository.UserRepo
	canViewFull    func(context.Context, uint64) (bool, error)
	getUser        func(context.Context, uint64) (*model.User, error)
	getPermissions func(context.Context, uint64) ([]string, error)
	reviewSQL      func(context.Context, uint64, model.TicketType, string, *string) []ticketReviewItem
	reviewTables   func(context.Context, uint64, string, sqlparse.ParsedStatement) []ticketReviewTableMetadata
	prospective    mysqlProspectiveWorkspaceFactory
	tickets        *TicketHandler
	// creationEnabled reads the platform setting on every request so admins can
	// toggle Change Plan creation without restarting the service. nil = enabled.
	creationEnabled func(context.Context) (bool, error)
}

type ChangePlanHandlerOption func(*ChangePlanHandler)

func WithChangePlanSettings(settings *repository.SettingsRepo) ChangePlanHandlerOption {
	return func(h *ChangePlanHandler) {
		h.creationEnabled = func(ctx context.Context) (bool, error) {
			current, err := settings.Get(ctx)
			if err != nil {
				return false, err
			}
			return current.ChangePlanCreationEnabled, nil
		}
	}
}

type changePlanRequest struct {
	Title                 string                            `json:"title"`
	Description           *string                           `json:"description"`
	PreviewHash           string                            `json:"preview_hash"`
	DefaultDBConnectionID uint64                            `json:"default_db_connection_id"`
	DefaultDatabaseName   string                            `json:"default_database_name"`
	SQLContent            string                            `json:"sql_content"`
	SourceChangePlanID    *uint64                           `json:"source_change_plan_id"`
	SQLBlocks             []changePlanSQLBlock              `json:"sql_blocks"`
	Stages                []repository.ChangePlanStageInput `json:"stages"`
}

type changePlanSQLBlock struct {
	Position       uint   `json:"position"`
	DBConnectionID uint64 `json:"db_connection_id"`
	DatabaseName   string `json:"database_name"`
	SQLContent     string `json:"sql_content"`
}

func NewChangePlanHandler(plans *repository.ChangePlanRepo, users *repository.UserRepo, connections *repository.DBConnectionRepo, rules *repository.SQLReviewRuleRepo, audit *repository.AuditRepo, tickets *TicketHandler, opts ...ChangePlanHandlerOption) *ChangePlanHandler {
	h := &ChangePlanHandler{plans: plans, canAccess: func(ctx context.Context, userID, connectionID uint64) (bool, error) {
		return userCanAccessConnection(ctx, users, userID, connectionID)
	}, getConnection: connections.GetByID, listRules: rules.List, audit: audit.Log, users: users,
		reviewSQL: tickets.runTicketSQLReviewWithType, reviewTables: tickets.loadMySQLStatementReviewTables, prospective: ticketMySQLProspectiveWorkspaceFactory{handler: tickets}, tickets: tickets,
		getUser: users.GetByID, getPermissions: users.GetEffectivePermissionKeys}
	for _, opt := range opts {
		opt(h)
	}
	return h
}

func (h *ChangePlanHandler) rejectCreationDisabled(w http.ResponseWriter, r *http.Request) bool {
	if h.creationEnabled == nil {
		return false
	}
	enabled, err := h.creationEnabled(r.Context())
	if err != nil {
		changePlanError(w, http.StatusInternalServerError, "settings_unavailable", "failed to load platform settings")
		return true
	}
	if enabled {
		return false
	}
	changePlanError(w, http.StatusServiceUnavailable, "change_plan_creation_disabled", "new change plans are temporarily disabled")
	return true
}

func (h *ChangePlanHandler) Preview(w http.ResponseWriter, r *http.Request) {
	var req changePlanRequest
	if bindJSON(r, &req) != nil {
		changePlanError(w, http.StatusBadRequest, "invalid_request", "invalid request body")
		return
	}
	input := repository.ChangePlanCreateInput{Title: req.Title, Description: nullableStringValue(req.Description), SubmitterID: middleware.UserIDFromCtx(r.Context()), Stages: req.Stages}
	var sources changePlanPreviewSources
	if len(input.Stages) == 0 {
		var previewErr *changePlanPreviewError
		input, sources, previewErr = h.suggestPreviewInput(r.Context(), input.SubmitterID, req)
		if previewErr != nil {
			changePlanError(w, previewErr.status, previewErr.code, previewErr.message, previewErr.blockPosition)
			return
		}
	}
	preview, previewErr := h.buildPreviewWithSources(r.Context(), input.SubmitterID, input, sources)
	if previewErr != nil {
		changePlanError(w, previewErr.status, previewErr.code, previewErr.message, previewErr.blockPosition)
		return
	}
	jsonOK(w, preview)
}

func (h *ChangePlanHandler) Create(w http.ResponseWriter, r *http.Request) {
	if h.rejectCreationDisabled(w, r) {
		return
	}
	var req changePlanRequest
	if bindJSON(r, &req) != nil {
		changePlanError(w, http.StatusBadRequest, "invalid_request", "invalid request body")
		return
	}
	ownerID := middleware.UserIDFromCtx(r.Context())
	input := repository.ChangePlanCreateInput{Title: strings.TrimSpace(req.Title), Description: nullableStringValue(req.Description), PreviewHash: strings.TrimSpace(req.PreviewHash), SubmitterID: ownerID, SourceChangePlanID: req.SourceChangePlanID, Stages: req.Stages}
	if req.SourceChangePlanID != nil {
		source, err := h.plans.GetOwnedByID(r.Context(), *req.SourceChangePlanID, ownerID)
		if err != nil || source == nil || source.Status != model.ChangePlanStatusFailed {
			changePlanError(w, http.StatusConflict, "invalid_continuation_source", "continuation source must be an owned failed change plan")
			return
		}
	}
	preview, previewErr := h.buildPreview(r.Context(), input.SubmitterID, input)
	if previewErr != nil {
		changePlanError(w, previewErr.status, previewErr.code, previewErr.message)
		return
	}
	if preview.FullReviewStatus == "failed" {
		changePlanError(w, http.StatusUnprocessableEntity, "sql_review_failed", "change plan static review failed")
		return
	}
	if input.PreviewHash == "" || input.PreviewHash != preview.PreviewHash {
		changePlanError(w, http.StatusConflict, "preview_stale", "preview is stale")
		return
	}
	plan, err := h.plans.Create(r.Context(), preview.input)
	if err != nil {
		changePlanError(w, http.StatusInternalServerError, "change_plan_create_failed", "create change plan failed")
		return
	}
	h.log(r, plan, "change_plan_create")
	jsonCreated(w, plan)
}

func validateChangePlanInput(input repository.ChangePlanCreateInput) (string, string) {
	if input.Title == "" || len(input.Title) > 255 || len(input.Stages) == 0 {
		return "invalid_change_plan", "title and stages are required"
	}
	if len(input.Stages) > changePlanMaxStages {
		return "change_plan_limit_exceeded", "change plan exceeds stage limit"
	}
	items, totalBytes := 0, 0
	for stageIndex, stage := range input.Stages {
		if stage.Position != uint(stageIndex+1) {
			return "invalid_stage_order", "stage positions must be contiguous"
		}
		if len(stage.Items) != 1 {
			return "invalid_stage_order", "each stage must contain exactly one item"
		}
		for itemIndex, item := range stage.Items {
			items++
			totalBytes += len(item.SQLContent)
			if item.Position != uint(itemIndex+1) {
				return "invalid_stage_order", "item positions must be contiguous"
			}
			if item.TicketType != model.TicketTypeDDL && item.TicketType != model.TicketTypeDML {
				return "unsupported_change_plan_ticket_type", "change plans only support ddl and dml"
			}
			if item.DBConnectionID == 0 || strings.TrimSpace(item.DatabaseName) == "" || strings.TrimSpace(item.Title) == "" || strings.TrimSpace(item.SQLContent) == "" {
				return "invalid_change_plan", "item target, title and sql_content are required"
			}
			if len(item.SQLContent) > changePlanMaxItemSQLSize {
				return "change_plan_limit_exceeded", "change plan item SQL exceeds size limit"
			}
		}
	}
	if items > changePlanMaxItems || totalBytes > changePlanMaxTotalSQL {
		return "change_plan_limit_exceeded", "change plan exceeds item or SQL size limit"
	}
	return "", ""
}

func (h *ChangePlanHandler) List(w http.ResponseWriter, r *http.Request) {
	limit, offset := uint(20), uint(0)
	if value, err := strconv.ParseUint(r.URL.Query().Get("limit"), 10, 32); err == nil && value > 0 && value <= 100 {
		limit = uint(value)
	}
	if value, err := strconv.ParseUint(r.URL.Query().Get("offset"), 10, 32); err == nil {
		offset = uint(value)
	}
	userID := middleware.UserIDFromCtx(r.Context())
	fullQueueVisible, err := h.canViewFullQueue(r.Context(), userID)
	if err != nil {
		changePlanError(w, http.StatusInternalServerError, "change_plan_access_check_failed", "check change plan access failed")
		return
	}
	filter := repository.ChangePlanListFilter{PlanNo: r.URL.Query().Get("plan_no"), Title: r.URL.Query().Get("title"), Submitter: r.URL.Query().Get("submitter"), Status: model.ChangePlanStatus(r.URL.Query().Get("status"))}
	if !fullQueueVisible {
		filter.OwnerID = &userID
	}
	if value := r.URL.Query().Get("from"); value != "" {
		if parsed, parseErr := time.Parse(time.RFC3339, value); parseErr == nil {
			filter.From = &parsed
		}
	}
	if value := r.URL.Query().Get("to"); value != "" {
		if parsed, parseErr := time.Parse(time.RFC3339, value); parseErr == nil {
			filter.To = &parsed
		}
	}
	plans, total, err := h.plans.List(r.Context(), filter, limit, offset)
	if err != nil {
		changePlanError(w, http.StatusInternalServerError, "change_plan_list_failed", "list change plans failed")
		return
	}
	jsonOK(w, map[string]any{"items": plans, "total": total, "limit": limit, "offset": offset})
}

func (h *ChangePlanHandler) Get(w http.ResponseWriter, r *http.Request) {
	id, ok := changePlanID(w, r)
	if !ok {
		return
	}
	userID := middleware.UserIDFromCtx(r.Context())
	fullQueueVisible, err := h.canViewFullQueue(r.Context(), userID)
	if err != nil {
		changePlanError(w, http.StatusInternalServerError, "change_plan_access_check_failed", "check change plan access failed")
		return
	}
	var plan *model.ChangePlan
	if fullQueueVisible {
		plan, err = h.plans.GetByID(r.Context(), id)
	} else {
		plan, err = h.plans.GetOwnedByID(r.Context(), id, userID)
	}
	if err != nil {
		changePlanError(w, http.StatusInternalServerError, "change_plan_load_failed", "load change plan failed")
		return
	}
	if plan == nil {
		changePlanError(w, http.StatusNotFound, "change_plan_not_found", "change plan not found")
		return
	}
	jsonOK(w, plan)
}

func (h *ChangePlanHandler) canViewFullQueue(ctx context.Context, userID uint64) (bool, error) {
	if h.canViewFull != nil {
		return h.canViewFull(ctx, userID)
	}
	return changePlanFullQueueViewer(ctx, h.users, userID)
}

// changePlanFullQueueViewer reports whether userID sees every change plan
// rather than only their own: all-permissions users and the admin and DBA groups.
func changePlanFullQueueViewer(ctx context.Context, users *repository.UserRepo, userID uint64) (bool, error) {
	if users == nil || userID == 0 {
		return false, nil
	}
	all, err := users.HasAllPermissions(ctx, userID)
	if err != nil || all {
		return all, err
	}
	groups, err := users.GetAuthGroups(ctx, userID)
	if err != nil {
		return false, err
	}
	for _, group := range groups {
		if group == model.AuthGroupAdmin || group == model.AuthGroupDBA {
			return true, nil
		}
	}
	return false, nil
}

func (h *ChangePlanHandler) Continuation(w http.ResponseWriter, r *http.Request) {
	plan, ok := h.ownedPlan(w, r)
	if !ok {
		return
	}
	if plan.Status != model.ChangePlanStatusFailed || plan.CurrentStagePosition == nil {
		changePlanError(w, http.StatusConflict, "invalid_continuation_source", "only a failed change plan can be continued")
		return
	}
	blocks := []changePlanSQLBlock{}
	for _, stage := range plan.Stages {
		for _, item := range stage.Items {
			if item.ChildTicketStatus != nil && *item.ChildTicketStatus == model.TicketStatusCompleted {
				continue
			}
			blocks = append(blocks, changePlanSQLBlock{Position: uint(len(blocks) + 1), DBConnectionID: item.DBConnectionID, DatabaseName: item.DatabaseName, SQLContent: item.SQLContent})
		}
	}
	if len(blocks) == 0 {
		changePlanError(w, http.StatusConflict, "continuation_empty", "change plan has no remaining items")
		return
	}
	jsonOK(w, map[string]any{"source_change_plan_id": plan.ID, "source_plan_no": plan.PlanNo, "title": plan.Title + " - continuation", "description": nullableStringValue(plan.Description), "sql_blocks": blocks})
}

func (h *ChangePlanHandler) Update(w http.ResponseWriter, r *http.Request) {
	if h.rejectCreationDisabled(w, r) {
		return
	}
	id, ok := changePlanID(w, r)
	if !ok {
		return
	}
	var req changePlanRequest
	if bindJSON(r, &req) != nil {
		changePlanError(w, http.StatusBadRequest, "invalid_request", "invalid request body")
		return
	}
	ownerID := middleware.UserIDFromCtx(r.Context())
	input := repository.ChangePlanCreateInput{Title: strings.TrimSpace(req.Title), Description: nullableStringValue(req.Description), PreviewHash: strings.TrimSpace(req.PreviewHash), SubmitterID: ownerID, Stages: req.Stages}
	preview, previewErr := h.buildPreview(r.Context(), ownerID, input)
	if previewErr != nil {
		changePlanError(w, previewErr.status, previewErr.code, previewErr.message)
		return
	}
	if preview.FullReviewStatus == "failed" {
		changePlanError(w, http.StatusUnprocessableEntity, "sql_review_failed", "change plan static review failed")
		return
	}
	if input.PreviewHash == "" || input.PreviewHash != preview.PreviewHash {
		changePlanError(w, http.StatusConflict, "preview_stale", "preview is stale")
		return
	}
	changed, err := h.plans.UpdateDraft(r.Context(), id, ownerID, preview.input)
	if err != nil {
		changePlanError(w, http.StatusInternalServerError, "change_plan_update_failed", "update change plan failed")
		return
	}
	if !changed {
		changePlanError(w, http.StatusConflict, "invalid_change_plan_transition", "only an owned draft can be updated")
		return
	}
	plan, _ := h.plans.GetOwnedByID(r.Context(), id, ownerID)
	jsonOK(w, plan)
}

func (h *ChangePlanHandler) Submit(w http.ResponseWriter, r *http.Request) {
	id, ok := changePlanID(w, r)
	if !ok {
		return
	}
	var req struct {
		PreviewHash string `json:"preview_hash"`
	}
	if bindJSON(r, &req) != nil || strings.TrimSpace(req.PreviewHash) == "" {
		changePlanError(w, http.StatusUnprocessableEntity, "preview_stale", "preview_hash is required")
		return
	}
	ownerID := middleware.UserIDFromCtx(r.Context())
	plan, err := h.plans.GetOwnedByID(r.Context(), id, ownerID)
	if err != nil {
		changePlanError(w, http.StatusInternalServerError, "change_plan_load_failed", "load change plan failed")
		return
	}
	if plan == nil {
		changePlanError(w, http.StatusNotFound, "change_plan_not_found", "change plan not found")
		return
	}
	requestHash := strings.TrimSpace(req.PreviewHash)
	if plan.Status == model.ChangePlanStatusActive && plan.PreviewHash != nil && *plan.PreviewHash == requestHash {
		jsonOK(w, plan)
		return
	}
	if h.rejectCreationDisabled(w, r) {
		return
	}
	preview, previewErr := h.buildPreview(r.Context(), ownerID, changePlanInputFromModel(plan))
	if previewErr != nil {
		changePlanError(w, previewErr.status, previewErr.code, previewErr.message)
		return
	}
	if plan.PreviewHash == nil || *plan.PreviewHash != preview.PreviewHash || requestHash != preview.PreviewHash {
		changePlanError(w, http.StatusConflict, "preview_stale", "preview is stale or plan cannot be submitted")
		return
	}
	inputs, prepareErr := h.changePlanTicketInputs(r.Context(), plan, preview)
	if prepareErr != nil {
		changePlanError(w, http.StatusUnprocessableEntity, "change_plan_ticket_prepare_failed", prepareErr.Error())
		return
	}
	changed, created, err := h.plans.SubmitWithTickets(r.Context(), id, ownerID, requestHash, inputs)
	if err != nil {
		changePlanError(w, http.StatusInternalServerError, "change_plan_submit_failed", "submit change plan failed")
		return
	}
	plan, err = h.plans.GetOwnedByID(r.Context(), id, ownerID)
	if err != nil {
		changePlanError(w, http.StatusInternalServerError, "change_plan_load_failed", "load change plan failed")
		return
	}
	if plan == nil {
		changePlanError(w, http.StatusNotFound, "change_plan_not_found", "change plan not found")
		return
	}
	if !changed && !(plan.Status == model.ChangePlanStatusActive && plan.PreviewHash != nil && *plan.PreviewHash == strings.TrimSpace(req.PreviewHash)) {
		changePlanError(w, http.StatusConflict, "preview_stale", "preview is stale or plan cannot be submitted")
		return
	}
	if changed {
		h.log(r, plan, "change_plan_submit")
		h.afterChangePlanTicketsCommitted(r.Context(), created, ownerID, middleware.UsernameFromCtx(r.Context()), clientIP(r))
	}
	jsonOK(w, plan)
}

func (h *ChangePlanHandler) changePlanTicketInputs(ctx context.Context, plan *model.ChangePlan, preview *changePlanPreviewResult) ([]repository.ChangePlanTicketInput, error) {
	if h.tickets == nil || len(plan.Stages) != len(preview.Stages) {
		return nil, fmt.Errorf("change plan ticket service is unavailable")
	}
	inputs := make([]repository.ChangePlanTicketInput, 0)
	for stageIndex := range plan.Stages {
		if len(plan.Stages[stageIndex].Items) != len(preview.Stages[stageIndex].Items) {
			return nil, fmt.Errorf("change plan preview no longer matches items")
		}
		for itemIndex := range plan.Stages[stageIndex].Items {
			item := plan.Stages[stageIndex].Items[itemIndex]
			previewItem := preview.Stages[stageIndex].Items[itemIndex]
			connectionID, database := item.DBConnectionID, item.DatabaseName
			ticket := model.Ticket{Title: item.Title, Description: item.Description, SQLContent: item.SQLContent, TicketType: item.TicketType, DBConnectionID: &connectionID, DatabaseName: &database, SubmitterID: plan.SubmitterID, SourceChangePlanItemID: &item.ID}
			resolution, err := resolveTicketWorkflow(ctx, h.tickets.settings, h.tickets.users, &ticket)
			if err != nil {
				return nil, fmt.Errorf("resolve workflow for item %d: %w", item.Position, err)
			}
			status := model.TicketStatusPendingReview
			if resolution == nil || resolution.ErrorCode != "" {
				status = model.TicketStatusNeedsAdminAttention
			} else if !resolution.ApprovalEnabled {
				status = model.TicketStatusPendingExecution
			}
			reviews := make([]model.TicketReviewResult, 0, len(previewItem.Statements))
			for _, statement := range previewItem.Statements {
				reviewStatus, err := changePlanTicketReviewStatus(statement.Status)
				if err != nil {
					return nil, fmt.Errorf("convert review status for item %d statement %d: %w", item.Position, statement.Seq, err)
				}
				tables := make(model.TicketReviewTables, 0, len(statement.Tables))
				for _, table := range statement.Tables {
					tables = append(tables, model.TicketReviewTable{DatabaseName: table.DatabaseName, SchemaName: table.SchemaName, TableName: table.TableName, RowCount: table.RowCount, DataSizeBytes: table.DataSizeBytes})
				}
				reviews = append(reviews, model.TicketReviewResult{Seq: statement.Seq, SQLStmt: statement.RawSQL, StatementKind: stringPtr(string(statement.Kind)), Tables: tables, ScanRows: pointerInt64Value(statement.ScanRows), Status: reviewStatus, Message: statement.Message, ValidationMethod: stringPtr(string(statement.ReviewMode))})
			}
			inputs = append(inputs, repository.ChangePlanTicketInput{ItemID: item.ID, Ticket: ticket, ReviewResults: reviews, Workflow: resolution, InitialStatus: status})
		}
	}
	return inputs, nil
}

func changePlanTicketReviewStatus(status string) (string, error) {
	switch status {
	case "pass", "passed":
		return "pass", nil
	case "warn", "warning":
		return "warn", nil
	case "error", "failed":
		return "error", nil
	default:
		return "", fmt.Errorf("unsupported status %q", status)
	}
}

func pointerInt64Value(value *int64) int64 {
	if value == nil {
		return 0
	}
	return *value
}

func (h *ChangePlanHandler) afterChangePlanTicketsCommitted(ctx context.Context, tickets []model.Ticket, actorID uint64, actorName, ipAddress string) {
	if h.tickets == nil {
		return
	}
	for i := range tickets {
		ticket := &tickets[i]
		h.tickets.audit.Log(ctx, repository.AuditEntry{ActorID: &actorID, ActorName: actorName, ActionType: "ticket_submit", ResourceType: "ticket", ResourceID: &ticket.ID, Details: h.tickets.ticketAuditDetails(ctx, ticket, nil), IPAddress: ipAddress})
		switch ticket.Status {
		case model.TicketStatusPendingReview:
			h.tickets.dispatchTicketNotification(ctx, ticket, ticketEventPendingReview, &actorID, "提交人已送出工單，等待 reviewer 處理。")
		case model.TicketStatusPendingExecution:
			h.tickets.dispatchTicketNotification(ctx, ticket, ticketEventPendingExecution, &actorID, "Workflow Rule 設定為免審批，工單已進入待執行隊列。")
		case model.TicketStatusNeedsAdminAttention:
			h.tickets.dispatchTicketNotification(ctx, ticket, ticketEventNeedsAdmin, &actorID, "Workflow Rule 無法解析，請管理員處理。")
		}
		h.tickets.publishTicketUpdateByID(ctx, ticket.ID, ticket, &actorID)
	}
}

func (h *ChangePlanHandler) Cancel(w http.ResponseWriter, r *http.Request) {
	h.Withdraw(w, r)
}

func (h *ChangePlanHandler) Withdraw(w http.ResponseWriter, r *http.Request) {
	plan, ok := h.ownedPlan(w, r)
	if !ok {
		return
	}
	result, err := h.plans.Terminalize(r.Context(), repository.ChangePlanTerminalizeInput{PlanID: plan.ID, TargetStatus: model.ChangePlanStatusWithdrawn})
	if errors.Is(err, repository.ErrChangePlanExecutingChild) || errors.Is(err, repository.ErrChangePlanTerminalConflict) {
		changePlanError(w, http.StatusConflict, "invalid_change_plan_transition", "change plan cannot be withdrawn")
		return
	}
	if err != nil {
		changePlanError(w, http.StatusInternalServerError, "change_plan_withdraw_failed", "withdraw change plan failed")
		return
	}
	if h.tickets != nil {
		h.tickets.syncChangePlanTerminalizedTickets(r.Context(), result)
		h.tickets.publishChangePlanUpdate(r.Context(), plan.ID, plan.SubmitterID)
	}
	updated, _ := h.plans.GetOwnedByID(r.Context(), plan.ID, plan.SubmitterID)
	h.log(r, updated, "change_plan_withdraw")
	jsonOK(w, updated)
}

func (h *ChangePlanHandler) Retry(w http.ResponseWriter, r *http.Request) {
	id, ok := changePlanID(w, r)
	if !ok {
		return
	}
	allowed, err := h.canViewFullQueue(r.Context(), middleware.UserIDFromCtx(r.Context()))
	if err != nil {
		changePlanError(w, http.StatusInternalServerError, "change_plan_access_check_failed", "check change plan access failed")
		return
	}
	if !allowed {
		changePlanError(w, http.StatusForbidden, "change_plan_retry_forbidden", "admin or DBA access is required")
		return
	}
	plan, err := h.plans.GetByID(r.Context(), id)
	if err != nil || plan == nil {
		changePlanError(w, http.StatusNotFound, "change_plan_not_found", "change plan not found")
		return
	}
	stage := currentChangePlanStage(plan)
	if plan.Status != model.ChangePlanStatusNeedsAdminAttention || stage == nil {
		changePlanError(w, http.StatusConflict, "invalid_change_plan_transition", "only a change plan needing admin attention can be retried")
		return
	}
	if !h.changePlanRetryBlockerResolved(r.Context(), plan, stage) {
		changePlanError(w, http.StatusConflict, "change_plan_blocker_unresolved", "change plan blocker is not resolved")
		return
	}
	changed, err := h.plans.RetryNeedsAdminAttention(r.Context(), plan.ID, stage.ID)
	if err != nil || !changed {
		changePlanError(w, http.StatusConflict, "invalid_change_plan_transition", "change plan cannot be retried")
		return
	}
	if h.tickets != nil {
		h.tickets.publishChangePlanUpdate(r.Context(), plan.ID, plan.SubmitterID)
	}
	updated, _ := h.plans.GetByID(r.Context(), plan.ID)
	h.log(r, updated, "change_plan_retry")
	jsonOK(w, updated)
}

func (h *ChangePlanHandler) changePlanRetryBlockerResolved(ctx context.Context, plan *model.ChangePlan, stage *model.ChangePlanStage) bool {
	if h.getUser == nil || h.getPermissions == nil {
		return false
	}
	user, err := h.getUser(ctx, plan.SubmitterID)
	if err != nil || user == nil || !user.IsActive {
		return false
	}
	permissions, err := h.getPermissions(ctx, plan.SubmitterID)
	if err != nil || !changePlanHasPermission(permissions, "tickets.apply") {
		return false
	}
	for _, item := range stage.Items {
		if item.ChildTicketStatus != nil && *item.ChildTicketStatus == model.TicketStatusNeedsAdminAttention {
			return false
		}
		allowed, err := h.canAccess(ctx, plan.SubmitterID, item.DBConnectionID)
		if err != nil || !allowed {
			return false
		}
	}
	return true
}

func (h *ChangePlanHandler) ownedPlan(w http.ResponseWriter, r *http.Request) (*model.ChangePlan, bool) {
	id, ok := changePlanID(w, r)
	if !ok {
		return nil, false
	}
	plan, err := h.plans.GetOwnedByID(r.Context(), id, middleware.UserIDFromCtx(r.Context()))
	if err != nil {
		changePlanError(w, http.StatusInternalServerError, "change_plan_load_failed", "load change plan failed")
		return nil, false
	}
	if plan == nil {
		changePlanError(w, http.StatusNotFound, "change_plan_not_found", "change plan not found")
		return nil, false
	}
	return plan, true
}

func changePlanID(w http.ResponseWriter, r *http.Request) (uint64, bool) {
	id, err := strconv.ParseUint(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id == 0 {
		changePlanError(w, http.StatusBadRequest, "invalid_change_plan_id", "invalid change plan id")
		return 0, false
	}
	return id, true
}
func changePlanError(w http.ResponseWriter, status int, code, message string, blockPosition ...uint) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	body := map[string]any{"code": code, "error": message}
	if len(blockPosition) > 0 && blockPosition[0] > 0 {
		body["block_position"] = blockPosition[0]
	}
	_ = json.NewEncoder(w).Encode(body)
}
func (h *ChangePlanHandler) log(r *http.Request, plan *model.ChangePlan, action string) {
	if h.audit == nil || plan == nil {
		return
	}
	actorID := middleware.UserIDFromCtx(r.Context())
	_ = h.audit(r.Context(), repository.AuditEntry{ActorID: &actorID, ActorName: middleware.UsernameFromCtx(r.Context()), ActionType: action, ResourceType: "change_plan", ResourceID: &plan.ID, IPAddress: clientIP(r)})
}
