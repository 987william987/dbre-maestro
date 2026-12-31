package handler

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dbre-maestro/maestro/internal/masking"
	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/notification"
	"github.com/dbre-maestro/maestro/internal/onlineddl"
	"github.com/dbre-maestro/maestro/internal/pool"
	"github.com/dbre-maestro/maestro/internal/realtime"
	"github.com/dbre-maestro/maestro/internal/repository"
	"github.com/dbre-maestro/maestro/internal/sqlparse"
	"github.com/dbre-maestro/maestro/internal/sqlpolicy"
	"github.com/dbre-maestro/maestro/internal/sqlreview"
	ticketsm "github.com/dbre-maestro/maestro/internal/ticket"
	"github.com/go-chi/chi/v5"
	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jmoiron/sqlx"
)

type TicketHandler struct {
	tickets            *repository.TicketRepo
	rollbacks          *repository.TicketRollbackRepo
	queryAccess        *repository.QueryAccessRepo
	exports            *repository.ExportRepo
	audit              *repository.AuditRepo
	settings           *repository.SettingsRepo
	dbConns            *repository.DBConnectionRepo
	dbMetadata         *repository.DBMetadataRepo
	users              *repository.UserRepo
	authGroups         *repository.AuthGroupRepo
	masking            *maskingRuntime
	sqlReviewRules     *repository.SQLReviewRuleRepo
	shadowValidationDB *sqlx.DB
	shadowReadonlyPool *pool.CredentialPoolManager
	shadowPoolEnabled  bool
	// ddlShadowReviews keeps recent DDL shadow validation results so submitting right after a review does not
	// repeat it; nil (handlers built directly in tests) means every review runs.
	ddlShadowReviews        *ddlShadowReviewCache
	notifRepo               *repository.NotificationRepo
	broker                  *realtime.Broker
	lark                    *notification.Dispatcher
	notifications           *NotificationRouter
	forbiddenLimiter        requestRateLimiter
	activeExecutions        *activeSQLQueryRegistry
	rollbackJobsMu          sync.Mutex
	rollbackJobs            map[uint64]*ticketRollbackJobLimiter
	larkCardSyncMu          sync.Mutex
	larkCardSyncLocks       map[uint64]*ticketCardSyncLock
	appBaseURL              string
	appEnv                  string
	onlineDDL               TicketOnlineDDLService
	executionPrecheckReview func(context.Context, uint64, model.TicketType, string, *string) []ticketReviewItem
	slowQuery               *SlowQueryHandler
}

type ticketRollbackJobLimiter struct {
	slots chan struct{}
	refs  int
}

type ticketCardSyncLock struct {
	mu   sync.Mutex
	refs int
}

type ticketResponse struct {
	model.Ticket
	DBConnectionName *string `json:"db_connection_name,omitempty"`
	// DBConnectionDeletedAt is set when the ticket's connection was deleted; its name may be in use again.
	DBConnectionDeletedAt *time.Time `json:"db_connection_deleted_at,omitempty"`
	// DBConnectionType lets the UI format SQL with the target's dialect.
	DBConnectionType *string `json:"db_connection_type,omitempty"`
	SubmitterName    string  `json:"submitter_name"`
	// SubmittedViaAgentName is the agent account that filed the ticket in the submitter's name, if any.
	SubmittedViaAgentName *string `json:"submitted_via_agent_name,omitempty"`
	ReviewerName          *string `json:"reviewer_name,omitempty"`
	ExecutorName          *string `json:"executor_name,omitempty"`
	RevokedByName         *string `json:"revoked_by_name,omitempty"`
}

type ticketWorkflowParticipants struct {
	Reviewers []string `json:"reviewers"`
	Executors []string `json:"executors"`
}

// rollbackPreviewItem lists one statement's rollback: what it is and how big, not the SQL itself. The SQL
// of one statement can be megabytes and is fetched per statement (RollbackSQL handler).
type rollbackPreviewItem struct {
	Rollback    model.TicketExecutionRollback `json:"rollback"`
	OriginalSQL string                        `json:"original_sql"`
}

const (
	// A rollback ticket's SQL goes into tickets.sql_content (MEDIUMTEXT, 16 MiB); leave room for separators.
	rollbackTicketMaxSQLBytes = 15 * 1024 * 1024
	// What the dialog shows of one statement's rollback SQL: enough to judge it, not megabytes in the page.
	rollbackSQLPreviewBytes = 256 * 1024
)

type createRollbackTicketRequest struct {
	RollbackIDs []uint64 `json:"rollback_ids"`
}

func formatIntList(values []int) string {
	parts := make([]string, 0, len(values))
	for _, value := range values {
		parts = append(parts, strconv.Itoa(value))
	}
	return strings.Join(parts, ", ")
}

type ticketWorkflowResolutionSummary struct {
	ApprovalEnabled bool   `json:"approval_enabled"`
	ExecutionMode   string `json:"execution_mode"`
}

type ticketStatementExecutionResult struct {
	rowsAffected       *int64
	durationMs         *int64
	errMsg             *string
	interruptionReason string
	outcomeConfidence  string
	sentToDB           bool
}

const (
	ticketExecutionOutcomeCompleted       = "completed"
	ticketExecutionOutcomeFailed          = "failed"
	ticketExecutionOutcomeNotSent         = "not_sent"
	ticketExecutionOutcomeUnknown         = "outcome_unknown"
	ticketExecutionOutcomeManuallyStopped = "manually_stopped"
	ticketExecutionOutcomeServiceShutdown = "service_shutdown"
)

type workflowTraceUser struct {
	ID       uint64 `json:"id"`
	Username string `json:"username"`
}

type workflowTraceAuthGroup struct {
	GroupKey string `json:"group_key"`
	Name     string `json:"name"`
}

type ticketWorkflowTrace struct {
	RuleID                *uint64                  `json:"workflow_rule_id,omitempty"`
	RuleName              string                   `json:"workflow_rule_name"`
	ApprovalEnabled       bool                     `json:"approval_enabled"`
	ExecutionMode         string                   `json:"execution_mode"`
	ApprovalUserIDs       []uint64                 `json:"approval_user_ids"`
	ExecutorUserIDs       []uint64                 `json:"executor_user_ids"`
	AdminUserIDs          []uint64                 `json:"admin_user_ids"`
	ApprovalUsers         []workflowTraceUser      `json:"approval_users"`
	ExecutorUsers         []workflowTraceUser      `json:"executor_users"`
	AdminUsers            []workflowTraceUser      `json:"admin_users"`
	MissingApprovalGroups []workflowTraceAuthGroup `json:"missing_approval_groups"`
	MissingExecutorGroups []workflowTraceAuthGroup `json:"missing_executor_groups"`
	ErrorCode             string                   `json:"error_code,omitempty"`
	ErrorMessage          string                   `json:"error_message,omitempty"`
	ResolvedAt            time.Time                `json:"resolved_at"`
	ResolutionTrace       json.RawMessage          `json:"resolution_trace,omitempty"`
}

type ticketReviewItem struct {
	Seq              int                         `json:"seq"`
	SQLStmt          string                      `json:"sql_stmt"`
	Phase            string                      `json:"phase"`
	ValidationStage  *string                     `json:"validation_stage,omitempty"`
	StatementKind    *string                     `json:"statement_kind,omitempty"`
	ObjectType       *string                     `json:"object_type,omitempty"`
	Tables           []ticketReviewTableMetadata `json:"tables,omitempty"`
	ValidationMethod *string                     `json:"validation_method,omitempty"`
	ScanRows         int64                       `json:"scan_rows"`
	Status           string                      `json:"status"`
	Message          *string                     `json:"message,omitempty"`
	Issues           model.ReviewIssues          `json:"issues,omitempty"`
}

type ticketReviewTableMetadata struct {
	DatabaseName  string `json:"database_name,omitempty"`
	SchemaName    string `json:"schema_name,omitempty"`
	TableName     string `json:"table_name"`
	RowCount      *int64 `json:"row_count,omitempty"`
	DataSizeBytes *int64 `json:"data_size_bytes,omitempty"`
}

type ticketDatabaseOption struct {
	Name string `json:"name"`
}

type ticketNotificationEvent string

const (
	ticketEventPendingReview    ticketNotificationEvent = "pending_review"
	ticketEventApproved         ticketNotificationEvent = "approved"
	ticketEventRejected         ticketNotificationEvent = "rejected"
	ticketEventWithdrawn        ticketNotificationEvent = "withdrawn"
	ticketEventPendingExecution ticketNotificationEvent = "pending_execution"
	ticketEventCompleted        ticketNotificationEvent = "completed"
	ticketEventExecutionFailed  ticketNotificationEvent = "execution_failed"
	ticketEventRevoked          ticketNotificationEvent = "revoked"
	ticketEventNeedsAdmin       ticketNotificationEvent = "needs_admin_attention"
)

type ticketExecutionRunOptions struct {
	Automated        bool
	ReviewerID       uint64
	WorkflowRuleID   *uint64
	WorkflowRuleName string
}

type ticketRecipientRole string

const (
	ticketRoleSubmitter        ticketRecipientRole = "submitter"
	ticketRoleReviewer         ticketRecipientRole = "reviewer"
	ticketRoleExecutorPool     ticketRecipientRole = "executor_pool"
	ticketRoleAssignedExecutor ticketRecipientRole = "assigned_executor"
	ticketRoleAdmin            ticketRecipientRole = "admin"
)

type ticketNotificationPolicy struct {
	Title       string
	NotifType   string
	Roles       []ticketRecipientRole
	NotifyActor bool
	Status      model.TicketStatus
	NextAction  string
}

var ticketNotificationPolicies = map[ticketNotificationEvent]ticketNotificationPolicy{
	ticketEventPendingReview: {
		Title:       "工單待審核",
		NotifType:   "ticket_pending_review",
		Roles:       []ticketRecipientRole{ticketRoleReviewer},
		NotifyActor: false,
		Status:      model.TicketStatusPendingReview,
		NextAction:  "請審核是否通過此工單",
	},
	ticketEventApproved: {
		Title:       "工單已核准",
		NotifType:   "ticket_approved",
		Roles:       []ticketRecipientRole{ticketRoleSubmitter},
		NotifyActor: false,
		Status:      model.TicketStatusApproved,
		NextAction:  "請查看工單詳情",
	},
	ticketEventRejected: {
		Title:       "工單已駁回",
		NotifType:   "ticket_rejected",
		Roles:       []ticketRecipientRole{ticketRoleSubmitter},
		NotifyActor: false,
		Status:      model.TicketStatusRejected,
		NextAction:  "請依駁回原因修正後重新提交",
	},
	ticketEventWithdrawn: {
		Title:       "工單已收回",
		NotifType:   "ticket_withdrawn",
		Roles:       []ticketRecipientRole{ticketRoleReviewer},
		NotifyActor: false,
		Status:      model.TicketStatusWithdrawn,
		NextAction:  "無需再處理此工單",
	},
	ticketEventPendingExecution: {
		Title:       "工單待執行",
		NotifType:   "ticket_pending_execution",
		Roles:       []ticketRecipientRole{ticketRoleExecutorPool},
		NotifyActor: true,
		Status:      model.TicketStatusPendingExecution,
		NextAction:  "請執行此工單",
	},
	ticketEventCompleted: {
		Title:       "工單已完成",
		NotifType:   "ticket_executed",
		Roles:       []ticketRecipientRole{ticketRoleSubmitter},
		NotifyActor: true,
		Status:      model.TicketStatusCompleted,
		NextAction:  "請查看執行結果",
	},
	ticketEventExecutionFailed: {
		Title:       "工單執行失敗",
		NotifType:   "ticket_execution_failed",
		Roles:       []ticketRecipientRole{ticketRoleSubmitter, ticketRoleAssignedExecutor, ticketRoleExecutorPool, ticketRoleAdmin},
		NotifyActor: true,
		Status:      model.TicketStatusFailed,
		NextAction:  "請查看錯誤並重新處理",
	},
	ticketEventRevoked: {
		Title:       "工單已撤銷",
		NotifType:   "ticket_revoked",
		Roles:       []ticketRecipientRole{ticketRoleSubmitter},
		NotifyActor: false,
		Status:      model.TicketStatusStopped,
		NextAction:  "請查看工單詳情",
	},
	ticketEventNeedsAdmin: {
		Title:       "工單需要管理員處理",
		NotifType:   "ticket_needs_admin_attention",
		Roles:       []ticketRecipientRole{ticketRoleAdmin},
		NotifyActor: false,
		Status:      model.TicketStatusNeedsAdminAttention,
		NextAction:  "請修正 Workflow Rules 後重試路由",
	},
}

type TicketHandlerOption func(*TicketHandler)

func WithTicketHandlerAppEnv(appEnv string) TicketHandlerOption {
	return func(h *TicketHandler) {
		h.appEnv = strings.TrimSpace(appEnv)
	}
}

func WithTicketHandlerDBMetadata(repo *repository.DBMetadataRepo) TicketHandlerOption {
	return func(h *TicketHandler) {
		h.dbMetadata = repo
	}
}

func WithTicketHandlerRollbacks(repo *repository.TicketRollbackRepo) TicketHandlerOption {
	return func(h *TicketHandler) {
		h.rollbacks = repo
	}
}

func WithTicketHandlerShadowReadonlyPool(manager *pool.CredentialPoolManager, enabled bool) TicketHandlerOption {
	return func(h *TicketHandler) {
		h.shadowReadonlyPool = manager
		h.shadowPoolEnabled = enabled
	}
}

// WithTicketHandlerSlowQuery routes slow_query_status Lark card buttons, which
// share the ticket card callback endpoint and long connection.
func WithTicketHandlerSlowQuery(slowQuery *SlowQueryHandler) TicketHandlerOption {
	return func(h *TicketHandler) { h.slowQuery = slowQuery }
}

func NewTicketHandler(
	tickets *repository.TicketRepo,
	queryAccess *repository.QueryAccessRepo,
	exports *repository.ExportRepo,
	audit *repository.AuditRepo,
	settings *repository.SettingsRepo,
	dbConns *repository.DBConnectionRepo,
	users *repository.UserRepo,
	authGroups *repository.AuthGroupRepo,
	maskingRules *repository.MaskingRuleRepo,
	whitelist *repository.MaskingWhitelistRepo,
	engine *masking.Engine,
	sqlReviewRules *repository.SQLReviewRuleRepo,
	shadowValidationDB *sqlx.DB,
	lark *notification.Dispatcher,
	notifRepo *repository.NotificationRepo,
	broker *realtime.Broker,
	appBaseURL string,
	opts ...TicketHandlerOption,
) *TicketHandler {
	h := &TicketHandler{
		tickets:            tickets,
		queryAccess:        queryAccess,
		exports:            exports,
		audit:              audit,
		settings:           settings,
		dbConns:            dbConns,
		users:              users,
		authGroups:         authGroups,
		masking:            newMaskingRuntime(users, maskingRules, whitelist, tickets, engine),
		sqlReviewRules:     sqlReviewRules,
		shadowValidationDB: shadowValidationDB,
		shadowReadonlyPool: pool.ShadowValidationPools(),
		ddlShadowReviews:   newDDLShadowReviewCache(),
		notifRepo:          notifRepo,
		broker:             broker,
		lark:               lark,
		notifications:      NewNotificationRouter(notifRepo, audit, users, broker, lark),
		forbiddenLimiter:   newRequestRateLimiter(20, time.Minute),
		activeExecutions:   newActiveSQLQueryRegistry(),
		rollbackJobs:       make(map[uint64]*ticketRollbackJobLimiter),
		larkCardSyncLocks:  make(map[uint64]*ticketCardSyncLock),
		appBaseURL:         strings.TrimRight(appBaseURL, "/"),
	}
	h.notifications.SetTicketCardSentHook(func(_ context.Context, ticketID uint64) { h.queueLarkTicketCardSync(ticketID) })
	for _, opt := range opts {
		opt(h)
	}
	return h
}

func (h *TicketHandler) ticketLink(ticketNo string) string {
	path := fmt.Sprintf("/tickets/%s", ticketNo)
	if h.appBaseURL == "" {
		return path
	}
	return h.appBaseURL + path
}

func (h *TicketHandler) ticketStateLabel(status model.TicketStatus) string {
	switch status {
	case model.TicketStatusPendingReview:
		return "待審核"
	case model.TicketStatusApproved:
		return "已核准"
	case model.TicketStatusRejected:
		return "已駁回"
	case model.TicketStatusWithdrawn:
		return "已收回"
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

func (h *TicketHandler) ticketTypeLabel(ticketType model.TicketType) string {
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

func approvalWorkflowForTicket(ticket *model.Ticket) model.ApprovalWorkflowType {
	if ticket == nil {
		return ""
	}
	switch ticket.TicketType {
	case model.TicketTypeDDL:
		return model.ApprovalWorkflowDDL
	case model.TicketTypeDML:
		return model.ApprovalWorkflowDML
	case model.TicketTypeRedisCommand:
		return model.ApprovalWorkflowRedisCommand
	case model.TicketTypeQueryAccess:
		return model.ApprovalWorkflowQueryAccess
	case model.TicketTypeSQLExport:
		if ticket.ContainsSensitive != nil && *ticket.ContainsSensitive {
			return model.ApprovalWorkflowSQLExportSensitive
		}
		return model.ApprovalWorkflowSQLExportNormal
	case model.TicketTypeSensitiveQueryAccess:
		return model.ApprovalWorkflowSensitiveQueryAccess
	default:
		return ""
	}
}

func (h *TicketHandler) workflowReviewerIDs(ctx context.Context, ticket *model.Ticket) ([]uint64, error) {
	resolution, err := h.ticketWorkflowResolution(ctx, ticket)
	if err != nil {
		return nil, err
	}
	if resolution == nil {
		return []uint64{}, nil
	}
	return resolution.ApprovalUserIDs, nil
}

func (h *TicketHandler) ticketWorkflowResolution(ctx context.Context, ticket *model.Ticket) (*model.WorkflowResolution, error) {
	if ticket == nil {
		return nil, nil
	}
	if h.tickets != nil {
		snapshot, err := cachedWorkflowSnapshot(ctx, h.tickets, ticket.ID)
		if err != nil {
			return nil, err
		}
		if snapshot != nil {
			resolution := workflowResolutionFromSnapshot(ticket, snapshot)
			allowSelfReview, err := workflowBypassAllowed(ctx, h.settings, h.users, ticket.SubmitterID, workflowBypassSelfReview)
			if err != nil {
				return nil, err
			}
			allowSelfExecute, err := workflowBypassAllowed(ctx, h.settings, h.users, ticket.SubmitterID, workflowBypassSelfExecute)
			if err != nil {
				return nil, err
			}
			excludeSubmitterFromWorkflowResolutionWithBypass(ticket, resolution, allowSelfReview, allowSelfExecute)
			return resolution, nil
		}
	}
	return resolveTicketWorkflow(ctx, h.settings, h.users, ticket)
}

func (h *TicketHandler) buildTicketNotificationBody(ctx context.Context, ticket *model.Ticket, currentStatus model.TicketStatus) string {
	parts := []string{
		fmt.Sprintf("工單類型：%s", h.ticketTypeLabel(ticket.TicketType)),
		fmt.Sprintf("目前狀態：%s", h.ticketStateLabel(currentStatus)),
	}
	if submitterName := h.ticketSubmitterName(ctx, ticket); submitterName != "" {
		parts = append(parts, fmt.Sprintf("提交者：%s%s", submitterName, submittedViaAgentNote(ctx, h.users, ticket)))
	}
	if ticket.DBConnectionID != nil && h.dbConns != nil {
		conn, err := h.dbConns.GetAnyByID(ctx, *ticket.DBConnectionID)
		if err == nil && conn != nil {
			parts = append(parts, fmt.Sprintf("數據庫實例：%s", connectionDisplayName(conn.Name, conn.DeletedAt)))
		}
	}
	if ticket.DatabaseName != nil && strings.TrimSpace(*ticket.DatabaseName) != "" {
		parts = append(parts, fmt.Sprintf("數據庫：%s", strings.TrimSpace(*ticket.DatabaseName)))
	}
	if ticket.SchemaName != nil && strings.TrimSpace(*ticket.SchemaName) != "" {
		parts = append(parts, fmt.Sprintf("Schema：%s", strings.TrimSpace(*ticket.SchemaName)))
	}
	parts = append(parts, fmt.Sprintf("工單連結：%s", h.ticketLink(ticket.TicketNo)))
	return strings.Join(parts, "\n")
}

func (h *TicketHandler) ticketSubmitterName(ctx context.Context, ticket *model.Ticket) string {
	if ticket == nil || ticket.SubmitterID == 0 {
		return ""
	}
	if h.users == nil {
		return strconv.FormatUint(ticket.SubmitterID, 10)
	}
	name, err := h.lookupUsername(ctx, ticket.SubmitterID)
	if err != nil || strings.TrimSpace(name) == "" {
		return strconv.FormatUint(ticket.SubmitterID, 10)
	}
	return name
}

func (h *TicketHandler) dispatchTicketNotification(
	ctx context.Context,
	ticket *model.Ticket,
	event ticketNotificationEvent,
	actorID *uint64,
	detail string,
) {
	if ticket != nil {
		h.queueLarkTicketCardSync(ticket.ID)
	}
	policy, ok := ticketNotificationPolicies[event]
	if !ok {
		return
	}
	recipientIDs, err := h.resolveTicketNotificationRecipients(ctx, ticket, policy, actorID)
	if err != nil || len(recipientIDs) == 0 {
		return
	}
	body := h.buildTicketNotificationBody(ctx, ticket, policy.Status)
	larkCard := buildLarkTicketCard(
		ctx,
		h.settings,
		h.dbConns,
		h.users,
		h.appBaseURL,
		ticket,
		policy.Title,
		policy.NotifType,
		h.ticketStateLabel(policy.Status),
	)
	// A pending execution card shows the execution plan and only offers what the plan allows.
	h.applyLarkExecutionState(ctx, ticket, larkCard, larkTicketCardStageForNotification(policy.NotifType), larkTicketCardHandledForNotification(policy.NotifType), false)
	h.applyLarkAccessReviewInfo(ctx, ticket, larkCard, false)
	h.notifications.SendTicket(ctx, ticket, NotificationRoute{
		RecipientIDs: recipientIDs,
		ActorID:      actorID,
		NotifyActor:  policy.NotifyActor,
		NotifType:    policy.NotifType,
		Title:        policy.Title,
		Body:         body,
		LarkCard:     larkCard,
	})
}

func (h *TicketHandler) resolveTicketNotificationRecipients(
	ctx context.Context,
	ticket *model.Ticket,
	policy ticketNotificationPolicy,
	actorID *uint64,
) ([]uint64, error) {
	seen := make(map[uint64]struct{})
	recipients := make([]uint64, 0, 4)
	addRecipient := func(userID uint64) {
		if userID == 0 {
			return
		}
		if actorID != nil && !policy.NotifyActor && *actorID == userID {
			return
		}
		if _, ok := seen[userID]; ok {
			return
		}
		seen[userID] = struct{}{}
		recipients = append(recipients, userID)
	}

	for _, role := range policy.Roles {
		switch role {
		case ticketRoleSubmitter:
			addRecipient(ticket.SubmitterID)
		case ticketRoleReviewer:
			reviewerIDs, err := h.workflowReviewerIDs(ctx, ticket)
			if err != nil {
				return nil, err
			}
			for _, reviewerID := range reviewerIDs {
				addRecipient(reviewerID)
			}
		case ticketRoleExecutorPool:
			resolution, err := h.ticketWorkflowResolution(ctx, ticket)
			if err != nil {
				return nil, err
			}
			for _, executorID := range resolution.ExecutorUserIDs {
				addRecipient(executorID)
			}
		case ticketRoleAssignedExecutor:
			if ticket.ExecutorID != nil {
				addRecipient(*ticket.ExecutorID)
			}
		case ticketRoleAdmin:
			resolution, err := h.ticketWorkflowResolution(ctx, ticket)
			if err != nil {
				return nil, err
			}
			adminIDs := []uint64{}
			if resolution != nil {
				adminIDs = resolution.AdminUserIDs
			}
			if len(adminIDs) == 0 {
				adminIDs, err = workflowAdminUserIDs(ctx, h.users)
				if err != nil {
					return nil, err
				}
			}
			for _, adminID := range adminIDs {
				addRecipient(adminID)
			}
		}
	}

	return recipients, nil
}

func (h *TicketHandler) publishTicketUpdate(ctx context.Context, ticket *model.Ticket, actorID *uint64) {
	if h.broker == nil || ticket == nil || h.users == nil {
		return
	}

	recipients := make([]uint64, 0, 8)
	recipients = append(recipients, ticket.SubmitterID)
	if actorID != nil && *actorID != 0 {
		recipients = append(recipients, *actorID)
	}
	if resolution, err := h.ticketWorkflowResolution(ctx, ticket); err == nil && resolution != nil {
		recipients = append(recipients, resolution.ApprovalUserIDs...)
		recipients = append(recipients, resolution.ExecutorUserIDs...)
		if ticket.Status == model.TicketStatusNeedsAdminAttention {
			recipients = append(recipients, resolution.AdminUserIDs...)
		}
	}
	if ticket.ExecutorID != nil {
		recipients = append(recipients, *ticket.ExecutorID)
	}

	h.broker.PublishToUsers(recipients, "ticket.updated", ticketUpdatedEvent{
		TicketID: ticket.ID,
		Status:   string(ticket.Status),
	})
	// A change plan's detail shows its child tickets' status. Tickets loaded
	// with SELECT * carry only the plan item, so resolve the plan from it.
	if ticket.SourceChangePlanItemID != nil && h.tickets != nil {
		if planID, err := h.tickets.ChangePlanIDForItem(ctx, *ticket.SourceChangePlanItemID); err == nil {
			h.publishChangePlanUpdate(ctx, planID, ticket.SubmitterID)
		}
	}
}

type changePlanUpdatedEvent struct {
	PlanID uint64 `json:"plan_id"`
}

// publishChangePlanUpdate tells the plan's submitter and connected full-queue
// viewers (who may open any plan) that it changed; the page re-reads it.
func (h *TicketHandler) publishChangePlanUpdate(ctx context.Context, planID, submitterID uint64) {
	if h.broker == nil || h.users == nil || planID == 0 {
		return
	}
	recipients := []uint64{submitterID}
	for _, userID := range h.broker.SubscribedUserIDs() {
		if userID == submitterID {
			continue
		}
		if full, err := changePlanFullQueueViewer(ctx, h.users, userID); err == nil && full {
			recipients = append(recipients, userID)
		}
	}
	h.broker.PublishToUsers(recipients, "change_plan.updated", changePlanUpdatedEvent{PlanID: planID})
}

func (h *TicketHandler) publishTicketUpdateByID(ctx context.Context, ticketID uint64, fallback *model.Ticket, actorID *uint64) {
	var current *model.Ticket
	if h.tickets != nil {
		updated, err := h.tickets.GetByID(ctx, ticketID)
		if err != nil {
			slog.Warn("load ticket for realtime update failed", "ticket_id", ticketID, "err", err)
		} else if updated != nil {
			current = updated
		}
	}
	if current == nil {
		current = fallback
	}
	h.publishTicketUpdate(ctx, current, actorID)
}

// GET /tickets/connections
func (h *TicketHandler) ListConnections(w http.ResponseWriter, r *http.Request) {
	userID := middleware.UserIDFromCtx(r.Context())
	connections, err := listAccessibleConnections(r.Context(), h.dbConns, h.users, userID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "list ticket connections failed")
		return
	}
	jsonOK(w, map[string]any{"connections": connections})
}

// GET /tickets/connections/{id}/databases
func (h *TicketHandler) ListDatabases(w http.ResponseWriter, r *http.Request) {
	connID, err := strconv.ParseUint(chi.URLParam(r, "id"), 10, 64)
	if err != nil || connID == 0 {
		jsonErr(w, http.StatusBadRequest, "invalid connection id")
		return
	}

	userID := middleware.UserIDFromCtx(r.Context())
	hasAccess, err := userCanAccessConnection(r.Context(), h.users, userID, connID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "db scope check failed")
		return
	}
	if !hasAccess {
		jsonErr(w, http.StatusForbidden, "access to this connection is not allowed")
		return
	}

	databases, err := h.listTicketDatabases(r.Context(), connID)
	if err != nil {
		slog.Warn("list ticket databases failed", "connection_id", connID, "err", err)
		jsonErr(w, http.StatusInternalServerError, "list ticket databases failed")
		return
	}

	jsonOK(w, map[string]any{"databases": databases})
}

// POST /tickets/review
func (h *TicketHandler) ReviewSQL(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SQLContent     string           `json:"sql_content"`
		TicketType     model.TicketType `json:"ticket_type"`
		DBConnectionID *uint64          `json:"db_connection_id"`
		DatabaseName   *string          `json:"database_name"`
	}
	if err := bindJSON(r, &req); err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if strings.TrimSpace(req.SQLContent) == "" || req.DBConnectionID == nil {
		jsonErr(w, http.StatusUnprocessableEntity, "db_connection_id and sql_content are required")
		return
	}
	if strings.TrimSpace(nullableStringValue(req.DatabaseName)) == "" {
		jsonErr(w, http.StatusUnprocessableEntity, "database_name is required")
		return
	}

	userID := middleware.UserIDFromCtx(r.Context())
	hasAccess, err := userCanAccessConnection(r.Context(), h.users, userID, *req.DBConnectionID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "db scope check failed")
		return
	}
	if !hasAccess {
		jsonErr(w, http.StatusForbidden, "access to this connection is not allowed")
		return
	}
	if err := h.validateTicketConnectionType(r.Context(), req.TicketType, *req.DBConnectionID); err != nil {
		jsonErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}

	results := h.runTicketSQLReviewWithType(r.Context(), *req.DBConnectionID, req.TicketType, req.SQLContent, req.DatabaseName)
	blocked := false
	for _, result := range results {
		if result.Status == "error" {
			blocked = true
			break
		}
	}

	jsonOK(w, map[string]any{
		"passed":  !blocked,
		"results": results,
	})
}

