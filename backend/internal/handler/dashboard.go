package handler

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
	"github.com/dbre-maestro/maestro/internal/timeutil"
	"golang.org/x/sync/errgroup"
)

type dashboardTicketSummary struct {
	Total     int64                               `json:"total"`
	Completed int64                               `json:"completed"`
	Failed    int64                               `json:"failed"`
	Active    int64                               `json:"active"`
	ByType    []repository.WorkflowDashboardCount `json:"by_type"`
	ByStatus  []repository.WorkflowDashboardCount `json:"by_status"`
}

type dashboardAccessScope struct {
	ID              uint64     `json:"id"`
	ConnectionID    uint64     `json:"connection_id"`
	ConnectionName  string     `json:"connection_name"`
	SubjectType     string     `json:"subject_type"`
	Effect          string     `json:"effect"`
	DatabasePattern string     `json:"database_pattern"`
	TablePattern    string     `json:"table_pattern"`
	GrantedVia      string     `json:"granted_via"`
	ExpiresAt       *time.Time `json:"expires_at,omitempty"`
	RemainingDays   *int       `json:"remaining_days,omitempty"`
	SourceTicketID  *uint64    `json:"source_ticket_id,omitempty"`
	SourceTicketNo  *string    `json:"source_ticket_no,omitempty"`
	ExpiringSoon    bool       `json:"expiring_soon"`
	RenewTicketPath string     `json:"renew_ticket_path"`
}

type dashboardDBScope struct {
	ID     uint64 `json:"id"`
	Name   string `json:"name"`
	DBType string `json:"db_type"`
}

type dashboardDBMetadataHealth struct {
	DBTypeCounts                   []repository.WorkflowDashboardCount `json:"db_type_counts"`
	EnabledMetadataConnectionCount int                                 `json:"enabled_metadata_connection_count"`
	ObjectSnapshotConnectionCount  int64                               `json:"object_snapshot_connection_count"`
	StaleObjectConnectionCount     int64                               `json:"stale_object_connection_count"`
	ObjectCount                    int64                               `json:"object_count"`
	InventoryJob                   *model.DBMetadataJobRun             `json:"inventory_job,omitempty"`
	ObjectJob                      *model.DBMetadataJobRun             `json:"object_job,omitempty"`
	AccountJob                     *model.DBMetadataJobRun             `json:"account_job,omitempty"`
	ObjectSyncFailed               bool                                `json:"object_sync_failed"`
}

type dashboardOperationTrendPoint struct {
	Date                 string `json:"date"`
	DDL                  int64  `json:"ddl"`
	DML                  int64  `json:"dml"`
	Redis                int64  `json:"redis"`
	SQLExport            int64  `json:"sql_export"`
	QueryAccess          int64  `json:"query_access"`
	SensitiveQueryAccess int64  `json:"sensitive_query_access"`
	Query                int64  `json:"query"`
}

type dashboardOperationTrend struct {
	Timezone  string                         `json:"timezone"`
	StartDate string                         `json:"start_date"`
	EndDate   string                         `json:"end_date"`
	Points    []dashboardOperationTrendPoint `json:"points"`
}

type dashboardPlatform struct {
	TicketSummary        dashboardTicketSummary                `json:"ticket_summary"`
	Queue                repository.PlatformQueueStats         `json:"queue"`
	Aging                repository.PlatformAgingStats         `json:"aging"`
	ExecutionRisk        repository.PlatformExecutionRiskStats `json:"execution_risk"`
	AccessGovernance     repository.AccessGovernanceStats      `json:"access_governance"`
	DBMetadataHealth     dashboardDBMetadataHealth             `json:"db_metadata_health"`
	NotificationHealth   repository.NotificationHealthStats    `json:"notification_health"`
	TopUsage             repository.PlatformTopUsageStats      `json:"top_usage"`
	OperationsTrend      dashboardOperationTrend               `json:"operations_trend"`
	RecentAttention      []ticketResponse                      `json:"recent_attention"`
	LongPendingTickets   []ticketResponse                      `json:"long_pending_tickets"`
	RecentFailedTickets  []ticketResponse                      `json:"recent_failed_tickets"`
	DBConnectionFailures []model.DBConnection                  `json:"db_connection_failures"`
}

