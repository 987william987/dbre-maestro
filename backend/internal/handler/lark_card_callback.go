package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"

	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/notification"
	"github.com/go-chi/chi/v5"
)

type larkCardActionRequest struct {
	Action    string
	Ticket    string
	OpenID    string
	UnionID   string
	CardStage string
	Handled   bool
	// PrecheckAt is the unix time of the pre-flight check a "仍要執行" button was rendered for.
	PrecheckAt string
	// ExecutionID and RunVersion identify the statement (and the tool run as the card showed it) for
	// pause / resume / cancel / retry. They are references only: the server checks them against the ticket.
	ExecutionID uint64
	RunVersion  uint64
	// PatternHash, Status and Option are only used by slow_query_status actions.
	// Buttons carry status in value; overflow menus send the chosen option instead.
	PatternHash string
	Status      string
	Option      string
}

// larkCardActionMissingTarget reports whether a card action lacks the target it
// needs: ticket actions need a ticket, slow query actions carry their own target.
func larkCardActionMissingTarget(action larkCardActionRequest) bool {
	if action.Action == "" {
		return true
	}
	return action.Action != larkSlowQueryActionStatus && action.Ticket == ""
}

func (h *TicketHandler) LarkCardCallback(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid callback body")
		return
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid callback json")
		return
	}
	if challenge, _ := payload["challenge"].(string); challenge != "" {
		if !h.verifyLarkCardToken(r.Context(), payload) {
			jsonErr(w, http.StatusForbidden, "invalid lark callback token")
			return
		}
		jsonOK(w, map[string]string{"challenge": challenge})
		return
	}
	if !h.verifyLarkCardToken(r.Context(), payload) {
		jsonErr(w, http.StatusForbidden, "invalid lark callback token")
		return
	}

	actionReq := parseLarkCardAction(payload)
	if larkCardActionMissingTarget(actionReq) {
		jsonErr(w, http.StatusBadRequest, "invalid lark card action")
		return
	}
	resp, err := h.HandleLarkCardAction(r.Context(), actionReq)
	if err != nil {
		jsonOK(w, resp)
		return
	}
	jsonOK(w, resp)
}

func (h *TicketHandler) HandleLarkCardAction(ctx context.Context, actionReq larkCardActionRequest) (map[string]any, error) {
	if actionReq.Action == larkSlowQueryActionStatus {
		return h.slowQuery.HandleLarkStatusAction(ctx, actionReq)
	}
	user, err := h.users.GetByLarkOperator(ctx, actionReq.OpenID, actionReq.UnionID)
	if err != nil {
		return larkCardToast("error", "resolve lark operator failed"), err
	}
	if user == nil {
		return larkCardToast("error", "User is not linked to DBRE Maestro."), fmt.Errorf("lark operator is not linked")
	}
	if !user.IsActive {
		return larkCardToast("error", "User is disabled."), fmt.Errorf("lark operator user is disabled")
	}

	if actionReq.Action == larkTicketActionViewDetails {
		resp, err := h.larkTicketDetailsResponse(ctx, actionReq, user.ID)
		if err != nil {
			return larkCardToast("error", err.Error()), err
		}
		return resp, nil
	}
	if actionReq.Action == larkTicketActionHideDetails || actionReq.Action == larkTicketActionRefresh {
		resp, err := h.larkTicketSummaryResponse(ctx, actionReq, user.ID)
		if err != nil {
			return larkCardToast("error", err.Error()), err
		}
		if actionReq.Action == larkTicketActionRefresh {
			resp["toast"] = map[string]string{"type": "success", "content": "已更新為最新狀態。"}
		}
		return resp, nil
	}

	if err := h.validateLarkTicketActionStage(ctx, actionReq); err != nil {
		return larkCardToast("error", err.Error()), err
	}
	if actionReq.Action == larkTicketActionExecute || actionReq.Action == larkTicketActionExecuteConfirmed {
		if resp, stop := h.larkCardDDLPrecheck(ctx, actionReq, user.ID, user.Username); stop {
			return resp, nil
		}
	}
	updated, err := h.executeLarkTicketAction(ctx, actionReq, user.ID, user.Username)
	if err != nil {
		return larkCardToast("error", err.Error()), err
	}
	resp := larkCardToast("success", "工單操作完成。")
	if updated != nil {
		// Confirming the plan leaves the ticket pending execution, so the card stays actionable.
		handled := actionReq.Action != larkTicketActionConfirmPlan || larkTicketCardContextHandled(updated, actionReq.CardStage, false)
		card := buildLarkTicketSummaryCard(ctx, h.dbConns, h.users, h.appBaseURL, updated, h.ticketStateLabel(updated.Status), actionReq.CardStage, handled)
		h.applyLarkExecutionState(ctx, updated, card, actionReq.CardStage, handled, false)
		h.applyLarkAccessReviewInfo(ctx, updated, card, false)
		if toast, ok := larkTicketActionToasts[actionReq.Action]; ok {
			resp = larkCardToast("success", toast)
		}
		resp["card"] = notification.BuildCardContent(*card)
	}
	return resp, nil
}