// POST /tickets
func (h *TicketHandler) Create(w http.ResponseWriter, r *http.Request) {
	startedAt := time.Now()
	userID := middleware.UserIDFromCtx(r.Context())
	var validationDuration, reviewDuration, ticketPersistDuration, scopePersistDuration, reviewPersistDuration, auditDuration, workflowDuration, publishDuration time.Duration

	var req struct {
		Title                   string                      `json:"title"`
		Description             *string                     `json:"description"`
		SQLContent              string                      `json:"sql_content"`
		TicketType              model.TicketType            `json:"ticket_type"`
		DBConnectionID          *uint64                     `json:"db_connection_id"`
		DatabaseName            *string                     `json:"database_name"`
		ApprovedDurationMinutes *int                        `json:"approved_duration_minutes"`
		Scopes                  []model.TicketScope         `json:"scopes"`
		ScopeMode               *model.QueryAccessScopeMode `json:"scope_mode"`
		Items                   []struct {
			DatabaseName string  `json:"database_name"`
			TableName    *string `json:"table_name"`
		} `json:"items"`
		Rules []struct {
			Effect          model.QueryAccessEffect `json:"effect"`
			ConnectionID    uint64                  `json:"connection_id"`
			DatabasePattern string                  `json:"database_pattern"`
			TablePattern    string                  `json:"table_pattern"`
		} `json:"rules"`
	}
	if err := bindJSON(r, &req); err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.TicketType != model.TicketTypeQueryAccess && (req.Title == "" || req.SQLContent == "") {
		jsonErr(w, http.StatusUnprocessableEntity, "title and sql_content are required")
		return
	}
	switch req.TicketType {
	case model.TicketTypeSQLExport, model.TicketTypeSensitiveQueryAccess:
		jsonErr(w, http.StatusUnprocessableEntity, "sql_export and sensitive_query_access tickets must be created from SQL Editor")
		return
	}
	if !isGeneralTicketApplyType(req.TicketType) {
		jsonErr(w, http.StatusUnprocessableEntity, "invalid ticket_type")
		return
	}
	// Agent accounts submit three kinds of ticket; the list is explicit so a new type is not open by default.
	if middleware.AgentCallFromCtx(r.Context()) != nil && !agentMaySubmitTicketType(req.TicketType) {
		jsonErrCode(w, http.StatusForbidden, "agent_not_allowed", fmt.Sprintf("Agent accounts can submit query_access, ddl and dml tickets only, not %s. A person has to submit this on the platform.", req.TicketType))
		return
	}
	if req.TicketType == model.TicketTypeDDL || req.TicketType == model.TicketTypeDML {
		result, err := h.createDDLOrDMLTicket(r.Context(), createDDLOrDMLTicketCommand{
			Title: req.Title, Description: req.Description, SQLContent: req.SQLContent, TicketType: req.TicketType,
			DBConnectionID: req.DBConnectionID, DatabaseName: nullableStringValue(req.DatabaseName), SubmitterID: userID,
			ActorName: middleware.UsernameFromCtx(r.Context()), IPAddress: clientIP(r),
		})
		if err != nil {
			appErr, ok := err.(*createDDLOrDMLTicketError)
			if !ok {
				jsonErr(w, http.StatusInternalServerError, "create ticket failed")
				return
			}
			status := http.StatusInternalServerError
			if appErr.Kind == createDDLOrDMLTicketInvalid {
				status = http.StatusUnprocessableEntity
			} else if appErr.Kind == createDDLOrDMLTicketForbidden {
				status = http.StatusForbidden
			}
			jsonErr(w, status, appErr.Message)
			return
		}
		slog.Info("ticket submit complete",
			"ticket_id", result.Ticket.ID, "ticket_type", result.Ticket.TicketType, "db_connection_id", result.Ticket.DBConnectionID,
			"review_result_count", result.ReviewResultCount, "validation_ms", result.ValidationDuration.Milliseconds(),
			"sql_review_ms", result.ReviewDuration.Milliseconds(), "ticket_persist_ms", result.TicketPersistDuration.Milliseconds(),
			"scope_persist_ms", int64(0), "review_persist_ms", result.ReviewPersistDuration.Milliseconds(),
			"audit_ms", result.AuditDuration.Milliseconds(), "workflow_ms", result.WorkflowDuration.Milliseconds(),
			"publish_ms", result.PublishDuration.Milliseconds(), "duration_ms", time.Since(startedAt).Milliseconds(),
		)
		jsonCreated(w, result.Ticket)
		return
	}
	if req.DBConnectionID != nil {
		hasAccess, err := userCanAccessConnection(r.Context(), h.users, userID, *req.DBConnectionID)
		if err != nil {
			jsonErr(w, http.StatusInternalServerError, "db scope check failed")
			return
		}
		if !hasAccess {
			jsonErr(w, http.StatusForbidden, "access to this connection is not allowed")
			return
		}
		if err := h.validateTicketConnectionType(r.Context(), req.TicketType, *req.DBConnectionID); err != nil {
			jsonErr(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
	}
	if req.TicketType == model.TicketTypeRedisCommand && strings.TrimSpace(nullableStringValue(req.DatabaseName)) == "" {
		jsonErr(w, http.StatusUnprocessableEntity, "database_name is required")
		return
	}

	// SQL/Command Review
	var reviewResults []ticketReviewItem
	validationDuration += time.Since(startedAt)
	if req.DBConnectionID != nil && req.TicketType == model.TicketTypeRedisCommand {
		reviewStartedAt := time.Now()
		reviewResults = h.runTicketSQLReviewWithType(r.Context(), *req.DBConnectionID, req.TicketType, req.SQLContent, req.DatabaseName)
		reviewDuration = time.Since(reviewStartedAt)
		issues := make([]string, 0)
		for _, result := range reviewResults {
			if result.Status == "error" && result.Message != nil && strings.TrimSpace(*result.Message) != "" {
				issues = append(issues, fmt.Sprintf("statement %d (%s): %s", result.Seq, result.Phase, *result.Message))
			}
		}
		if len(issues) > 0 {
			jsonErr(w, http.StatusUnprocessableEntity, "SQL review failed: "+strings.Join(issues, "; "))
			return
		}
	}
	postReviewValidationStartedAt := time.Now()
	if req.TicketType == model.TicketTypeSensitiveQueryAccess {
		if req.DBConnectionID == nil || len(req.Scopes) == 0 {
			jsonErr(w, http.StatusUnprocessableEntity, "sensitive_query_access requires db_connection_id and scopes")
			return
		}
		if req.ApprovedDurationMinutes == nil {
			jsonErr(w, http.StatusUnprocessableEntity, "approved_duration_minutes is required")
			return
		}
		approvedDurationMinutes, err := normalizeSensitiveAccessDurationMinutes(*req.ApprovedDurationMinutes)
		if err != nil {
			jsonErr(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		req.ApprovedDurationMinutes = &approvedDurationMinutes
	}
	if req.TicketType == model.TicketTypeQueryAccess {
		if req.ApprovedDurationMinutes == nil || *req.ApprovedDurationMinutes <= 0 {
			jsonErr(w, http.StatusUnprocessableEntity, "query_access requires approved_duration_minutes")
			return
		}
		approvedDurationMinutes, err := normalizeQueryAccessDurationMinutes(*req.ApprovedDurationMinutes)
		if err != nil {
			jsonErr(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		req.ApprovedDurationMinutes = &approvedDurationMinutes

		queryAccessConnectionIDs := make([]uint64, 0)
		if len(req.Rules) > 0 {
			for _, rule := range req.Rules {
				if rule.ConnectionID == 0 {
					jsonErr(w, http.StatusUnprocessableEntity, "query_access rule requires connection_id")
					return
				}
				if strings.TrimSpace(rule.DatabasePattern) == "" || strings.TrimSpace(rule.TablePattern) == "" {
					jsonErr(w, http.StatusUnprocessableEntity, "query_access rule requires database_pattern and table_pattern")
					return
				}
				if rule.Effect != model.QueryAccessEffectAllow && rule.Effect != model.QueryAccessEffectDeny {
					jsonErr(w, http.StatusUnprocessableEntity, "query_access rule effect must be allow or deny")
					return
				}
				queryAccessConnectionIDs = append(queryAccessConnectionIDs, rule.ConnectionID)
			}
		} else {
			if req.DBConnectionID == nil {
				jsonErr(w, http.StatusUnprocessableEntity, "query_access requires db_connection_id")
				return
			}
			if req.ScopeMode == nil || (*req.ScopeMode != model.QueryAccessScopeModeDatabase && *req.ScopeMode != model.QueryAccessScopeModeTable) {
				jsonErr(w, http.StatusUnprocessableEntity, "query_access requires scope_mode=database or table")
				return
			}
			if len(req.Items) == 0 {
				jsonErr(w, http.StatusUnprocessableEntity, "query_access requires items")
				return
			}
			for _, item := range req.Items {
				if strings.TrimSpace(item.DatabaseName) == "" {
					jsonErr(w, http.StatusUnprocessableEntity, "query_access item database_name is required")
					return
				}
				if *req.ScopeMode == model.QueryAccessScopeModeTable && strings.TrimSpace(nullableStringValue(item.TableName)) == "" {
					jsonErr(w, http.StatusUnprocessableEntity, "query_access table scope requires table_name")
					return
				}
				queryAccessConnectionIDs = append(queryAccessConnectionIDs, *req.DBConnectionID)
			}
		}
		for _, connectionID := range dedupeUint64(queryAccessConnectionIDs) {
			hasAccess, err := userCanAccessConnection(r.Context(), h.users, userID, connectionID)
			if err != nil {
				jsonErr(w, http.StatusInternalServerError, "db scope check failed")
				return
			}
			if !hasAccess {
				jsonErr(w, http.StatusForbidden, "access to this connection is not allowed")
				return
			}
		}
		if req.DBConnectionID == nil && len(queryAccessConnectionIDs) > 0 {
			firstConnectionID := queryAccessConnectionIDs[0]
			req.DBConnectionID = &firstConnectionID
		}
		if strings.TrimSpace(req.Title) == "" {
			req.Title = "Query Access Request"
		}
		if strings.TrimSpace(req.SQLContent) == "" {
			req.SQLContent = "QUERY ACCESS REQUEST"
		}
	}
	validationDuration += time.Since(postReviewValidationStartedAt)

	t := &model.Ticket{
		Title:                   req.Title,
		Description:             req.Description,
		SQLContent:              req.SQLContent,
		TicketType:              req.TicketType,
		DBConnectionID:          req.DBConnectionID,
		DatabaseName:            optionalTrimmedString(nullableStringValue(req.DatabaseName)),
		SubmitterID:             userID,
		ApprovedDurationMinutes: req.ApprovedDurationMinutes,
	}

	ticketPersistStartedAt := time.Now()
	created, err := h.tickets.CreateWithScopes(r.Context(), t, req.Scopes)
	ticketPersistDuration = time.Since(ticketPersistStartedAt)
	if err != nil {
		slog.Error("create ticket failed",
			"err", err,
			"title", req.Title,
			"ticket_type", req.TicketType,
			"db_connection_id", req.DBConnectionID,
			"submitter_id", userID,
		)
		jsonErr(w, http.StatusInternalServerError, "create ticket failed")
		return
	}
	if req.TicketType == model.TicketTypeQueryAccess && h.queryAccess != nil {
		scopePersistStartedAt := time.Now()
		items := make([]model.QueryAccessTicketItem, 0, len(req.Rules)+len(req.Items))
		if len(req.Rules) > 0 {
			for _, rule := range req.Rules {
				items = append(items, model.QueryAccessTicketItem{
					TicketID:        created.ID,
					ConnectionID:    rule.ConnectionID,
					Effect:          rule.Effect,
					DatabasePattern: strings.TrimSpace(rule.DatabasePattern),
					TablePattern:    strings.TrimSpace(rule.TablePattern),
				})
			}
		} else {
			for _, item := range req.Items {
				tablePattern := "*"
				tableName := optionalTrimmedString(nullableStringValue(item.TableName))
				if tableName != nil {
					tablePattern = *tableName
				}
				items = append(items, model.QueryAccessTicketItem{
					TicketID:        created.ID,
					ConnectionID:    *req.DBConnectionID,
					ScopeMode:       *req.ScopeMode,
					DatabaseName:    strings.TrimSpace(item.DatabaseName),
					TableName:       tableName,
					Effect:          model.QueryAccessEffectAllow,
					DatabasePattern: strings.TrimSpace(item.DatabaseName),
					TablePattern:    tablePattern,
				})
			}
		}
		if err := h.queryAccess.CreateTicketItems(r.Context(), created.ID, items); err != nil {
			_ = h.tickets.Delete(r.Context(), created.ID)
			slog.Error("persist query access ticket items failed", "ticket_id", created.ID, "err", err)
			jsonErr(w, http.StatusInternalServerError, "persist query access ticket items failed")
			return
		}
		scopePersistDuration = time.Since(scopePersistStartedAt)
	}
	if len(reviewResults) > 0 {
		reviewPersistStartedAt := time.Now()
		persistedResults := make([]model.TicketReviewResult, 0, len(reviewResults))
		for _, result := range reviewResults {
			tables := make(model.TicketReviewTables, 0, len(result.Tables))
			for _, table := range result.Tables {
				tables = append(tables, model.TicketReviewTable{
					DatabaseName:  table.DatabaseName,
					SchemaName:    table.SchemaName,
					TableName:     table.TableName,
					RowCount:      table.RowCount,
					DataSizeBytes: table.DataSizeBytes,
				})
			}
			persistedResults = append(persistedResults, model.TicketReviewResult{
				TicketID:         created.ID,
				Seq:              result.Seq,
				SQLStmt:          result.SQLStmt,
				Phase:            result.Phase,
				ValidationStage:  result.ValidationStage,
				StatementKind:    result.StatementKind,
				ObjectType:       result.ObjectType,
				Tables:           tables,
				ValidationMethod: result.ValidationMethod,
				ScanRows:         result.ScanRows,
				Status:           result.Status,
				Message:          result.Message,
				Issues:           result.Issues,
			})
		}
		if err := h.tickets.ReplaceReviewResults(r.Context(), created.ID, persistedResults); err != nil {
			slog.Error("persist ticket review results failed", "ticket_id", created.ID, "err", err)
			jsonErr(w, http.StatusInternalServerError, "persist ticket review results failed")
			return
		}
		reviewPersistDuration = time.Since(reviewPersistStartedAt)
	}

	auditStartedAt := time.Now()
	h.audit.Log(r.Context(), repository.AuditEntry{
		ActorID:      &userID,
		ActorName:    middleware.UsernameFromCtx(r.Context()),
		ActionType:   "ticket_submit",
		ResourceType: "ticket",
		ResourceID:   &created.ID,
		Details:      h.ticketAuditDetails(r.Context(), created, nil),
		IPAddress:    clientIP(r),
	})
	auditDuration = time.Since(auditStartedAt)

	workflowStartedAt := time.Now()
	created, err = h.applyWorkflowAfterCreate(r.Context(), created, &userID, clientIP(r))
	workflowDuration = time.Since(workflowStartedAt)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "resolve ticket workflow failed")
		return
	}
	publishStartedAt := time.Now()
	h.publishTicketUpdateByID(r.Context(), created.ID, created, &userID)
	publishDuration = time.Since(publishStartedAt)
	slog.Info("ticket submit complete",
		"ticket_id", created.ID,
		"ticket_type", created.TicketType,
		"db_connection_id", created.DBConnectionID,
		"review_result_count", len(reviewResults),
		"validation_ms", validationDuration.Milliseconds(),
		"sql_review_ms", reviewDuration.Milliseconds(),
		"ticket_persist_ms", ticketPersistDuration.Milliseconds(),
		"scope_persist_ms", scopePersistDuration.Milliseconds(),
		"review_persist_ms", reviewPersistDuration.Milliseconds(),
		"audit_ms", auditDuration.Milliseconds(),
		"workflow_ms", workflowDuration.Milliseconds(),
		"publish_ms", publishDuration.Milliseconds(),
		"duration_ms", time.Since(startedAt).Milliseconds(),
	)
	jsonCreated(w, created)
}

func (h *TicketHandler) applyWorkflowAfterCreate(ctx context.Context, ticket *model.Ticket, actorID *uint64, ipAddress string) (*model.Ticket, error) {
	resolution, err := h.ticketWorkflowResolution(ctx, ticket)
	if err != nil {
		return ticket, err
	}
	if err := h.tickets.SaveWorkflowSnapshot(ctx, ticket.ID, resolution); err != nil {
		return ticket, err
	}
	if resolution == nil || resolution.ErrorCode != "" {
		comment := "Workflow resolution failed."
		if resolution != nil && resolution.ErrorMessage != "" {
			comment = resolution.ErrorMessage
		}
		ok, err := h.tickets.UpdateStatus(ctx, ticket.ID, model.TicketStatusPendingReview, model.TicketStatusNeedsAdminAttention, nil, &comment, nil)
		if err != nil {
			return ticket, err
		}
		if ok {
			updated, loadErr := h.tickets.GetByID(ctx, ticket.ID)
			if loadErr != nil {
				return ticket, loadErr
			}
			if updated != nil {
				ticket = updated
			}
		}
		h.audit.Log(ctx, repository.AuditEntry{
			ActorID:      actorID,
			ActorName:    h.auditActorName(ctx, actorID, ""),
			ActionType:   "workflow_resolution_failed",
			ResourceType: "ticket",
			ResourceID:   &ticket.ID,
			Details:      h.workflowAuditDetails(ctx, ticket, resolution),
			IPAddress:    ipAddress,
		})
		h.dispatchTicketNotification(ctx, ticket, ticketEventNeedsAdmin, actorID, comment)
		return ticket, nil
	}
	if !resolution.ApprovalEnabled {
		comment := "Auto-approved because workflow rule approval is disabled."
		ok, err := h.tickets.UpdateStatus(ctx, ticket.ID, model.TicketStatusPendingReview, model.TicketStatusApproved, nil, &comment, nil)
		if err != nil {
			return ticket, err
		}
		if ok {
			updated, loadErr := h.tickets.GetByID(ctx, ticket.ID)
			if loadErr != nil {
				return ticket, loadErr
			}
			if updated != nil {
				ticket = updated
			}
		}
		h.audit.Log(ctx, repository.AuditEntry{
			ActorID:      actorID,
			ActorName:    h.auditActorName(ctx, actorID, ""),
			ActionType:   "ticket_auto_approve",
			ResourceType: "ticket",
			ResourceID:   &ticket.ID,
			Details:      h.workflowAuditDetails(ctx, ticket, resolution),
			IPAddress:    ipAddress,
		})
		return h.finishNoApprovalWorkflow(ctx, ticket, actorID, resolution)
	}
	h.dispatchTicketNotification(ctx, ticket, ticketEventPendingReview, actorID, "提交人已送出工單，等待 reviewer 處理。")
	return ticket, nil
}

func (h *TicketHandler) finishNoApprovalWorkflow(ctx context.Context, ticket *model.Ticket, actorID *uint64, resolution *model.WorkflowResolution) (*model.Ticket, error) {
	if ticket == nil {
		return ticket, nil
	}
	if !isExecutableTicketType(ticket.TicketType) {
		h.dispatchTicketNotification(ctx, ticket, ticketEventApproved, actorID, "Workflow Rule 設定為免審批，工單已自動核准。")
		return ticket, nil
	}

	comment := "Workflow Rule 設定為免審批，工單已進入待執行隊列。"
	if h.shouldAutoExecuteAfterApproval(ticket, resolution) {
		comment = "Workflow Rule 設定為免審批並自動執行，系統已開始執行。"
	}
	if err := h.moveApprovedTicketToPendingExecution(ctx, ticket, nil, &comment); err != nil {
		return ticket, err
	}
	updated, loadErr := h.tickets.GetByID(ctx, ticket.ID)
	if loadErr != nil {
		return ticket, loadErr
	}
	if updated != nil {
		ticket = updated
	}
	h.ensureTicketExecutionPlanBestEffort(ctx, ticket)
	if h.shouldAutoExecuteAfterApproval(ticket, resolution) {
		if err := h.startWorkflowAutoExecution(ctx, ticket, actorID, resolution, comment); err != nil {
			return ticket, err
		}
		return ticket, nil
	}
	h.dispatchTicketNotification(ctx, ticket, ticketEventPendingExecution, actorID, comment)
	return ticket, nil
}

func (h *TicketHandler) ticketAuditDetails(ctx context.Context, ticket *model.Ticket, extra map[string]any) map[string]any {
	details := map[string]any{}
	addAuditTicketDetails(details, ticket)
	if ticket == nil {
		return details
	}
	details["status"] = string(ticket.Status)
	details["submitter_id"] = ticket.SubmitterID
	if submitterName, err := h.lookupUsername(ctx, ticket.SubmitterID); err == nil && submitterName != "" {
		details["submitter_name"] = submitterName
	}
	if strings.TrimSpace(ticket.SQLContent) != "" {
		details["sql"] = truncate(ticket.SQLContent, 500)
	}
	if ticket.DBConnectionID != nil {
		details["db_connection_id"] = *ticket.DBConnectionID
		if h.dbConns != nil {
			conn, err := h.dbConns.GetAnyByID(ctx, *ticket.DBConnectionID)
			if err == nil && conn != nil {
				addAuditConnectionDetails(details, conn)
			}
		}
	}
	if ticket.ContainsSensitive != nil {
		details["contains_sensitive"] = *ticket.ContainsSensitive
	}
	for key, value := range extra {
		details[key] = value
	}
	return details
}

func (h *TicketHandler) workflowAuditDetails(ctx context.Context, ticket *model.Ticket, resolution *model.WorkflowResolution) map[string]any {
	details := h.ticketAuditDetails(ctx, ticket, nil)
	addWorkflowResolutionAuditDetails(details, resolution)
	return details
}

func workflowAuditDetails(ticket *model.Ticket, resolution *model.WorkflowResolution) map[string]any {
	details := map[string]any{}
	addAuditTicketDetails(details, ticket)
	if ticket != nil {
		details["status"] = string(ticket.Status)
		if strings.TrimSpace(ticket.SQLContent) != "" {
			details["sql"] = truncate(ticket.SQLContent, 500)
		}
		if ticket.DBConnectionID != nil {
			details["db_connection_id"] = *ticket.DBConnectionID
		}
		if ticket.ContainsSensitive != nil {
			details["contains_sensitive"] = *ticket.ContainsSensitive
		}
	}
	addWorkflowResolutionAuditDetails(details, resolution)
	return details
}

func addWorkflowResolutionAuditDetails(details map[string]any, resolution *model.WorkflowResolution) {
	if resolution != nil {
		if resolution.RuleID != nil {
			details["workflow_rule_id"] = *resolution.RuleID
		}
		details["workflow_rule_name"] = resolution.RuleName
		details["approval_enabled"] = resolution.ApprovalEnabled
		details["execution_mode"] = resolution.ExecutionMode
		details["approval_user_ids"] = resolution.ApprovalUserIDs
		details["executor_user_ids"] = resolution.ExecutorUserIDs
		details["admin_user_ids"] = resolution.AdminUserIDs
		details["missing_approval_groups"] = resolution.MissingApprovalGroups
		details["missing_executor_groups"] = resolution.MissingExecutorGroups
		details["excluded_approval_users"] = resolution.ExcludedApprovalUsers
		details["excluded_executor_users"] = resolution.ExcludedExecutorUsers
		details["error_code"] = resolution.ErrorCode
		details["error_message"] = resolution.ErrorMessage
	}
}

// GET /tickets
func (h *TicketHandler) List(w http.ResponseWriter, r *http.Request) {
	// Visibility is checked ticket by ticket; share the user's permission data across those checks.
	r = r.WithContext(withAccessCache(r.Context()))
	timings := newRequestPhaseTimings()
	outcome := "failed"
	fullQueueVisible := false
	resultCount := 0
	defer func() {
		timings.log("tickets list complete", outcome,
			"full_queue_visible", fullQueueVisible,
			"result_count", resultCount,
		)
	}()

	userID := middleware.UserIDFromCtx(r.Context())

	limit := 20
	offset := 0
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 100 {
			limit = n
		}
	}
	if v := r.URL.Query().Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			offset = n
		}
	}

	filter := repository.TicketListFilter{}
	filter.Statuses = parseTicketStatusFilter(r.URL.Query().Get("status"))
	if s := strings.TrimSpace(r.URL.Query().Get("type")); s != "" {
		tt := model.TicketType(s)
		filter.Type = &tt
	}
	if s := strings.TrimSpace(r.URL.Query().Get("q")); s != "" {
		filter.Keyword = &s
	}
	if s := strings.TrimSpace(r.URL.Query().Get("ticket_no")); s != "" {
		filter.TicketNo = &s
	}
	if s := strings.TrimSpace(r.URL.Query().Get("title")); s != "" {
		filter.Title = &s
	}
	if s := strings.TrimSpace(r.URL.Query().Get("submitter")); s != "" {
		filter.Submitter = &s
	}
	if s := strings.TrimSpace(r.URL.Query().Get("db_connection")); s != "" {
		filter.DBConnection = &s
	}
	if s := strings.TrimSpace(r.URL.Query().Get("database")); s != "" {
		filter.Database = &s
	}
	if s := r.URL.Query().Get("from"); s != "" {
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			filter.From = &t
		}
	}
	if s := r.URL.Query().Get("to"); s != "" {
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			filter.To = &t
		}
	}

	// T5: IDOR — ticket workspace permissions open the page, while workflow
	// rules narrow review/execute visibility to assigned participants.
	var err error
	fullQueueVisible, err = h.canViewFullTicketQueue(r.Context(), userID)
	timings.mark("access_check")
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "ticket access check failed")
		return
	}
	if fullQueueVisible {
		filter.VisibleToAllTickets = true
	} else {
		filter.VisibleToUserID = &userID
	}

	var visibleTickets []repository.TicketListItem
	var total int64
	if fullQueueVisible {
		visibleTickets, total, err = h.tickets.List(r.Context(), filter, limit, offset)
		timings.mark("ticket_query")
		if err != nil {
			jsonErr(w, http.StatusInternalServerError, "list tickets failed")
			return
		}
	} else {
		const candidateBatchSize = 100
		candidateOffset := 0
		for {
			candidates, candidateTotal, listErr := h.tickets.List(r.Context(), filter, candidateBatchSize, candidateOffset)
			if listErr != nil {
				jsonErr(w, http.StatusInternalServerError, "list tickets failed")
				return
			}
			// Load this batch's workflow snapshots in one query instead of one per ticket; on failure the
			// checks below simply read them individually.
			snapshotIDs := make([]uint64, 0, len(candidates))
			for index := range candidates {
				if candidates[index].SubmitterID != userID {
					snapshotIDs = append(snapshotIDs, candidates[index].ID)
				}
			}
			if prefetchErr := prefetchWorkflowSnapshots(r.Context(), h.tickets, snapshotIDs); prefetchErr != nil {
				slog.Warn("prefetch ticket workflow snapshots failed", "user_id", userID, "err", prefetchErr)
			}
			for index := range candidates {
				authorizationTicket := candidates[index].TicketForAccessCheck()
				canView, viewErr := h.canViewTicket(r.Context(), &authorizationTicket, userID)
				if viewErr != nil {
					jsonErr(w, http.StatusInternalServerError, "ticket access check failed")
					return
				}
				if !canView {
					continue
				}
				if total >= int64(offset) && len(visibleTickets) < limit {
					visibleTickets = append(visibleTickets, candidates[index])
				}
				total++
			}
			candidateOffset += len(candidates)
			if len(candidates) == 0 || int64(candidateOffset) >= candidateTotal {
				break
			}
		}
		timings.mark("ticket_visibility_scan")
	}
	if visibleTickets == nil {
		visibleTickets = []repository.TicketListItem{}
	}

	responseTickets := visibleTickets
	timings.mark("ticket_enrichment")
	resultCount = len(responseTickets)
	outcome = "success"

	jsonOK(w, map[string]any{"tickets": responseTickets, "total": total, "limit": limit, "offset": offset})
}