type dashboardPersonal struct {
	TicketSummary     dashboardTicketSummary
	ActiveTickets     []ticketResponse
	RecentTickets     []ticketResponse
	DBScopes          []dashboardDBScope
	QueryAccessScopes []dashboardAccessScope
}

// GET /account/access-scopes
func (h *TicketHandler) AccountAccessScopes(w http.ResponseWriter, r *http.Request) {
	userID := middleware.UserIDFromCtx(r.Context())
	dbScopes, err := h.dashboardDBScopes(r.Context(), userID, 0)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "load account db scopes failed")
		return
	}
	queryScopes, err := h.accountQueryAccessScopes(r.Context(), userID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "load account query access scopes failed")
		return
	}
	jsonOK(w, map[string]any{
		"db_scopes":           dbScopes,
		"query_access_scopes": queryScopes,
		"db_scope_count":      len(dbScopes),
		"query_scope_count":   len(queryScopes),
	})
}

// GET /dashboard
func (h *TicketHandler) Dashboard(w http.ResponseWriter, r *http.Request) {
	timings := newRequestPhaseTimings()
	outcome := "failed"
	fullQueueVisible := false
	defer func() { timings.log("dashboard load complete", outcome, "full_queue_visible", fullQueueVisible) }()

	userID := middleware.UserIDFromCtx(r.Context())
	var err error
	fullQueueVisible, err = h.canViewFullTicketQueue(r.Context(), userID)
	timings.mark("access_check")
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "dashboard access check failed")
		return
	}

	personal, err := h.loadDashboardPersonal(r.Context(), userID)
	timings.mark("personal_parallel")
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "load dashboard personal data failed")
		return
	}

	var platform *dashboardPlatform
	if fullQueueVisible {
		platform, err = h.loadDashboardPlatform(r.Context())
		timings.mark("platform_parallel")
		if err != nil {
			jsonErr(w, http.StatusInternalServerError, "load dashboard platform data failed")
			return
		}
	}

	outcome = "success"
	jsonOK(w, map[string]any{
		"personal": map[string]any{
			"ticket_summary":      personal.TicketSummary,
			"active_tickets":      personal.ActiveTickets,
			"recent_tickets":      personal.RecentTickets,
			"db_scopes":           personal.DBScopes,
			"query_access_scopes": personal.QueryAccessScopes,
		},
		"platform": platform,
	})
}

func (h *TicketHandler) loadDashboardPersonal(ctx context.Context, userID uint64) (*dashboardPersonal, error) {
	result := &dashboardPersonal{}
	group, groupCtx := errgroup.WithContext(ctx)
	group.SetLimit(4)
	group.Go(func() error {
		var err error
		result.TicketSummary, err = h.dashboardTicketSummary(groupCtx, &userID)
		if err != nil {
			return fmt.Errorf("ticket summary: %w", err)
		}
		return nil
	})
	group.Go(func() error {
		tickets, err := h.tickets.RecentTicketsBySubmitter(groupCtx, userID, 5)
		if err == nil {
			result.RecentTickets, err = h.enrichDashboardTickets(groupCtx, tickets)
		}
		if err != nil {
			return fmt.Errorf("recent tickets: %w", err)
		}
		return nil
	})
	group.Go(func() error {
		tickets, err := h.tickets.ActiveTicketsBySubmitter(groupCtx, userID, 5)
		if err == nil {
			result.ActiveTickets, err = h.enrichDashboardTickets(groupCtx, tickets)
		}
		if err != nil {
			return fmt.Errorf("active tickets: %w", err)
		}
		return nil
	})
	group.Go(func() error {
		var err error
		result.DBScopes, err = h.dashboardDBScopes(groupCtx, userID, 8)
		if err != nil {
			return fmt.Errorf("db scopes: %w", err)
		}
		return nil
	})
	group.Go(func() error {
		var err error
		result.QueryAccessScopes, err = h.dashboardQueryAccessScopes(groupCtx, userID, 20)
		if err != nil {
			return fmt.Errorf("query access scopes: %w", err)
		}
		return nil
	})
	if err := group.Wait(); err != nil {
		return nil, err
	}
	return result, nil
}

