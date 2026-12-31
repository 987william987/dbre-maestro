package handler

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dbre-maestro/maestro/internal/masking"
	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/notification"
	"github.com/dbre-maestro/maestro/internal/pool"
	"github.com/dbre-maestro/maestro/internal/queryaccess"
	"github.com/dbre-maestro/maestro/internal/realtime"
	"github.com/dbre-maestro/maestro/internal/repository"
	"github.com/dbre-maestro/maestro/internal/sqlparse"
	"github.com/dbre-maestro/maestro/internal/sqlreview"
	"github.com/go-chi/chi/v5"
	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
)

type ExportHandler struct {
	// disclosures records unmasked sensitive data handed to an agent account, with its recall deadline.
	disclosures         *agentDisclosures
	exports             *repository.ExportRepo
	tickets             *repository.TicketRepo
	dbConns             *repository.DBConnectionRepo
	users               *repository.UserRepo
	audit               *repository.AuditRepo
	settings            *repository.SettingsRepo
	queryAccess         *queryaccess.Service
	masking             *maskingRuntime
	notifRepo           *repository.NotificationRepo
	broker              *realtime.Broker
	lark                *notification.Dispatcher
	notifications       *NotificationRouter
	downloadRateLimiter requestRateLimiter
	exportSlots         *exportSlots
	appBaseURL          string
	jwtSecret           []byte
}

func NewExportHandler(
	exports *repository.ExportRepo,
	tickets *repository.TicketRepo,
	dbConns *repository.DBConnectionRepo,
	users *repository.UserRepo,
	audit *repository.AuditRepo,
	settings *repository.SettingsRepo,
	queryAccessRepo *repository.QueryAccessRepo,
	maskingRules *repository.MaskingRuleRepo,
	whitelist *repository.MaskingWhitelistRepo,
	engine *masking.Engine,
	notifRepo *repository.NotificationRepo,
	broker *realtime.Broker,
	lark *notification.Dispatcher,
	appBaseURL string,
	jwtSecret []byte,
) *ExportHandler {
	return &ExportHandler{
		exports:             exports,
		tickets:             tickets,
		dbConns:             dbConns,
		users:               users,
		audit:               audit,
		settings:            settings,
		queryAccess:         queryaccess.NewService(queryAccessRepo, users),
		masking:             newMaskingRuntime(users, maskingRules, whitelist, tickets, engine),
		notifRepo:           notifRepo,
		broker:              broker,
		lark:                lark,
		notifications:       NewNotificationRouter(notifRepo, audit, users, broker, lark),
		downloadRateLimiter: newRequestRateLimiter(5, time.Minute),
		exportSlots:         newExportSlots(maxConcurrentExportsPerConnection),
		appBaseURL:          strings.TrimRight(appBaseURL, "/"),
		jwtSecret:           append([]byte(nil), jwtSecret...),
	}
}

// maxConcurrentExportsPerConnection caps the exports running against one database connection at a time. An
// export holds a connection of the query pool the SQL Editor shares (10 per connection) for as long as it
// runs, and its query loads the target database; two leaves the pool to interactive queries.
const maxConcurrentExportsPerConnection = 2

// exportSlots counts the exports running per database connection in this process.
type exportSlots struct {
	mu     sync.Mutex
	limit  int
	active map[uint64]int
}

func newExportSlots(limit int) *exportSlots {
	return &exportSlots{limit: limit, active: map[uint64]int{}}
}

// acquire takes a slot for the connection; the caller releases it when the export ends.
func (s *exportSlots) acquire(connectionID uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active[connectionID] >= s.limit {
		return false
	}
	s.active[connectionID]++
	return true
}

func (s *exportSlots) release(connectionID uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active[connectionID] <= 1 {
		delete(s.active, connectionID)
		return
	}
	s.active[connectionID]--
}

// writeExportQueryError answers an export whose query failed before any of the file was sent. The SQL was
// approved earlier, so an error from the database usually means the table, a column or the account's access
// changed since then; saying so (422, with the database's message) tells the requester to submit a new export
// instead of retrying a "server error". Only a failure the platform cannot explain stays a 500.
func writeExportQueryError(w http.ResponseWriter, err error, timeout time.Duration) {
	var mysqlErr *mysql.MySQLError
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		http.Error(w, fmt.Sprintf("The export did not finish within the export time limit (%s). Narrow the query, or ask an administrator to raise the limit in Settings.", timeout), http.StatusRequestTimeout)
	case errors.Is(err, context.Canceled):
		http.Error(w, "The export was cancelled before it started.", http.StatusRequestTimeout)
	case errors.As(err, &mysqlErr), errors.As(err, &pgErr):
		http.Error(w, "The database rejected the export query: "+err.Error()+". The table, a column or the account's access may have changed since the export was approved; submit a new export.", http.StatusUnprocessableEntity)
	default:
		http.Error(w, "query failed", http.StatusInternalServerError)
	}
}