func (h *TicketHandler) WorkflowDashboardSummary(w http.ResponseWriter, r *http.Request) {
	summary, err := h.tickets.WorkflowDashboardSummary(r.Context())
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "load workflow dashboard summary failed")
		return
	}
	jsonOK(w, map[string]any{"summary": summary})
}

// GET /tickets/{id}/rollbacks/preview
func (h *TicketHandler) PreviewRollbackTicket(w http.ResponseWriter, r *http.Request) {
	if h.rollbacks == nil {
		jsonErr(w, http.StatusUnprocessableEntity, "rollback is not configured")
		return
	}
	sourceTicket, resolved := h.resolveTicketRef(w, r)
	if !resolved {
		return
	}
	if sourceTicket == nil {
		jsonErr(w, http.StatusNotFound, "ticket not found")
		return
	}
	userID := middleware.UserIDFromCtx(r.Context())
	canView, err := h.canViewTicket(r.Context(), sourceTicket, userID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "ticket access check failed")
		return
	}
	if !canView {
		h.forbidTicketAccess(w, r, sourceTicket, "create_rollback_ticket", "not_visible")
		return
	}
	rollbackRecords, err := h.rollbacks.ListByTicket(r.Context(), sourceTicket.ID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "load rollback failed")
		return
	}
	executions, err := h.tickets.ListExecutions(r.Context(), sourceTicket.ID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "load ticket executions failed")
		return
	}
	executionSQL := map[uint64]string{}
	for _, execRow := range executions {
		executionSQL[execRow.ID] = execRow.SQLStmt
	}
	items := []rollbackPreviewItem{}
	for _, rollbackRecord := range rollbackRecords {
		if rollbackRecord.Status != repository.RollbackStatusGenerated {
			continue
		}
		items = append(items, rollbackPreviewItem{Rollback: rollbackRecord, OriginalSQL: executionSQL[rollbackRecord.ExecutionID]})
	}
	jsonOK(w, map[string]any{"items": items, "max_ticket_sql_bytes": rollbackTicketMaxSQLBytes})
}

// GET /tickets/{id}/rollbacks/{rollbackID}/sql: the rollback SQL of one statement, for the DBA to read
// before choosing it. Long SQL is cut at a line break; the rollback ticket always gets all of it.
func (h *TicketHandler) RollbackSQL(w http.ResponseWriter, r *http.Request) {
	if h.rollbacks == nil {
		jsonErr(w, http.StatusUnprocessableEntity, "rollback is not configured")
		return
	}
	rollbackID, err := strconv.ParseUint(chi.URLParam(r, "rollbackID"), 10, 64)
	if err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid rollback id")
		return
	}
	sourceTicket, resolved := h.resolveTicketRef(w, r)
	if !resolved {
		return
	}
	if sourceTicket == nil {
		jsonErr(w, http.StatusNotFound, "ticket not found")
		return
	}
	canView, err := h.canViewTicket(r.Context(), sourceTicket, middleware.UserIDFromCtx(r.Context()))
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "ticket access check failed")
		return
	}
	if !canView {
		h.forbidTicketAccess(w, r, sourceTicket, "create_rollback_ticket", "not_visible")
		return
	}
	records, err := h.rollbacks.ListWithSQLByIDs(r.Context(), sourceTicket.ID, []uint64{rollbackID})
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "load rollback failed")
		return
	}
	if len(records) == 0 || records[0].Status != repository.RollbackStatusGenerated {
		jsonErr(w, http.StatusNotFound, "This statement has no generated rollback SQL. Reload the ticket to see its current rollback state.")
		return
	}
	sqlText, err := h.rollbacks.DecryptSQL(&records[0])
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "load rollback sql failed")
		return
	}
	total := len(sqlText)
	shown := sqlText
	if total > rollbackSQLPreviewBytes {
		shown = sqlText[:rollbackSQLPreviewBytes]
		if cut := strings.LastIndexByte(shown, '\n'); cut > 0 {
			shown = shown[:cut]
		}
		shown = strings.ToValidUTF8(shown, "")
	}
	jsonOK(w, map[string]any{"rollback_sql": shown, "truncated": len(shown) < total, "total_bytes": total})
}

// POST /tickets/{id}/rollbacks/create-ticket
func (h *TicketHandler) CreateRollbackTicketFromSelection(w http.ResponseWriter, r *http.Request) {
	if h.rollbacks == nil {
		jsonErr(w, http.StatusUnprocessableEntity, "rollback is not configured")
		return
	}
	var req createRollbackTicketRequest
	if err := bindJSON(r, &req); err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	h.createRollbackTicket(w, r, req.RollbackIDs)
}

// POST /tickets/{id}/rollbacks/{rollbackID}/create-ticket
func (h *TicketHandler) CreateRollbackTicket(w http.ResponseWriter, r *http.Request) {
	rollbackID, err := strconv.ParseUint(chi.URLParam(r, "rollbackID"), 10, 64)
	if err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid rollback id")
		return
	}
	h.createRollbackTicket(w, r, []uint64{rollbackID})
}

func (h *TicketHandler) createRollbackTicket(w http.ResponseWriter, r *http.Request, rollbackIDs []uint64) {
	if h.rollbacks == nil {
		jsonErr(w, http.StatusUnprocessableEntity, "rollback is not configured")
		return
	}
	sourceTicket, resolved := h.resolveTicketRef(w, r)
	if !resolved {
		return
	}
	if sourceTicket == nil {
		jsonErr(w, http.StatusNotFound, "ticket not found")
		return
	}
	userID := middleware.UserIDFromCtx(r.Context())
	canView, err := h.canViewTicket(r.Context(), sourceTicket, userID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "ticket access check failed")
		return
	}
	if !canView {
		h.forbidTicketAccess(w, r, sourceTicket, "create_rollback_ticket", "not_visible")
		return
	}
	if len(rollbackIDs) == 0 {
		jsonErr(w, http.StatusBadRequest, "select at least one rollback statement")
		return
	}
	selectedIDs := map[uint64]bool{}
	for _, id := range rollbackIDs {
		selectedIDs[id] = true
	}
	// Check the size on the summaries before reading any SQL: a ticket's SQL is limited, and the statements
	// of a bulk copy can add up to gigabytes.
	summaries, err := h.rollbacks.ListByTicket(r.Context(), sourceTicket.ID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "load rollback failed")
		return
	}
	var totalBytes int64
	for _, summary := range summaries {
		if selectedIDs[summary.ID] && summary.RollbackSQLBytes != nil {
			totalBytes += *summary.RollbackSQLBytes
		}
	}
	if totalBytes > rollbackTicketMaxSQLBytes {
		jsonErrCode(w, http.StatusUnprocessableEntity, "rollback_ticket_too_large", fmt.Sprintf(
			"The selected rollback SQL is %.1f MB; one ticket can hold at most %d MB. Select fewer statements and create several rollback tickets.",
			float64(totalBytes)/1048576, rollbackTicketMaxSQLBytes/1048576))
		return
	}
	// Only the chosen statements' rollback SQL is read.
	selected, err := h.rollbacks.ListWithSQLByIDs(r.Context(), sourceTicket.ID, rollbackIDs)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "load rollback failed")
		return
	}
	if len(selected) != len(selectedIDs) {
		jsonErr(w, http.StatusNotFound, "rollback not found")
		return
	}
	var rollbackSQL strings.Builder
	selectedSeqs := make([]int, 0, len(selected))
	selectedIDsForAudit := make([]uint64, 0, len(selected))
	for _, rollbackRecord := range selected {
		if rollbackRecord.Status != repository.RollbackStatusGenerated {
			jsonErr(w, http.StatusUnprocessableEntity, "rollback sql is not ready")
			return
		}
		sqlText, err := h.rollbacks.DecryptSQL(&rollbackRecord)
		if err != nil {
			jsonErr(w, http.StatusInternalServerError, "load rollback sql failed")
			return
		}
		if rollbackSQL.Len() > 0 {
			rollbackSQL.WriteString("\n\n")
		}
		rollbackSQL.WriteString(strings.TrimSpace(sqlText))
		selectedSeqs = append(selectedSeqs, rollbackRecord.Seq)
		selectedIDsForAudit = append(selectedIDsForAudit, rollbackRecord.ID)
	}
	title := fmt.Sprintf("Rollback %s", sourceTicket.TicketNo)
	if len(selected) == 1 {
		title = fmt.Sprintf("Rollback %s seq %d", sourceTicket.TicketNo, selected[0].Seq)
	}
	description := fmt.Sprintf("Rollback ticket generated from %s statement(s) %s. Review generated SQL before execution.", sourceTicket.TicketNo, formatIntList(selectedSeqs))
	created, err := h.tickets.Create(r.Context(), &model.Ticket{
		Title:          title,
		Description:    &description,
		SQLContent:     strings.TrimSpace(rollbackSQL.String()),
		TicketType:     model.TicketTypeDML,
		DBConnectionID: sourceTicket.DBConnectionID,
		DatabaseName:   sourceTicket.DatabaseName,
		SchemaName:     sourceTicket.SchemaName,
		SubmitterID:    userID,
	})
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "create rollback ticket failed")
		return
	}
	created, err = h.applyWorkflowAfterCreate(r.Context(), created, &userID, clientIP(r))
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "route rollback ticket failed")
		return
	}
	for _, rollbackRecord := range selected {
		if err := h.rollbacks.MarkSubmitted(r.Context(), rollbackRecord.ID, created.ID); err != nil {
			jsonErr(w, http.StatusInternalServerError, "link rollback ticket failed")
			return
		}
	}
	h.audit.Log(r.Context(), repository.AuditEntry{
		ActorID:      &userID,
		ActorName:    middleware.UsernameFromCtx(r.Context()),
		ActionType:   "ticket_rollback_ticket_created",
		ResourceType: "ticket",
		ResourceID:   &sourceTicket.ID,
		Details: h.ticketAuditDetails(r.Context(), sourceTicket, map[string]any{
			"rollback_ids":       selectedIDsForAudit,
			"seqs":               selectedSeqs,
			"rollback_ticket_id": created.ID,
			"rollback_ticket_no": created.TicketNo,
		}),
		IPAddress: clientIP(r),
	})
	enriched, err := h.buildTicketResponse(r.Context(), created)
	if err != nil {
		jsonOK(w, map[string]any{"ticket": created})
		return
	}
	jsonCreated(w, map[string]any{"ticket": enriched})
}

// GET /tickets/{id}
func (h *TicketHandler) Get(w http.ResponseWriter, r *http.Request) {
	// The capability checks below read the same permission data; load it once for this request.
	r = r.WithContext(withAccessCache(r.Context()))
	ticket, resolved := h.resolveTicketRef(w, r)
	if !resolved {
		return
	}
	if ticket == nil {
		jsonErr(w, http.StatusNotFound, "ticket not found")
		return
	}
	id := ticket.ID

	// T5: IDOR — only submitters, ticket-wide roles, or policy reviewers for this
	// workflow can view a ticket.
	userID := middleware.UserIDFromCtx(r.Context())
	canView, err := h.canViewTicket(r.Context(), ticket, userID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "ticket access check failed")
		return
	}
	if !canView {
		h.forbidTicketAccess(w, r, ticket, "view", "not_visible")
		return
	}

	if (ticket.Status == model.TicketStatusPendingExecution || ticket.Status == model.TicketStatusExecuting) &&
		(ticket.TicketType == model.TicketTypeDDL || ticket.TicketType == model.TicketTypeDML) {
		_ = h.ensureTicketExecutionRows(r.Context(), ticket)
	}
	executions, _ := h.tickets.ListExecutions(r.Context(), id)
	if executions == nil {
		executions = []model.TicketExecution{}
	}
	onlineDDLRuns := []model.OnlineDDLRun{}
	onlineDDLModes := map[string]any{}
	onlineDDLEligibleExecutionIDs := []uint64{}
	if h.onlineDDL != nil && ticket.TicketType == model.TicketTypeDDL {
		if lister, ok := h.onlineDDL.(ticketOnlineDDLRunLister); ok {
			onlineDDLRuns, err = lister.ListByTicket(r.Context(), id)
		}
		if err != nil {
			jsonErr(w, http.StatusInternalServerError, "get online ddl runs failed")
			return
		}
		var supportsOnlineDDL bool
		if ticket.DBConnectionID != nil && h.dbConns != nil {
			connection, connectionErr := h.dbConns.GetByID(r.Context(), *ticket.DBConnectionID)
			if connectionErr != nil {
				jsonErr(w, http.StatusInternalServerError, "get ticket connection failed")
				return
			}
			supportsOnlineDDL = onlineDDLSupportsConnection(connection)
		}
		if supportsOnlineDDL && h.settings != nil {
			platformSettings, settingsErr := h.settings.Get(r.Context())
			if settingsErr != nil {
				jsonErr(w, http.StatusInternalServerError, "get online ddl settings failed")
				return
			}
			onlineDDLModes = map[string]any{
				onlineddl.ModeGhost: map[string]any{"enabled": platformSettings.DDLGhostEnabled},
				onlineddl.ModePTOSC: map[string]any{"enabled": platformSettings.DDLPTOSCEnabled},
			}
		}
		if supportsOnlineDDL {
			onlineDDLEligibleExecutionIDs = onlineDDLEligibleExecutions(executions, nullableStringValue(ticket.DatabaseName))
		}
	}
	scopes, _ := h.tickets.ListScopes(r.Context(), id)
	if scopes == nil {
		scopes = []model.TicketScope{}
	}
	reviewResults, _ := h.tickets.ListReviewResults(r.Context(), id)
	if reviewResults == nil {
		reviewResults = []model.TicketReviewResult{}
	}
	rollbackRecords := []model.TicketExecutionRollback{}
	if h.rollbacks != nil {
		rollbackRecords, _ = h.rollbacks.ListByTicket(r.Context(), id)
		if rollbackRecords == nil {
			rollbackRecords = []model.TicketExecutionRollback{}
		}
	}
	canReview, err := h.canReviewTicket(r.Context(), ticket, userID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "ticket capability check failed")
		return
	}
	canReject, err := h.canRejectTicket(r.Context(), ticket, userID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "ticket capability check failed")
		return
	}
	canWithdraw, err := h.canWithdrawTicket(r.Context(), ticket, userID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "ticket capability check failed")
		return
	}
	canRevoke, err := h.canRevokeTicket(r.Context(), ticket, userID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "ticket capability check failed")
		return
	}
	canExecute, err := h.canExecuteTicket(r.Context(), ticket, userID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "ticket capability check failed")
		return
	}
	canStop, err := h.canStopTicket(r.Context(), ticket, userID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "ticket capability check failed")
		return
	}
	canRetryStatement := false
	if ticket.TicketType == model.TicketTypeDDL && (ticket.Status == model.TicketStatusFailed || ticket.Status == model.TicketStatusExecuting) {
		canRetryStatement, _ = h.canChangeExecutionPlan(r.Context(), ticket, userID)
	}
	canRetryLockWait, err := h.canRetryTicketLockWait(r.Context(), ticket, userID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "ticket capability check failed")
		return
	}
	lockWaitMaxRetries := 0
	if canRetryLockWait {
		lockWaitMaxRetries = h.ddlNativeLockWaitMaxRetries(r.Context())
	}
	lockWaitTimeoutSeconds := 0
	if ticket.TicketType == model.TicketTypeDDL {
		lockWaitTimeoutSeconds = h.ddlNativeLockWaitTimeoutSeconds(r.Context())
	}

	var exportDetail map[string]any
	if ticket.TicketType == model.TicketTypeSQLExport && h.exports != nil {
		exportReq, err := h.exports.GetByTicketID(r.Context(), id)
		if err != nil {
			jsonErr(w, http.StatusInternalServerError, "get export failed")
			return
		}
		if exportReq != nil {
			canDownloadExport := ticket.Status == model.TicketStatusApproved &&
				exportReq.Status == model.ExportStatusReady &&
				time.Now().Before(exportReq.ExpiresAt) &&
				(ticket.SubmitterID == userID ||
					(exportReq.ApproverID != nil && *exportReq.ApproverID == userID) ||
					middleware.HasPermission(r.Context(), permissionSQLEditorExportReview))
			exportDetail = map[string]any{
				"id":            exportReq.ID,
				"status":        exportReq.Status,
				"expires_at":    exportReq.ExpiresAt,
				"downloaded_at": exportReq.DownloadedAt,
			}
			if canDownloadExport {
				exportDetail["download_url"] = fmt.Sprintf("/api/exports/%d/download", exportReq.ID)
			}
		}
	}

	enrichedTicket, err := h.buildTicketResponse(r.Context(), ticket)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "get ticket failed")
		return
	}
	workflowParticipants, err := h.loadWorkflowParticipants(r.Context(), ticket)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "get ticket workflow failed")
		return
	}
	workflowResolution, err := h.loadWorkflowResolutionSummary(r.Context(), ticket)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "get ticket workflow failed")
		return
	}
	auditResourceType := "ticket"
	auditLogs, _, err := h.audit.List(r.Context(), repository.AuditListFilter{
		ResourceType: &auditResourceType,
		ResourceID:   &id,
	}, 200, 0)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "get ticket activity logs failed")
		return
	}
	if auditLogs == nil {
		auditLogs = []model.AuditLog{}
	}
	var workflowTrace *ticketWorkflowTrace
	if ticket.Status == model.TicketStatusNeedsAdminAttention {
		if allowed, err := h.canViewWorkflowTrace(r.Context(), userID); err != nil {
			jsonErr(w, http.StatusInternalServerError, "ticket workflow trace check failed")
			return
		} else if allowed {
			trace, err := h.loadWorkflowTrace(r.Context(), ticket)
			if err != nil {
				jsonErr(w, http.StatusInternalServerError, "get ticket workflow trace failed")
				return
			}
			workflowTrace = trace
		}
	}

	executionPlan := h.ticketDetailExecutionPlan(r.Context(), ticket)

	jsonOK(w, map[string]any{
		"ticket":                            enrichedTicket,
		"executions":                        executions,
		"execution_plan":                    executionPlan,
		"online_ddl_runs":                   onlineDDLRuns,
		"online_ddl_modes":                  onlineDDLModes,
		"online_ddl_eligible_execution_ids": onlineDDLEligibleExecutionIDs,
		"execution_rollbacks":               rollbackRecords,
		"review_results":                    reviewResults,
		"activity_logs":                     auditLogs,
		"scopes":                            scopes,
		"query_access_items":                h.mustListQueryAccessItems(r.Context(), id),
		"export_request":                    exportDetail,
		"workflow_participants":             workflowParticipants,
		"workflow_resolution":               workflowResolution,
		"workflow_resolution_trace":         workflowTrace,
		"capabilities": map[string]any{
			"can_review":   canReview,
			"can_reject":   canReject,
			"can_withdraw": canWithdraw,
			"can_revoke":   canRevoke,
			"can_execute":  canExecute,
			"can_stop":     canStop,
			// Per-statement eligibility (failed on lock_wait_timeout, under the limit) is decided by the client from the execution row.
			"can_retry_lock_wait":   canRetryLockWait,
			"can_retry_statement":   canRetryStatement,
			"lock_wait_max_retries": lockWaitMaxRetries,
			// Lets the client tell a fast MDL acquisition failure from a rolled-back INPLACE/COPY rebuild.
			"lock_wait_timeout_seconds": lockWaitTimeoutSeconds,
			"can_retry_workflow_resolution": middleware.HasPermission(r.Context(), "settings.write") &&
				ticket.Status == model.TicketStatusNeedsAdminAttention,
			"can_download_export": exportDetail != nil && exportDetail["download_url"] != nil,
		},
	})
}