func (h *TicketHandler) loadDashboardPlatform(ctx context.Context) (*dashboardPlatform, error) {
	result := &dashboardPlatform{}
	longPendingBefore := timeutil.NowUTC().Add(-1 * time.Hour)
	trendEnd := startOfUTCDay(timeutil.NowUTC()).AddDate(0, 0, 1)
	trendStart := trendEnd.AddDate(0, 0, -30)
	group, groupCtx := errgroup.WithContext(ctx)
	group.SetLimit(4)
	group.Go(func() error {
		var err error
		result.TicketSummary, err = h.dashboardTicketSummary(groupCtx, nil)
		return err
	})
	group.Go(func() error {
		value, err := h.tickets.PlatformQueueStats(groupCtx, longPendingBefore)
		if err == nil {
			result.Queue = *value
		}
		return err
	})
	group.Go(func() error {
		value, err := h.tickets.PlatformAgingStats(groupCtx)
		if err == nil {
			result.Aging = *value
		}
		return err
	})
	group.Go(func() error {
		value, err := h.tickets.PlatformExecutionRiskStats(groupCtx)
		if err == nil {
			result.ExecutionRisk = *value
		}
		return err
	})
	group.Go(func() error {
		value, err := h.dashboardAccessGovernance(groupCtx)
		if err == nil {
			result.AccessGovernance = *value
		}
		return err
	})
	group.Go(func() error {
		value, err := h.dashboardNotificationHealth(groupCtx)
		if err == nil {
			result.NotificationHealth = *value
		}
		return err
	})
	group.Go(func() error {
		value, err := h.tickets.PlatformTopUsageStats(groupCtx)
		if err == nil {
			result.TopUsage = *value
		}
		return err
	})
	group.Go(func() error {
		counts, err := h.tickets.PlatformOperationDailyCounts(groupCtx, trendStart, trendEnd)
		if err == nil {
			result.OperationsTrend = buildDashboardOperationTrend(trendStart, trendEnd, counts)
		}
		return err
	})
	group.Go(func() error {
		tickets, err := h.tickets.RecentPlatformAttentionTickets(groupCtx, 8)
		if err == nil {
			result.RecentAttention, err = h.enrichDashboardTickets(groupCtx, tickets)
		}
		return err
	})
	group.Go(func() error {
		tickets, err := h.tickets.LongPendingTickets(groupCtx, longPendingBefore, 8)
		if err == nil {
			result.LongPendingTickets, err = h.enrichDashboardTickets(groupCtx, tickets)
		}
		return err
	})
	group.Go(func() error {
		tickets, err := h.tickets.RecentFailedExecutionTickets(groupCtx, 8)
		if err == nil {
			result.RecentFailedTickets, err = h.enrichDashboardTickets(groupCtx, tickets)
		}
		return err
	})
	group.Go(func() error {
		var err error
		result.DBConnectionFailures, err = h.dashboardDBConnectionFailures(groupCtx)
		return err
	})
	group.Go(func() error {
		var err error
		result.DBMetadataHealth, err = h.dashboardDBMetadataHealth(groupCtx)
		return err
	})
	if err := group.Wait(); err != nil {
		return nil, err
	}
	return result, nil
}

func startOfUTCDay(value time.Time) time.Time {
	value = value.UTC()
	return time.Date(value.Year(), value.Month(), value.Day(), 0, 0, 0, 0, time.UTC)
}

