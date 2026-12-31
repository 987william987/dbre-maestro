package handler

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/notification"
	"github.com/dbre-maestro/maestro/internal/repository"
)

const (
	larkTicketActionApprove     = "ticket_approve"
	larkTicketActionReject      = "ticket_reject"
	larkTicketActionExecute     = "ticket_execute"
	larkTicketActionViewDetails = "ticket_view_details"
	larkTicketActionHideDetails = "ticket_hide_details"

	larkTicketCardStageReview    = "review"
	larkTicketCardStageExecution = "execution"
	larkTicketCardStageResult    = "result"
)

func buildLarkTicketCard(
	ctx context.Context,
	settingsRepo *repository.SettingsRepo,
	dbConns *repository.DBConnectionRepo,
	users *repository.UserRepo,
	appBaseURL string,
	ticket *model.Ticket,
	title string,
	notifType string,
	statusLabel string,
) *notification.Card {
	if ticket == nil || settingsRepo == nil {
		return nil
	}
	settings, err := settingsRepo.Get(ctx)
	if err != nil || settings == nil {
		return nil
	}
	if !settings.LarkInteractiveCardsEnabled ||
		strings.TrimSpace(settings.LarkAppID) == "" ||
		!settings.LarkAppSecretConfigured ||
		(settings.LarkCardCallbackMode != "long_connection" && !settings.LarkCardVerificationTokenConfigured) {
		return nil
	}

	fields := []notification.CardField{
		{Label: "工單號", Value: ticket.TicketNo},
		{Label: "工單類型", Value: larkTicketTypeLabel(ticket.TicketType)},
		{Label: "目前狀態", Value: statusLabel},
	}
	if submitter := larkTicketSubmitterName(ctx, users, ticket); submitter != "" {
		fields = append(fields, notification.CardField{Label: "提交者", Value: submitter})
	}
	if ticket.DBConnectionID != nil && dbConns != nil {
		if conn, err := dbConns.GetAnyByID(ctx, *ticket.DBConnectionID); err == nil && conn != nil {
			fields = append(fields, notification.CardField{Label: "數據庫實例", Value: connectionDisplayName(conn.Name, conn.DeletedAt)})
		}
	}
	if ticket.DatabaseName != nil && strings.TrimSpace(*ticket.DatabaseName) != "" {
		fields = append(fields, notification.CardField{Label: "數據庫", Value: strings.TrimSpace(*ticket.DatabaseName)})
	}
	if ticket.SchemaName != nil && strings.TrimSpace(*ticket.SchemaName) != "" {
		fields = append(fields, notification.CardField{Label: "Schema", Value: strings.TrimSpace(*ticket.SchemaName)})
	}

	viewURL := ticketURL(appBaseURL, ticket.TicketNo)
	fields = appendLarkTicketLinkField(fields, viewURL)
	actions := buildLarkTicketCardActions(ticket, notifType)
	return &notification.Card{
		Title:    title,
		Template: larkTicketCardTemplate(notifType),
		Fields:   fields,
		Actions:  actions,
	}
}

func buildLarkTicketSummaryCard(
	ctx context.Context,
	dbConns *repository.DBConnectionRepo,
	users *repository.UserRepo,
	appBaseURL string,
	ticket *model.Ticket,
	statusLabel string,
	cardStage string,
	handled bool,
) *notification.Card {
	if ticket == nil {
		return nil
	}
	fields := buildLarkTicketSummaryFields(ctx, dbConns, users, appBaseURL, ticket, statusLabel)
	return &notification.Card{
		Title:    larkTicketSummaryTitleForCardContext(ticket.Status, cardStage, handled),
		Template: larkTicketCardTemplate(string(ticket.Status)),
		Fields:   fields,
		Actions:  buildLarkTicketCardActionsForCardContext(ticket, cardStage, handled, false),
	}
}