// GET /tickets/{id}/progress: what changes while a ticket executes, and nothing else. The detail page asks
// for this on every statement that finishes; the full detail repeats the SQL text and review results, which
// for a ticket with hundreds of statements is megabytes per refresh.
func (h *TicketHandler) Progress(w http.ResponseWriter, r *http.Request) {
	r = r.WithContext(withAccessCache(r.Context()))
	ticket, resolved := h.resolveTicketRef(w, r)
	if !resolved {
		return
	}
	if ticket == nil {
		jsonErr(w, http.StatusNotFound, "ticket not found")
		return
	}
	canView, err := h.canViewTicket(r.Context(), ticket, middleware.UserIDFromCtx(r.Context()))
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "ticket access check failed")
		return
	}
	if !canView {
		h.forbidTicketAccess(w, r, ticket, "view", "not_visible")
		return
	}
	executions, err := h.tickets.ListExecutionProgress(r.Context(), ticket.ID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "get ticket executions failed")
		return
	}
	rollbackRecords := []model.TicketExecutionRollback{}
	if h.rollbacks != nil {
		if rollbackRecords, err = h.rollbacks.ListByTicket(r.Context(), ticket.ID); err != nil {
			jsonErr(w, http.StatusInternalServerError, "get ticket rollbacks failed")
			return
		}
	}
	jsonOK(w, map[string]any{
		"status":              ticket.Status,
		"updated_at":          ticket.UpdatedAt,
		"executions":          executions,
		"execution_rollbacks": rollbackRecords,
	})
}

func (h *TicketHandler) loadWorkflowParticipants(ctx context.Context, ticket *model.Ticket) (ticketWorkflowParticipants, error) {
	participants := ticketWorkflowParticipants{
		Reviewers: []string{},
		Executors: []string{},
	}
	if ticket == nil || h.users == nil {
		return participants, nil
	}

	resolution, err := h.ticketWorkflowResolution(ctx, ticket)
	if err != nil {
		return participants, err
	}
	if resolution == nil {
		return participants, nil
	}
	participants.Reviewers, err = h.lookupUsernamesByIDs(ctx, resolution.ApprovalUserIDs)
	if err != nil {
		return participants, err
	}
	if isExecutableTicketType(ticket.TicketType) {
		participants.Executors, err = h.lookupUsernamesByIDs(ctx, resolution.ExecutorUserIDs)
		if err != nil {
			return participants, err
		}
	}

	return participants, nil
}

func (h *TicketHandler) loadWorkflowResolutionSummary(ctx context.Context, ticket *model.Ticket) (*ticketWorkflowResolutionSummary, error) {
	resolution, err := h.ticketWorkflowResolution(ctx, ticket)
	if err != nil {
		return nil, err
	}
	if resolution == nil {
		return nil, nil
	}
	return &ticketWorkflowResolutionSummary{
		ApprovalEnabled: resolution.ApprovalEnabled,
		ExecutionMode:   normalizeWorkflowExecutionMode(resolution.ExecutionMode),
	}, nil
}

func (h *TicketHandler) canViewWorkflowTrace(ctx context.Context, userID uint64) (bool, error) {
	if h.users == nil || userID == 0 {
		return false, nil
	}
	user, err := h.users.GetByID(ctx, userID)
	if err != nil {
		return false, err
	}
	if user != nil && (user.Username == "admin" || user.IsProtected) {
		return true, nil
	}
	groups, err := h.users.GetAuthGroups(ctx, userID)
	if err != nil {
		return false, err
	}
	for _, group := range groups {
		if group == model.AuthGroupAdmin {
			return true, nil
		}
	}
	return false, nil
}

func (h *TicketHandler) loadWorkflowTrace(ctx context.Context, ticket *model.Ticket) (*ticketWorkflowTrace, error) {
	if h.tickets == nil || ticket == nil {
		return nil, nil
	}
	snapshot, err := h.tickets.GetWorkflowSnapshot(ctx, ticket.ID)
	if err != nil {
		return nil, err
	}
	if snapshot == nil {
		return nil, nil
	}
	trace := &ticketWorkflowTrace{
		RuleID:          snapshot.RuleID,
		RuleName:        snapshot.RuleName,
		ApprovalEnabled: snapshot.ApprovalEnabled,
		ExecutionMode:   normalizeWorkflowExecutionMode(snapshot.ExecutionMode),
		ApprovalUserIDs: append([]uint64{}, snapshot.ApprovalUserIDs...),
		ExecutorUserIDs: append([]uint64{}, snapshot.ExecutorUserIDs...),
		AdminUserIDs:    append([]uint64{}, snapshot.AdminUserIDs...),
		ErrorCode:       snapshot.ErrorCode,
		ErrorMessage:    snapshot.ErrorMessage,
		ResolvedAt:      snapshot.ResolvedAt,
	}
	if strings.TrimSpace(snapshot.ResolutionTrace) != "" {
		trace.ResolutionTrace = json.RawMessage(snapshot.ResolutionTrace)
	}
	trace.ApprovalUsers, err = h.lookupWorkflowTraceUsers(ctx, trace.ApprovalUserIDs)
	if err != nil {
		return nil, err
	}
	trace.ExecutorUsers, err = h.lookupWorkflowTraceUsers(ctx, trace.ExecutorUserIDs)
	if err != nil {
		return nil, err
	}
	trace.AdminUsers, err = h.lookupWorkflowTraceUsers(ctx, trace.AdminUserIDs)
	if err != nil {
		return nil, err
	}
	missingApprovalGroups, missingExecutorGroups := extractMissingWorkflowGroups(snapshot.ResolutionTrace)
	trace.MissingApprovalGroups, err = h.lookupWorkflowTraceAuthGroups(ctx, missingApprovalGroups)
	if err != nil {
		return nil, err
	}
	trace.MissingExecutorGroups, err = h.lookupWorkflowTraceAuthGroups(ctx, missingExecutorGroups)
	if err != nil {
		return nil, err
	}
	return trace, nil
}

func extractMissingWorkflowGroups(raw string) ([]string, []string) {
	if strings.TrimSpace(raw) == "" {
		return []string{}, []string{}
	}
	var payload struct {
		MissingApprovalGroups []string `json:"missing_approval_groups"`
		MissingExecutorGroups []string `json:"missing_executor_groups"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return []string{}, []string{}
	}
	return payload.MissingApprovalGroups, payload.MissingExecutorGroups
}

func (h *TicketHandler) lookupWorkflowTraceUsers(ctx context.Context, userIDs []uint64) ([]workflowTraceUser, error) {
	if len(userIDs) == 0 {
		return []workflowTraceUser{}, nil
	}
	if h.users == nil {
		users := make([]workflowTraceUser, 0, len(userIDs))
		for _, id := range userIDs {
			users = append(users, workflowTraceUser{ID: id, Username: strconv.FormatUint(id, 10)})
		}
		return users, nil
	}
	records, err := h.users.ListByIDs(ctx, userIDs)
	if err != nil {
		return nil, err
	}
	byID := make(map[uint64]string, len(records))
	for _, user := range records {
		byID[user.ID] = user.Username
	}
	users := make([]workflowTraceUser, 0, len(userIDs))
	for _, id := range userIDs {
		username := byID[id]
		if strings.TrimSpace(username) == "" {
			username = strconv.FormatUint(id, 10)
		}
		users = append(users, workflowTraceUser{ID: id, Username: username})
	}
	return users, nil
}

func (h *TicketHandler) lookupWorkflowTraceAuthGroups(ctx context.Context, groupKeys []string) ([]workflowTraceAuthGroup, error) {
	if len(groupKeys) == 0 {
		return []workflowTraceAuthGroup{}, nil
	}
	uniqueKeys := make([]string, 0, len(groupKeys))
	seen := make(map[string]struct{}, len(groupKeys))
	for _, groupKey := range groupKeys {
		normalized := strings.TrimSpace(groupKey)
		if normalized == "" {
			continue
		}
		if _, ok := seen[normalized]; ok {
			continue
		}
		seen[normalized] = struct{}{}
		uniqueKeys = append(uniqueKeys, normalized)
	}
	if h.authGroups == nil {
		groups := make([]workflowTraceAuthGroup, 0, len(uniqueKeys))
		for _, groupKey := range uniqueKeys {
			groups = append(groups, workflowTraceAuthGroup{GroupKey: groupKey, Name: groupKey})
		}
		return groups, nil
	}
	records, err := h.authGroups.ListByKeys(ctx, uniqueKeys)
	if err != nil {
		return nil, err
	}
	byKey := make(map[string]string, len(records))
	for _, group := range records {
		byKey[group.GroupKey] = group.Name
	}
	groups := make([]workflowTraceAuthGroup, 0, len(uniqueKeys))
	for _, groupKey := range uniqueKeys {
		name := byKey[groupKey]
		if strings.TrimSpace(name) == "" {
			name = groupKey
		}
		groups = append(groups, workflowTraceAuthGroup{GroupKey: groupKey, Name: name})
	}
	return groups, nil
}

// POST /tickets/{id}/retry-workflow-resolution
func (h *TicketHandler) RetryWorkflowResolution(w http.ResponseWriter, r *http.Request) {
	ticket, resolved := h.resolveTicketRef(w, r)
	if !resolved {
		return
	}
	if ticket == nil {
		jsonErr(w, http.StatusNotFound, "ticket not found")
		return
	}
	id := ticket.ID
	if !middleware.HasPermission(r.Context(), "settings.write") {
		h.forbidTicketAccess(w, r, ticket, "retry_workflow_resolution", "missing_settings_write")
		return
	}
	if ticket.Status != model.TicketStatusNeedsAdminAttention {
		jsonErr(w, http.StatusUnprocessableEntity, "ticket is not waiting for admin attention")
		return
	}
	resolution, err := resolveTicketWorkflow(r.Context(), h.settings, h.users, ticket)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "resolve workflow failed")
		return
	}
	if err := h.tickets.SaveWorkflowSnapshot(r.Context(), ticket.ID, resolution); err != nil {
		jsonErr(w, http.StatusInternalServerError, "save workflow snapshot failed")
		return
	}
	actorID := middleware.UserIDFromCtx(r.Context())
	if resolution == nil || resolution.ErrorCode != "" {
		h.audit.Log(r.Context(), repository.AuditEntry{
			ActorID:      &actorID,
			ActorName:    middleware.UsernameFromCtx(r.Context()),
			ActionType:   "workflow_resolution_retry_failed",
			ResourceType: "ticket",
			ResourceID:   &id,
			Details:      h.workflowAuditDetails(r.Context(), ticket, resolution),
			IPAddress:    clientIP(r),
		})
		h.dispatchTicketNotification(r.Context(), ticket, ticketEventNeedsAdmin, &actorID, "Workflow Rule 仍無法解析，工單維持需管理員處理狀態。")
		jsonOK(w, map[string]any{"ticket": ticket, "workflow_resolution": resolution})
		return
	}
	target := model.TicketStatusPendingReview
	if !resolution.ApprovalEnabled {
		target = model.TicketStatusApproved
	}
	comment := "Workflow Rule 已重新解析。"
	ok, err := h.tickets.UpdateStatus(r.Context(), id, model.TicketStatusNeedsAdminAttention, target, nil, &comment, nil)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "update ticket status failed")
		return
	}
	if !ok {
		jsonErr(w, http.StatusConflict, "ticket status changed concurrently")
		return
	}
	updated, _ := h.tickets.GetByID(r.Context(), id)
	if updated == nil {
		updated = ticket
		updated.Status = target
	}
	h.audit.Log(r.Context(), repository.AuditEntry{
		ActorID:      &actorID,
		ActorName:    middleware.UsernameFromCtx(r.Context()),
		ActionType:   "workflow_resolution_retry",
		ResourceType: "ticket",
		ResourceID:   &id,
		Details:      h.workflowAuditDetails(r.Context(), updated, resolution),
		IPAddress:    clientIP(r),
	})
	if target == model.TicketStatusApproved {
		updated, err = h.finishNoApprovalWorkflow(r.Context(), updated, &actorID, resolution)
		if err != nil {
			jsonErr(w, http.StatusInternalServerError, "finish no-approval workflow failed")
			return
		}
	} else {
		h.dispatchTicketNotification(r.Context(), updated, ticketEventPendingReview, &actorID, "Workflow Rule 已重新解析，工單等待 reviewer 處理。")
	}
	h.publishTicketUpdate(r.Context(), updated, &actorID)
	jsonOK(w, map[string]any{"ticket": updated, "workflow_resolution": resolution})
}

func (h *TicketHandler) RetryWorkflowResolutionBatch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TicketIDs []uint64 `json:"ticket_ids"`
	}
	_ = bindJSON(r, &req)

	tickets := []model.Ticket{}
	if len(req.TicketIDs) > 0 {
		for _, id := range req.TicketIDs {
			ticket, err := h.tickets.GetByID(r.Context(), id)
			if err != nil {
				jsonErr(w, http.StatusInternalServerError, "load ticket failed")
				return
			}
			if ticket != nil && ticket.Status == model.TicketStatusNeedsAdminAttention {
				tickets = append(tickets, *ticket)
			}
		}
	} else {
		list, err := h.tickets.ListNeedsAdminAttention(r.Context(), 500)
		if err != nil {
			jsonErr(w, http.StatusInternalServerError, "list needs-admin tickets failed")
			return
		}
		tickets = list
	}

	actorID := middleware.UserIDFromCtx(r.Context())
	results := make([]map[string]any, 0, len(tickets))
	for _, item := range tickets {
		ticket := item
		resolution, err := resolveTicketWorkflow(r.Context(), h.settings, h.users, &ticket)
		if err != nil {
			results = append(results, map[string]any{"ticket_id": ticket.ID, "status": "failed", "error": err.Error()})
			continue
		}
		if err := h.tickets.SaveWorkflowSnapshot(r.Context(), ticket.ID, resolution); err != nil {
			results = append(results, map[string]any{"ticket_id": ticket.ID, "status": "failed", "error": err.Error()})
			continue
		}
		if resolution == nil || resolution.ErrorCode != "" {
			h.dispatchTicketNotification(r.Context(), &ticket, ticketEventNeedsAdmin, &actorID, "Workflow Rule 仍無法解析，工單維持需管理員處理狀態。")
			results = append(results, map[string]any{"ticket_id": ticket.ID, "status": "needs_admin_attention", "workflow_resolution": resolution})
			continue
		}
		target := model.TicketStatusPendingReview
		if !resolution.ApprovalEnabled {
			target = model.TicketStatusApproved
		}
		comment := "Workflow Rule 已批次重新解析。"
		ok, err := h.tickets.UpdateStatus(r.Context(), ticket.ID, model.TicketStatusNeedsAdminAttention, target, nil, &comment, nil)
		if err != nil || !ok {
			errorText := "ticket status changed concurrently"
			if err != nil {
				errorText = err.Error()
			}
			results = append(results, map[string]any{"ticket_id": ticket.ID, "status": "failed", "error": errorText})
			continue
		}
		updated, _ := h.tickets.GetByID(r.Context(), ticket.ID)
		if updated == nil {
			updated = &ticket
			updated.Status = target
		}
		if target == model.TicketStatusApproved {
			updated, err = h.finishNoApprovalWorkflow(r.Context(), updated, &actorID, resolution)
			if err != nil {
				results = append(results, map[string]any{"ticket_id": ticket.ID, "status": "failed", "error": err.Error()})
				continue
			}
		} else {
			h.dispatchTicketNotification(r.Context(), updated, ticketEventPendingReview, &actorID, "Workflow Rule 已批次重新解析，工單等待 reviewer 處理。")
		}
		h.publishTicketUpdate(r.Context(), updated, &actorID)
		results = append(results, map[string]any{"ticket_id": ticket.ID, "status": string(target), "workflow_resolution": resolution})
	}
	jsonOK(w, map[string]any{"results": results})
}

func (h *TicketHandler) buildTicketResponse(ctx context.Context, ticket *model.Ticket) (ticketResponse, error) {
	response := ticketResponse{Ticket: *ticket}

	if ticket.DBConnectionID != nil {
		conn, err := h.dbConns.GetAnyByID(ctx, *ticket.DBConnectionID)
		if err != nil {
			return ticketResponse{}, fmt.Errorf("load db connection %d: %w", *ticket.DBConnectionID, err)
		}
		if conn != nil {
			response.DBConnectionName = &conn.Name
			response.DBConnectionDeletedAt = conn.DeletedAt
			response.DBConnectionType = &conn.DBType
		}
	}

	submitterName, err := h.lookupUsername(ctx, ticket.SubmitterID)
	if err != nil {
		return ticketResponse{}, err
	}
	response.SubmitterName = submitterName
	if ticket.SubmittedViaAgentID != nil {
		agentName, err := h.lookupUsername(ctx, *ticket.SubmittedViaAgentID)
		if err != nil {
			return ticketResponse{}, err
		}
		response.SubmittedViaAgentName = &agentName
	}

	if ticket.ReviewerID != nil {
		reviewerName, err := h.lookupUsername(ctx, *ticket.ReviewerID)
		if err != nil {
			return ticketResponse{}, err
		}
		response.ReviewerName = &reviewerName
	}

	if ticket.ExecutorID != nil {
		executorName, err := h.lookupUsername(ctx, *ticket.ExecutorID)
		if err != nil {
			return ticketResponse{}, err
		}
		response.ExecutorName = &executorName
	}

	if ticket.RevokedBy != nil {
		revokedByName, err := h.lookupUsername(ctx, *ticket.RevokedBy)
		if err != nil {
			return ticketResponse{}, err
		}
		response.RevokedByName = &revokedByName
	}

	return response, nil
}

// buildTicketResponses is buildTicketResponse for a list: it loads every
// connection and user the tickets refer to in two queries instead of several
// per ticket. The result matches calling buildTicketResponse on each ticket.
func (h *TicketHandler) buildTicketResponses(ctx context.Context, tickets []model.Ticket) ([]ticketResponse, error) {
	connIDSet := map[uint64]struct{}{}
	userIDSet := map[uint64]struct{}{}
	for _, ticket := range tickets {
		if ticket.DBConnectionID != nil {
			connIDSet[*ticket.DBConnectionID] = struct{}{}
		}
		userIDSet[ticket.SubmitterID] = struct{}{}
		if ticket.SubmittedViaAgentID != nil {
			userIDSet[*ticket.SubmittedViaAgentID] = struct{}{}
		}
		for _, id := range []*uint64{ticket.ReviewerID, ticket.ExecutorID, ticket.RevokedBy} {
			if id != nil {
				userIDSet[*id] = struct{}{}
			}
		}
	}

	connLabels := map[uint64]repository.DBConnectionLabel{}
	if len(connIDSet) > 0 {
		labels, err := h.dbConns.ListLabelsByIDs(ctx, sortedUint64Keys(connIDSet))
		if err != nil {
			return nil, fmt.Errorf("load db connections: %w", err)
		}
		for _, label := range labels {
			connLabels[label.ID] = label
		}
	}

	usernames := map[uint64]string{}
	if h.users != nil && len(userIDSet) > 0 {
		users, err := h.users.ListByIDs(ctx, sortedUint64Keys(userIDSet))
		if err != nil {
			return nil, fmt.Errorf("load users: %w", err)
		}
		for _, user := range users {
			usernames[user.ID] = user.Username
		}
	}
	// Same fallback as lookupUsername: an unknown user shows as its id.
	username := func(id uint64) string {
		if name, ok := usernames[id]; ok {
			return name
		}
		return strconv.FormatUint(id, 10)
	}

	responses := make([]ticketResponse, 0, len(tickets))
	for _, ticket := range tickets {
		response := ticketResponse{Ticket: ticket}
		if ticket.DBConnectionID != nil {
			if label, ok := connLabels[*ticket.DBConnectionID]; ok {
				name, dbType := label.Name, label.DBType
				response.DBConnectionName = &name
				response.DBConnectionDeletedAt = label.DeletedAt
				response.DBConnectionType = &dbType
			}
		}
		response.SubmitterName = username(ticket.SubmitterID)
		if ticket.SubmittedViaAgentID != nil {
			name := username(*ticket.SubmittedViaAgentID)
			response.SubmittedViaAgentName = &name
		}
		if ticket.ReviewerID != nil {
			name := username(*ticket.ReviewerID)
			response.ReviewerName = &name
		}
		if ticket.ExecutorID != nil {
			name := username(*ticket.ExecutorID)
			response.ExecutorName = &name
		}
		if ticket.RevokedBy != nil {
			name := username(*ticket.RevokedBy)
			response.RevokedByName = &name
		}
		responses = append(responses, response)
	}
	return responses, nil
}

// parseTicketStatusFilter reads the list endpoint's status parameter: one status, or several separated by
// commas ("failed,stopped,interrupted"), which is how the dashboard's ticket lists link to the full list.
// Blanks and repeats are dropped; a value that is not a status simply matches no ticket.
func parseTicketStatusFilter(raw string) []model.TicketStatus {
	var statuses []model.TicketStatus
	seen := map[model.TicketStatus]struct{}{}
	for _, part := range strings.Split(raw, ",") {
		status := model.TicketStatus(strings.TrimSpace(part))
		if status == "" {
			continue
		}
		if _, ok := seen[status]; ok {
			continue
		}
		seen[status] = struct{}{}
		statuses = append(statuses, status)
	}
	return statuses
}

func sortedUint64Keys(set map[uint64]struct{}) []uint64 {
	keys := make([]uint64, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func (h *TicketHandler) lookupUsername(ctx context.Context, userID uint64) (string, error) {
	if h.users == nil {
		return strconv.FormatUint(userID, 10), nil
	}
	user, err := h.users.GetByID(ctx, userID)
	if err != nil {
		return "", fmt.Errorf("load user %d: %w", userID, err)
	}
	if user == nil {
		return strconv.FormatUint(userID, 10), nil
	}
	return user.Username, nil
}

func (h *TicketHandler) auditActorName(ctx context.Context, actorID *uint64, fallback string) string {
	if strings.TrimSpace(fallback) != "" {
		return strings.TrimSpace(fallback)
	}
	if actorID == nil || h.users == nil {
		return ""
	}
	if *actorID == 0 {
		// No user: the platform acted on its own (automatic execution).
		return "workflow automation"
	}
	name, err := h.lookupUsername(ctx, *actorID)
	if err != nil {
		return ""
	}
	return name
}

func (h *TicketHandler) lookupUsernamesByIDs(ctx context.Context, userIDs []uint64) ([]string, error) {
	if len(userIDs) == 0 || h.users == nil {
		return []string{}, nil
	}
	users, err := h.users.ListByIDs(ctx, userIDs)
	if err != nil {
		return nil, err
	}
	usernames := make([]string, 0, len(users))
	for _, user := range users {
		if user.Username == "" {
			continue
		}
		usernames = append(usernames, user.Username)
	}
	return usernames, nil
}

// POST /tickets/{id}/approve
func (h *TicketHandler) Approve(w http.ResponseWriter, r *http.Request) {
	ticket, resolved := h.resolveTicketRef(w, r)
	if !resolved {
		return
	}
	if ticket == nil {
		jsonErr(w, http.StatusNotFound, "ticket not found")
		return
	}
	id := ticket.ID

	var req struct {
		Comment *string `json:"comment"`
	}
	bindJSON(r, &req)
	comment := trimOptionalString(req.Comment)

	userID := middleware.UserIDFromCtx(r.Context())
	allowed, err := h.canRejectTicket(r.Context(), ticket, userID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "ticket review check failed")
		return
	}
	if !allowed {
		h.forbidTicketAccess(w, r, ticket, "approve", "not_reviewer")
		return
	}

	targetStatus := model.TicketStatusApproved
	if ticket.TicketType == model.TicketTypeDDL || ticket.TicketType == model.TicketTypeDML || ticket.TicketType == model.TicketTypeRedisCommand {
		targetStatus = model.TicketStatusPendingExecution
	}

	if err := ticketsm.ValidateTransition(ticket.Status, model.TicketStatusApproved); err != nil {
		jsonErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}

	var ok bool
	if ticket.TicketType == model.TicketTypeSensitiveQueryAccess && ticket.ApprovedDurationMinutes != nil {
		approvedUntil := time.Now().Add(time.Duration(*ticket.ApprovedDurationMinutes) * time.Minute)
		ok, err = h.tickets.ApproveSensitiveAccess(r.Context(), id, ticket.Status, userID, approvedUntil)
	} else if ticket.TicketType == model.TicketTypeQueryAccess {
		if h.queryAccess == nil {
			jsonErr(w, http.StatusInternalServerError, "query access repository is not configured")
			return
		}
		var expiresAt *time.Time
		if ticket.ApprovedDurationMinutes != nil && *ticket.ApprovedDurationMinutes > 0 {
			value := time.Now().UTC().Add(time.Duration(*ticket.ApprovedDurationMinutes) * time.Minute)
			expiresAt = &value
		}
		ok, err = h.queryAccess.ApproveTicket(r.Context(), id, ticket.Status, userID, comment, ticket.SubmitterID, expiresAt)
	} else {
		ok, err = h.tickets.UpdateStatus(r.Context(), id,
			ticket.Status, model.TicketStatusApproved,
			&userID, comment, nil,
		)
	}
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "update failed")
		return
	}
	if !ok {
		jsonErr(w, http.StatusConflict, "ticket status changed concurrently")
		return
	}

	auditDetails := h.ticketAuditDetails(r.Context(), ticket, nil)
	if comment != nil {
		auditDetails["comment"] = *comment
	}
	h.audit.Log(r.Context(), repository.AuditEntry{
		ActorID:      &userID,
		ActorName:    middleware.UsernameFromCtx(r.Context()),
		ActionType:   "ticket_approve",
		ResourceType: "ticket",
		ResourceID:   &id,
		Details:      auditDetails,
		IPAddress:    clientIP(r),
	})

	body := fmt.Sprintf("Ticket %s has been approved", ticket.TicketNo)
	if comment != nil {
		body += " — " + *comment
	}
	if ticket.TicketType == model.TicketTypeSQLExport {
		if _, err := h.ensureReadyExportRequest(r.Context(), ticket, &userID); err != nil {
			jsonErr(w, http.StatusInternalServerError, "create ready export failed")
			return
		}
	}
	if targetStatus == model.TicketStatusPendingExecution {
		ok, err = h.tickets.UpdateStatus(r.Context(), id,
			model.TicketStatusApproved, model.TicketStatusPendingExecution,
			&userID, comment, nil,
		)
		if err != nil {
			jsonErr(w, http.StatusInternalServerError, "move to pending execution failed")
			return
		}
		if !ok {
			jsonErr(w, http.StatusConflict, "ticket status changed concurrently")
			return
		}
		updated, _ := h.tickets.GetByID(r.Context(), id)
		if updated != nil {
			ticket = updated
		}
		h.ensureTicketExecutionPlanBestEffort(r.Context(), ticket)
		resolution, resolveErr := h.ticketWorkflowResolution(r.Context(), ticket)
		if resolveErr != nil {
			jsonErr(w, http.StatusInternalServerError, "load workflow resolution failed")
			return
		}
		if h.shouldAutoExecuteAfterApproval(ticket, resolution) {
			if err := h.startWorkflowAutoExecution(r.Context(), ticket, &userID, resolution, "Workflow Rule 設定為審批後自動執行，系統已開始執行。"); err != nil {
				jsonErr(w, http.StatusInternalServerError, "workflow auto execution start failed")
				return
			}
		} else {
			h.dispatchTicketNotification(r.Context(), ticket, ticketEventPendingExecution, &userID, "reviewer 已通過審核，工單已進入待執行隊列。")
		}
	} else {
		h.dispatchTicketNotification(r.Context(), ticket, ticketEventApproved, &userID, body)
	}

	updated, err := h.tickets.GetByID(r.Context(), id)
	if err != nil {
		slog.Warn("load ticket after approve failed", "ticket_id", id, "err", err)
		updated = ticket
	} else if updated == nil {
		updated = ticket
	}
	h.publishTicketUpdate(r.Context(), updated, &userID)
	jsonOK(w, updated)
}

func (h *TicketHandler) shouldAutoExecuteAfterApproval(ticket *model.Ticket, resolution *model.WorkflowResolution) bool {
	if ticket == nil || resolution == nil {
		return false
	}
	if h.appEnv == "production" {
		return false
	}
	if resolution.ExecutionMode != workflowExecutionModeAutoApproval {
		return false
	}
	return ticket.TicketType == model.TicketTypeDDL || ticket.TicketType == model.TicketTypeDML || ticket.TicketType == model.TicketTypeRedisCommand
}

func (h *TicketHandler) moveApprovedTicketToPendingExecution(ctx context.Context, ticket *model.Ticket, actorID *uint64, comment *string) error {
	if ticket == nil || h.tickets == nil {
		return nil
	}
	ok, err := h.tickets.UpdateStatus(ctx, ticket.ID, model.TicketStatusApproved, model.TicketStatusPendingExecution, actorID, comment, nil)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("ticket status changed concurrently")
	}
	return nil
}

func (h *TicketHandler) startWorkflowAutoExecution(ctx context.Context, ticket *model.Ticket, actorID *uint64, resolution *model.WorkflowResolution, notification string) error {
	if ticket == nil || h.tickets == nil {
		return nil
	}
	if err := h.enforceChangePlanExecutionGate(ctx, ticket, 0); err != nil {
		return err
	}
	if h.ticketHasExecutionPlan(ctx, ticket) {
		// A ticket with an execution plan runs by it. Confirming the plan (dry-runs included) and waiting
		// for a busy table take minutes, so that happens in the background and the approval returns now.
		go h.runWorkflowAutoExecutionByPlanSafely(ticket, actorID, resolution, notification)
		return nil
	}
	return h.beginWorkflowAutoRun(ctx, ticket, actorID, resolution, notification, model.TicketExecutionRunModeWorkflowAuto, nil)
}

// beginWorkflowAutoRun moves the ticket to executing and starts the run that needs no person.
func (h *TicketHandler) beginWorkflowAutoRun(ctx context.Context, ticket *model.Ticket, actorID *uint64, resolution *model.WorkflowResolution, notification, mode string, extraAudit map[string]any) error {
	ok, err := h.tickets.StartExecution(ctx, ticket.ID, 0, mode, nil)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("ticket already taken by another executor")
	}
	ticket.ExecutionRunMode = &mode
	details := map[string]any{
		"automated":          true,
		"workflow_rule_name": resolution.RuleName,
		"execution_mode":     resolution.ExecutionMode,
	}
	if actorID != nil {
		details["actor_id"] = *actorID
	}
	if resolution.RuleID != nil {
		details["workflow_rule_id"] = *resolution.RuleID
	}
	for key, value := range extraAudit {
		details[key] = value
	}
	details = h.ticketAuditDetails(ctx, ticket, details)
	h.audit.Log(ctx, repository.AuditEntry{
		ActorID:      actorID,
		ActorName:    h.auditActorName(ctx, actorID, middleware.UsernameFromCtx(ctx)),
		ActionType:   "workflow_auto_execute_start",
		ResourceType: "ticket",
		ResourceID:   &ticket.ID,
		Details:      details,
	})
	// No "pending execution" notification here: the platform is running the ticket and nobody has to act.
	// The executors a rule names are only told when the automatic run cannot start or fails, and the
	// submitter when it completes. (Sending it here once notified every executor of every automatic ticket.)
	go h.runTicketExecutionSafely(ticket, 0, ticketExecutionRunOptions{
		Automated:        true,
		ReviewerID:       optionalUint64Value(actorID),
		WorkflowRuleID:   resolution.RuleID,
		WorkflowRuleName: resolution.RuleName,
	})
	return nil
}

func optionalUint64Value(value *uint64) uint64 {
	if value == nil {
		return 0
	}
	return *value
}

// POST /tickets/{id}/reject
func (h *TicketHandler) Reject(w http.ResponseWriter, r *http.Request) {
	ticket, resolved := h.resolveTicketRef(w, r)
	if !resolved {
		return
	}
	if ticket == nil {
		jsonErr(w, http.StatusNotFound, "ticket not found")
		return
	}
	id := ticket.ID

	var req struct {
		Reason string `json:"reason"`
	}
	if err := bindJSON(r, &req); err != nil || req.Reason == "" {
		jsonErr(w, http.StatusUnprocessableEntity, "rejection reason is required")
		return
	}

	userID := middleware.UserIDFromCtx(r.Context())
	allowed, err := h.canRejectTicket(r.Context(), ticket, userID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "ticket review check failed")
		return
	}
	if !allowed {
		h.forbidTicketAccess(w, r, ticket, "reject", "not_reviewer_or_executor")
		return
	}

	if err := ticketsm.ValidateTransition(ticket.Status, model.TicketStatusRejected); err != nil {
		jsonErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}

	isExecutionStageReject := ticket.Status == model.TicketStatusApproved || ticket.Status == model.TicketStatusPendingExecution
	reviewerID := &userID
	if isExecutionStageReject {
		reviewerID = nil
	}

	ok, err := h.tickets.UpdateStatus(r.Context(), id,
		ticket.Status, model.TicketStatusRejected,
		reviewerID, nil, &req.Reason,
	)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "update failed")
		return
	}
	if !ok {
		jsonErr(w, http.StatusConflict, "ticket status changed concurrently")
		return
	}
	if isExecutionStageReject {
		_ = h.tickets.SetExecutorIfEmpty(r.Context(), id, userID)
	}

	h.audit.Log(r.Context(), repository.AuditEntry{
		ActorID:      &userID,
		ActorName:    middleware.UsernameFromCtx(r.Context()),
		ActionType:   "ticket_reject",
		ResourceType: "ticket",
		ResourceID:   &id,
		Details:      map[string]string{"reason": req.Reason},
		IPAddress:    clientIP(r),
	})

	rejectDetail := req.Reason
	if isExecutionStageReject {
		rejectDetail = "執行階段駁回：" + req.Reason
	}
	h.dispatchTicketNotification(r.Context(), ticket, ticketEventRejected, &userID, rejectDetail)

	h.publishTicketUpdateByID(r.Context(), id, ticket, &userID)
	updated, _ := h.tickets.GetByID(r.Context(), id)
	jsonOK(w, updated)
}

// POST /tickets/{id}/withdraw
func (h *TicketHandler) Withdraw(w http.ResponseWriter, r *http.Request) {
	ticket, resolved := h.resolveTicketRef(w, r)
	if !resolved {
		return
	}
	if ticket == nil {
		jsonErr(w, http.StatusNotFound, "ticket not found")
		return
	}
	id := ticket.ID

	var req struct {
		Reason *string `json:"reason"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if err := bindJSON(r, &req); err != nil {
			jsonErr(w, http.StatusBadRequest, "invalid withdraw request")
			return
		}
	}
	var reason *string
	if req.Reason != nil {
		trimmed := strings.TrimSpace(*req.Reason)
		if trimmed != "" {
			reason = &trimmed
		}
	}

	userID := middleware.UserIDFromCtx(r.Context())
	allowed, err := h.canWithdrawTicket(r.Context(), ticket, userID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "ticket withdraw check failed")
		return
	}
	if !allowed {
		h.forbidTicketAccess(w, r, ticket, "withdraw", "not_submitter")
		return
	}

	if err := ticketsm.ValidateTransition(ticket.Status, model.TicketStatusWithdrawn); err != nil {
		jsonErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}

	ok, err := h.tickets.UpdateStatus(r.Context(), id, ticket.Status, model.TicketStatusWithdrawn, nil, nil, reason)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "withdraw failed")
		return
	}
	if !ok {
		jsonErr(w, http.StatusConflict, "ticket status changed concurrently")
		return
	}

	auditDetails := map[string]string{"status": string(model.TicketStatusWithdrawn)}
	notificationDetail := "工單撤銷。"
	if reason != nil {
		auditDetails["reason"] = *reason
		notificationDetail = *reason
	}
	h.audit.Log(r.Context(), repository.AuditEntry{
		ActorID:      &userID,
		ActorName:    middleware.UsernameFromCtx(r.Context()),
		ActionType:   "ticket_withdraw",
		ResourceType: "ticket",
		ResourceID:   &id,
		Details:      auditDetails,
		IPAddress:    clientIP(r),
	})

	h.dispatchTicketNotification(r.Context(), ticket, ticketEventWithdrawn, &userID, notificationDetail)

	h.publishTicketUpdateByID(r.Context(), id, ticket, &userID)
	updated, _ := h.tickets.GetByID(r.Context(), id)
	jsonOK(w, updated)
}