// exportCSVRecord renders one result row the way the export has always written it.
func exportCSVRecord(row []any) []string {
	record := make([]string, len(row))
	for i, v := range row {
		if v == nil {
			record[i] = ""
		} else {
			record[i] = fmt.Sprintf("%v", v)
		}
	}
	return record
}

func buildTicketNotificationBody(ticket *model.Ticket, connName *string, submitterName string, currentStatus, link string) string {
	parts := []string{
		fmt.Sprintf("工單類型：%s", exportTicketTypeLabel(ticket.TicketType)),
		fmt.Sprintf("目前狀態：%s", currentStatus),
	}
	if strings.TrimSpace(submitterName) != "" {
		parts = append(parts, fmt.Sprintf("提交者：%s", strings.TrimSpace(submitterName)))
	}
	if ticket.TicketType == model.TicketTypeSQLExport && ticket.ContainsSensitive != nil {
		parts = append(parts, fmt.Sprintf("導出類型：%s", exportSensitivityLabel(*ticket.ContainsSensitive)))
	}
	if connName != nil && strings.TrimSpace(*connName) != "" {
		parts = append(parts, fmt.Sprintf("數據庫實例：%s", strings.TrimSpace(*connName)))
	}
	if ticket.DatabaseName != nil && strings.TrimSpace(*ticket.DatabaseName) != "" {
		parts = append(parts, fmt.Sprintf("數據庫：%s", strings.TrimSpace(*ticket.DatabaseName)))
	}
	if ticket.SchemaName != nil && strings.TrimSpace(*ticket.SchemaName) != "" {
		parts = append(parts, fmt.Sprintf("Schema：%s", strings.TrimSpace(*ticket.SchemaName)))
	}
	if strings.TrimSpace(link) != "" {
		parts = append(parts, fmt.Sprintf("工單連結：%s", strings.TrimSpace(link)))
	}
	return strings.Join(parts, "\n")
}

func exportSensitivityLabel(containsSensitive bool) string {
	if containsSensitive {
		return "敏感數據導出"
	}
	return "普通數據導出"
}