func (h *TicketHandler) larkTicketSummaryResponse(ctx context.Context, action larkCardActionRequest, userID uint64) (map[string]any, error) {
	permissions, err := h.users.GetEffectivePermissionKeys(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("load user permissions failed")
	}
	actionCtx := context.WithValue(ctx, middleware.CtxUserID, userID)
	actionCtx = context.WithValue(actionCtx, middleware.CtxPermissions, permissions)

	ticket, err := h.resolveTicketByRef(actionCtx, action.Ticket)
	if err != nil {
		return nil, fmt.Errorf("load ticket failed")
	}
	if ticket == nil {
		return nil, fmt.Errorf("ticket not found")
	}
	canView, err := h.canViewTicket(actionCtx, ticket, userID)
	if err != nil {
		return nil, fmt.Errorf("check ticket permission failed")
	}
	if !canView {
		return nil, fmt.Errorf("permission denied")
	}

	handled := larkTicketCardContextHandled(ticket, action.CardStage, action.Handled)
	card := buildLarkTicketSummaryCard(actionCtx, h.dbConns, h.users, h.appBaseURL, ticket, h.ticketStateLabel(ticket.Status), action.CardStage, handled)
	h.applyLarkExecutionState(actionCtx, ticket, card, action.CardStage, handled, false)
	h.applyLarkAccessReviewInfo(actionCtx, ticket, card, false)
	resp := larkCardToast("success", "工單詳情已收起。")
	if card != nil {
		resp["card"] = notification.BuildCardContent(*card)
	}
	return resp, nil
}

func (h *TicketHandler) larkTicketDetailsResponse(ctx context.Context, action larkCardActionRequest, userID uint64) (map[string]any, error) {
	permissions, err := h.users.GetEffectivePermissionKeys(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("load user permissions failed")
	}
	actionCtx := context.WithValue(ctx, middleware.CtxUserID, userID)
	actionCtx = context.WithValue(actionCtx, middleware.CtxPermissions, permissions)

	ticket, err := h.resolveTicketByRef(actionCtx, action.Ticket)
	if err != nil {
		return nil, fmt.Errorf("load ticket failed")
	}
	if ticket == nil {
		return nil, fmt.Errorf("ticket not found")
	}
	canView, err := h.canViewTicket(actionCtx, ticket, userID)
	if err != nil {
		return nil, fmt.Errorf("check ticket permission failed")
	}
	if !canView {
		return nil, fmt.Errorf("permission denied")
	}
	handled := larkTicketCardContextHandled(ticket, action.CardStage, action.Handled)
	var queryAccessItems []model.QueryAccessTicketItem
	if ticket.TicketType == model.TicketTypeQueryAccess {
		queryAccessItems = h.mustListQueryAccessItems(actionCtx, ticket.ID)
	}
	card := buildLarkTicketDetailCard(actionCtx, h.dbConns, h.users, h.appBaseURL, ticket, h.ticketStateLabel(ticket.Status), action.CardStage, handled, queryAccessItems)
	// The expanded card keeps the same plan / progress section and buttons as the summary card.
	h.applyLarkExecutionState(actionCtx, ticket, card, action.CardStage, handled, true)
	h.applyLarkAccessReviewInfo(actionCtx, ticket, card, true)
	resp := larkCardToast("success", "工單詳情已載入。")
	if card != nil {
		resp["card"] = notification.BuildCardContent(*card)
	}
	return resp, nil
}

func (h *TicketHandler) validateLarkTicketActionStage(ctx context.Context, action larkCardActionRequest) error {
	ticket, err := h.resolveTicketByRef(ctx, action.Ticket)
	if err != nil {
		return fmt.Errorf("load ticket failed")
	}
	if ticket == nil {
		return fmt.Errorf("ticket not found")
	}
	return validateLarkTicketActionStageForTicket(ticket, action)
}