// POST /tickets/{id}/stop — DBA/Admin only; stops an executing ticket
func (h *TicketHandler) Stop(w http.ResponseWriter, r *http.Request) {
	ticket, resolved := h.resolveTicketRef(w, r)
	if !resolved {
		return
	}
	if ticket == nil {
		jsonErr(w, http.StatusNotFound, "ticket not found")
		return
	}
	id := ticket.ID
	userID := middleware.UserIDFromCtx(r.Context())
	allowed, err := h.canStopTicket(r.Context(), ticket, userID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "ticket stop check failed")
		return
	}
	if !allowed {
		h.forbidTicketAccess(w, r, ticket, "stop", "not_executor_or_admin")
		return
	}

	if cancelled, cancelErr := h.cancelPlanBatchRunningTool(r.Context(), ticket, userID); cancelErr != nil {
		writeOnlineDDLError(w, cancelErr)
		return
	} else if cancelled {
		// The tool decides the outcome: once it stops, the ticket becomes failed, or stopped when the
		// statement had already been applied.
	} else if isFullTicketExecutionRunMode(ticket.ExecutionRunMode) {
		if err := h.tickets.MarkCompleted(r.Context(), id, model.TicketStatusFailed); err != nil {
			jsonErr(w, http.StatusInternalServerError, "stop failed")
			return
		}
	} else {
		ok, err := h.tickets.MarkStopped(r.Context(), id)
		if err != nil {
			jsonErr(w, http.StatusInternalServerError, "stop failed")
			return
		}
		if !ok {
			jsonErr(w, http.StatusConflict, "ticket is not currently executing")
			return
		}
	}

	h.audit.Log(r.Context(), repository.AuditEntry{
		ActorID:      &userID,
		ActorName:    middleware.UsernameFromCtx(r.Context()),
		ActionType:   "ticket_stop",
		ResourceType: "ticket",
		ResourceID:   &id,
		IPAddress:    clientIP(r),
	})

	h.publishTicketUpdateByID(r.Context(), id, nil, &userID)
	w.WriteHeader(http.StatusNoContent)
}

// POST /tickets/{id}/execute — T9: OCC protected; runs SQL on target DB
// Body (optional): { "scheduled_at": "2026-06-11T10:00:00Z", "comment": "..." }
func (h *TicketHandler) Execute(w http.ResponseWriter, r *http.Request) {
	ticket, resolved := h.resolveTicketRef(w, r)
	if !resolved {
		return
	}
	if ticket == nil {
		jsonErr(w, http.StatusNotFound, "ticket not found")
		return
	}
	id := ticket.ID

	var req struct {
		ScheduledAt      *time.Time `json:"scheduled_at"`
		Comment          *string    `json:"comment"`
		DMLExecutionMode *string    `json:"dml_execution_mode"`
	}
	bindJSON(r, &req) // optional body; ignore parse errors
	comment := trimOptionalString(req.Comment)
	requestedDMLExecutionMode := ""
	if req.DMLExecutionMode != nil {
		requestedDMLExecutionMode = strings.TrimSpace(*req.DMLExecutionMode)
	}

	if ticket.Status != model.TicketStatusPendingExecution {
		jsonErr(w, http.StatusUnprocessableEntity, "ticket is not pending execution")
		return
	}
	if ticket.TicketType != model.TicketTypeDDL && ticket.TicketType != model.TicketTypeDML && ticket.TicketType != model.TicketTypeRedisCommand {
		jsonErr(w, http.StatusUnprocessableEntity, "only ddl/dml/redis tickets can execute")
		return
	}
	if ticket.TicketType != model.TicketTypeDML && requestedDMLExecutionMode != "" {
		jsonErr(w, http.StatusUnprocessableEntity, "dml execution mode is only supported for dml tickets")
		return
	}

	if ticket.DBConnectionID == nil {
		jsonErr(w, http.StatusUnprocessableEntity, "ticket has no target db_connection")
		return
	}

	userID := middleware.UserIDFromCtx(r.Context())
	allowed, err := h.canExecuteTicket(r.Context(), ticket, userID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "ticket execution check failed")
		return
	}
	if !allowed {
		h.forbidTicketAccess(w, r, ticket, "execute", "not_executor")
		return
	}

	// A DDL ticket with an execution plan runs by that plan; it must be fully confirmed first.
	planItems, planProblem := h.executionPlanForRun(r.Context(), ticket)
	if planProblem != nil {
		planError(w, planProblem.status, planProblem.code, planProblem.message)
		return
	}

	// Scheduled execution: store scheduled_at and return without running
	if req.ScheduledAt != nil && req.ScheduledAt.After(time.Now()) {
		if problem := executionPlanScheduleProblem(planItems); problem != nil {
			planError(w, problem.status, problem.code, problem.message)
			return
		}
		if err := h.tickets.SetScheduled(r.Context(), id, userID, *req.ScheduledAt); err != nil {
			jsonErr(w, http.StatusInternalServerError, "set scheduled time failed")
			return
		}
		h.audit.Log(r.Context(), repository.AuditEntry{
			ActorID:      &userID,
			ActorName:    middleware.UsernameFromCtx(r.Context()),
			ActionType:   "ticket_schedule",
			ResourceType: "ticket",
			ResourceID:   &id,
			Details:      executionAuditDetails(h.ticketAuditDetails(r.Context(), ticket, map[string]any{"scheduled_at": req.ScheduledAt}), comment),
			IPAddress:    clientIP(r),
		})
		updated, _ := h.tickets.GetByID(r.Context(), id)
		jsonOK(w, updated)
		return
	}

	if err := h.enforceChangePlanExecutionGate(r.Context(), ticket, userID); err != nil {
		writeChangePlanExecutionGateError(w, err)
		return
	}

	// T9: OCC — WHERE status='pending_execution', returns 409 if 0 rows affected
	runMode := model.TicketExecutionRunModeBatch
	var dmlExecutionMode *string
	if ticket.TicketType == model.TicketTypeDML {
		switch requestedDMLExecutionMode {
		case "", model.TicketDMLExecutionModePerStatement:
			runMode = model.TicketExecutionRunModeBatch
			mode := model.TicketDMLExecutionModePerStatement
			dmlExecutionMode = &mode
		case model.TicketDMLExecutionModeWholeTicket:
			runMode = model.TicketExecutionRunModeWholeTicket
			mode := model.TicketDMLExecutionModeWholeTicket
			dmlExecutionMode = &mode
		default:
			jsonErr(w, http.StatusUnprocessableEntity, "invalid dml execution mode")
			return
		}
	}
	if len(planItems) > 0 {
		runMode = model.TicketExecutionRunModePlanBatch
	}
	ok, err := h.tickets.StartExecution(r.Context(), id, userID, runMode, dmlExecutionMode)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "execution start failed")
		return
	}
	if !ok {
		jsonErr(w, http.StatusConflict, "ticket already taken by another executor")
		return
	}
	h.queueLarkTicketCardSync(id)
	ticket.ExecutionRunMode = &runMode
	if dmlExecutionMode != nil {
		ticket.DMLExecutionMode = dmlExecutionMode
	}

	h.audit.Log(r.Context(), repository.AuditEntry{
		ActorID:      &userID,
		ActorName:    middleware.UsernameFromCtx(r.Context()),
		ActionType:   "ticket_execute_start",
		ResourceType: "ticket",
		ResourceID:   &id,
		Details:      executionAuditDetails(h.ticketAuditDetails(r.Context(), ticket, executionPlanAuditSnapshot(planItems)), comment),
		IPAddress:    clientIP(r),
	})

	// Run SQL asynchronously so the HTTP response returns immediately.
	// Status is persisted to DB; the client polls GET /tickets/{id} for progress.
	ticket.ExecutorID = &userID
	go h.runTicketExecutionSafely(ticket, userID, ticketExecutionRunOptions{})

	h.publishTicketUpdateByID(r.Context(), id, ticket, &userID)
	updated, _ := h.tickets.GetByID(r.Context(), id)
	jsonOK(w, updated)
}