func exportTicketTypeLabel(ticketType model.TicketType) string {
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

func exportTicketStateLabel(status model.TicketStatus) string {
	switch status {
	case model.TicketStatusPendingReview:
		return "待審核"
	case model.TicketStatusApproved:
		return "已核准"
	case model.TicketStatusRejected:
		return "已駁回"
	case model.TicketStatusPendingExecution:
		return "待執行"
	case model.TicketStatusExecuting:
		return "執行中"
	case model.TicketStatusCompleted:
		return "已完成"
	case model.TicketStatusFailed:
		return "執行失敗"
	case model.TicketStatusStopped:
		return "已停止"
	case model.TicketStatusInterrupted:
		return "已中斷"
	case model.TicketStatusNeedsAdminAttention:
		return "需要管理員處理"
	default:
		return string(status)
	}
}

func (h *ExportHandler) ticketLink(ticketNo string) string {
	path := fmt.Sprintf("/tickets/%s", ticketNo)
	if h.appBaseURL == "" {
		return path
	}
	return h.appBaseURL + path
}

func exportPendingReviewTitle() string {
	return "工單待審核"
}

func (h *ExportHandler) loadTicketNotificationContext(ctx context.Context, ticket *model.Ticket) *string {
	if ticket == nil || ticket.DBConnectionID == nil || h.dbConns == nil {
		return nil
	}
	conn, err := h.dbConns.GetAnyByID(ctx, *ticket.DBConnectionID)
	if err != nil || conn == nil {
		return nil
	}
	name := connectionDisplayName(conn.Name, conn.DeletedAt)
	return &name
}

func (h *ExportHandler) ticketSubmitterName(ctx context.Context, ticket *model.Ticket) string {
	if ticket == nil || ticket.SubmitterID == 0 {
		return ""
	}
	if h.users == nil {
		return strconv.FormatUint(ticket.SubmitterID, 10)
	}
	user, err := h.users.GetByID(ctx, ticket.SubmitterID)
	if err != nil || user == nil || strings.TrimSpace(user.Username) == "" {
		return strconv.FormatUint(ticket.SubmitterID, 10)
	}
	// Used in the notices sent to reviewers: say so when an agent filed the export in this person's name.
	return user.Username + submittedViaAgentNote(ctx, h.users, ticket)
}

// POST /exports
// Creates a sql_export ticket from SQL Editor context.
func (h *ExportHandler) Create(w http.ResponseWriter, r *http.Request) {
	userID := middleware.UserIDFromCtx(r.Context())

	var req struct {
		SQLContent     string `json:"sql_content"`
		DBConnectionID uint64 `json:"db_connection_id"`
		DatabaseName   string `json:"database_name"`
		SchemaName     string `json:"schema_name"`
		QueryContext   string `json:"query_context_token"`
		Reason         string `json:"reason"`
	}
	if err := bindJSON(r, &req); err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.SQLContent == "" || req.DBConnectionID == 0 {
		jsonErr(w, http.StatusUnprocessableEntity, "sql_content and db_connection_id are required")
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		jsonErr(w, http.StatusUnprocessableEntity, "export reason is required")
		return
	}
	conn, err := h.dbConns.GetByID(r.Context(), req.DBConnectionID)
	if err != nil || conn == nil {
		jsonErr(w, http.StatusNotFound, "db connection not found")
		return
	}

	if err := sqlreview.CheckReadOnly(sqlparse.DialectFromDBType(conn.DBType), req.SQLContent); err != nil {
		jsonErr(w, http.StatusUnprocessableEntity, readOnlySQLErrorMessage(err))
		return
	}

	hasAccess, err := userCanAccessConnection(r.Context(), h.users, userID, req.DBConnectionID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "db scope check failed")
		return
	}
	if !hasAccess {
		jsonErr(w, http.StatusForbidden, "access to this connection is not allowed")
		return
	}
	if err := h.queryAccess.CheckSQL(r.Context(), userID, conn, req.SQLContent, queryaccess.CheckContext{
		DatabaseName: strings.TrimSpace(req.DatabaseName),
		SchemaName:   queryContextSchemaName(conn, req.SchemaName),
	}); err != nil {
		if missingErr, ok := err.(*queryaccess.MissingAccessError); ok {
			jsonErr(w, http.StatusForbidden, missingErr.Error())
			return
		}
		if message, ok := querySyntaxErrorMessage(err); ok {
			jsonErr(w, http.StatusUnprocessableEntity, message)
			return
		}
		slog.Error("query access check failed for export", "user_id", userID, "connection_id", conn.ID, "err", err)
		jsonErr(w, http.StatusUnprocessableEntity, "Query access is temporarily unavailable. Please try again later.")
		return
	}

	analysis, err := validateQueryContextToken(h.jwtSecret, req.QueryContext, userID, conn.ID, req.SQLContent, req.DatabaseName, queryContextSchemaName(conn, req.SchemaName))
	if err != nil {
		jsonErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	containsSensitive := analysis.ContainsSensitive
	title := fmt.Sprintf("SQL Export / %s", conn.Name)
	description := fmt.Sprintf("導出原因：%s\nSensitive=%t", reason, containsSensitive)
	ticket, err := h.tickets.CreateWithScopes(r.Context(), &model.Ticket{
		Title:             title,
		Description:       &description,
		SQLContent:        req.SQLContent,
		TicketType:        model.TicketTypeSQLExport,
		ContainsSensitive: &containsSensitive,
		DBConnectionID:    &req.DBConnectionID,
		DatabaseName:      nullableTrimmedString(req.DatabaseName),
		SchemaName:        nullableTrimmedString(queryContextSchemaName(conn, req.SchemaName)),
		SubmitterID:       userID,
	}, analysis.Scopes)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "create export ticket failed")
		return
	}
	resolution, err := resolveTicketWorkflow(r.Context(), h.settings, h.users, ticket)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "resolve export workflow failed")
		return
	}
	if err := h.tickets.SaveWorkflowSnapshot(r.Context(), ticket.ID, resolution); err != nil {
		jsonErr(w, http.StatusInternalServerError, "save export workflow snapshot failed")
		return
	}
	if resolution == nil || resolution.ErrorCode != "" {
		comment := "Workflow resolution failed."
		if resolution != nil && resolution.ErrorMessage != "" {
			comment = resolution.ErrorMessage
		}
		if _, err := h.tickets.UpdateStatus(r.Context(), ticket.ID, model.TicketStatusPendingReview, model.TicketStatusNeedsAdminAttention, nil, &comment, nil); err != nil {
			jsonErr(w, http.StatusInternalServerError, "mark export workflow attention failed")
			return
		}
		if updated, err := h.tickets.GetByID(r.Context(), ticket.ID); err == nil && updated != nil {
			ticket = updated
		}
		h.audit.Log(r.Context(), repository.AuditEntry{
			ActorID:      &userID,
			ActorName:    middleware.UsernameFromCtx(r.Context()),
			ActionType:   "workflow_resolution_failed",
			ResourceType: "ticket",
			ResourceID:   &ticket.ID,
			Details:      workflowAuditDetails(ticket, resolution),
			IPAddress:    clientIP(r),
		})
		connName := h.loadTicketNotificationContext(r.Context(), ticket)
		submitterName := h.ticketSubmitterName(r.Context(), ticket)
		body := buildTicketNotificationBody(ticket, connName, submitterName, exportTicketStateLabel(ticket.Status), h.ticketLink(ticket.TicketNo))
		h.notifications.SendTicket(r.Context(), ticket, NotificationRoute{
			RecipientIDs: resolution.AdminUserIDs,
			ActorID:      &userID,
			NotifType:    "ticket_needs_admin_attention",
			Title:        "工單需要管理員處理",
			Body:         body,
			LarkCard: buildLarkTicketCard(
				r.Context(),
				h.settings,
				h.dbConns,
				h.users,
				h.appBaseURL,
				ticket,
				"工單需要管理員處理",
				"ticket_needs_admin_attention",
				exportTicketStateLabel(ticket.Status),
			),
		})
		publishTicketRealtimeEvent(r.Context(), h.broker, ticket, resolution, &userID)
		jsonCreated(w, map[string]any{
			"ticket_id":          ticket.ID,
			"ticket_no":          ticket.TicketNo,
			"status":             string(ticket.Status),
			"contains_sensitive": containsSensitive,
			"scope_count":        len(analysis.Scopes),
		})
		return
	}
	if !resolution.ApprovalEnabled {
		comment := "Auto-approved because workflow rule approval is disabled."
		ok, err := h.tickets.UpdateStatus(r.Context(), ticket.ID, model.TicketStatusPendingReview, model.TicketStatusApproved, nil, &comment, nil)
		if err != nil {
			jsonErr(w, http.StatusInternalServerError, "auto-approve export ticket failed")
			return
		}
		if !ok {
			jsonErr(w, http.StatusConflict, "ticket status changed concurrently")
			return
		}
		updated, err := h.tickets.GetByID(r.Context(), ticket.ID)
		if err != nil || updated == nil {
			jsonErr(w, http.StatusInternalServerError, "load auto-approved export ticket failed")
			return
		}
		ticket = updated
		if _, err := h.ensureReadyExportRequest(r.Context(), ticket); err != nil {
			jsonErr(w, http.StatusInternalServerError, "create ready export failed")
			return
		}
		h.audit.Log(r.Context(), repository.AuditEntry{
			ActorID:      &userID,
			ActorName:    middleware.UsernameFromCtx(r.Context()),
			ActionType:   "ticket_auto_approve",
			ResourceType: "ticket",
			ResourceID:   &ticket.ID,
			Details: map[string]any{
				"ticket_type":        ticket.TicketType,
				"contains_sensitive": containsSensitive,
				"workflow_rule_id":   *resolution.RuleID,
			},
			IPAddress: clientIP(r),
		})
	}

	h.audit.Log(r.Context(), repository.AuditEntry{
		ActorID:      &userID,
		ActorName:    middleware.UsernameFromCtx(r.Context()),
		ActionType:   "ticket_submit",
		ResourceType: "ticket",
		ResourceID:   &ticket.ID,
		Details: map[string]any{
			"ticket_type":        ticket.TicketType,
			"contains_sensitive": containsSensitive,
			"export_reason":      reason,
		},
		IPAddress: clientIP(r),
	})
	connName := h.loadTicketNotificationContext(r.Context(), ticket)
	submitterName := h.ticketSubmitterName(r.Context(), ticket)
	if resolution.ApprovalEnabled {
		body := buildTicketNotificationBody(
			ticket,
			connName,
			submitterName,
			exportTicketStateLabel(ticket.Status),
			h.ticketLink(ticket.TicketNo),
		)
		h.notifications.SendTicket(r.Context(), ticket, NotificationRoute{
			RecipientIDs: []uint64{userID},
			ActorID:      &userID,
			NotifyActor:  true,
			NotifType:    "ticket_submitted",
			Title:        fmt.Sprintf("匯出工單已建立：%s", ticket.TicketNo),
			Body:         body,
			LarkCard: buildLarkTicketCard(
				r.Context(),
				h.settings,
				h.dbConns,
				h.users,
				h.appBaseURL,
				ticket,
				fmt.Sprintf("匯出工單已建立：%s", ticket.TicketNo),
				"ticket_submitted",
				exportTicketStateLabel(ticket.Status),
			),
		})
		h.notifications.SendTicket(r.Context(), ticket, NotificationRoute{
			RecipientIDs: resolution.ApprovalUserIDs,
			ActorID:      &userID,
			NotifType:    "ticket_pending_review",
			Title:        exportPendingReviewTitle(),
			Body:         body,
			LarkCard: buildLarkTicketCard(
				r.Context(),
				h.settings,
				h.dbConns,
				h.users,
				h.appBaseURL,
				ticket,
				exportPendingReviewTitle(),
				"ticket_pending_review",
				exportTicketStateLabel(ticket.Status),
			),
		})
	} else {
		body := buildTicketNotificationBody(
			ticket,
			connName,
			submitterName,
			exportTicketStateLabel(ticket.Status),
			h.ticketLink(ticket.TicketNo),
		)
		h.notifications.SendTicket(r.Context(), ticket, NotificationRoute{
			RecipientIDs: []uint64{userID},
			ActorID:      &userID,
			NotifyActor:  true,
			NotifType:    "ticket_auto_approved",
			Title:        fmt.Sprintf("普通匯出已建立：%s", ticket.TicketNo),
			Body:         body,
			LarkCard: buildLarkTicketCard(
				r.Context(),
				h.settings,
				h.dbConns,
				h.users,
				h.appBaseURL,
				ticket,
				fmt.Sprintf("普通匯出已建立：%s", ticket.TicketNo),
				"ticket_auto_approved",
				exportTicketStateLabel(ticket.Status),
			),
		})
	}
	publishTicketRealtimeEvent(r.Context(), h.broker, ticket, resolution, &userID)

	jsonCreated(w, map[string]any{
		"ticket_id":          ticket.ID,
		"ticket_no":          ticket.TicketNo,
		"status":             string(ticket.Status),
		"contains_sensitive": containsSensitive,
		"scope_count":        len(analysis.Scopes),
	})
}