func buildLarkTicketSummaryFields(
	ctx context.Context,
	dbConns *repository.DBConnectionRepo,
	users *repository.UserRepo,
	appBaseURL string,
	ticket *model.Ticket,
	statusLabel string,
) []notification.CardField {
	fields := []notification.CardField{
		{Label: "工單號", Value: ticket.TicketNo},
		{Label: "工單類型", Value: larkTicketTypeLabel(ticket.TicketType)},
		{Label: "目前狀態", Value: statusLabel},
	}
	if submitter := larkTicketSubmitterName(ctx, users, ticket); submitter != "" {
		fields = append(fields, notification.CardField{Label: "提交者", Value: submitter})
	}
	if ticket.DBConnectionID != nil && dbConns != nil {
		if conn, err := dbConns.GetAnyByID(ctx, *ticket.DBConnectionID); err == nil && conn != nil {
			fields = append(fields, notification.CardField{Label: "數據庫實例", Value: connectionDisplayName(conn.Name, conn.DeletedAt)})
		}
	}
	if ticket.DatabaseName != nil && strings.TrimSpace(*ticket.DatabaseName) != "" {
		fields = append(fields, notification.CardField{Label: "數據庫", Value: strings.TrimSpace(*ticket.DatabaseName)})
	}
	if ticket.SchemaName != nil && strings.TrimSpace(*ticket.SchemaName) != "" {
		fields = append(fields, notification.CardField{Label: "Schema", Value: strings.TrimSpace(*ticket.SchemaName)})
	}
	return appendLarkTicketLinkField(fields, ticketURL(appBaseURL, ticket.TicketNo))
}

func larkTicketSummaryTitle(status model.TicketStatus) string {
	switch status {
	case model.TicketStatusPendingReview:
		return "工單待審核"
	case model.TicketStatusApproved, model.TicketStatusPendingExecution:
		return "工單待執行"
	case model.TicketStatusExecuting:
		return "工單執行中"
	case model.TicketStatusCompleted:
		return "工單已完成"
	case model.TicketStatusRejected:
		return "工單已拒絕"
	case model.TicketStatusFailed, model.TicketStatusStopped, model.TicketStatusInterrupted:
		return "工單失敗"
	default:
		return "工單狀態更新"
	}
}

func larkTicketSummaryTitleForCardContext(status model.TicketStatus, cardStage string, handled bool) string {
	if !handled {
		return larkTicketSummaryTitle(status)
	}
	switch normalizeLarkTicketCardStage(cardStage) {
	case larkTicketCardStageReview:
		if status == model.TicketStatusRejected {
			return "工單已拒絕"
		}
		return "審批已完成"
	case larkTicketCardStageExecution:
		switch status {
		case model.TicketStatusExecuting:
			return "工單執行中"
		case model.TicketStatusRejected:
			return "工單已拒絕"
		case model.TicketStatusFailed, model.TicketStatusStopped, model.TicketStatusInterrupted:
			return "工單失敗"
		case model.TicketStatusCompleted:
			return "工單已完成"
		default:
			return "執行操作已完成"
		}
	default:
		return larkTicketSummaryTitle(status)
	}
}

func (h *TicketHandler) queueLarkTicketCardSync(ticketID uint64) {
	if h == nil || h.notifRepo == nil || h.lark == nil || ticketID == 0 {
		return
	}
	go h.syncLarkTicketCardsByID(context.Background(), ticketID)
}