func (h *TicketHandler) ExecuteStatement(w http.ResponseWriter, r *http.Request) {
	ticket, resolved := h.resolveTicketRef(w, r)
	if !resolved {
		return
	}
	if ticket == nil {
		jsonErr(w, http.StatusNotFound, "ticket not found")
		return
	}
	executionID, err := strconv.ParseUint(chi.URLParam(r, "executionID"), 10, 64)
	if err != nil || executionID == 0 {
		jsonErr(w, http.StatusBadRequest, "invalid execution id")
		return
	}
	var request struct {
		Mode       string               `json:"mode"`
		Parameters onlineddl.Parameters `json:"parameters"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil && !errors.Is(err, io.EOF) {
		jsonErr(w, http.StatusUnprocessableEntity, onlineddl.ErrInvalidParameters.Error())
		return
	}
	if request.Mode == "" {
		request.Mode = "native"
	}
	if request.Mode != "native" && ticket.TicketType != model.TicketTypeDDL {
		jsonErr(w, http.StatusUnprocessableEntity, onlineddl.ErrUnsupportedStatement.Error())
		return
	}
	if ticket.TicketType != model.TicketTypeDDL && ticket.TicketType != model.TicketTypeDML {
		jsonErr(w, http.StatusUnprocessableEntity, "only ddl/dml statement executions are supported")
		return
	}
	if ticket.DBConnectionID == nil {
		jsonErr(w, http.StatusUnprocessableEntity, "ticket has no target db_connection")
		return
	}
	if ticket.Status != model.TicketStatusPendingExecution && ticket.Status != model.TicketStatusExecuting {
		jsonErr(w, http.StatusUnprocessableEntity, "ticket is not executable")
		return
	}

	userID := middleware.UserIDFromCtx(r.Context())
	allowed, err := h.canExecuteTicket(r.Context(), ticket, userID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "ticket execution check failed")
		return
	}
	if !allowed {
		h.forbidTicketAccess(w, r, ticket, "execute_statement", "not_executor")
		return
	}
	if isFullTicketExecutionRunMode(ticket.ExecutionRunMode) || isDMLWholeTicketExecutionMode(ticket.DMLExecutionMode) {
		jsonErr(w, http.StatusConflict, "ticket is already running by full execution")
		return
	}
	if err := h.enforceChangePlanExecutionGate(r.Context(), ticket, userID); err != nil {
		writeChangePlanExecutionGateError(w, err)
		return
	}
	if err := h.ensureTicketExecutionRows(r.Context(), ticket); err != nil {
		jsonErr(w, http.StatusInternalServerError, "prepare statement executions failed")
		return
	}
	execRow, err := h.tickets.GetExecution(r.Context(), ticket.ID, executionID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "load statement execution failed")
		return
	}
	if execRow == nil {
		jsonErr(w, http.StatusNotFound, "statement execution not found")
		return
	}
	if execRow.Status != "pending" {
		jsonErr(w, http.StatusConflict, "statement is not pending")
		return
	}
	// A statement whose plan item still waits for a person must be confirmed first, exactly as for a
	// whole-ticket run; otherwise running statements one by one would bypass the plan.
	if problem := h.executionPlanStatementProblem(r.Context(), ticket, execRow, request.Mode); problem != nil {
		planError(w, problem.status, problem.code, problem.message)
		return
	}
	ok, err := h.tickets.ClaimManualStatementExecution(r.Context(), ticket.ID, userID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "statement execution start failed")
		return
	}
	if !ok {
		jsonErr(w, http.StatusConflict, "ticket is already running by full execution")
		return
	}
	h.queueLarkTicketCardSync(ticket.ID)
	mode := model.TicketExecutionRunModeManualStatement
	ticket.ExecutionRunMode = &mode
	if request.Mode != "native" && h.statementHasExecutionPlan(r.Context(), ticket, execRow) {
		// Dry-run first, now that the statements before this one have run; it takes up to 5 minutes, so it
		// runs in the background and the statement shows "Dry-run" meanwhile.
		go h.runPlannedToolStatementSafely(ticket, *execRow, userID, onlineddl.Parameters{})
		h.publishTicketUpdateByID(r.Context(), ticket.ID, ticket, &userID)
		updated, _ := h.tickets.GetByID(r.Context(), ticket.ID)
		jsonOK(w, updated)
		return
	}
	if request.Mode != "native" {
		queued, queueErr := h.queueOnlineDDL(r.Context(), ticket, execRow, userID, request.Mode, request.Parameters)
		if queueErr != nil {
			code := onlineDDLQueueErrorCode(queueErr)
			_ = h.tickets.MarkExecutionFailedWithOutcome(r.Context(), execRow.ID, nil, code, code, ticketExecutionOutcomeNotSent)
			h.refreshTicketStatusFromExecutions(r.Context(), ticket.ID)
			writeOnlineDDLError(w, queueErr)
			return
		} else if queued {
			h.publishTicketUpdateByID(r.Context(), ticket.ID, ticket, &userID)
			updated, _ := h.tickets.GetByID(r.Context(), ticket.ID)
			jsonOK(w, updated)
			return
		}
	}

	go h.runTicketStatementExecutionSafely(ticket, *execRow, userID, true)
	updated, _ := h.tickets.GetByID(r.Context(), ticket.ID)
	jsonOK(w, updated)
}

func (h *TicketHandler) StopStatement(w http.ResponseWriter, r *http.Request) {
	ticket, resolved := h.resolveTicketRef(w, r)
	if !resolved {
		return
	}
	if ticket == nil {
		jsonErr(w, http.StatusNotFound, "ticket not found")
		return
	}
	executionID, err := strconv.ParseUint(chi.URLParam(r, "executionID"), 10, 64)
	if err != nil || executionID == 0 {
		jsonErr(w, http.StatusBadRequest, "invalid execution id")
		return
	}
	userID := middleware.UserIDFromCtx(r.Context())
	allowed, err := h.canStopTicket(r.Context(), ticket, userID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "ticket stop check failed")
		return
	}
	if !allowed {
		h.forbidTicketAccess(w, r, ticket, "stop_statement", "not_executor_or_admin")
		return
	}
	execRow, err := h.tickets.GetExecution(r.Context(), ticket.ID, executionID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "load statement execution failed")
		return
	}
	if execRow == nil {
		jsonErr(w, http.StatusNotFound, "statement execution not found")
		return
	}
	if execRow.Status != "running" {
		jsonErr(w, http.StatusConflict, "statement is not running")
		return
	}

	query, ok := h.activeExecutions.cancelAnyOrPending(ticketExecutionQueryID(executionID))
	if ok {
		if query.Cancel != nil {
			query.Cancel()
		}
		if err := cancelActiveSQLQuery(r.Context(), query); err != nil {
			jsonErr(w, http.StatusInternalServerError, "statement stop failed")
			return
		}
	}
	_ = h.tickets.MarkExecutionStopped(r.Context(), executionID, "manually stopped")
	h.audit.Log(r.Context(), repository.AuditEntry{
		ActorID:      &userID,
		ActorName:    middleware.UsernameFromCtx(r.Context()),
		ActionType:   "ticket_statement_stop",
		ResourceType: "ticket",
		ResourceID:   &ticket.ID,
		Details:      h.ticketAuditDetails(r.Context(), ticket, map[string]any{"execution_id": executionID, "seq": execRow.Seq, "sql": ticketStatementAuditSQL(execRow.SQLStmt)}),
		IPAddress:    clientIP(r),
	})
	h.refreshTicketStatusFromExecutions(r.Context(), ticket.ID)
	h.publishTicketUpdateByID(r.Context(), ticket.ID, ticket, &userID)
	w.WriteHeader(http.StatusNoContent)
}

// RetryStatementLockWait lets the executor re-run a native DDL statement that failed only because
// it could not acquire the metadata lock within lock_wait_timeout. The statement made no change, so
// re-running it is safe; the executor decides when, and the platform caps how many times.
func (h *TicketHandler) RetryStatementLockWait(w http.ResponseWriter, r *http.Request) {
	ticket, resolved := h.resolveTicketRef(w, r)
	if !resolved {
		return
	}
	if ticket == nil {
		jsonErr(w, http.StatusNotFound, "ticket not found")
		return
	}
	executionID, err := strconv.ParseUint(chi.URLParam(r, "executionID"), 10, 64)
	if err != nil || executionID == 0 {
		jsonErr(w, http.StatusBadRequest, "invalid execution id")
		return
	}
	if ticket.TicketType != model.TicketTypeDDL || ticket.DBConnectionID == nil {
		jsonErr(w, http.StatusUnprocessableEntity, "only native ddl statements support lock wait retry")
		return
	}
	if ticket.SourceChangePlanItemID != nil {
		jsonErr(w, http.StatusUnprocessableEntity, "change plan tickets do not support lock wait retry")
		return
	}
	userID := middleware.UserIDFromCtx(r.Context())
	allowed, err := h.canRetryTicketLockWait(r.Context(), ticket, userID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "ticket execution check failed")
		return
	}
	if !allowed {
		h.forbidTicketAccess(w, r, ticket, "retry_statement_lock_wait", "not_executor")
		return
	}
	execRow, err := h.tickets.GetExecution(r.Context(), ticket.ID, executionID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "load statement execution failed")
		return
	}
	if execRow == nil {
		jsonErr(w, http.StatusNotFound, "statement execution not found")
		return
	}
	if execRow.Status != "failed" || execRow.InterruptionReason == nil || *execRow.InterruptionReason != model.TicketExecutionInterruptionLockWaitTimeout {
		jsonErr(w, http.StatusConflict, "statement did not fail on lock wait timeout")
		return
	}
	maxRetries := h.ddlNativeLockWaitMaxRetries(r.Context())
	if execRow.LockWaitRetryCount >= maxRetries {
		jsonErr(w, http.StatusConflict, "lock wait retry limit reached")
		return
	}
	ok, err := h.tickets.RetryLockWaitTimeoutExecution(r.Context(), ticket.ID, execRow.ID, maxRetries)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "statement retry failed")
		return
	}
	if !ok {
		jsonErr(w, http.StatusConflict, "statement is no longer retryable")
		return
	}
	attempt := execRow.LockWaitRetryCount + 1
	details := map[string]any{
		"execution_id": execRow.ID,
		"seq":          execRow.Seq,
		"sql":          ticketStatementAuditSQL(execRow.SQLStmt),
		"retry_count":  attempt,
		"max_retries":  maxRetries,
	}
	if execRow.ErrorMsg != nil {
		details["previous_error"] = *execRow.ErrorMsg
	}
	if execRow.DurationMs != nil {
		details["previous_duration_ms"] = *execRow.DurationMs
	}
	h.audit.Log(r.Context(), repository.AuditEntry{
		ActorID:      &userID,
		ActorName:    middleware.UsernameFromCtx(r.Context()),
		ActionType:   "ticket_statement_lock_wait_retry",
		ResourceType: "ticket",
		ResourceID:   &ticket.ID,
		Details:      h.ticketAuditDetails(r.Context(), ticket, details),
		IPAddress:    clientIP(r),
	})
	h.queueLarkTicketCardSync(ticket.ID)
	execRow.Status = "pending"
	execRow.LockWaitRetryCount = attempt
	if ticket.ExecutionRunMode != nil && *ticket.ExecutionRunMode == model.TicketExecutionRunModePlanBatch {
		// A plan-driven run stays plan-driven: after the retried statement succeeds the remaining
		// statements continue by the plan without another click.
		go h.runPlanBatchLockWaitRetrySafely(ticket, *execRow, userID)
		updated, _ := h.tickets.GetByID(r.Context(), ticket.ID)
		jsonOK(w, updated)
		return
	}
	mode := model.TicketExecutionRunModeManualStatement
	ticket.ExecutionRunMode = &mode
	go h.runTicketStatementExecutionSafely(ticket, *execRow, userID, true)
	updated, _ := h.tickets.GetByID(r.Context(), ticket.ID)
	jsonOK(w, updated)
}

func (h *TicketHandler) runTicketExecutionSafely(ticket *model.Ticket, executorID uint64, opts ticketExecutionRunOptions) {
	defer h.recoverTicketExecutionPanic(ticket, executorID, opts, nil)
	h.runTicketExecutionWithOptions(ticket, executorID, opts)
}

func (h *TicketHandler) runTicketExecutionWithOptions(ticket *model.Ticket, executorID uint64, opts ticketExecutionRunOptions) {
	if ticket.TicketType == model.TicketTypeRedisCommand {
		h.runTicketRedisCommands(ticket, executorID, opts)
		return
	}
	h.runTicketSQL(ticket, executorID, opts)
}

func (h *TicketHandler) runTicketStatementExecutionSafely(ticket *model.Ticket, execRow model.TicketExecution, executorID uint64, manual bool) {
	defer h.recoverTicketExecutionPanic(ticket, executorID, ticketExecutionRunOptions{}, &execRow)
	h.runTicketStatementExecution(ticket, execRow, executorID, manual)
}

func (h *TicketHandler) recoverTicketExecutionPanic(ticket *model.Ticket, executorID uint64, opts ticketExecutionRunOptions, execRow *model.TicketExecution) {
	recovered := recover()
	if recovered == nil {
		return
	}
	ctx := context.Background()
	var ticketID uint64
	if ticket != nil {
		ticketID = ticket.ID
	}
	message := fmt.Sprintf("ticket execution panic: %v", recovered)
	stack := string(debug.Stack())
	slog.Error("ticket execution goroutine recovered panic",
		"ticket_id", ticketID,
		"executor_id", executorID,
		"automated", opts.Automated,
		"execution_id", optionalExecutionID(execRow),
		"panic", recovered,
		"stack", stack,
	)

	if ticket == nil || h.tickets == nil {
		return
	}
	if execRow != nil && execRow.ID != 0 {
		_ = h.tickets.MarkExecutionInterrupted(ctx, execRow.ID, message, "execution_panic", ticketExecutionOutcomeUnknown)
	} else if executions, err := h.tickets.ListExecutions(ctx, ticket.ID); err == nil {
		for _, execution := range executions {
			if execution.Status == "running" {
				_ = h.tickets.MarkExecutionInterrupted(ctx, execution.ID, message, "execution_panic", ticketExecutionOutcomeUnknown)
			}
		}
	}
	if execRow == nil {
		h.finishTicket(ctx, ticket.ID, model.TicketStatusFailed, message)
	} else {
		h.refreshTicketStatusFromExecutions(ctx, ticket.ID)
	}

	details := map[string]any{
		"status": string(model.TicketStatusFailed),
		"error":  message,
	}
	if execRow != nil {
		details["execution_id"] = execRow.ID
		details["seq"] = execRow.Seq
		details["sql"] = ticketStatementAuditSQL(execRow.SQLStmt)
	}
	if opts.Automated {
		details["automated"] = true
		details["reviewer_id"] = opts.ReviewerID
		details["workflow_rule_name"] = opts.WorkflowRuleName
		if opts.WorkflowRuleID != nil {
			details["workflow_rule_id"] = *opts.WorkflowRuleID
		}
	}
	details = h.ticketAuditDetails(ctx, ticket, details)
	actorID := ticketExecutionActorID(executorID, opts)
	actorName := h.auditActorName(ctx, actorID, "")
	if opts.Automated {
		actorName = "workflow automation"
	}
	if h.audit != nil {
		actionType := "ticket_execute_failed"
		if execRow != nil {
			actionType = "ticket_statement_execute_failed"
		}
		if opts.Automated {
			actionType = "workflow_auto_execute_failed"
		}
		_ = h.audit.Log(ctx, repository.AuditEntry{
			ActorID:      actorID,
			ActorName:    actorName,
			ActionType:   actionType,
			ResourceType: "ticket",
			ResourceID:   &ticket.ID,
			Details:      details,
		})
	}
	notificationActorID := actorID
	if !opts.Automated && executorID == 0 {
		notificationActorID = nil
	}
	h.dispatchTicketNotification(ctx, ticket, ticketEventExecutionFailed, notificationActorID, "工單執行程序異常中斷，平台已將執行狀態標記為失敗，請查看 execution log。")
	h.publishTicketUpdateByID(ctx, ticket.ID, ticket, notificationActorID)
}

func optionalExecutionID(execRow *model.TicketExecution) uint64 {
	if execRow == nil {
		return 0
	}
	return execRow.ID
}

func ticketExecutionActorID(executorID uint64, opts ticketExecutionRunOptions) *uint64 {
	if opts.Automated {
		return &opts.ReviewerID
	}
	if executorID == 0 {
		return nil
	}
	return &executorID
}

func isFullTicketExecutionRunMode(runMode *string) bool {
	if runMode == nil {
		return false
	}
	switch strings.TrimSpace(*runMode) {
	case model.TicketExecutionRunModeBatch, model.TicketExecutionRunModeWorkflowAuto, model.TicketExecutionRunModeWholeTicket,
		model.TicketExecutionRunModePlanBatch:
		return true
	default:
		return false
	}
}

func isDMLWholeTicketExecutionMode(mode *string) bool {
	if mode == nil {
		return false
	}
	return strings.TrimSpace(*mode) == model.TicketDMLExecutionModeWholeTicket
}

func ticketExecutionQueryID(executionID uint64) string {
	return fmt.Sprintf("ticket-execution-%d", executionID)
}

func ticketExecutionIDFromQueryID(queryID string) (uint64, bool) {
	value := strings.TrimPrefix(queryID, "ticket-execution-")
	if value == queryID || value == "" {
		return 0, false
	}
	id, err := strconv.ParseUint(value, 10, 64)
	return id, err == nil && id != 0
}

func trimOptionalString(value *string) *string {
	if value == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*value)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func executionAuditDetails(details map[string]any, comment *string) map[string]any {
	if details == nil {
		details = map[string]any{}
	}
	if comment != nil {
		details["comment"] = *comment
	}
	return details
}

// ticketStatementAuditSQL bounds statement SQL stored in audit details. Full SQL
// lives in ticket_executions; oversized audit rows break the activity log query.
func ticketStatementAuditSQL(sql string) string {
	return truncate(sql, 500)
}

func addTicketStatementOutcomeAuditDetails(details map[string]any, result ticketStatementExecutionResult) {
	if result.outcomeConfidence != "" {
		details["outcome_confidence"] = result.outcomeConfidence
	}
	if result.interruptionReason != "" {
		details["interruption_reason"] = result.interruptionReason
	}
	if result.sentToDB {
		details["sent_to_db"] = true
	}
}

func (h *TicketHandler) ensureTicketExecutionRows(ctx context.Context, ticket *model.Ticket) error {
	if ticket == nil || ticket.DBConnectionID == nil {
		return fmt.Errorf("ticket has no target db_connection")
	}
	parsedStatements, dialect, err := h.parseTicketStatements(ctx, *ticket.DBConnectionID, ticket.SQLContent)
	if err != nil {
		if dialect != sqlparse.DialectMySQL || sqlreview.UnsupportedMySQLObjectRule(ticket.SQLContent) == "" {
			return err
		}
		rawSQL := strings.TrimSpace(ticket.SQLContent)
		parsedStatements = []sqlparse.ParsedStatement{{Seq: 1, RawSQL: rawSQL, NormalizedSQL: rawSQL, Kind: sqlparse.StatementKindCreate}}
	}
	rows := make([]model.TicketExecution, 0, len(parsedStatements))
	for _, parsedStatement := range parsedStatements {
		stmt := strings.TrimSpace(parsedStatement.RawSQL)
		if stmt == "" {
			continue
		}
		rows = append(rows, model.TicketExecution{TicketID: ticket.ID, Seq: parsedStatement.Seq, SQLStmt: stmt})
	}
	return h.tickets.EnsureExecutions(ctx, ticket.ID, rows)
}

func (h *TicketHandler) runTicketSQL(ticket *model.Ticket, executorID uint64, opts ticketExecutionRunOptions) {
	ctx := context.Background()
	executorName, err := h.lookupUsername(ctx, executorID)
	if err != nil {
		executorName = ""
	}
	if opts.Automated {
		executorName = "workflow automation"
	}
	if ticket.TicketType == model.TicketTypeDML && isDMLWholeTicketExecutionMode(ticket.DMLExecutionMode) {
		h.runTicketWholeTicketSQL(ticket, executorID, opts, executorName)
		return
	}

	finalStatus := model.TicketStatusCompleted
	executedStatements := []map[string]any{}
	if err := h.ensureTicketExecutionRows(ctx, ticket); err != nil {
		h.finishTicketExecutionStartFailure(ctx, ticket, executorID, opts, "parse SQL failed: "+err.Error())
		return
	}
	executions, err := h.tickets.ListExecutions(ctx, ticket.ID)
	if err != nil {
		h.finishTicketExecutionStartFailure(ctx, ticket, executorID, opts, "load execution rows failed: "+err.Error())
		return
	}

	planBatch := ticket.ExecutionRunMode != nil && *ticket.ExecutionRunMode == model.TicketExecutionRunModePlanBatch
	plansByExecution := map[uint64]model.TicketExecutionPlan{}
	if planBatch {
		plans, planErr := h.tickets.ListExecutionPlans(ctx, ticket.ID)
		if planErr != nil {
			h.finishTicketExecutionStartFailure(ctx, ticket, executorID, opts, "load execution plan failed: "+planErr.Error())
			return
		}
		for _, plan := range plans {
			plansByExecution[plan.ExecutionID] = plan
		}
	}

	for _, execRow := range executions {
		stmt := strings.TrimSpace(execRow.SQLStmt)
		if execRow.Status != "pending" {
			if execRow.Status == "failed" || execRow.Status == "stopped" {
				finalStatus = model.TicketStatusFailed
				break
			}
			if planBatch && execRow.Status == "running" {
				// An external tool is still working on this statement; the loop resumes when it finishes.
				return
			}
			continue
		}

		// Check if ticket was stopped between statements. Stop marks a whole-ticket run failed when no
		// statement is running (for example between statements, or while a dry-run runs), so anything but
		// executing ends the run here; checking for stopped alone let later statements keep running.
		current, err := h.tickets.GetByID(ctx, ticket.ID)
		if err == nil && current != nil && current.Status != model.TicketStatusExecuting {
			return
		}

		if plan, ok := plansByExecution[execRow.ID]; planBatch && ok && (plan.Mode == onlineddl.ModeGhost || plan.Mode == onlineddl.ModePTOSC) {
			// Dry-run now, after the statements before this one ran: a statement may depend on them (an
			// index on a column added earlier in the same ticket), exactly as the SQL review replayed them.
			if passed, failure := h.dryRunBeforeStatement(ctx, ticket, execRow, executorID); !passed {
				executedStatements = append(executedStatements, map[string]any{"seq": execRow.Seq, "sql": ticketStatementAuditSQL(stmt), "mode": plan.Mode, "error": failure})
				finalStatus = model.TicketStatusFailed
				break
			}
			if h.stoppedBeforeToolStart(ctx, ticket.ID, execRow, executorID) {
				return
			}
			if queueErr := h.queuePlannedOnlineDDL(ctx, ticket, &execRow, executorID, plan); queueErr != nil {
				message := "queue " + plan.Mode + " failed: " + queueErr.Error()
				executedStatements = append(executedStatements, map[string]any{"seq": execRow.Seq, "sql": ticketStatementAuditSQL(stmt), "mode": plan.Mode, "error": message})
				finalStatus = model.TicketStatusFailed
				break
			}
			// The tool runs in the background; the coordinator calls this loop again when it reaches a
			// terminal state. Finishing the ticket here would mark it completed while the tool still runs.
			h.publishTicketUpdateByID(ctx, ticket.ID, ticket, &executorID)
			return
		}

		result := h.runTicketStatementExecution(ticket, execRow, executorID, false)
		if planBatch && opts.Automated {
			// Nobody is there to press "retry", so a lock wait timeout is retried by the platform.
			result = h.autoRetryLockWait(ctx, ticket, execRow, executorID, result)
		}
		statementAudit := map[string]any{
			"seq": execRow.Seq,
			"sql": ticketStatementAuditSQL(stmt),
		}
		if result.durationMs != nil {
			statementAudit["duration_ms"] = *result.durationMs
		}
		if result.rowsAffected != nil {
			statementAudit["rows_affected"] = *result.rowsAffected
		}
		if result.errMsg != nil {
			statementAudit["error"] = *result.errMsg
		}
		addTicketStatementOutcomeAuditDetails(statementAudit, result)
		executedStatements = append(executedStatements, statementAudit)

		if result.errMsg != nil {
			finalStatus = model.TicketStatusFailed
			break
		}
	}

	h.finishTicket(ctx, ticket.ID, finalStatus, "")

	actionType := "ticket_execute_complete"
	if finalStatus == model.TicketStatusFailed {
		actionType = "ticket_execute_failed"
	}
	if opts.Automated {
		actionType = "workflow_auto_execute_complete"
		if finalStatus != model.TicketStatusCompleted {
			actionType = "workflow_auto_execute_failed"
		}
	}
	details := map[string]any{
		"status":     string(finalStatus),
		"statements": executedStatements,
	}
	if opts.Automated {
		details["automated"] = true
		details["reviewer_id"] = opts.ReviewerID
		details["workflow_rule_name"] = opts.WorkflowRuleName
		if opts.WorkflowRuleID != nil {
			details["workflow_rule_id"] = *opts.WorkflowRuleID
		}
	}
	details = h.ticketAuditDetails(ctx, ticket, details)
	auditActorID := &executorID
	notificationActorID := &executorID
	if opts.Automated {
		auditActorID = &opts.ReviewerID
		notificationActorID = &opts.ReviewerID
	}
	h.audit.Log(ctx, repository.AuditEntry{
		ActorID:      auditActorID,
		ActorName:    executorName,
		ActionType:   actionType,
		ResourceType: "ticket",
		ResourceID:   &ticket.ID,
		Details:      details,
	})

	if finalStatus == model.TicketStatusCompleted {
		detail := "工單已執行完成。"
		if opts.Automated {
			detail = "Workflow Rule 已自動執行完成。"
		}
		h.dispatchTicketNotification(ctx, ticket, ticketEventCompleted, notificationActorID, detail)
	} else if opts.Automated {
		h.dispatchTicketNotification(ctx, ticket, ticketEventExecutionFailed, notificationActorID, "Workflow Rule 自動執行失敗，請 DBA/Admin 查看 execution log 並重新處理。")
	} else {
		h.dispatchTicketNotification(ctx, ticket, ticketEventExecutionFailed, &executorID, "工單執行失敗，請查看 execution log。")
	}
	h.publishTicketUpdateByID(ctx, ticket.ID, ticket, notificationActorID)
}

func (h *TicketHandler) runTicketWholeTicketSQL(ticket *model.Ticket, executorID uint64, opts ticketExecutionRunOptions, executorName string) {
	ctx := context.Background()
	finalStatus := model.TicketStatusCompleted
	executedStatements := []map[string]any{}
	rollbackTriggered := false
	commitErrorMessage := ""
	publishActorID := &executorID
	if opts.Automated {
		publishActorID = &opts.ReviewerID
	}

	if err := h.ensureTicketExecutionRows(ctx, ticket); err != nil {
		h.finishTicketExecutionStartFailure(ctx, ticket, executorID, opts, "parse SQL failed: "+err.Error())
		return
	}
	executions, err := h.tickets.ListExecutions(ctx, ticket.ID)
	if err != nil {
		h.finishTicketExecutionStartFailure(ctx, ticket, executorID, opts, "load execution rows failed: "+err.Error())
		return
	}

	execDB, cleanup, resolvedConn, err := h.openTicketSQLDBWithConnection(ctx, *ticket.DBConnectionID, model.DBCredentialRoleReadwrite, ticket.DatabaseName)
	if err != nil {
		h.finishTicketExecutionStartFailure(ctx, ticket, executorID, opts, err.Error())
		return
	}
	defer cleanup()

	cancelOpener := func(cancelCtx context.Context) (*sql.DB, string, func(), error) {
		db, cleanup, err := h.openTicketSQLDB(cancelCtx, *ticket.DBConnectionID, model.DBCredentialRoleReadwrite, ticket.DatabaseName)
		return db, model.DBCredentialRoleReadwrite, cleanup, err
	}

	pinnedConn, err := execDB.Conn(ctx)
	if err != nil {
		h.finishTicketExecutionStartFailure(ctx, ticket, executorID, opts, "prepare execution connection failed: "+err.Error())
		return
	}
	defer pinnedConn.Close()

	if resolvedConn.DBType == "postgres" || resolvedConn.DBType == "postgresql" {
		if ticket.SchemaName != nil && strings.TrimSpace(*ticket.SchemaName) != "" {
			schemaName := strings.ReplaceAll(strings.TrimSpace(*ticket.SchemaName), `"`, `""`)
			if _, err := pinnedConn.ExecContext(ctx, fmt.Sprintf(`SET search_path TO "%s"`, schemaName)); err != nil {
				h.finishTicketExecutionStartFailure(ctx, ticket, executorID, opts, "prepare execution schema failed: "+err.Error())
				return
			}
		}
	}
	if ticket.DatabaseName != nil && strings.TrimSpace(*ticket.DatabaseName) != "" && (resolvedConn.DBType == "mysql" || resolvedConn.DBType == "mariadb") {
		if _, err := pinnedConn.ExecContext(ctx, fmt.Sprintf("USE %s", quoteMySQLIdentifier(*ticket.DatabaseName))); err != nil {
			h.finishTicketExecutionStartFailure(ctx, ticket, executorID, opts, "prepare execution database failed: "+err.Error())
			return
		}
	}

	tx, err := pinnedConn.BeginTx(ctx, nil)
	if err != nil {
		h.finishTicketExecutionStartFailure(ctx, ticket, executorID, opts, "begin transaction failed: "+err.Error())
		return
	}
	txCommitted := false
	defer func() {
		if !txCommitted {
			_ = tx.Rollback()
		}
	}()

	var backendPID uint64
	var threadID uint64
	if resolvedConn.DBType == "postgres" || resolvedConn.DBType == "postgresql" {
		_ = pinnedConn.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&backendPID)
	} else {
		threadID = currentMySQLConnectionID(ctx, pinnedConn)
	}

	for _, execRow := range executions {
		stmt := strings.TrimSpace(execRow.SQLStmt)
		if execRow.Status != "pending" {
			if execRow.Status == "failed" || execRow.Status == "stopped" {
				finalStatus = model.TicketStatusFailed
				break
			}
			continue
		}

		current, err := h.tickets.GetByID(ctx, ticket.ID)
		if err == nil && current != nil && current.Status == model.TicketStatusStopped {
			rollbackTriggered = true
			finalStatus = model.TicketStatusFailed
			break
		}

		result := ticketStatementExecutionResult{}
		ok, err := h.tickets.MarkExecutionRunningIfPending(ctx, execRow.ID)
		if err != nil {
			msg := err.Error()
			result.errMsg = &msg
		} else if !ok {
			currentRow, _ := h.tickets.GetExecution(ctx, ticket.ID, execRow.ID)
			msg := "statement is not pending"
			if currentRow != nil {
				msg = "statement is " + currentRow.Status
			}
			result.errMsg = &msg
		}
		if result.errMsg != nil {
			finalStatus = model.TicketStatusFailed
			break
		}

		h.publishTicketUpdateByID(ctx, ticket.ID, ticket, &executorID)

		query := activeSQLQuery{
			UserID:         executorID,
			ConnectionID:   resolvedConn.ID,
			TicketID:       ticket.ID,
			DBType:         resolvedConn.DBType,
			Statement:      stmt,
			Conn:           resolvedConn,
			CancelDBOpener: cancelOpener,
			RegisteredAt:   time.Now(),
		}
		if backendPID != 0 {
			query.PostgresPID = backendPID
			_ = h.tickets.MarkExecutionSentToDB(ctx, execRow.ID, "postgres_pid", backendPID)
		}
		if threadID != 0 {
			query.MySQLThreadID = threadID
			_ = h.tickets.MarkExecutionSentToDB(ctx, execRow.ID, "mysql_thread_id", threadID)
		}

		rowsAffected, durationMs, sentToDB, execErr := h.execRegisteredTicketStatementWithRunner(ctx, execRow, query, func(statementCtx context.Context) (sql.Result, error) {
			return tx.ExecContext(statementCtx, execRow.SQLStmt)
		})
		result.durationMs = durationMs
		result.rowsAffected = rowsAffected
		result.sentToDB = sentToDB
		if execErr != nil {
			msg := execErr.Error()
			result.errMsg = &msg
			result.interruptionReason, result.outcomeConfidence = classifyTicketStatementExecutionError(execErr, sentToDB)
		}

		currentRow, _ := h.tickets.GetExecution(ctx, ticket.ID, execRow.ID)
		if currentRow != nil && currentRow.Status == "stopped" {
			msg := "manually stopped"
			result.errMsg = &msg
			if currentRow.InterruptionReason != nil {
				result.interruptionReason = *currentRow.InterruptionReason
			}
			if currentRow.OutcomeConfidence != nil {
				result.outcomeConfidence = *currentRow.OutcomeConfidence
			}
			rollbackTriggered = true
			finalStatus = model.TicketStatusFailed
		} else if currentRow != nil && currentRow.Status == "failed" {
			result.errMsg = currentRow.ErrorMsg
			result.durationMs = currentRow.DurationMs
			if currentRow.InterruptionReason != nil {
				result.interruptionReason = *currentRow.InterruptionReason
			}
			if currentRow.OutcomeConfidence != nil {
				result.outcomeConfidence = *currentRow.OutcomeConfidence
			}
			finalStatus = model.TicketStatusFailed
		} else if execErr != nil {
			if result.outcomeConfidence == ticketExecutionOutcomeNotSent || result.outcomeConfidence == ticketExecutionOutcomeUnknown {
				result.durationMs = nil
			}
			_ = h.tickets.MarkExecutionFailedWithOutcome(ctx, execRow.ID, result.durationMs, *result.errMsg, result.interruptionReason, result.outcomeConfidence)
			finalStatus = model.TicketStatusFailed
			rollbackTriggered = true
		} else {
			result.outcomeConfidence = ticketExecutionOutcomeCompleted
			_ = h.tickets.MarkExecutionDone(ctx, execRow.ID, result.rowsAffected, result.durationMs, result.errMsg)
		}

		statementAudit := map[string]any{
			"seq": execRow.Seq,
			"sql": ticketStatementAuditSQL(stmt),
		}
		if result.durationMs != nil {
			statementAudit["duration_ms"] = *result.durationMs
		}
		if result.rowsAffected != nil {
			statementAudit["rows_affected"] = *result.rowsAffected
		}
		if result.errMsg != nil {
			statementAudit["error"] = *result.errMsg
		}
		addTicketStatementOutcomeAuditDetails(statementAudit, result)
		executedStatements = append(executedStatements, statementAudit)

		if result.errMsg != nil {
			h.publishTicketUpdateByID(ctx, ticket.ID, ticket, publishActorID)
			break
		}

		h.publishTicketUpdateByID(ctx, ticket.ID, ticket, publishActorID)
	}

	if finalStatus == model.TicketStatusCompleted {
		if err := tx.Commit(); err != nil {
			finalStatus = model.TicketStatusFailed
			rollbackTriggered = true
			commitErrorMessage = err.Error()
		} else {
			txCommitted = true
		}
	}

	if finalStatus == model.TicketStatusFailed {
		rollbackTriggered = true
	}

	h.finishTicket(ctx, ticket.ID, finalStatus, "")

	actionType := "ticket_execute_complete"
	if finalStatus == model.TicketStatusFailed {
		actionType = "ticket_execute_failed"
	}
	if opts.Automated {
		actionType = "workflow_auto_execute_complete"
		if finalStatus != model.TicketStatusCompleted {
			actionType = "workflow_auto_execute_failed"
		}
	}
	details := map[string]any{
		"status":                string(finalStatus),
		"statements":            executedStatements,
		"dml_execution_mode":    model.TicketDMLExecutionModeWholeTicket,
		"whole_ticket_rollback": rollbackTriggered,
	}
	if commitErrorMessage != "" {
		details["commit_error"] = commitErrorMessage
	}
	if opts.Automated {
		details["automated"] = true
		details["reviewer_id"] = opts.ReviewerID
		details["workflow_rule_name"] = opts.WorkflowRuleName
		if opts.WorkflowRuleID != nil {
			details["workflow_rule_id"] = *opts.WorkflowRuleID
		}
	}
	details = h.ticketAuditDetails(ctx, ticket, details)
	auditActorID := &executorID
	notificationActorID := &executorID
	if opts.Automated {
		auditActorID = &opts.ReviewerID
		notificationActorID = &opts.ReviewerID
	}
	h.audit.Log(ctx, repository.AuditEntry{
		ActorID:      auditActorID,
		ActorName:    executorName,
		ActionType:   actionType,
		ResourceType: "ticket",
		ResourceID:   &ticket.ID,
		Details:      details,
	})

	if finalStatus == model.TicketStatusCompleted {
		detail := "工單已執行完成。"
		if opts.Automated {
			detail = "Workflow Rule 已自動執行完成。"
		}
		h.dispatchTicketNotification(ctx, ticket, ticketEventCompleted, notificationActorID, detail)
	} else if opts.Automated {
		h.dispatchTicketNotification(ctx, ticket, ticketEventExecutionFailed, notificationActorID, "Workflow Rule 自動執行失敗，請 DBA/Admin 查看 execution log 並重新處理。")
	} else {
		h.dispatchTicketNotification(ctx, ticket, ticketEventExecutionFailed, &executorID, "工單執行失敗，請查看 execution log。")
	}
	h.publishTicketUpdateByID(ctx, ticket.ID, ticket, notificationActorID)
}