func validateLarkTicketActionStageForTicket(ticket *model.Ticket, action larkCardActionRequest) error {
	if ticket == nil {
		return fmt.Errorf("ticket not found")
	}
	switch action.Action {
	case larkTicketActionApprove:
		if normalizeLarkTicketCardStage(action.CardStage) != larkTicketCardStageReview || ticket.Status != model.TicketStatusPendingReview {
			return fmt.Errorf("ticket is no longer pending review")
		}
	case larkTicketActionExecute, larkTicketActionExecuteConfirmed, larkTicketActionConfirmPlan:
		if normalizeLarkTicketCardStage(action.CardStage) != larkTicketCardStageExecution || ticket.Status != model.TicketStatusPendingExecution {
			return fmt.Errorf("ticket is no longer pending execution")
		}
	case larkTicketActionStmtPause, larkTicketActionStmtResume, larkTicketActionStmtCancel:
		if normalizeLarkTicketCardStage(action.CardStage) != larkTicketCardStageExecution || ticket.Status != model.TicketStatusExecuting {
			return fmt.Errorf("工單已不在執行中，無法操作；請按「重新整理」或到平台查看最新狀態")
		}
	case larkTicketActionStmtRetry, larkTicketActionStmtRetryDryRun:
		if normalizeLarkTicketCardStage(action.CardStage) != larkTicketCardStageExecution || (ticket.Status != model.TicketStatusFailed && ticket.Status != model.TicketStatusExecuting) {
			return fmt.Errorf("這一句已無法重試；請到平台查看最新狀態")
		}
	case larkTicketActionReject:
		switch normalizeLarkTicketCardStage(action.CardStage) {
		case larkTicketCardStageReview:
			if ticket.Status != model.TicketStatusPendingReview {
				return fmt.Errorf("ticket is no longer pending review")
			}
		case larkTicketCardStageExecution:
			if ticket.Status != model.TicketStatusPendingExecution {
				return fmt.Errorf("ticket is no longer pending execution")
			}
		default:
			return fmt.Errorf("ticket action is no longer available")
		}
	}
	return nil
}

func (h *TicketHandler) verifyLarkCardToken(ctx context.Context, payload map[string]any) bool {
	if h == nil || h.settings == nil {
		return false
	}
	settings, err := h.settings.Get(ctx)
	if err != nil || settings == nil || !settings.LarkInteractiveCardsEnabled || !settings.LarkCardVerificationTokenConfigured {
		return false
	}
	expected, err := h.settings.GetLarkCardVerificationToken(ctx)
	if err != nil || strings.TrimSpace(expected) == "" {
		return false
	}
	actual := larkFirstNonEmptyString(
		stringAt(payload, "token"),
		stringAt(mapAt(payload, "header"), "token"),
		stringAt(mapAt(payload, "event"), "token"),
	)
	return strings.TrimSpace(actual) == strings.TrimSpace(expected)
}

func parseLarkCardAction(payload map[string]any) larkCardActionRequest {
	event := mapAt(payload, "event")
	action := mapAt(event, "action")
	if len(action) == 0 {
		action = mapAt(payload, "action")
	}
	value := mapAt(action, "value")
	operator := mapAt(event, "operator")
	if len(operator) == 0 {
		operator = mapAt(payload, "operator")
	}

	ticket := larkFirstNonEmptyString(
		stringAt(value, "ticket_no"),
		stringAt(value, "ticket_id"),
		stringAt(action, "ticket_no"),
		stringAt(payload, "ticket_no"),
	)
	return larkCardActionRequest{
		Action:      larkFirstNonEmptyString(stringAt(value, "action"), stringAt(action, "action"), stringAt(payload, "action")),
		Ticket:      ticket,
		PrecheckAt:  stringAt(value, "precheck_at"),
		ExecutionID: uintFromAny(value["execution_id"]),
		RunVersion:  uintFromAny(value["run_version"]),
		CardStage: larkFirstNonEmptyString(
			stringAt(value, "card_stage"),
			stringAt(action, "card_stage"),
			stringAt(payload, "card_stage"),
		),
		Handled:     boolAt(value, "handled") || boolAt(action, "handled") || boolAt(payload, "handled"),
		PatternHash: stringAt(value, "pattern_hash"),
		Status:      stringAt(value, "status"),
		Option:      stringAt(action, "option"),
		OpenID: larkFirstNonEmptyString(
			stringAt(operator, "open_id"),
			stringAt(operator, "open_id_v2"),
			stringAt(event, "open_id"),
			stringAt(payload, "open_id"),
		),
		UnionID: larkFirstNonEmptyString(
			stringAt(operator, "union_id"),
			stringAt(event, "union_id"),
			stringAt(payload, "union_id"),
		),
	}
}