func (h *TicketHandler) syncLarkTicketCardsByID(ctx context.Context, ticketID uint64) {
	if h == nil || h.tickets == nil || h.notifRepo == nil || h.lark == nil {
		return
	}
	release := h.lockLarkTicketCardSync(ticketID)
	defer release()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	ticket, err := h.tickets.GetByID(ctx, ticketID)
	if err != nil || ticket == nil {
		if err != nil {
			slog.Warn("load ticket for lark card sync failed", "ticket_id", ticketID, "err", err)
		}
		return
	}
	// The same for every reviewer's card, so it is read once per sync and only when a card needs it.
	var accessReviewBlocks []string
	accessReviewLoaded := false
	for _, stage := range []string{larkTicketCardStageReview, larkTicketCardStageExecution} {
		renderState, statusLabel := larkTicketCardRenderState(stage, ticket.Status)
		if renderState == "" {
			continue
		}
		renderState = h.larkExecutionCardRenderState(ctx, ticket, stage, renderState)
		cards, err := h.notifRepo.ListLarkTicketCards(ctx, ticket.ID, stage)
		if err != nil {
			slog.Warn("list lark ticket cards failed", "ticket_id", ticket.ID, "stage", stage, "err", err)
			continue
		}
		seen := map[string]notification.SendResult{}
		for _, saved := range cards {
			if !larkTicketCardNeedsSync(saved, renderState) {
				continue
			}
			if larkTicketCardTooOldToUpdate(saved.CreatedAt, time.Now()) {
				// Lark only updates messages for 14 days. A card that still has something to show is sent
				// again as a new message, which then replaces the old one in the records.
				h.resendLarkTicketCard(ctx, ticket, saved, stage)
				continue
			}
			result, ok := seen[saved.MessageID]
			if !ok {
				handled := larkTicketCardContextHandled(ticket, stage, false)
				card := buildLarkTicketSummaryCard(ctx, h.dbConns, h.users, h.appBaseURL, ticket, statusLabel, stage, handled)
				h.applyLarkExecutionState(ctx, ticket, card, stage, handled, false)
				if !accessReviewLoaded {
					accessReviewBlocks, accessReviewLoaded = h.larkAccessReviewBlocksFor(ctx, ticket, false), true
				}
				card.MarkdownBlocks = append(card.MarkdownBlocks, accessReviewBlocks...)
				result = h.lark.UpdateMessage(ctx, saved.MessageID, *card)
				seen[saved.MessageID] = result
			}
			updateErr := result.Err
			if updateErr == nil && result.Attempts == 0 {
				updateErr = fmt.Errorf("lark card update skipped: %s", result.SkippedReason)
			}
			if err := h.notifRepo.RecordLarkTicketCardUpdate(ctx, saved.ID, renderState, updateErr); err != nil {
				slog.Warn("record lark ticket card update failed", "ticket_id", ticket.ID, "card_id", saved.ID, "err", err)
			}
			if updateErr != nil {
				slog.Warn("lark ticket card update failed", "ticket_id", ticket.ID, "stage", stage, "message_id", saved.MessageID, "err", updateErr)
			}
		}
	}
}

func (h *TicketHandler) lockLarkTicketCardSync(ticketID uint64) func() {
	h.larkCardSyncMu.Lock()
	lock := h.larkCardSyncLocks[ticketID]
	if lock == nil {
		lock = &ticketCardSyncLock{}
		h.larkCardSyncLocks[ticketID] = lock
	}
	lock.refs++
	h.larkCardSyncMu.Unlock()
	lock.mu.Lock()
	return func() {
		lock.mu.Unlock()
		h.larkCardSyncMu.Lock()
		lock.refs--
		if lock.refs == 0 {
			delete(h.larkCardSyncLocks, ticketID)
		}
		h.larkCardSyncMu.Unlock()
	}
}

func larkTicketCardRenderState(stage string, status model.TicketStatus) (string, string) {
	switch stage {
	case larkTicketCardStageReview:
		switch status {
		case model.TicketStatusPendingReview:
			return "pending_review", "待審核"
		case model.TicketStatusRejected:
			return "review_rejected", "已拒絕"
		case model.TicketStatusWithdrawn:
			return "review_withdrawn", "已收回"
		default:
			return "review_approved", "已審批"
		}
	case larkTicketCardStageExecution:
		switch status {
		case model.TicketStatusApproved, model.TicketStatusPendingExecution:
			return "pending_execution", "待執行"
		case model.TicketStatusExecuting:
			return "executing", "執行中"
		case model.TicketStatusCompleted:
			return "completed", "執行成功"
		case model.TicketStatusFailed, model.TicketStatusInterrupted:
			return "failed", "執行失敗"
		case model.TicketStatusStopped:
			return "stopped", "已停止"
		case model.TicketStatusRejected:
			return "execution_rejected", "已拒絕"
		default:
			return "", ""
		}
	default:
		return "", ""
	}
}