func buildDashboardOperationTrend(start, end time.Time, counts []repository.PlatformOperationDailyCount) dashboardOperationTrend {
	pointIndexByDate := make(map[string]int)
	points := make([]dashboardOperationTrendPoint, 0, int(end.Sub(start).Hours()/24))
	for day := start; day.Before(end); day = day.AddDate(0, 0, 1) {
		point := dashboardOperationTrendPoint{Date: day.Format("2006-01-02")}
		points = append(points, point)
		pointIndexByDate[point.Date] = len(points) - 1
	}
	for _, item := range counts {
		pointIndex, ok := pointIndexByDate[item.Date]
		if !ok {
			continue
		}
		point := &points[pointIndex]
		switch item.Type {
		case string(model.TicketTypeDDL):
			point.DDL = item.Count
		case string(model.TicketTypeDML):
			point.DML = item.Count
		case string(model.TicketTypeRedisCommand):
			point.Redis = item.Count
		case string(model.TicketTypeSQLExport):
			point.SQLExport = item.Count
		case string(model.TicketTypeQueryAccess):
			point.QueryAccess = item.Count
		case string(model.TicketTypeSensitiveQueryAccess):
			point.SensitiveQueryAccess = item.Count
		case "query":
			point.Query = item.Count
		}
	}

	result := dashboardOperationTrend{Timezone: "UTC", Points: points}
	if len(points) > 0 {
		result.StartDate = points[0].Date
		result.EndDate = points[len(points)-1].Date
	}
	return result
}

func (h *TicketHandler) dashboardTicketSummary(ctx context.Context, submitterID *uint64) (dashboardTicketSummary, error) {
	summary, err := h.tickets.TicketDashboardSummary(ctx, submitterID)
	if err != nil {
		return dashboardTicketSummary{}, err
	}
	return buildDashboardTicketSummary(summary), nil
}

func buildDashboardTicketSummary(summary *repository.TicketDashboardSummary) dashboardTicketSummary {
	if summary == nil {
		return dashboardTicketSummary{}
	}
	result := dashboardTicketSummary{
		Total:    summary.Total,
		ByType:   summary.ByType,
		ByStatus: summary.ByStatus,
	}
	for _, item := range summary.ByStatus {
		switch model.TicketStatus(item.Key) {
		case model.TicketStatusCompleted:
			result.Completed += item.Count
		case model.TicketStatusFailed, model.TicketStatusStopped, model.TicketStatusInterrupted, model.TicketStatusRejected:
			result.Failed += item.Count
		case model.TicketStatusPendingReview, model.TicketStatusPendingExecution, model.TicketStatusExecuting, model.TicketStatusNeedsAdminAttention:
			result.Active += item.Count
		}
	}
	return result
}

func (h *TicketHandler) enrichDashboardTickets(ctx context.Context, tickets []model.Ticket) ([]ticketResponse, error) {
	responses := make([]ticketResponse, 0, len(tickets))
	for _, ticket := range tickets {
		t := ticket
		enriched, err := h.buildTicketResponse(ctx, &t)
		if err != nil {
			return nil, err
		}
		responses = append(responses, enriched)
	}
	return responses, nil
}

func (h *TicketHandler) dashboardDBScopes(ctx context.Context, userID uint64, limit int) ([]dashboardDBScope, error) {
	if h.users == nil || h.dbConns == nil {
		return []dashboardDBScope{}, nil
	}
	ids, err := h.users.GetEffectiveDBConnectionIDs(ctx, userID)
	if err != nil {
		return nil, err
	}
	conns, err := h.dbConns.List(ctx)
	if err != nil {
		return nil, err
	}
	allowed := map[uint64]bool{}
	for _, id := range ids {
		allowed[id] = true
	}
	scopes := make([]dashboardDBScope, 0)
	for _, conn := range conns {
		if allowed[conn.ID] {
			scopes = append(scopes, dashboardDBScope{ID: conn.ID, Name: conn.Name, DBType: conn.DBType})
			if limit > 0 && len(scopes) >= limit {
				break
			}
		}
	}
	return scopes, nil
}