func (h *TicketHandler) executeLarkTicketAction(ctx context.Context, action larkCardActionRequest, userID uint64, username string) (*model.Ticket, error) {
	permissions, err := h.users.GetEffectivePermissionKeys(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("load user permissions failed")
	}
	actionCtx := context.WithValue(ctx, middleware.CtxUserID, userID)
	actionCtx = context.WithValue(actionCtx, middleware.CtxUsername, username)
	actionCtx = context.WithValue(actionCtx, middleware.CtxPermissions, permissions)

	var body string
	var handlerFunc http.HandlerFunc
	switch action.Action {
	case larkTicketActionApprove:
		body = fmt.Sprintf(`{"comment":%q}`, username+" 經由 Lark app 觸發審批")
		handlerFunc = h.Approve
	case larkTicketActionReject:
		body = fmt.Sprintf(`{"reason":%q}`, username+" 經由 Lark app 觸發拒絕")
		handlerFunc = h.Reject
	case larkTicketActionExecute:
		body = fmt.Sprintf(`{"comment":%q}`, username+" 經由 Lark app 觸發執行")
		handlerFunc = h.Execute
	case larkTicketActionExecuteConfirmed:
		body = fmt.Sprintf(`{"comment":%q}`, username+" 經由 Lark app 觸發執行（執行前檢查有警告，仍要執行）")
		handlerFunc = h.Execute
	case larkTicketActionConfirmPlan:
		body = `{}`
		handlerFunc = h.ConfirmExecutionPlan
	case larkTicketActionStmtPause:
		body = fmt.Sprintf(`{"version":%d}`, action.RunVersion)
		handlerFunc = h.PauseOnlineDDL
	case larkTicketActionStmtResume:
		body = fmt.Sprintf(`{"version":%d}`, action.RunVersion)
		handlerFunc = h.ResumeOnlineDDL
	case larkTicketActionStmtCancel:
		body = fmt.Sprintf(`{"version":%d}`, action.RunVersion)
		handlerFunc = h.CancelOnlineDDL
	case larkTicketActionStmtRetry:
		if err := h.larkCardRetryLockWaitGuard(actionCtx, action, userID); err != nil {
			return nil, err
		}
		handlerFunc = h.RetryStatementLockWait
	case larkTicketActionStmtRetryDryRun:
		body = `{}`
		handlerFunc = h.RetryStatement
	default:
		return nil, fmt.Errorf("unsupported lark ticket action")
	}

	req := httptest.NewRequest(http.MethodPost, "/api/tickets/"+action.Ticket+"/"+action.Action, bytes.NewBufferString(body))
	req = req.WithContext(actionCtx)
	req.Header.Set("Content-Type", "application/json")
	routeCtx := chi.NewRouteContext()
	routeCtx.URLParams.Add("id", action.Ticket)
	if isLarkStatementAction(action.Action) {
		routeCtx.URLParams.Add("executionID", strconv.FormatUint(action.ExecutionID, 10))
	}
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, routeCtx))
	rec := httptest.NewRecorder()
	handlerFunc(rec, req)
	if rec.Code >= 200 && rec.Code < 300 {
		updated, _ := h.resolveTicketByRef(ctx, action.Ticket)
		return updated, nil
	}
	return nil, errors.New(readHandlerError(rec.Body.String(), rec.Code))
}

func (h *TicketHandler) resolveTicketByRef(ctx context.Context, ref string) (*model.Ticket, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" || h.tickets == nil {
		return nil, nil
	}
	if id, err := strconv.ParseUint(ref, 10, 64); err == nil && id > 0 {
		return h.tickets.GetByID(ctx, id)
	}
	return h.tickets.GetByTicketNo(ctx, ref)
}

func larkCardToast(tone string, content string) map[string]any {
	return map[string]any{
		"toast": map[string]string{
			"type":    tone,
			"content": content,
		},
	}
}