func (h *ExportHandler) ensureReadyExportRequest(ctx context.Context, ticket *model.Ticket) (*model.ExportRequest, error) {
	if ticket.DBConnectionID == nil {
		return nil, fmt.Errorf("export ticket has no db connection")
	}
	existing, err := h.exports.GetByTicketID(ctx, ticket.ID)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		return existing, nil
	}

	exportTicketID := ticket.ID
	id, token, err := h.exports.Create(ctx, &model.ExportRequest{
		TicketID:       &exportTicketID,
		RequesterID:    ticket.SubmitterID,
		SQLContent:     ticket.SQLContent,
		DBConnectionID: *ticket.DBConnectionID,
	}, model.ExportStatusReady)
	if err != nil {
		return nil, err
	}
	req, err := h.exports.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if req != nil && req.DownloadToken == "" {
		req.DownloadToken = token
	}
	return req, nil
}

// GET /exports/download/{token} — legacy authenticated download route.
// Token-not-found, expired, or unauthorized all avoid token enumeration.
func (h *ExportHandler) Download(w http.ResponseWriter, r *http.Request) {
	token := chi.URLParam(r, "token")
	userID := middleware.UserIDFromCtx(r.Context())
	if userID == 0 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if len(token) != 64 {
		h.auditExportDownloadFailure(r, userID, nil, "invalid_token")
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	req, err := h.exports.GetByToken(r.Context(), token)
	if err != nil {
		h.auditExportDownloadFailure(r, userID, nil, "lookup_failed")
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if req == nil {
		h.auditExportDownloadFailure(r, userID, nil, "not_found")
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	h.downloadExportRequest(w, r, req, userID)
}

// GET /exports/{id}/download — authenticated repeated download within export TTL.
func (h *ExportHandler) DownloadByID(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseUint(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	userID := middleware.UserIDFromCtx(r.Context())
	if userID == 0 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	req, err := h.exports.GetByID(r.Context(), id)
	if err != nil {
		h.auditExportDownloadFailure(r, userID, nil, "lookup_failed")
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if req == nil {
		h.auditExportDownloadFailure(r, userID, nil, "not_found")
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	h.downloadExportRequest(w, r, req, userID)
}

func (h *ExportHandler) downloadExportRequest(w http.ResponseWriter, r *http.Request, req *model.ExportRequest, userID uint64) {
	if time.Now().After(req.ExpiresAt) {
		h.auditExportDownloadFailure(r, userID, req, "expired")
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if req.Status != model.ExportStatusReady {
		h.auditExportDownloadFailure(r, userID, req, "not_ready")
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if req.RequesterID != userID && (req.ApproverID == nil || *req.ApproverID != userID) && !middleware.HasPermission(r.Context(), permissionSQLEditorExportReview) {
		h.auditExportDownloadFailure(r, userID, req, "unauthorized")
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	rateLimitKey := fmt.Sprintf("export-download:%d:user:%d", req.ID, userID)
	if !h.downloadRateLimiter.Allow(rateLimitKey, time.Now()) {
		h.auditExportDownloadFailure(r, userID, req, "rate_limited")
		http.Error(w, "At most five downloads are allowed per minute. Please try again later.", http.StatusTooManyRequests)
		return
	}
	if err := http.NewResponseController(w).SetWriteDeadline(time.Time{}); err != nil {
		h.auditExportDownloadFailure(r, userID, req, "streaming_unsupported")
		http.Error(w, "download streaming unsupported", http.StatusInternalServerError)
		return
	}

	var ticket *model.Ticket
	var err error
	if req.TicketID != nil && h.tickets != nil {
		ticket, err = h.tickets.GetByID(r.Context(), *req.TicketID)
		if err != nil {
			h.auditExportDownloadFailure(r, userID, req, "ticket_lookup_failed")
			http.Error(w, "ticket lookup failed", http.StatusInternalServerError)
			return
		}
		if ticket == nil || ticket.TicketType != model.TicketTypeSQLExport || ticket.Status != model.TicketStatusApproved {
			h.auditExportDownloadFailure(r, userID, req, "ticket_not_approved")
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
	}
	// An approved export is not masked. When an agent fetches it for someone, a file with sensitive columns
	// may only go to a private chat: whatever is posted in a group is read by everyone in it.
	if call := middleware.AgentCallFromCtx(r.Context()); call != nil && !call.PrivateChat() && exportHasSensitiveData(ticket) {
		h.auditExportDownloadFailure(r, userID, req, "sensitive_not_private")
		jsonErrCode(w, http.StatusForbidden, "sensitive_export_not_private", "This export contains sensitive columns, so it can only be delivered in a private chat. Continue in a private chat with the asker and download it there.")
		return
	}
	// The file goes to an agent, which will send it on in a private chat. Record the hand-over and tell the
	// agent, in response headers, by when to recall the message that carries the file.
	if call := middleware.AgentCallFromCtx(r.Context()); call != nil && exportHasSensitiveData(ticket) {
		var disclosure *repository.AgentDisclosure
		var recordErr error
		if h.disclosures != nil {
			disclosure, recordErr = h.disclosures.record(r.Context(), repository.AgentDisclosure{
				AgentID: call.Agent.ID, RequesterID: userID, Kind: repository.AgentDisclosureExport, DBConnectionID: &req.DBConnectionID, ExportID: &req.ID,
				ChatID: call.ChatID, MessageID: call.MessageID,
			})
		}
		if disclosure == nil {
			slog.Error("record agent export disclosure failed", "export_id", req.ID, "err", recordErr)
			h.auditExportDownloadFailure(r, userID, req, "disclosure_record_failed")
			http.Error(w, "could not record the hand-over of sensitive data, so the file was not sent; try again shortly", http.StatusInternalServerError)
			return
		}
		w.Header().Set("X-Maestro-Disclosure-Id", strconv.FormatUint(disclosure.ID, 10))
		w.Header().Set("X-Maestro-Recall-Due-At", disclosure.RecallDueAt.UTC().Format(time.RFC3339))
	}

	conn, err := h.dbConns.GetByID(r.Context(), req.DBConnectionID)
	if err != nil {
		h.auditExportDownloadFailure(r, userID, req, "connection_lookup_failed")
		http.Error(w, "connection lookup failed", http.StatusInternalServerError)
		return
	}
	if conn == nil {
		h.auditExportDownloadFailure(r, userID, req, "connection_not_found")
		http.Error(w, "The database connection of this export was deleted, so it can no longer be downloaded. Submit a new export on a current connection.", http.StatusNotFound)
		return
	}

	resolvedConn, password, err := h.dbConns.ResolveCredential(conn, model.DBCredentialRoleReadonly)
	if err != nil {
		h.auditExportDownloadFailure(r, userID, req, "credential_resolution_failed")
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	driver, dsn := pool.BuildDSN(resolvedConn, password)
	pools, err := pool.Global().GetOrCreate(conn.ID, driver, dsn)
	if err != nil {
		h.auditExportDownloadFailure(r, userID, req, "pool_failed")
		http.Error(w, "pool error", http.StatusInternalServerError)
		return
	}

	timeoutSettings := h.loadSQLExportTimeoutSettings(r.Context())
	ctx, cancel := context.WithTimeout(r.Context(), timeoutSettings.AppTimeout)
	defer cancel()

	queryCtx, err := h.exportQueryExecutionContext(r.Context(), req, resolvedConn)
	if err != nil {
		h.auditExportDownloadFailure(r, userID, req, "query_context_failed")
		http.Error(w, "query context failed", http.StatusInternalServerError)
		return
	}

	if !h.exportSlots.acquire(conn.ID) {
		h.auditExportDownloadFailure(r, userID, req, "too_many_exports")
		http.Error(w, fmt.Sprintf("%d exports are already running on this database connection, which is the limit. Wait for one to finish, then download again.", maxConcurrentExportsPerConnection), http.StatusTooManyRequests)
		return
	}
	defer h.exportSlots.release(conn.ID)

	shouldApplyMasking := true
	if ticket != nil && ticket.TicketType == model.TicketTypeSQLExport && ticket.Status == model.TicketStatusApproved {
		shouldApplyMasking = false
	}

	filename := exportDownloadFilename(req, ticket)
	rowCount := 0
	if shouldApplyMasking {
		// Masking needs the whole result and its column origins, so this path still collects the rows.
		// Every export created today belongs to an approved export ticket and takes the other path.
		result, err := executeQueryForConnection(ctx, resolvedConn, password, pools.QueryPool, req.SQLContent, queryCtx, timeoutSettings, sqlQueryExecutionOptions{})
		if err != nil {
			h.auditExportDownloadFailure(r, userID, req, "query_failed")
			writeExportQueryError(w, err, timeoutSettings.AppTimeout)
			return
		}
		if _, _, err := h.masking.applyResult(r.Context(), resolvedConn, req.RequesterID, result); err != nil {
			h.auditExportDownloadFailure(r, userID, req, "masking_failed")
			http.Error(w, "masking failed", http.StatusUnprocessableEntity)
			return
		}
		if err := h.exports.MarkDownloaded(r.Context(), req.ID); err != nil {
			h.auditExportDownloadFailure(r, userID, req, "mark_downloaded_failed")
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
		cw := csv.NewWriter(w)
		_ = cw.Write(result.Columns)
		for _, row := range result.Rows {
			_ = cw.Write(exportCSVRecord(row))
		}
		cw.Flush()
		rowCount = len(result.Rows)
	} else {
		// Each row is written to the response as it is read, so the export uses the same memory whatever
		// its size. The status line is sent with the first bytes; a failure after that cannot change it.
		cw := csv.NewWriter(w)
		started := false
		sink := &queryRowSink{
			Header: func(columns []string) error {
				w.Header().Set("Content-Type", "text/csv; charset=utf-8")
				w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
				started = true
				return cw.Write(columns)
			},
			Row: func(values []any) error {
				rowCount++
				return cw.Write(exportCSVRecord(values))
			},
		}
		_, err := executeQueryForConnection(ctx, resolvedConn, password, pools.QueryPool, req.SQLContent, queryCtx, timeoutSettings, sqlQueryExecutionOptions{RowSink: sink})
		if err == nil {
			cw.Flush()
			err = cw.Error()
		}
		if err != nil && !started {
			h.auditExportDownloadFailure(r, userID, req, "query_failed")
			writeExportQueryError(w, err, timeoutSettings.AppTimeout)
			return
		}
		if err != nil {
			// Part of the file is already on its way. Cut the connection instead of ending the response
			// normally, so the browser reports a failed download rather than saving a short file.
			slog.Warn("export download interrupted", "export_id", req.ID, "rows_sent", rowCount, "err", err)
			h.auditExportDownloadInterrupted(r, userID, req, rowCount)
			panic(http.ErrAbortHandler)
		}
		if err := h.exports.MarkDownloaded(r.Context(), req.ID); err != nil {
			slog.Warn("export downloaded but not marked", "export_id", req.ID, "err", err)
		}
	}

	resourceType := "export"
	reqID := req.ID
	resourceID := &reqID
	if req.TicketID != nil {
		resourceType = "ticket"
		resourceID = req.TicketID
	}
	details := h.exportDownloadAuditDetails(r.Context(), req, ticket, conn, queryCtx)
	details["rows"] = rowCount
	h.audit.Log(r.Context(), repository.AuditEntry{
		ActorID:      &userID,
		ActorName:    middleware.UsernameFromCtx(r.Context()),
		ActionType:   "export_download",
		ResourceType: resourceType,
		ResourceID:   resourceID,
		Details:      details,
		IPAddress:    clientIP(r),
	})
}

func exportDownloadFilename(req *model.ExportRequest, ticket *model.Ticket) string {
	if ticket != nil {
		if ticketNo := strings.TrimSpace(ticket.TicketNo); ticketNo != "" {
			return fmt.Sprintf("export-%s.csv", ticketNo)
		}
	}
	if req != nil {
		return fmt.Sprintf("export-%d.csv", req.ID)
	}
	return "export.csv"
}

func (h *ExportHandler) auditExportDownloadFailure(r *http.Request, userID uint64, req *model.ExportRequest, reason string) {
	if h.audit == nil {
		return
	}
	resourceType := "export"
	var resourceID *uint64
	details := map[string]any{
		"reason": reason,
	}
	if req != nil {
		resourceID = &req.ID
		if req.TicketID != nil {
			resourceType = "ticket"
			resourceID = req.TicketID
		}
		details["status"] = req.Status
		details["expires_at"] = req.ExpiresAt
		for key, value := range h.exportDownloadAuditDetails(r.Context(), req, nil, nil, queryExecutionContext{}) {
			details[key] = value
		}
	}
	_ = h.audit.Log(r.Context(), repository.AuditEntry{
		ActorID:      &userID,
		ActorName:    middleware.UsernameFromCtx(r.Context()),
		ActionType:   "export_download_failed",
		ResourceType: resourceType,
		ResourceID:   resourceID,
		Details:      details,
		IPAddress:    clientIP(r),
	})
}

// auditExportDownloadInterrupted records an export that stopped after part of it was sent. The request may
// already be cancelled (timeout, client gone), so the entry is written without the request's deadline.
func (h *ExportHandler) auditExportDownloadInterrupted(r *http.Request, userID uint64, req *model.ExportRequest, rowsSent int) {
	if h.audit == nil {
		return
	}
	ctx := context.WithoutCancel(r.Context())
	resourceType, resourceID := "export", &req.ID
	if req.TicketID != nil {
		resourceType, resourceID = "ticket", req.TicketID
	}
	details := h.exportDownloadAuditDetails(ctx, req, nil, nil, queryExecutionContext{})
	details["reason"] = "interrupted"
	details["rows_sent"] = rowsSent
	_ = h.audit.Log(ctx, repository.AuditEntry{
		ActorID:      &userID,
		ActorName:    middleware.UsernameFromCtx(r.Context()),
		ActionType:   "export_download_failed",
		ResourceType: resourceType,
		ResourceID:   resourceID,
		Details:      details,
		IPAddress:    clientIP(r),
	})
}

func (h *ExportHandler) exportDownloadAuditDetails(ctx context.Context, req *model.ExportRequest, ticket *model.Ticket, conn *model.DBConnection, queryCtx queryExecutionContext) map[string]any {
	details := map[string]any{}
	if req == nil {
		return details
	}
	details["export_id"] = req.ID
	details["ticket_id"] = req.TicketID
	details["requester_id"] = req.RequesterID
	details["approver_id"] = req.ApproverID
	if h.users != nil {
		if requester, err := h.users.GetByID(ctx, req.RequesterID); err == nil && requester != nil && strings.TrimSpace(requester.Username) != "" {
			details["requester_name"] = strings.TrimSpace(requester.Username)
		}
		if req.ApproverID != nil {
			if approver, err := h.users.GetByID(ctx, *req.ApproverID); err == nil && approver != nil && strings.TrimSpace(approver.Username) != "" {
				details["approver_name"] = strings.TrimSpace(approver.Username)
			}
		}
	}
	details["sql"] = truncate(req.SQLContent, 500)
	details["connection_id"] = req.DBConnectionID

	if ticket == nil && req.TicketID != nil && h.tickets != nil {
		loaded, err := h.tickets.GetByID(ctx, *req.TicketID)
		if err == nil {
			ticket = loaded
		}
	}
	addAuditTicketDetails(details, ticket)

	if conn == nil && h.dbConns != nil {
		loaded, err := h.dbConns.GetAnyByID(ctx, req.DBConnectionID)
		if err == nil {
			conn = loaded
		}
	}
	addAuditConnectionDetails(details, conn)
	addAuditQueryContextDetails(details, queryCtx)
	if _, ok := details["database_name"]; !ok && ticket != nil && ticket.DatabaseName != nil {
		details["database_name"] = strings.TrimSpace(*ticket.DatabaseName)
	}
	if _, ok := details["schema_name"]; !ok && ticket != nil && ticket.SchemaName != nil {
		details["schema_name"] = strings.TrimSpace(*ticket.SchemaName)
	}
	return details
}

func (h *ExportHandler) loadSQLExportTimeoutSettings(ctx context.Context) sqlEditorTimeoutSettings {
	settings := defaultSQLEditorTimeoutSettings()
	if h.settings == nil {
		return settings
	}

	platformSettings, err := h.settings.Get(ctx)
	if err != nil || platformSettings == nil {
		return settings
	}
	if platformSettings.SQLExportAppTimeoutSeconds > 0 {
		settings.AppTimeout = time.Duration(platformSettings.SQLExportAppTimeoutSeconds) * time.Second
	}
	if platformSettings.SQLExportMySQLMaxExecutionTimeMs > 0 {
		settings.MySQLMaxExecutionTimeMs = platformSettings.SQLExportMySQLMaxExecutionTimeMs
	}
	if platformSettings.SQLExportPostgresStatementTimeoutMs > 0 {
		settings.PostgresStatementTimeoutMs = platformSettings.SQLExportPostgresStatementTimeoutMs
	}
	return settings
}

func nullableTrimmedString(value string) *string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func (h *ExportHandler) exportQueryExecutionContext(ctx context.Context, req *model.ExportRequest, conn *model.DBConnection) (queryExecutionContext, error) {
	queryCtx := exportQueryExecutionContextFromContext(conn, "", "", nil)

	if req == nil || req.TicketID == nil || h.tickets == nil {
		return queryCtx, nil
	}

	ticket, err := h.tickets.GetByID(ctx, *req.TicketID)
	if err != nil {
		return queryCtx, err
	}
	ticketDatabaseName := ""
	ticketSchemaName := ""
	if ticket != nil && ticket.DatabaseName != nil {
		ticketDatabaseName = *ticket.DatabaseName
	}
	if ticket != nil && ticket.SchemaName != nil {
		ticketSchemaName = *ticket.SchemaName
	}
	scopes, err := h.tickets.ListScopes(ctx, *req.TicketID)
	if err != nil {
		return queryCtx, err
	}
	return exportQueryExecutionContextFromContext(conn, ticketDatabaseName, ticketSchemaName, scopes), nil
}

func exportQueryExecutionContextFromContext(conn *model.DBConnection, ticketDatabaseName string, ticketSchemaName string, scopes []model.TicketScope) queryExecutionContext {
	queryCtx := queryExecutionContext{}

	if queryCtx.DatabaseName == "" {
		queryCtx.DatabaseName = strings.TrimSpace(ticketDatabaseName)
	}
	if queryCtx.SchemaName == "" {
		queryCtx.SchemaName = strings.TrimSpace(ticketSchemaName)
	}
	for _, scope := range scopes {
		if queryCtx.DatabaseName == "" && scope.DatabaseName != nil {
			queryCtx.DatabaseName = strings.TrimSpace(*scope.DatabaseName)
		}
		if queryCtx.SchemaName == "" && scope.SchemaName != nil {
			queryCtx.SchemaName = strings.TrimSpace(*scope.SchemaName)
		}
		if queryCtx.DatabaseName != "" && queryCtx.SchemaName != "" {
			break
		}
	}

	if queryCtx.DatabaseName == "" && conn != nil && conn.DatabaseName != nil {
		queryCtx.DatabaseName = *conn.DatabaseName
	}

	return queryCtx
}

// SetAgentDisclosures wires the record of unmasked data handed to agent accounts.
func (h *ExportHandler) SetAgentDisclosures(repo *repository.AgentDisclosureRepo) {
	h.disclosures = newAgentDisclosures(repo, h.settings, h.audit)
}