func (h *TicketHandler) dashboardQueryAccessScopes(ctx context.Context, userID uint64, limit int) ([]dashboardAccessScope, error) {
	if h.queryAccess == nil {
		return []dashboardAccessScope{}, nil
	}
	authGroupIDs := []uint64{}
	if h.users != nil {
		ids, err := h.users.GetEffectiveAuthGroupIDs(ctx, userID)
		if err != nil {
			return nil, err
		}
		authGroupIDs = ids
	}
	rules, err := h.queryAccess.ListActiveRulesForSubjects(ctx, userID, authGroupIDs, limit)
	if err != nil {
		return nil, err
	}
	connectionNames, err := h.dashboardConnectionNames(ctx)
	if err != nil {
		return nil, err
	}
	now := timeutil.NowUTC()
	scopes := make([]dashboardAccessScope, 0, len(rules))
	for _, rule := range rules {
		var remainingDays *int
		expiringSoon := false
		if rule.ExpiresAt != nil {
			days := int(rule.ExpiresAt.Sub(now).Hours() / 24)
			if days < 0 {
				days = 0
			}
			remainingDays = &days
			expiringSoon = rule.ExpiresAt.Before(now.Add(7 * 24 * time.Hour))
		}
		scopes = append(scopes, dashboardAccessScope{
			ID:              rule.ID,
			ConnectionID:    rule.ConnectionID,
			ConnectionName:  connectionNames[rule.ConnectionID],
			SubjectType:     string(rule.SubjectType),
			Effect:          string(rule.Effect),
			DatabasePattern: rule.DatabasePattern,
			TablePattern:    rule.TablePattern,
			GrantedVia:      rule.GrantedVia,
			ExpiresAt:       rule.ExpiresAt,
			RemainingDays:   remainingDays,
			SourceTicketID:  rule.SourceTicketID,
			SourceTicketNo:  rule.SourceTicketNo,
			ExpiringSoon:    expiringSoon,
			RenewTicketPath: dashboardRenewTicketPath(rule),
		})
	}
	return scopes, nil
}

func (h *TicketHandler) accountQueryAccessScopes(ctx context.Context, userID uint64) ([]dashboardAccessScope, error) {
	if h.queryAccess == nil {
		return []dashboardAccessScope{}, nil
	}
	authGroupIDs := []uint64{}
	if h.users != nil {
		ids, err := h.users.GetEffectiveAuthGroupIDs(ctx, userID)
		if err != nil {
			return nil, err
		}
		authGroupIDs = ids
	}
	rules, err := h.queryAccess.ListAllActiveRulesForSubjects(ctx, userID, authGroupIDs)
	if err != nil {
		return nil, err
	}
	return h.dashboardAccessScopesFromRules(ctx, rules)
}

func (h *TicketHandler) dashboardAccessScopesFromRules(ctx context.Context, rules []model.QueryAccessRule) ([]dashboardAccessScope, error) {
	connectionNames, err := h.dashboardConnectionNames(ctx)
	if err != nil {
		return nil, err
	}
	now := timeutil.NowUTC()
	scopes := make([]dashboardAccessScope, 0, len(rules))
	for _, rule := range rules {
		var remainingDays *int
		expiringSoon := false
		if rule.ExpiresAt != nil {
			days := int(rule.ExpiresAt.Sub(now).Hours() / 24)
			if days < 0 {
				days = 0
			}
			remainingDays = &days
			expiringSoon = rule.ExpiresAt.Before(now.Add(7 * 24 * time.Hour))
		}
		scopes = append(scopes, dashboardAccessScope{
			ID:              rule.ID,
			ConnectionID:    rule.ConnectionID,
			ConnectionName:  connectionNames[rule.ConnectionID],
			SubjectType:     string(rule.SubjectType),
			Effect:          string(rule.Effect),
			DatabasePattern: rule.DatabasePattern,
			TablePattern:    rule.TablePattern,
			GrantedVia:      rule.GrantedVia,
			ExpiresAt:       rule.ExpiresAt,
			RemainingDays:   remainingDays,
			SourceTicketID:  rule.SourceTicketID,
			SourceTicketNo:  rule.SourceTicketNo,
			ExpiringSoon:    expiringSoon,
			RenewTicketPath: dashboardRenewTicketPath(rule),
		})
	}
	return scopes, nil
}