func readHandlerError(body string, status int) string {
	var payload map[string]string
	if err := json.Unmarshal([]byte(body), &payload); err == nil {
		if msg := strings.TrimSpace(payload["error"]); msg != "" {
			return msg
		}
	}
	return "ticket action failed: " + strconv.Itoa(status)
}

func mapAt(values map[string]any, key string) map[string]any {
	if values == nil {
		return nil
	}
	item, _ := values[key].(map[string]any)
	return item
}

func stringAt(values map[string]any, key string) string {
	if values == nil {
		return ""
	}
	item := values[key]
	switch value := item.(type) {
	case string:
		return strings.TrimSpace(value)
	case float64:
		if value == float64(uint64(value)) {
			return strconv.FormatUint(uint64(value), 10)
		}
	}
	return ""
}

func boolAt(values map[string]any, key string) bool {
	if values == nil {
		return false
	}
	item := values[key]
	switch value := item.(type) {
	case bool:
		return value
	case string:
		return strings.EqualFold(strings.TrimSpace(value), "true")
	}
	return false
}

func larkFirstNonEmptyString(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// larkTicketActionToasts tells the executor what a card action did when the default "done" is not enough.
var larkTicketActionToasts = map[string]string{
	larkTicketActionConfirmPlan:     "計畫已確認；需要 Dry-run 的語句會在背景執行，完成後卡片會更新。",
	larkTicketActionStmtPause:       "已要求暫停，工具會在目前這一批資料複製完後停下。",
	larkTicketActionStmtResume:      "已恢復執行。",
	larkTicketActionStmtCancel:      "已要求取消；結果確認後卡片會更新。",
	larkTicketActionStmtRetry:       "已重新執行這一句；成功後會自動接續剩下的語句。",
	larkTicketActionStmtRetryDryRun: "已重試這一句：會先重新跑 Dry-run，通過後執行；整單執行會接著跑剩下的語句。",
}

func uintFromAny(value any) uint64 {
	switch v := value.(type) {
	case float64:
		if v > 0 {
			return uint64(v)
		}
	case int:
		if v > 0 {
			return uint64(v)
		}
	case int64:
		if v > 0 {
			return uint64(v)
		}
	case uint64:
		return v
	case json.Number:
		if parsed, err := v.Int64(); err == nil && parsed > 0 {
			return uint64(parsed)
		}
	case string:
		if parsed, err := strconv.ParseUint(strings.TrimSpace(v), 10, 64); err == nil {
			return parsed
		}
	}
	return 0
}

// larkCardRetryLockWaitGuard looks for lock holders before a card retries a statement that hit lock_wait_timeout,
// so the retry does not just queue behind the transaction that blocked the first attempt. Only someone who may
// retry is checked (the target database is not queried for anyone else; RetryStatementLockWait then refuses
// them). The card retries only on a clear result: a warning, or a check that could not finish, is sent to the
// platform, where the result is shown and the executor can still choose to retry, as with Execute.
func (h *TicketHandler) larkCardRetryLockWaitGuard(actionCtx context.Context, action larkCardActionRequest, userID uint64) error {
	ticket, _ := h.resolveTicketByRef(actionCtx, action.Ticket)
	if ticket == nil {
		return nil // RetryStatementLockWait reports a missing ticket itself.
	}
	if allowed, err := h.canExecuteTicket(actionCtx, ticket, userID); err != nil || !allowed {
		return nil
	}
	result, _, checkErr := h.computeDDLPrecheck(actionCtx, ticket, action.ExecutionID, larkCardDDLPrecheckTimeout)
	return larkCardRetryLockWaitRefusal(result, checkErr)
}

// larkCardRetryLockWaitRefusal: nil lets the card retry (no lock holder, or a database without a pre-flight
// check, as Execute does); otherwise the reason to go to the platform.
func larkCardRetryLockWaitRefusal(result ddlPrecheckResult, checkErr error) error {
	if !larkCardPrecheckNeedsConfirm(result, checkErr) {
		return nil
	}
	if checkErr == nil && result.Status == ddlPrecheckStatusWarning {
		return fmt.Errorf("目標表仍有 MDL 持有者或長交易，現在重試很可能再次等鎖逾時。請到平台查看是誰持有鎖，處理後再重試（平台上也可以選擇仍要重試）")
	}
	return fmt.Errorf("無法確認目標表上是否有鎖（執行前檢查沒有完成），現在重試可能再次等鎖逾時。請到平台重試：平台會顯示檢查結果，也可以選擇仍要重試")
}