func (h *TicketHandler) runTicketStatementExecution(ticket *model.Ticket, execRow model.TicketExecution, executorID uint64, manual bool) ticketStatementExecutionResult {
	ctx := context.Background()
	result := ticketStatementExecutionResult{}
	if ticket == nil || ticket.DBConnectionID == nil {
		msg := "ticket has no target db_connection"
		result.errMsg = &msg
		return result
	}
	if err := h.tickets.MarkTicketExecuting(ctx, ticket.ID, executorID); err != nil {
		msg := err.Error()
		result.errMsg = &msg
		return result
	}
	ok, err := h.tickets.MarkExecutionRunningIfPending(ctx, execRow.ID)
	if err != nil {
		msg := err.Error()
		result.errMsg = &msg
		return result
	}
	if !ok {
		current, _ := h.tickets.GetExecution(ctx, ticket.ID, execRow.ID)
		msg := "statement is not pending"
		if current != nil {
			msg = "statement is " + current.Status
		}
		result.errMsg = &msg
		return result
	}
	h.publishTicketUpdateByID(ctx, ticket.ID, ticket, &executorID)

	if manual {
		h.audit.Log(ctx, repository.AuditEntry{
			ActorID:      &executorID,
			ActorName:    h.auditActorName(ctx, &executorID, ""),
			ActionType:   "ticket_statement_execute_start",
			ResourceType: "ticket",
			ResourceID:   &ticket.ID,
			Details:      h.ticketAuditDetails(ctx, ticket, map[string]any{"execution_id": execRow.ID, "seq": execRow.Seq, "sql": ticketStatementAuditSQL(execRow.SQLStmt)}),
		})
	}

	rollbackRuntime := h.prepareMySQLRollbackRuntime(ctx, ticket, execRow)
	rowsAffected, durationMs, sentToDB, execErr := h.executeTicketStatementSQL(ctx, ticket, execRow, executorID, rollbackRuntime)
	result.durationMs = durationMs
	result.rowsAffected = rowsAffected
	result.sentToDB = sentToDB
	if execErr != nil {
		msg := execErr.Error()
		result.errMsg = &msg
		result.interruptionReason, result.outcomeConfidence = classifyTicketStatementExecutionError(execErr, sentToDB)
		if ticket.TicketType == model.TicketTypeDDL && (isMySQLLockWaitTimeout(execErr) || isPostgresLockTimeout(execErr)) {
			result.interruptionReason = model.TicketExecutionInterruptionLockWaitTimeout
		}
	}

	current, _ := h.tickets.GetExecution(ctx, ticket.ID, execRow.ID)
	if current != nil && current.Status == "stopped" {
		msg := "manually stopped"
		result.errMsg = &msg
		if current.InterruptionReason != nil {
			result.interruptionReason = *current.InterruptionReason
		}
		if current.OutcomeConfidence != nil {
			result.outcomeConfidence = *current.OutcomeConfidence
		}
	} else if current != nil && current.Status == "failed" {
		result.errMsg = current.ErrorMsg
		result.durationMs = current.DurationMs
		if current.InterruptionReason != nil {
			result.interruptionReason = *current.InterruptionReason
		}
		if current.OutcomeConfidence != nil {
			result.outcomeConfidence = *current.OutcomeConfidence
		}
	} else {
		if execErr != nil {
			if result.outcomeConfidence == ticketExecutionOutcomeNotSent || result.outcomeConfidence == ticketExecutionOutcomeUnknown {
				result.durationMs = nil
			}
			_ = h.tickets.MarkExecutionFailedWithOutcome(ctx, execRow.ID, result.durationMs, *result.errMsg, result.interruptionReason, result.outcomeConfidence)
		} else {
			result.outcomeConfidence = ticketExecutionOutcomeCompleted
			_ = h.tickets.MarkExecutionDone(ctx, execRow.ID, result.rowsAffected, result.durationMs, result.errMsg)
			h.finalizeMySQLRollback(ctx, ticket, execRow, rollbackRuntime, result.rowsAffected)
		}
	}
	if manual {
		actionType := "ticket_statement_execute_complete"
		if result.errMsg != nil {
			actionType = "ticket_statement_execute_failed"
		}
		details := map[string]any{"execution_id": execRow.ID, "seq": execRow.Seq, "sql": ticketStatementAuditSQL(execRow.SQLStmt)}
		if result.durationMs != nil {
			details["duration_ms"] = *result.durationMs
		}
		if result.rowsAffected != nil {
			details["rows_affected"] = *result.rowsAffected
		}
		if result.errMsg != nil {
			details["error"] = *result.errMsg
		}
		addTicketStatementOutcomeAuditDetails(details, result)
		h.audit.Log(ctx, repository.AuditEntry{
			ActorID:      &executorID,
			ActorName:    h.auditActorName(ctx, &executorID, ""),
			ActionType:   actionType,
			ResourceType: "ticket",
			ResourceID:   &ticket.ID,
			Details:      h.ticketAuditDetails(ctx, ticket, details),
		})
	}
	h.refreshTicketStatusFromExecutions(ctx, ticket.ID)
	h.publishTicketUpdateByID(ctx, ticket.ID, ticket, &executorID)
	return result
}

func (h *TicketHandler) executeTicketStatementSQL(ctx context.Context, ticket *model.Ticket, execRow model.TicketExecution, executorID uint64, rollbackRuntime mysqlRollbackRuntime) (*int64, *int64, bool, error) {
	execDB, cleanup, resolvedConn, err := h.openTicketSQLDBWithConnection(ctx, *ticket.DBConnectionID, model.DBCredentialRoleReadwrite, ticket.DatabaseName)
	if err != nil {
		return nil, nil, false, err
	}
	defer cleanup()

	cancelOpener := func(cancelCtx context.Context) (*sql.DB, string, func(), error) {
		db, cleanup, err := h.openTicketSQLDB(cancelCtx, *ticket.DBConnectionID, model.DBCredentialRoleReadwrite, ticket.DatabaseName)
		return db, model.DBCredentialRoleReadwrite, cleanup, err
	}

	pinnedConn, err := execDB.Conn(ctx)
	if err != nil {
		return nil, nil, false, err
	}
	defer pinnedConn.Close()

	if resolvedConn.DBType == "postgres" || resolvedConn.DBType == "postgresql" {
		if ticket.SchemaName != nil && strings.TrimSpace(*ticket.SchemaName) != "" {
			schemaName := strings.ReplaceAll(strings.TrimSpace(*ticket.SchemaName), `"`, `""`)
			if _, err := pinnedConn.ExecContext(ctx, fmt.Sprintf(`SET search_path TO "%s"`, schemaName)); err != nil {
				return nil, nil, false, err
			}
		}
		var backendPID uint64
		_ = pinnedConn.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&backendPID)
		if backendPID != 0 {
			_ = h.tickets.MarkExecutionSentToDB(ctx, execRow.ID, "postgres_pid", backendPID)
		}
		traits, _ := sqlparse.PostgresDDLTraitsOf(execRow.SQLStmt)
		if ticket.TicketType == model.TicketTypeDDL && !traits.Concurrently {
			// Most DDL needs an ACCESS EXCLUSIVE lock. While it waits for one, every later query on the table
			// queues behind it, so it gives up quickly instead (the same setting as MySQL native DDL). DDL is
			// transactional: a statement that times out changed nothing and can be retried.
			// CONCURRENTLY statements are left alone: they wait without blocking anyone, and timing out a
			// CREATE INDEX CONCURRENTLY would leave an INVALID index behind.
			if _, err := pinnedConn.ExecContext(ctx, fmt.Sprintf("SET lock_timeout = '%ds'", h.ddlNativeLockWaitTimeoutSeconds(ctx))); err != nil {
				return nil, nil, false, fmt.Errorf("set lock_timeout: %w", err)
			}
		}
		rowsAffected, durationMs, sentToDB, execErr := h.execRegisteredTicketStatement(ctx, pinnedConn, execRow, activeSQLQuery{
			UserID:         executorID,
			ConnectionID:   resolvedConn.ID,
			TicketID:       ticket.ID,
			DBType:         resolvedConn.DBType,
			PostgresPID:    backendPID,
			Statement:      execRow.SQLStmt,
			Conn:           resolvedConn,
			CancelDBOpener: cancelOpener,
			RegisteredAt:   time.Now(),
		})
		if execErr != nil && traits.CreatesIndexConcurrently {
			if hint := postgresInvalidIndexHint(pinnedConn, traits); hint != "" {
				execErr = fmt.Errorf("%w\n%s", execErr, hint)
			}
		}
		return rowsAffected, durationMs, sentToDB, execErr
	}

	if ticket.DatabaseName != nil && strings.TrimSpace(*ticket.DatabaseName) != "" {
		if _, err := pinnedConn.ExecContext(ctx, fmt.Sprintf("USE %s", quoteMySQLIdentifier(*ticket.DatabaseName))); err != nil {
			return nil, nil, false, err
		}
	}
	threadID := currentMySQLConnectionID(ctx, pinnedConn)
	if threadID != 0 {
		_ = h.tickets.MarkExecutionSentToDB(ctx, execRow.ID, "mysql_thread_id", threadID)
	}
	if rollbackRuntime.method == "prior_backup" && rollbackRuntime.prior != nil {
		if err := h.executeMySQLPriorBackup(ctx, pinnedConn, ticket, rollbackRuntime.prior); err != nil {
			_ = h.rollbacks.MarkGenerationFailed(ctx, ticket, execRow, err.Error())
			slog.Warn("ticket prior backup failed; continuing statement execution", "ticket_id", ticket.ID, "execution_id", execRow.ID, "seq", execRow.Seq, "err", err)
		}
	}
	if ticket.TicketType == model.TicketTypeDDL {
		// A pending exclusive MDL request queues every later query on the table, so native DDL
		// gives up quickly instead of blocking a hot table while another transaction holds the lock.
		if _, err := pinnedConn.ExecContext(ctx, fmt.Sprintf("SET SESSION lock_wait_timeout = %d", h.ddlNativeLockWaitTimeoutSeconds(ctx))); err != nil {
			return nil, nil, false, fmt.Errorf("set lock_wait_timeout: %w", err)
		}
		if resolvedConn.DBType == "mysql" && isAlterTableStatement(execRow.SQLStmt) {
			// Without strict mode an ALTER that cannot convert existing values (truncation, NULL into NOT NULL)
			// changes them and only raises a warning. With it the ALTER fails and the data stays untouched.
			// This affects only this session, not the server default or the applications.
			if _, err := pinnedConn.ExecContext(ctx, nativeAlterStrictModeSQL); err != nil {
				return nil, nil, false, fmt.Errorf("enable strict sql_mode for ALTER TABLE: %w", err)
			}
		}
		// After lock_wait_timeout is set, so a warm-up ANALYZE that cannot get its lock fails fast too.
		if resolvedConn.DBType == "mysql" {
			h.warmUpBeforeNativeDDL(ctx, pinnedConn, ticket, execRow, executorID)
		}
	}
	return h.execRegisteredTicketStatement(ctx, pinnedConn, execRow, activeSQLQuery{
		UserID:         executorID,
		ConnectionID:   resolvedConn.ID,
		TicketID:       ticket.ID,
		DBType:         resolvedConn.DBType,
		MySQLThreadID:  threadID,
		Statement:      execRow.SQLStmt,
		Conn:           resolvedConn,
		CancelDBOpener: cancelOpener,
		RegisteredAt:   time.Now(),
	})
}

func (h *TicketHandler) execRegisteredTicketStatement(ctx context.Context, pinnedConn *sql.Conn, execRow model.TicketExecution, query activeSQLQuery) (*int64, *int64, bool, error) {
	return h.execRegisteredTicketStatementWithRunner(ctx, execRow, query, func(statementCtx context.Context) (sql.Result, error) {
		return pinnedConn.ExecContext(statementCtx, execRow.SQLStmt)
	})
}

func (h *TicketHandler) execRegisteredTicketStatementWithRunner(
	ctx context.Context,
	execRow model.TicketExecution,
	query activeSQLQuery,
	runner func(context.Context) (sql.Result, error),
) (*int64, *int64, bool, error) {
	statementCtx, cancel := context.WithCancel(ctx)
	query.Cancel = cancel
	queryID := ticketExecutionQueryID(execRow.ID)
	if canceled := h.activeExecutions.register(queryID, query); canceled {
		cancel()
		return nil, nil, false, context.Canceled
	}
	defer func() {
		h.activeExecutions.remove(queryID)
		cancel()
	}()

	startedAt := time.Now()
	res, err := runner(statementCtx)
	durationMs := time.Since(startedAt).Milliseconds()
	if err != nil {
		return nil, &durationMs, true, err
	}
	value, err := res.RowsAffected()
	if err != nil {
		return nil, &durationMs, true, nil
	}
	return &value, &durationMs, true, nil
}

func (h *TicketHandler) ddlNativeLockWaitTimeoutSeconds(ctx context.Context) int {
	if h.settings != nil {
		if settings, err := h.settings.Get(ctx); err == nil && settings != nil && settings.DDLNativeLockWaitTimeoutSeconds > 0 {
			return settings.DDLNativeLockWaitTimeoutSeconds
		}
	}
	return model.DefaultDDLNativeLockWaitTimeoutSeconds
}

func (h *TicketHandler) ddlNativeLockWaitMaxRetries(ctx context.Context) int {
	if h.settings != nil {
		if settings, err := h.settings.Get(ctx); err == nil && settings != nil && settings.DDLNativeLockWaitMaxRetries > 0 {
			return settings.DDLNativeLockWaitMaxRetries
		}
	}
	return model.DefaultDDLNativeLockWaitMaxRetries
}

// isPostgresLockTimeout: SQLSTATE 55P03 (lock_not_available), raised when lock_timeout expires.
func isPostgresLockTimeout(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "55P03"
}

// postgresInvalidIndexHint looks for the INVALID index a failed CREATE INDEX CONCURRENTLY leaves behind and
// says how to deal with it. Such an index is never used by queries but is still maintained on every write,
// and running the same statement again fails because the name is taken. Empty when there is none.
func postgresInvalidIndexHint(conn *sql.Conn, traits sqlparse.PostgresDDLTraits) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rows, err := conn.QueryContext(ctx, `SELECT quote_ident(n.nspname) || '.' || quote_ident(c.relname)
		FROM pg_index i
		JOIN pg_class c ON c.oid = i.indexrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		JOIN pg_class t ON t.oid = i.indrelid
		JOIN pg_namespace tn ON tn.oid = t.relnamespace
		WHERE NOT i.indisvalid AND t.relname = $1
		  AND ($2 = '' OR tn.nspname = $2) AND ($3 = '' OR c.relname = $3)
		ORDER BY c.relname`, traits.TableName, traits.TableSchema, traits.IndexName)
	if err != nil {
		return ""
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if rows.Scan(&name) != nil {
			return ""
		}
		names = append(names, name)
	}
	return postgresInvalidIndexMessage(names)
}

func postgresInvalidIndexMessage(indexes []string) string {
	if len(indexes) == 0 {
		return ""
	}
	first := indexes[0]
	return fmt.Sprintf("CREATE INDEX CONCURRENTLY failed and left an INVALID index behind: %s. Queries never use it, but every write still maintains it, "+
		"and running this statement again fails because the name is taken. Submit a DDL ticket to remove it (DROP INDEX CONCURRENTLY %s) and then create the index again, "+
		"or to rebuild it in place (REINDEX INDEX CONCURRENTLY %s).", strings.Join(indexes, ", "), first, first)
}

func isMySQLLockWaitTimeout(err error) bool {
	var mysqlErr *mysql.MySQLError
	return errors.As(err, &mysqlErr) && mysqlErr.Number == 1205
}

func classifyTicketStatementExecutionError(err error, sentToDB bool) (string, string) {
	if err == nil {
		return "", ticketExecutionOutcomeCompleted
	}
	if !sentToDB {
		return ticketExecutionOutcomeNotSent, ticketExecutionOutcomeNotSent
	}
	if isExplicitDatabaseExecutionError(err) {
		return "", ticketExecutionOutcomeFailed
	}
	return "connection_interrupted", ticketExecutionOutcomeUnknown
}

func isExplicitDatabaseExecutionError(err error) bool {
	if err == nil {
		return false
	}
	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) {
		return true
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return true
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, driver.ErrBadConn) {
		return false
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return false
	}
	msg := strings.ToLower(err.Error())
	connectionMarkers := []string{
		"bad connection",
		"broken pipe",
		"connection refused",
		"connection reset",
		"connection was killed",
		"server closed the connection",
		"unexpected eof",
	}
	for _, marker := range connectionMarkers {
		if strings.Contains(msg, marker) {
			return false
		}
	}
	return true
}

func (h *TicketHandler) CancelActiveExecutionsForShutdown(ctx context.Context) int {
	if h == nil || h.activeExecutions == nil {
		return 0
	}
	queries := h.activeExecutions.cancelAll()
	if len(queries) == 0 {
		return 0
	}

	slog.Info("ticket graceful shutdown cancellation started", "active_executions", len(queries))
	var wg sync.WaitGroup
	for queryID, query := range queries {
		executionID, ok := ticketExecutionIDFromQueryID(queryID)
		if !ok {
			continue
		}
		wg.Add(1)
		go func(queryID string, executionID uint64, query activeSQLQuery) {
			defer wg.Done()
			if query.Cancel != nil {
				query.Cancel()
			}
			err := cancelActiveSQLQuery(ctx, query)
			message := "service shutdown during execution; database query cancellation completed"
			if err != nil {
				message = "service shutdown during execution; database query cancellation failed; database outcome unknown: " + err.Error()
				slog.Warn("ticket graceful shutdown query cancellation failed",
					"query_id", queryID,
					"ticket_id", query.TicketID,
					"execution_id", executionID,
					"connection_id", query.ConnectionID,
					"err", err,
					"sql", truncate(query.Statement, 500),
				)
			} else {
				slog.Info("ticket graceful shutdown query cancellation completed",
					"query_id", queryID,
					"ticket_id", query.TicketID,
					"execution_id", executionID,
					"connection_id", query.ConnectionID,
					"sql", truncate(query.Statement, 500),
				)
			}
			if h.tickets != nil {
				outcomeConfidence := ticketExecutionOutcomeServiceShutdown
				if err != nil {
					outcomeConfidence = ticketExecutionOutcomeUnknown
				}
				_ = h.tickets.MarkExecutionInterrupted(ctx, executionID, message, "service_shutdown", outcomeConfidence)
				if query.TicketID != 0 {
					h.refreshTicketStatusFromExecutions(ctx, query.TicketID)
					if h.broker != nil {
						h.publishTicketUpdateByID(ctx, query.TicketID, nil, nil)
					}
				}
			}
		}(queryID, executionID, query)
	}
	wg.Wait()
	slog.Info("ticket graceful shutdown cancellation finished", "active_executions", len(queries))
	return len(queries)
}