func (h *TicketHandler) dashboardConnectionNames(ctx context.Context) (map[uint64]string, error) {
	names := map[uint64]string{}
	if h.dbConns == nil {
		return names, nil
	}
	conns, err := h.dbConns.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, conn := range conns {
		names[conn.ID] = conn.Name
	}
	return names, nil
}

func (h *TicketHandler) dashboardDBConnectionFailures(ctx context.Context) ([]model.DBConnection, error) {
	if h.dbConns == nil {
		return []model.DBConnection{}, nil
	}
	conns, err := h.dbConns.List(ctx)
	if err != nil {
		return nil, err
	}
	failures := make([]model.DBConnection, 0)
	for _, conn := range conns {
		if conn.LastTestStatus != nil && *conn.LastTestStatus == "failed" {
			failures = append(failures, conn)
		}
	}
	return failures, nil
}

func (h *TicketHandler) dashboardAccessGovernance(ctx context.Context) (*repository.AccessGovernanceStats, error) {
	if h.queryAccess == nil {
		return &repository.AccessGovernanceStats{}, nil
	}
	return h.queryAccess.AccessGovernanceStats(ctx)
}

func (h *TicketHandler) dashboardNotificationHealth(ctx context.Context) (*repository.NotificationHealthStats, error) {
	if h.notifRepo == nil {
		return &repository.NotificationHealthStats{}, nil
	}
	return h.notifRepo.HealthStats(ctx)
}

func (h *TicketHandler) dashboardDBMetadataHealth(ctx context.Context) (dashboardDBMetadataHealth, error) {
	health := dashboardDBMetadataHealth{DBTypeCounts: []repository.WorkflowDashboardCount{}}
	conns := []model.DBConnection{}
	if h.dbConns != nil {
		loaded, err := h.dbConns.List(ctx)
		if err != nil {
			return health, err
		}
		conns = loaded
		byType := map[string]int64{}
		for _, conn := range conns {
			byType[conn.DBType]++
		}
		for dbType, count := range byType {
			health.DBTypeCounts = append(health.DBTypeCounts, repository.WorkflowDashboardCount{Key: dbType, Count: count})
		}
	}

	staleBefore := timeutil.NowUTC().Add(-2 * time.Hour)
	if h.settings != nil {
		settings, err := h.settings.Get(ctx)
		if err != nil {
			return health, err
		}
		if settings.DBMetadataObjectEnabled {
			health.EnabledMetadataConnectionCount = len(settings.DBMetadataObjectEnabledConnectionIDs)
		}
		interval := settings.DBMetadataObjectSyncIntervalMins
		if interval <= 0 {
			interval = 60
		}
		staleBefore = timeutil.NowUTC().Add(-2 * time.Duration(interval) * time.Minute)
	}

	if h.dbMetadata == nil {
		return health, nil
	}
	objectStats, err := h.dbMetadata.ObjectHealthStats(ctx, staleBefore)
	if err != nil {
		return health, err
	}
	health.ObjectSnapshotConnectionCount = objectStats.SnapshotConnectionCount
	health.StaleObjectConnectionCount = objectStats.StaleConnectionCount
	health.ObjectCount = objectStats.ObjectCount
	jobRuns, err := h.dbMetadata.GetJobRuns(ctx, []string{"db_metadata_inventory", "db_metadata_object", "db_metadata_account"})
	if err != nil {
		return health, err
	}
	health.InventoryJob = jobRuns["db_metadata_inventory"]
	health.ObjectJob = jobRuns["db_metadata_object"]
	health.AccountJob = jobRuns["db_metadata_account"]
	health.ObjectSyncFailed = health.ObjectJob != nil && health.ObjectJob.Status == "failed"
	return health, nil
}

func dashboardRenewTicketPath(rule model.QueryAccessRule) string {
	return "/tickets/new?ticket_type=query_access&db_connection_id=" + strconv.FormatUint(rule.ConnectionID, 10) +
		"&database_name=" + url.QueryEscape(rule.DatabasePattern) +
		"&table_name=" + url.QueryEscape(rule.TablePattern)
}