func buildLarkTicketCardActions(ticket *model.Ticket, notifType string) []notification.CardAction {
	baseValue := map[string]any{
		"ticket_id":  ticket.ID,
		"ticket_no":  ticket.TicketNo,
		"card_stage": larkTicketCardStageForNotification(notifType),
		"handled":    larkTicketCardHandledForNotification(notifType),
	}
	actions := []notification.CardAction{}
	if baseValue["card_stage"] == larkTicketCardStageReview && !baseValue["handled"].(bool) {
		actions = append(actions,
			notification.CardAction{Action: larkTicketActionApprove, Text: "Approve", Type: "primary", Value: baseValue},
			notification.CardAction{Action: larkTicketActionReject, Text: "Reject", Type: "danger", Value: baseValue},
		)
	}
	if baseValue["card_stage"] == larkTicketCardStageExecution && !baseValue["handled"].(bool) && isExecutableTicketType(ticket.TicketType) {
		actions = append(actions,
			notification.CardAction{Action: larkTicketActionExecute, Text: "Execute", Type: "primary", Value: baseValue},
			notification.CardAction{Action: larkTicketActionReject, Text: "Reject", Type: "danger", Value: baseValue},
		)
	}
	actions = append(actions, notification.CardAction{Action: larkTicketActionViewDetails, Text: "查看詳情", Type: "default", Value: baseValue})
	return actions
}

func buildLarkTicketCardActionsForCardContext(ticket *model.Ticket, cardStage string, handled bool, detailExpanded bool) []notification.CardAction {
	if ticket == nil {
		return nil
	}
	viewAction := larkTicketActionViewDetails
	viewText := "查看詳情"
	if detailExpanded {
		viewAction = larkTicketActionHideDetails
		viewText = "收起詳情"
	}
	switch normalizeLarkTicketCardStage(cardStage) {
	case larkTicketCardStageReview:
		return buildLarkTicketCardActionsWithView(ticket, "ticket_pending_review", handled, viewAction, viewText)
	case larkTicketCardStageExecution:
		return buildLarkTicketCardActionsWithView(ticket, "ticket_pending_execution", handled, viewAction, viewText)
	default:
		return buildLarkTicketCardActionsWithView(ticket, string(ticket.Status), true, viewAction, viewText)
	}
}

func buildLarkTicketCardActionsWithView(ticket *model.Ticket, notifType string, handled bool, viewAction string, viewText string) []notification.CardAction {
	if handled {
		return []notification.CardAction{
			{
				Action: viewAction,
				Text:   viewText,
				Type:   "default",
				Value:  larkTicketCardActionValue(ticket, larkTicketCardStageForNotification(notifType), true),
			},
		}
	}
	actions := buildLarkTicketCardActions(ticket, notifType)
	if len(actions) == 0 {
		return actions
	}
	last := len(actions) - 1
	if actions[last].Action == larkTicketActionViewDetails {
		actions[last].Action = viewAction
		actions[last].Text = viewText
		actions[last].Value = cloneLarkCardActionValue(actions[last].Value)
		actions[last].Value["handled"] = handled
	}
	return actions
}

func larkTicketCardActionValue(ticket *model.Ticket, cardStage string, handled bool) map[string]any {
	return map[string]any{
		"ticket_id":  ticket.ID,
		"ticket_no":  ticket.TicketNo,
		"card_stage": normalizeLarkTicketCardStage(cardStage),
		"handled":    handled,
	}
}

func larkTicketCardStageForNotification(notifType string) string {
	switch notifType {
	case "ticket_pending_review":
		return larkTicketCardStageReview
	case "ticket_pending_execution":
		return larkTicketCardStageExecution
	default:
		return larkTicketCardStageResult
	}
}

func larkTicketCardHandledForNotification(notifType string) bool {
	return larkTicketCardStageForNotification(notifType) == larkTicketCardStageResult
}

func larkTicketCardContextHandled(ticket *model.Ticket, cardStage string, handled bool) bool {
	if handled || ticket == nil {
		return true
	}
	switch normalizeLarkTicketCardStage(cardStage) {
	case larkTicketCardStageReview:
		return ticket.Status != model.TicketStatusPendingReview
	case larkTicketCardStageExecution:
		return ticket.Status != model.TicketStatusPendingExecution
	default:
		return true
	}
}