func (h *TicketHandler) refreshTicketStatusFromExecutions(ctx context.Context, ticketID uint64) {
	ticket, err := h.tickets.GetByID(ctx, ticketID)
	if err != nil || ticket == nil {
		return
	}
	executions, err := h.tickets.ListExecutions(ctx, ticketID)
	if err != nil || len(executions) == 0 {
		return
	}
	pending, running, completed, failed := 0, 0, 0, 0
	for _, execRow := range executions {
		switch execRow.Status {
		case "pending":
			pending++
		case "running":
			running++
		case "completed":
			completed++
		case "failed", "stopped":
			failed++
		}
	}
	status := repository.AggregateTicketStatusFromCounts(len(executions), pending, running, completed, failed, ticket.ExecutionRunMode)
	_ = h.tickets.SetExecutionAggregateStatus(ctx, ticketID, status)
}

func (h *TicketHandler) finishTicket(ctx context.Context, id uint64, status model.TicketStatus, _ string) {
	_ = h.tickets.MarkCompleted(ctx, id, status)
}

func (h *TicketHandler) finishTicketExecutionStartFailure(ctx context.Context, ticket *model.Ticket, executorID uint64, opts ticketExecutionRunOptions, message string) {
	if ticket == nil {
		return
	}
	status := model.TicketStatusFailed
	actionType := "ticket_execute_failed"
	details := map[string]any{
		"status": string(status),
		"error":  message,
	}
	actorID := &executorID
	actorName, _ := h.lookupUsername(ctx, executorID)
	notificationActorID := &executorID
	if opts.Automated {
		actionType = "workflow_auto_execute_failed"
		details["status"] = string(status)
		details["automated"] = true
		details["reviewer_id"] = opts.ReviewerID
		details["workflow_rule_name"] = opts.WorkflowRuleName
		if opts.WorkflowRuleID != nil {
			details["workflow_rule_id"] = *opts.WorkflowRuleID
		}
		actorID = &opts.ReviewerID
		actorName = "workflow automation"
		notificationActorID = &opts.ReviewerID
	}
	details = h.ticketAuditDetails(ctx, ticket, details)
	h.finishTicket(ctx, ticket.ID, status, message)
	h.audit.Log(ctx, repository.AuditEntry{
		ActorID:      actorID,
		ActorName:    actorName,
		ActionType:   actionType,
		ResourceType: "ticket",
		ResourceID:   &ticket.ID,
		Details:      details,
	})
	if opts.Automated {
		h.dispatchTicketNotification(ctx, ticket, ticketEventExecutionFailed, notificationActorID, "Workflow Rule 自動執行失敗，請 DBA/Admin 查看 execution log 並重新處理。")
	} else {
		h.dispatchTicketNotification(ctx, ticket, ticketEventExecutionFailed, notificationActorID, "工單執行失敗，請查看 execution log。")
	}
	h.publishTicketUpdateByID(ctx, ticket.ID, ticket, notificationActorID)
}

// StartScheduledTicket applies the same dependency gate as interactive execution.
func (h *TicketHandler) StartScheduledTicket(ctx context.Context, ticket *model.Ticket, executorID uint64) bool {
	if err := h.enforceChangePlanExecutionGate(ctx, ticket, executorID); err != nil {
		return false
	}
	// A DDL ticket with an execution plan runs by it. The plan may have changed since the run was scheduled,
	// and nobody is watching now, so the conditions are checked again before anything runs.
	runMode := model.TicketExecutionRunModeBatch
	plans, problem := h.scheduledRunPlan(ctx, ticket)
	if problem != nil {
		h.skipScheduledRun(ctx, ticket, executorID, problem)
		return false
	}
	if len(plans) > 0 {
		runMode = model.TicketExecutionRunModePlanBatch
	}
	ok, err := h.tickets.StartExecution(ctx, ticket.ID, executorID, runMode, nil)
	if err != nil || !ok {
		return false
	}
	ticket.ExecutionRunMode = &runMode
	go h.runTicketExecutionSafely(ticket, executorID, ticketExecutionRunOptions{})
	return true
}

func (h *TicketHandler) Revoke(w http.ResponseWriter, r *http.Request) {
	ticket, resolved := h.resolveTicketRef(w, r)
	if !resolved {
		return
	}
	if ticket == nil {
		jsonErr(w, http.StatusNotFound, "ticket not found")
		return
	}
	id := ticket.ID
	if ticket.TicketType != model.TicketTypeSensitiveQueryAccess && ticket.TicketType != model.TicketTypeQueryAccess {
		jsonErr(w, http.StatusUnprocessableEntity, "only sensitive_query_access and query_access tickets can be revoked")
		return
	}

	userID := middleware.UserIDFromCtx(r.Context())
	allowed, err := h.canRevokeTicket(r.Context(), ticket, userID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "ticket revoke check failed")
		return
	}
	if !allowed {
		h.forbidTicketAccess(w, r, ticket, "revoke", "not_revoker")
		return
	}

	var ok bool
	switch ticket.TicketType {
	case model.TicketTypeSensitiveQueryAccess:
		ok, err = h.tickets.RevokeSensitiveAccess(r.Context(), id, userID)
	case model.TicketTypeQueryAccess:
		if h.queryAccess == nil {
			jsonErr(w, http.StatusInternalServerError, "query access repository is not configured")
			return
		}
		ok, err = h.queryAccess.RevokeTicket(r.Context(), id, userID)
	}
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "revoke failed")
		return
	}
	if !ok {
		jsonErr(w, http.StatusConflict, "ticket is not revocable")
		return
	}

	h.audit.Log(r.Context(), repository.AuditEntry{
		ActorID:      &userID,
		ActorName:    middleware.UsernameFromCtx(r.Context()),
		ActionType:   "ticket_revoke",
		ResourceType: "ticket",
		ResourceID:   &id,
		IPAddress:    clientIP(r),
	})

	detail := "敏感權限已提前撤銷，後續查詢起即失效。"
	if ticket.TicketType == model.TicketTypeQueryAccess {
		detail = "查詢權限已提前回收，後續查詢起即失效。"
	}
	h.dispatchTicketNotification(r.Context(), ticket, ticketEventRevoked, &userID, detail)
	h.publishTicketUpdateByID(r.Context(), id, ticket, &userID)
	updated, _ := h.tickets.GetByID(r.Context(), id)
	jsonOK(w, updated)
}

func (h *TicketHandler) canViewFullTicketQueue(ctx context.Context, userID uint64) (bool, error) {
	if h.users == nil || userID == 0 {
		return false, nil
	}
	hasAllPermissions, err := cachedHasAllPermissions(ctx, h.users, userID)
	if err != nil {
		return false, err
	}
	if hasAllPermissions {
		return true, nil
	}
	groups, err := cachedAuthGroups(ctx, h.users, userID)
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

func (h *TicketHandler) canViewTicket(ctx context.Context, ticket *model.Ticket, userID uint64) (bool, error) {
	if ticket == nil {
		return false, nil
	}
	if allowed, err := h.canViewFullTicketQueue(ctx, userID); err != nil || allowed {
		return allowed, err
	}
	if ticket.SubmitterID == userID {
		return true, nil
	}
	if allowed, err := h.canReviewTicket(ctx, ticket, userID); err != nil || allowed {
		return allowed, err
	}
	return h.canExecuteTicket(ctx, ticket, userID)
}

func (h *TicketHandler) canReviewTicket(ctx context.Context, ticket *model.Ticket, userID uint64) (bool, error) {
	if ticket == nil {
		return false, nil
	}
	if ticket.SubmitterID == userID {
		allowed, err := workflowBypassAllowed(ctx, h.settings, h.users, userID, workflowBypassSelfReview)
		if err != nil || !allowed {
			return false, err
		}
	}
	if !h.canReviewWorkflowByPermission(ctx, approvalWorkflowForTicket(ticket)) {
		return false, nil
	}
	resolution, err := h.ticketWorkflowResolution(ctx, ticket)
	if err != nil {
		return false, err
	}
	if resolution == nil || resolution.ErrorCode != "" || !resolution.ApprovalEnabled {
		return false, nil
	}
	if allowed, err := h.canAdminOverrideTicketReview(ctx, userID); err != nil || allowed {
		return allowed, err
	}
	return uint64InSlice(userID, resolution.ApprovalUserIDs), nil
}

func (h *TicketHandler) canAdminOverrideTicketReview(ctx context.Context, userID uint64) (bool, error) {
	if h.users == nil || userID == 0 {
		return false, nil
	}
	hasAllPermissions, err := cachedHasAllPermissions(ctx, h.users, userID)
	if err != nil {
		return false, err
	}
	if hasAllPermissions {
		return true, nil
	}
	groups, err := cachedAuthGroups(ctx, h.users, userID)
	if err != nil {
		return false, err
	}
	for _, group := range groups {
		if group == model.AuthGroupAdmin {
			return true, nil
		}
	}
	return false, nil
}

// canRetryTicketLockWait applies the normal executor rules to a native DDL ticket that a lock wait
// timeout may already have failed; retrying reopens it, so the failed status must not block the check.
func (h *TicketHandler) canRetryTicketLockWait(ctx context.Context, ticket *model.Ticket, userID uint64) (bool, error) {
	if ticket == nil || ticket.TicketType != model.TicketTypeDDL || ticket.SourceChangePlanItemID != nil {
		return false, nil
	}
	if ticket.Status != model.TicketStatusFailed && ticket.Status != model.TicketStatusExecuting {
		return false, nil
	}
	probe := *ticket
	probe.Status = model.TicketStatusExecuting
	return h.canExecuteTicket(ctx, &probe, userID)
}

// workflowSeparationAllows applies the workflow rules that keep one person from carrying a change alone: by
// default the submitter does not execute their own ticket and the reviewer does not execute what they
// approved. The workflow safety exceptions (self_execute, multi_step) list who may anyway.
func (h *TicketHandler) workflowSeparationAllows(ctx context.Context, ticket *model.Ticket, userID uint64) (bool, error) {
	if ticket.SubmitterID == userID {
		allowed, err := workflowBypassAllowed(ctx, h.settings, h.users, userID, workflowBypassSelfExecute)
		if err != nil || !allowed {
			return false, err
		}
	}
	if ticket.ReviewerID != nil && *ticket.ReviewerID == userID {
		allowed, err := workflowBypassAllowed(ctx, h.settings, h.users, userID, workflowBypassMultiStep)
		if err != nil || !allowed {
			return false, err
		}
	}
	return true, nil
}

func (h *TicketHandler) canExecuteTicket(ctx context.Context, ticket *model.Ticket, userID uint64) (bool, error) {
	if ticket == nil || !isExecutableTicketType(ticket.TicketType) ||
		(ticket.Status != model.TicketStatusPendingExecution && ticket.Status != model.TicketStatusExecuting) {
		return false, nil
	}
	if allowed, err := h.workflowSeparationAllows(ctx, ticket, userID); err != nil || !allowed {
		return false, err
	}
	if !middleware.HasPermission(ctx, permissionTicketExecute) {
		return false, nil
	}
	resolution, err := h.ticketWorkflowResolution(ctx, ticket)
	if err != nil {
		return false, err
	}
	if resolution == nil || resolution.ErrorCode != "" {
		return false, nil
	}
	return uint64InSlice(userID, resolution.ExecutorUserIDs), nil
}

func (h *TicketHandler) canStopTicket(ctx context.Context, ticket *model.Ticket, userID uint64) (bool, error) {
	if ticket == nil {
		return false, nil
	}
	if !middleware.HasPermission(ctx, permissionTicketExecute) {
		return false, nil
	}
	if ticket.ExecutorID != nil && *ticket.ExecutorID == userID {
		return true, nil
	}
	// Any executor eligible under the ticket's workflow resolution can stop it,
	// not just whoever actually clicked "execute" — so a co-executor can still
	// halt a run if the one who started it has gone offline.
	if allowed, err := h.canExecuteTicket(ctx, ticket, userID); err != nil || allowed {
		return allowed, err
	}
	return h.canViewFullTicketQueue(ctx, userID)
}

func uint64InSlice(value uint64, values []uint64) bool {
	for _, item := range values {
		if item == value {
			return true
		}
	}
	return false
}

func (h *TicketHandler) canReviewWorkflowByPermission(ctx context.Context, workflowType model.ApprovalWorkflowType) bool {
	for _, permissionKey := range reviewPermissionsForWorkflow(workflowType) {
		if middleware.HasPermission(ctx, permissionKey) {
			return true
		}
	}
	return false
}

func isExecutableTicketType(ticketType model.TicketType) bool {
	return ticketType == model.TicketTypeDDL || ticketType == model.TicketTypeDML || ticketType == model.TicketTypeRedisCommand
}

func isGeneralTicketApplyType(ticketType model.TicketType) bool {
	return ticketType == model.TicketTypeDDL ||
		ticketType == model.TicketTypeDML ||
		ticketType == model.TicketTypeRedisCommand ||
		ticketType == model.TicketTypeQueryAccess
}

func (h *TicketHandler) canRejectTicket(ctx context.Context, ticket *model.Ticket, userID uint64) (bool, error) {
	allowed, err := h.canReviewTicket(ctx, ticket, userID)
	if err != nil || allowed {
		return allowed, err
	}
	if ticket.TicketType == model.TicketTypeDDL || ticket.TicketType == model.TicketTypeDML || ticket.TicketType == model.TicketTypeRedisCommand {
		if ticket.Status == model.TicketStatusApproved || ticket.Status == model.TicketStatusPendingExecution {
			return h.canExecuteTicket(ctx, ticket, userID)
		}
	}
	return false, nil
}

func (h *TicketHandler) canWithdrawTicket(ctx context.Context, ticket *model.Ticket, userID uint64) (bool, error) {
	if ticket == nil {
		return false, nil
	}
	if !middleware.HasPermission(ctx, "tickets.apply") {
		return false, nil
	}
	return ticket.SubmitterID == userID && ticket.Status == model.TicketStatusPendingReview, nil
}

func (h *TicketHandler) canRevokeTicket(ctx context.Context, ticket *model.Ticket, userID uint64) (bool, error) {
	if ticket.TicketType != model.TicketTypeSensitiveQueryAccess && ticket.TicketType != model.TicketTypeQueryAccess {
		return false, nil
	}
	if ticket.Status != model.TicketStatusApproved {
		return false, nil
	}
	_ = userID
	if ticket.TicketType == model.TicketTypeSensitiveQueryAccess {
		return middleware.HasPermission(ctx, permissionSQLEditorSensitiveRev), nil
	}
	return middleware.HasPermission(ctx, permissionTicketReview), nil
}

func (h *TicketHandler) validateTicketConnectionType(ctx context.Context, ticketType model.TicketType, connID uint64) error {
	conn, err := h.dbConns.GetByID(ctx, connID)
	if err != nil {
		return fmt.Errorf("load db connection failed")
	}
	if conn == nil {
		return fmt.Errorf("db connection not found")
	}
	return validateTicketDBType(ticketType, conn.DBType)
}

func (h *TicketHandler) mustListQueryAccessItems(ctx context.Context, ticketID uint64) []model.QueryAccessTicketItem {
	if h.queryAccess == nil {
		return []model.QueryAccessTicketItem{}
	}
	items, err := h.queryAccess.ListTicketItems(ctx, ticketID)
	if err != nil || items == nil {
		return []model.QueryAccessTicketItem{}
	}
	connectionNames := make(map[uint64]*string)
	connectionDeletedAt := make(map[uint64]*time.Time)
	for i := range items {
		connectionID := items[i].ConnectionID
		if _, ok := connectionNames[connectionID]; !ok {
			connectionNames[connectionID] = nil
			conn, err := h.dbConns.GetAnyByID(ctx, connectionID)
			if err == nil && conn != nil {
				name := conn.Name
				connectionNames[connectionID] = &name
				connectionDeletedAt[connectionID] = conn.DeletedAt
			}
		}
		items[i].DBConnectionName = connectionNames[connectionID]
		items[i].DBConnectionDeletedAt = connectionDeletedAt[connectionID]
	}
	return items
}

func (h *TicketHandler) ensureReadyExportRequest(ctx context.Context, ticket *model.Ticket, approverID *uint64) (*model.ExportRequest, error) {
	if h.exports == nil {
		return nil, fmt.Errorf("export repository is not configured")
	}
	existing, err := h.exports.GetByTicketID(ctx, ticket.ID)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		if existing.ApproverID == nil && approverID != nil {
			if err := h.exports.UpdateStatus(ctx, existing.ID, existing.Status, approverID); err != nil {
				return nil, err
			}
			existing.ApproverID = approverID
		}
		return existing, nil
	}

	exportTicketID := ticket.ID
	id, token, err := h.exports.Create(ctx, &model.ExportRequest{
		TicketID:       &exportTicketID,
		RequesterID:    ticket.SubmitterID,
		ApproverID:     approverID,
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

func (h *TicketHandler) parseTicketStatements(ctx context.Context, dbConnID uint64, sqlContent string) ([]sqlparse.ParsedStatement, sqlparse.Dialect, error) {
	conn, err := h.dbConns.GetByID(ctx, dbConnID)
	if err != nil {
		return nil, sqlparse.DialectGeneric, err
	}
	if conn == nil {
		return nil, sqlparse.DialectGeneric, fmt.Errorf("db connection not found")
	}
	dialect := sqlparse.DialectFromDBType(conn.DBType)
	parsed, err := sqlparse.ParseSQL(dialect, sqlContent)
	if err != nil {
		return nil, dialect, err
	}
	return parsed.Statements, dialect, nil
}

func (h *TicketHandler) listTicketDatabases(ctx context.Context, connID uint64) ([]ticketDatabaseOption, error) {
	conn, err := h.dbConns.GetByID(ctx, connID)
	if err != nil {
		return nil, err
	}
	if conn == nil {
		return nil, fmt.Errorf("db connection not found")
	}
	if conn.DBType == "redis" {
		return buildRedisTicketDatabaseOptions(), nil
	}

	queryDB, cleanup, conn, err := h.openTicketSQLDBWithConnection(ctx, connID, model.DBCredentialRoleReadonly, nil)
	if err != nil {
		return nil, err
	}
	defer cleanup()

	switch conn.DBType {
	case "postgres", "postgresql":
		rows, err := queryDB.QueryContext(ctx,
			`SELECT datname
			 FROM pg_database
			 WHERE datistemplate = false
			   AND datallowconn = true
			 ORDER BY datname`,
		)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		items := make([]ticketDatabaseOption, 0)
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				return nil, err
			}
			if shouldSkipPostgresMetadataDatabase(name) {
				continue
			}
			items = append(items, ticketDatabaseOption{Name: name})
		}
		return items, rows.Err()
	default:
		rows, err := queryDB.QueryContext(ctx,
			`SELECT SCHEMA_NAME
			 FROM information_schema.SCHEMATA
			 WHERE SCHEMA_NAME NOT IN ('information_schema', 'performance_schema', 'mysql', 'sys')
			 ORDER BY SCHEMA_NAME`,
		)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		items := make([]ticketDatabaseOption, 0)
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				return nil, err
			}
			items = append(items, ticketDatabaseOption{Name: name})
		}
		return items, rows.Err()
	}
}

func buildRedisTicketDatabaseOptions() []ticketDatabaseOption {
	items := make([]ticketDatabaseOption, 0, 16)
	for index := 0; index < 16; index++ {
		items = append(items, ticketDatabaseOption{Name: strconv.Itoa(index)})
	}
	return items
}

func (h *TicketHandler) openTicketSQLDB(
	ctx context.Context,
	connID uint64,
	credentialRole string,
	databaseName *string,
) (*sql.DB, func(), error) {
	db, cleanup, _, err := h.openTicketSQLDBWithConnection(ctx, connID, credentialRole, databaseName)
	return db, cleanup, err
}

func (h *TicketHandler) openTicketSQLDBWithConnection(
	ctx context.Context,
	connID uint64,
	credentialRole string,
	databaseName *string,
) (*sql.DB, func(), *model.DBConnection, error) {
	conn, err := h.dbConns.GetByID(ctx, connID)
	if err != nil {
		return nil, nil, nil, err
	}
	if conn == nil {
		return nil, nil, nil, fmt.Errorf("db connection not found")
	}

	resolvedConn, password, err := h.dbConns.ResolveCredential(conn, credentialRole)
	if err != nil {
		return nil, nil, nil, err
	}
	if databaseName != nil && strings.TrimSpace(*databaseName) != "" {
		targetDatabase := strings.TrimSpace(*databaseName)
		resolvedConn.DatabaseName = &targetDatabase
	}

	driver, dsn := pool.BuildDSN(resolvedConn, password)
	db, err := pool.Open(driver, dsn, pool.ProfileExec)
	if err != nil {
		return nil, nil, nil, err
	}

	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		_ = db.Close()
		return nil, nil, nil, err
	}

	return db, func() { _ = db.Close() }, resolvedConn, nil
}

func buildSyntaxErrorReviewItems(parseErr error, sqlContent string) []ticketReviewItem {
	message := parseErr.Error()
	if syntaxErr, ok := parseErr.(*sqlparse.SyntaxError); ok {
		seq := syntaxErr.StatementSeq
		if seq <= 0 {
			seq = 1
		}
		return []ticketReviewItem{buildParserErrorReviewItem(seq, strings.TrimSpace(sqlContent), message)}
	}
	return []ticketReviewItem{buildParserErrorReviewItem(1, strings.TrimSpace(sqlContent), message)}
}

func buildTicketKindReviewItems(statements []sqlparse.ParsedStatement, kindErr error) []ticketReviewItem {
	items := make([]ticketReviewItem, 0, len(statements))
	// Every refused statement is marked; the others keep their parser result.
	messages := map[int]string{}
	if typed, ok := kindErr.(*sqlpolicy.ErrTicketStatementKinds); ok {
		for seq, refusal := range typed.BySeq() {
			messages[seq] = refusal.Error()
		}
	} else if len(statements) > 0 {
		messages[statements[0].Seq] = kindErr.Error()
	}
	for _, stmt := range statements {
		if message, refused := messages[stmt.Seq]; refused {
			items = append(items, buildValidationReviewItem(stmt.Seq, stmt.RawSQL, validationMethodTicketPolicy, nil, string(stmt.Kind), inferReviewObjectType(stmt), 0, []string{message}))
		}
	}
	return items
}

func (h *TicketHandler) resolveTicketRef(w http.ResponseWriter, r *http.Request) (*model.Ticket, bool) {
	ref := strings.TrimSpace(chi.URLParam(r, "id"))
	if ref == "" {
		jsonErr(w, http.StatusBadRequest, "invalid ticket reference")
		return nil, false
	}

	if id, err := strconv.ParseUint(ref, 10, 64); err == nil {
		if id == 0 {
			jsonErr(w, http.StatusBadRequest, "invalid ticket reference")
			return nil, false
		}
		ticket, err := h.tickets.GetByID(r.Context(), id)
		if err != nil {
			jsonErr(w, http.StatusInternalServerError, "get ticket failed")
			return nil, false
		}
		return ticket, true
	}

	ticket, err := h.tickets.GetByTicketNo(r.Context(), ref)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "get ticket failed")
		return nil, false
	}
	return ticket, true
}

func (h *TicketHandler) forbidTicketAccess(w http.ResponseWriter, r *http.Request, ticket *model.Ticket, action string, reason string) {
	userID := middleware.UserIDFromCtx(r.Context())
	key := fmt.Sprintf("%d:%s", userID, clientIP(r))
	if h.forbiddenLimiter != nil && !h.forbiddenLimiter.Allow(key, time.Now()) {
		h.logForbiddenTicketAccess(r, ticket, action, "rate_limited")
		jsonErr(w, http.StatusTooManyRequests, "too many forbidden ticket access attempts")
		return
	}
	h.logForbiddenTicketAccess(r, ticket, action, reason)
	jsonErr(w, http.StatusForbidden, "forbidden")
}

func (h *TicketHandler) logForbiddenTicketAccess(r *http.Request, ticket *model.Ticket, action string, reason string) {
	if h.audit == nil {
		return
	}
	userID := middleware.UserIDFromCtx(r.Context())
	var resourceID *uint64
	var ticketNo string
	if ticket != nil {
		id := ticket.ID
		resourceID = &id
		ticketNo = ticket.TicketNo
	}
	if err := h.audit.Log(r.Context(), repository.AuditEntry{
		ActorID:      &userID,
		ActorName:    middleware.UsernameFromCtx(r.Context()),
		ActionType:   "ticket_forbidden_access",
		ResourceType: "ticket",
		ResourceID:   resourceID,
		Details: map[string]any{
			"action":     action,
			"reason":     reason,
			"ticket_ref": chi.URLParam(r, "id"),
			"ticket_no":  ticketNo,
		},
		IPAddress: clientIP(r),
	}); err != nil {
		slog.Warn("write forbidden ticket access audit failed", "err", err)
	}
}

func dedupeUint64(values []uint64) []uint64 {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[uint64]struct{}, len(values))
	result := make([]uint64, 0, len(values))
	for _, value := range values {
		if value == 0 {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}