func normalizeLarkTicketCardStage(stage string) string {
	switch strings.TrimSpace(stage) {
	case larkTicketCardStageReview, "ticket_pending_review":
		return larkTicketCardStageReview
	case larkTicketCardStageExecution, "ticket_pending_execution":
		return larkTicketCardStageExecution
	default:
		return larkTicketCardStageResult
	}
}

func cloneLarkCardActionValue(value map[string]any) map[string]any {
	cloned := make(map[string]any, len(value))
	for key, item := range value {
		cloned[key] = item
	}
	return cloned
}

func buildLarkTicketDetailCard(
	ctx context.Context,
	dbConns *repository.DBConnectionRepo,
	users *repository.UserRepo,
	appBaseURL string,
	ticket *model.Ticket,
	statusLabel string,
	cardStage string,
	handled bool,
	queryAccessItems []model.QueryAccessTicketItem,
) *notification.Card {
	if ticket == nil {
		return nil
	}
	fields := []notification.CardField{
		{Label: "工單號", Value: ticket.TicketNo},
		{Label: "標題", Value: ticket.Title},
		{Label: "工單類型", Value: larkTicketTypeLabel(ticket.TicketType)},
		{Label: "目前狀態", Value: statusLabel},
	}
	if submitter := larkTicketSubmitterName(ctx, users, ticket); submitter != "" {
		fields = append(fields, notification.CardField{Label: "提交者", Value: submitter})
	}
	if ticket.DBConnectionID != nil && dbConns != nil {
		if conn, err := dbConns.GetAnyByID(ctx, *ticket.DBConnectionID); err == nil && conn != nil {
			fields = append(fields, notification.CardField{Label: "數據庫實例", Value: connectionDisplayName(conn.Name, conn.DeletedAt)})
		}
	}
	if ticket.DatabaseName != nil && strings.TrimSpace(*ticket.DatabaseName) != "" {
		fields = append(fields, notification.CardField{Label: "數據庫", Value: strings.TrimSpace(*ticket.DatabaseName)})
	}
	if ticket.SchemaName != nil && strings.TrimSpace(*ticket.SchemaName) != "" {
		fields = append(fields, notification.CardField{Label: "Schema", Value: strings.TrimSpace(*ticket.SchemaName)})
	}
	fields = appendLarkTicketLinkField(fields, ticketURL(appBaseURL, ticket.TicketNo))
	blocks := []string{}
	if ticket.Description != nil && strings.TrimSpace(*ticket.Description) != "" {
		blocks = append(blocks, "**說明**\n"+escapeLarkCardText(*ticket.Description))
	}
	if ticket.RejectionReason != nil && strings.TrimSpace(*ticket.RejectionReason) != "" {
		blocks = append(blocks, "**拒絕原因**\n"+escapeLarkCardText(*ticket.RejectionReason))
	}
	if ticket.TicketType == model.TicketTypeQueryAccess {
		// A query-access ticket has no SQL (only a placeholder); reviewers need the requested rules.
		blocks = append(blocks, larkQueryAccessRulesBlock(ticket, queryAccessItems))
	} else if strings.TrimSpace(ticket.SQLContent) != "" {
		blocks = append(blocks, larkTicketSQLBlockPrefix+"```sql\n"+larkCardCodeBlock(ticket.SQLContent, 3000)+"\n```")
	}
	return &notification.Card{
		Title:          "工單詳情",
		Template:       larkTicketCardTemplate(string(ticket.Status)),
		Fields:         fields,
		MarkdownBlocks: blocks,
		Actions:        buildLarkTicketCardActionsForCardContext(ticket, cardStage, handled, true),
	}
}

func larkTicketCardTemplate(notifType string) string {
	switch notifType {
	case "ticket_pending_review", "ticket_pending_execution":
		return "orange"
	case "ticket_execution_failed", "ticket_rejected":
		return "red"
	case "ticket_executed", "ticket_approved":
		return "green"
	case string(model.TicketStatusPendingReview), string(model.TicketStatusPendingExecution), string(model.TicketStatusExecuting):
		return "orange"
	case string(model.TicketStatusFailed), string(model.TicketStatusRejected), string(model.TicketStatusInterrupted):
		return "red"
	case string(model.TicketStatusCompleted), string(model.TicketStatusApproved):
		return "green"
	default:
		return "blue"
	}
}

func larkTicketTypeLabel(ticketType model.TicketType) string {
	switch ticketType {
	case model.TicketTypeDDL:
		return "DDL"
	case model.TicketTypeDML:
		return "DML"
	case model.TicketTypeRedisCommand:
		return "REDIS_COMMAND"
	case model.TicketTypeQueryAccess:
		return "QUERY_ACCESS"
	case model.TicketTypeSQLExport:
		return "SQL_EXPORT"
	case model.TicketTypeSensitiveQueryAccess:
		return "SENSITIVE_QUERY_ACCESS"
	default:
		return strings.ToUpper(string(ticketType))
	}
}

func ticketURL(appBaseURL string, ticketNo string) string {
	if strings.TrimSpace(ticketNo) == "" {
		return ""
	}
	path := fmt.Sprintf("/tickets/%s", ticketNo)
	base := strings.TrimRight(strings.TrimSpace(appBaseURL), "/")
	if base == "" {
		return path
	}
	return base + path
}

func appendLarkTicketLinkField(fields []notification.CardField, viewURL string) []notification.CardField {
	viewURL = strings.TrimSpace(viewURL)
	if viewURL == "" {
		return fields
	}
	return append(fields, notification.CardField{Label: "工單連結", Value: fmt.Sprintf("[%s](%s)", viewURL, larkCardMarkdownURL(viewURL))})
}

func larkTicketSubmitterName(ctx context.Context, users *repository.UserRepo, ticket *model.Ticket) string {
	if users == nil || ticket == nil || ticket.SubmitterID == 0 {
		return ""
	}
	user, err := users.GetByID(ctx, ticket.SubmitterID)
	if err != nil || user == nil {
		return ""
	}
	// A reviewer has to see that the person did not file this on the platform themselves.
	return strings.TrimSpace(user.Username) + submittedViaAgentNote(ctx, users, ticket)
}

func larkCardCodeBlock(value string, limit int) string {
	value = strings.TrimSpace(truncate(value, limit))
	value = strings.ReplaceAll(value, "```", "'''")
	return value
}

func larkCardMarkdownURL(value string) string {
	value = strings.TrimSpace(value)
	value = strings.ReplaceAll(value, ")", "%29")
	return value
}

func escapeLarkCardText(value string) string {
	value = truncate(strings.TrimSpace(value), 1000)
	value = strings.ReplaceAll(value, "\\", "\\\\")
	value = strings.ReplaceAll(value, "*", "\\*")
	value = strings.ReplaceAll(value, "`", "\\`")
	return value
}

// larkQueryAccessRulesBlock lists the requested query-access rules and duration for the detail card.
func larkQueryAccessRulesBlock(ticket *model.Ticket, items []model.QueryAccessTicketItem) string {
	lines := []string{"**申請規則**"}
	if ticket.ApprovedDurationMinutes != nil && *ticket.ApprovedDurationMinutes > 0 {
		lines[0] += "（存取期限：" + larkDurationLabel(*ticket.ApprovedDurationMinutes) + "）"
	}
	if len(items) == 0 {
		return lines[0] + "\n（無法載入規則，請開啟工單查看）"
	}
	for index, item := range items {
		effect := "允許"
		if item.Effect == model.QueryAccessEffectDeny {
			effect = "拒絕"
		}
		connection := strconv.FormatUint(item.ConnectionID, 10)
		if item.DBConnectionName != nil && strings.TrimSpace(*item.DBConnectionName) != "" {
			connection = connectionDisplayName(*item.DBConnectionName, item.DBConnectionDeletedAt)
		}
		database := item.DatabasePattern
		if database == "" {
			database = item.DatabaseName
		}
		if database == "*" {
			database = "全部資料庫"
		}
		table := item.TablePattern
		if table == "" && item.TableName != nil {
			table = *item.TableName
		}
		if table == "" || table == "*" {
			table = "全部資料表"
		}
		lines = append(lines, fmt.Sprintf("%d. %s %s / %s / %s", index+1, effect, escapeLarkCardText(connection), escapeLarkCardText(database), escapeLarkCardText(table)))
	}
	return strings.Join(lines, "\n")
}

// larkSensitiveColumnsLimit keeps a wide query from pushing the buttons off the card.
const larkSensitiveColumnsLimit = 20

// larkAccessReviewBlocks tells a reviewer why an access ticket was requested and, for sensitive access,
// which sensitive columns the query reads, so the request can be judged on the card itself.
// The detail card already shows a description that was filled in, so withDescription is false there; a missing
// description is noted on both cards, otherwise the note would disappear when the card is expanded.
func larkAccessReviewBlocks(ticket *model.Ticket, scopes []model.TicketScope, withDescription bool) []string {
	if ticket == nil || (ticket.TicketType != model.TicketTypeQueryAccess && ticket.TicketType != model.TicketTypeSensitiveQueryAccess) {
		return nil
	}
	blocks := []string{}
	if ticket.Description == nil || strings.TrimSpace(*ticket.Description) == "" {
		blocks = append(blocks, "**說明**\n（未填寫）")
	} else if withDescription {
		blocks = append(blocks, "**說明**\n"+escapeLarkCardText(*ticket.Description))
	}
	if ticket.TicketType != model.TicketTypeSensitiveQueryAccess {
		return blocks
	}
	lines := []string{"**命中敏感欄位**"}
	if ticket.ApprovedDurationMinutes != nil && *ticket.ApprovedDurationMinutes > 0 {
		lines[0] += "（存取期限：" + larkDurationLabel(*ticket.ApprovedDurationMinutes) + "）"
	}
	columns := []string{}
	seen := map[string]struct{}{}
	for _, scope := range scopes {
		if !scope.IsSensitive {
			continue
		}
		parts := []string{}
		for _, part := range []*string{scope.DatabaseName, scope.SchemaName, scope.TableName, &scope.ColumnName} {
			if part != nil && strings.TrimSpace(*part) != "" {
				parts = append(parts, strings.TrimSpace(*part))
			}
		}
		column := strings.Join(parts, ".")
		if _, ok := seen[column]; ok || column == "" {
			continue
		}
		seen[column] = struct{}{}
		columns = append(columns, column)
	}
	if len(columns) == 0 {
		return append(blocks, lines[0]+"\n（無法載入欄位，請開啟工單查看）")
	}
	for index, column := range columns {
		if index == larkSensitiveColumnsLimit {
			lines = append(lines, fmt.Sprintf("…另有 %d 個欄位，請開啟工單查看", len(columns)-larkSensitiveColumnsLimit))
			break
		}
		lines = append(lines, "- "+escapeLarkCardText(column))
	}
	return append(blocks, strings.Join(lines, "\n"))
}

// withLarkAccessReviewBlocks adds larkAccessReviewBlocks to the first card of a ticket whose scopes are at hand.
func withLarkAccessReviewBlocks(card *notification.Card, ticket *model.Ticket, scopes []model.TicketScope) *notification.Card {
	if card != nil {
		card.MarkdownBlocks = append(card.MarkdownBlocks, larkAccessReviewBlocks(ticket, scopes, true)...)
	}
	return card
}

// larkAccessReviewBlocksFor is larkAccessReviewBlocks for a saved ticket: it reads the ticket's scopes.
func (h *TicketHandler) larkAccessReviewBlocksFor(ctx context.Context, ticket *model.Ticket, expanded bool) []string {
	if h == nil || ticket == nil {
		return nil
	}
	var scopes []model.TicketScope
	if ticket.TicketType == model.TicketTypeSensitiveQueryAccess && h.tickets != nil {
		scopes, _ = h.tickets.ListScopes(ctx, ticket.ID)
	}
	return larkAccessReviewBlocks(ticket, scopes, !expanded)
}

// applyLarkAccessReviewInfo adds larkAccessReviewBlocks to a card of a saved access ticket.
func (h *TicketHandler) applyLarkAccessReviewInfo(ctx context.Context, ticket *model.Ticket, card *notification.Card, expanded bool) {
	if card == nil {
		return
	}
	card.MarkdownBlocks = append(card.MarkdownBlocks, h.larkAccessReviewBlocksFor(ctx, ticket, expanded)...)
}

func larkDurationLabel(minutes int) string {
	switch {
	case minutes%(24*60) == 0:
		return fmt.Sprintf("%d 天", minutes/(24*60))
	case minutes%60 == 0:
		return fmt.Sprintf("%d 小時", minutes/60)
	}
	return fmt.Sprintf("%d 分鐘", minutes)
}

// larkTicketCardUpdateWindow stays under Lark's 14 day limit for updating a sent message.
const larkTicketCardUpdateWindow = 13 * 24 * time.Hour

func larkTicketCardTooOldToUpdate(sentAt, now time.Time) bool {
	return !sentAt.IsZero() && now.Sub(sentAt) > larkTicketCardUpdateWindow
}

// larkTicketCardReplaced marks a card older than Lark's 14-day update window that was sent again as a new card
// (or retired because the ticket is finished). Syncs skip it; a delivered new card replaces the record.
const larkTicketCardReplaced = "replaced"

// larkTicketCardNeedsSync: a card is updated when it shows an older state, unless it was already replaced.
func larkTicketCardNeedsSync(saved repository.LarkTicketCard, renderState string) bool {
	return saved.LastTicketStatus != renderState && saved.LastTicketStatus != larkTicketCardReplaced
}

// resendLarkTicketCard sends the current state of a ticket to one recipient as a new card, because the
// card they have can no longer be updated. Only tickets that still need attention are sent again.
func (h *TicketHandler) resendLarkTicketCard(ctx context.Context, ticket *model.Ticket, saved repository.LarkTicketCard, stage string) {
	var event ticketNotificationEvent
	switch {
	case stage == larkTicketCardStageReview && ticket.Status == model.TicketStatusPendingReview:
		event = ticketEventPendingReview
	case stage == larkTicketCardStageExecution && (ticket.Status == model.TicketStatusPendingExecution || ticket.Status == model.TicketStatusExecuting || ticket.Status == model.TicketStatusFailed):
		event = ticketEventPendingExecution
	default:
		// The ticket is finished: nothing is sent, and the outdated card is retired so later syncs skip it.
		_ = h.notifRepo.RecordLarkTicketCardUpdate(ctx, saved.ID, larkTicketCardReplaced, nil)
		return
	}
	policy, ok := ticketNotificationPolicies[event]
	if !ok || h.notifications == nil {
		return
	}
	notifType := policy.NotifType
	// Built like a card update, so the buttons match the ticket's current state (no Execute on a running ticket).
	handled := larkTicketCardContextHandled(ticket, stage, false)
	card := buildLarkTicketSummaryCard(ctx, h.dbConns, h.users, h.appBaseURL, ticket, h.ticketStateLabel(ticket.Status), stage, handled)
	if card == nil {
		return
	}
	h.applyLarkExecutionState(ctx, ticket, card, stage, handled, false)
	h.applyLarkAccessReviewInfo(ctx, ticket, card, false)
	// The new card is sent in the background and replaces this record only once it is delivered. Retire the
	// old card first, so the syncs in between (every progress update of a running tool) do not send it again,
	// and a delivery that fails (no Lark account, blocked bot) is not retried on every sync.
	if err := h.notifRepo.RecordLarkTicketCardUpdate(ctx, saved.ID, larkTicketCardReplaced, nil); err != nil {
		slog.Warn("retire outdated lark ticket card failed", "ticket_id", ticket.ID, "card_id", saved.ID, "err", err)
		return
	}
	h.notifications.SendTicket(ctx, ticket, NotificationRoute{
		RecipientIDs: []uint64{saved.UserID},
		NotifyActor:  true,
		NotifType:    notifType,
		Title:        policy.Title,
		Body:         "原本的 Lark 卡片已超過 14 天無法更新，這是同一張工單的最新狀態。\n" + h.buildTicketNotificationBody(ctx, ticket, ticket.Status),
		LarkCard:     card,
	})
}

// larkTicketSQLBlockPrefix starts the SQL section of the expanded card; the execution plan replaces that
// section with the same statements annotated one by one.
const larkTicketSQLBlockPrefix = "**SQL**\n"
