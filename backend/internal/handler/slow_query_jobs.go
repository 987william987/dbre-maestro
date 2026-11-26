package handler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/notification"
	"github.com/dbre-maestro/maestro/internal/repository"
)

// Slow query governance jobs moved from the aurora_monitor Lambda.
// See docs/specs/active/20261126-slow-query-governance-migration-spec.md.
const (
	// The collector's CloudWatch subscription can arrive late or be redelivered,
	// so every rollup recomputes the last few whole hours plus the current one.
	slowQueryRollupLookbackHours = 3
	// Scheduled rollups run every 10 minutes so the governance page is at most
	// ~10 minutes behind slow_queries (the Lambda ran hourly at :10).
	slowQueryRollupInterval = 10 * time.Minute
	// Rollup runs (144 a day) are kept for a week; digest runs are kept.
	slowQueryRollupRunRetention = 7 * 24 * time.Hour
	// Manual rollups cover at most 30 days and are recomputed one day at a time
	// so a single INSERT ... SELECT never scans too much of slow_queries.
	slowQueryManualRollupMaxRange = 30 * 24 * time.Hour
	slowQueryManualRollupTimeout  = 30 * time.Minute
	slowQueryJobRunsDefaultLimit  = 20
	slowQueryJobRunsMaxLimit      = 100
	slowQueryJobSchedulerActor    = "scheduler"
)

type slowQueryJobStore interface {
	DBNow(context.Context) (time.Time, error)
	Rollup(context.Context, time.Time, time.Time) (int64, int64, error)
	MarkRegressed(context.Context) ([]string, error)
	DigestStats(ctx context.Context, now time.Time, window time.Duration, excludedUsers, excludedClusters []string) ([]model.SlowQueryDigestStat, error)
	DigestTotals(ctx context.Context, since time.Time, excludedUsers, excludedClusters []string) (int64, float64, error)
}

type slowQueryJobRunStore interface {
	Start(ctx context.Context, job, periodKey, triggeredBy string, startedAt time.Time) (uint64, bool, error)
	RestartFailed(ctx context.Context, job, periodKey, triggeredBy string, startedAt, failedBefore time.Time) (uint64, bool, error)
	Finish(ctx context.Context, id uint64, status string, result any, errMsg string, finishedAt time.Time) error
	ListRecent(ctx context.Context, jobs []string, limit int) ([]model.SlowQueryJobRun, error)
	DeleteBefore(ctx context.Context, job string, before time.Time) (int64, error)
}

type slowQueryJobSettingsStore interface {
	GetSlowQueryJobSettings(context.Context) (*model.SlowQueryJobSettings, error)
	UpdateSlowQueryJobSettings(context.Context, *model.SlowQueryJobSettings) error
}

// SlowQueryJobs runs the scheduled slow query jobs and serves their settings,
// manual triggers and run history.
type SlowQueryJobs struct {
	store    slowQueryJobStore // nil when SLOW_QUERY_DSN is not configured
	runs     slowQueryJobRunStore
	settings slowQueryJobSettingsStore
	logAudit func(context.Context, repository.AuditEntry) error
	sender   slowQueryDigestSender // nil when Lark is not wired
	// appBaseURL links each digest pattern to its maestro page.
	appBaseURL string
	now        func() time.Time
	// The scheduler and manual triggers must not recompute the same rows at once.
	rollupMu sync.Mutex
}

func NewSlowQueryJobs(store *repository.SlowQueryRepo, runs *repository.SlowQueryJobRunRepo, settings *repository.SettingsRepo, audit *repository.AuditRepo, sender *notification.Dispatcher, appBaseURL string) *SlowQueryJobs {
	j := &SlowQueryJobs{runs: runs, settings: settings, logAudit: audit.Log, appBaseURL: strings.TrimRight(appBaseURL, "/"), now: time.Now}
	if store != nil {
		j.store = store
	}
	if sender != nil {
		j.sender = sender
	}
	return j
}

func (j *SlowQueryJobs) enabled() bool {
	return j != nil && j.store != nil
}

// RunDue is called every minute by the scheduler goroutine: the hourly rollup
// first, then any daily / weekly digest that is due.
func (j *SlowQueryJobs) RunDue(ctx context.Context) {
	if !j.enabled() {
		return
	}
	settings, err := j.settings.GetSlowQueryJobSettings(ctx)
	if err != nil {
		slog.Warn("slow query jobs: read settings failed", "err", err)
		return
	}
	now := j.now().UTC()
	if settings.RollupEnabled {
		j.runDueRollup(ctx, now)
	}
	j.runDueDigests(ctx, settings, now)
}

func (j *SlowQueryJobs) runDueRollup(ctx context.Context, now time.Time) {
	periodKey := now.Truncate(slowQueryRollupInterval).Format("2006-01-02T15:04")
	runID, started, err := j.runs.Start(ctx, model.SlowQueryJobRollup, periodKey, slowQueryJobSchedulerActor, now)
	if err != nil {
		slog.Warn("slow query jobs: record rollup start failed", "period", periodKey, "err", err)
		return
	}
	if !started {
		// Already ran (or is running) in this slot. A failed slot is not retried:
		// the next slot recomputes the same hours.
		return
	}
	j.executeRollup(ctx, runID, slowQueryJobSchedulerActor, nil)
	if _, err := j.runs.DeleteBefore(ctx, model.SlowQueryJobRollup, now.Add(-slowQueryRollupRunRetention)); err != nil {
		slog.Warn("slow query jobs: prune old rollup runs failed", "err", err)
	}
}

type slowQueryRollupWindow struct {
	from, to time.Time
}

// executeRollup recomputes the window (default: the lookback hours around the
// meta DB clock), marks regressed patterns, and records the outcome on runID.
func (j *SlowQueryJobs) executeRollup(ctx context.Context, runID uint64, actor string, window *slowQueryRollupWindow) {
	j.rollupMu.Lock()
	defer j.rollupMu.Unlock()

	result, err := j.rollup(ctx, actor, window)
	status, errMsg := model.SlowQueryJobRunSuccess, ""
	if err != nil {
		status, errMsg = model.SlowQueryJobRunFailed, err.Error()
		slog.Warn("slow query rollup failed", "run_id", runID, "err", err)
	}
	// Record the outcome even if the request context that started a manual run is gone.
	if ferr := j.runs.Finish(context.WithoutCancel(ctx), runID, status, result, errMsg, j.now()); ferr != nil {
		slog.Warn("slow query jobs: record rollup result failed", "run_id", runID, "err", ferr)
	}
}

func (j *SlowQueryJobs) rollup(ctx context.Context, actor string, window *slowQueryRollupWindow) (*model.SlowQueryRollupResult, error) {
	if window == nil {
		dbNow, err := j.store.DBNow(ctx)
		if err != nil {
			return nil, err
		}
		hour := dbNow.Truncate(time.Hour)
		window = &slowQueryRollupWindow{from: hour.Add(-slowQueryRollupLookbackHours * time.Hour), to: hour.Add(time.Hour)}
	}
	result := &model.SlowQueryRollupResult{From: window.from, To: window.to, Regressed: []string{}}
	for from := window.from; from.Before(window.to); {
		to := from.Add(24 * time.Hour)
		if to.After(window.to) {
			to = window.to
		}
		patterns, hourly, err := j.store.Rollup(ctx, from, to)
		result.PatternsAffected += patterns
		result.HourlyAffected += hourly
		if err != nil {
			return result, err
		}
		from = to
	}
	regressed, err := j.store.MarkRegressed(ctx)
	if err != nil {
		return result, err
	}
	result.Regressed = regressed
	for _, hash := range regressed {
		j.auditRegressed(ctx, actor, hash)
	}
	return result, nil
}

func (j *SlowQueryJobs) auditRegressed(ctx context.Context, actor, hash string) {
	if j.logAudit == nil {
		return
	}
	if err := j.logAudit(context.WithoutCancel(ctx), repository.AuditEntry{
		ActorName:    actor,
		ActionType:   "slow_query_status_update",
		ResourceType: "slow_query_pattern",
		Details: map[string]any{
			"pattern_hash": hash,
			"old_status":   model.SlowQueryStatusResolved,
			"new_status":   model.SlowQueryStatusRegressed,
			"source":       "rollup",
		},
	}); err != nil {
		slog.Warn("slow query regressed audit log failed", "pattern_hash", hash, "err", err)
	}
}

func (j *SlowQueryJobs) ready(w http.ResponseWriter) bool {
	if !j.enabled() {
		jsonErr(w, http.StatusNotFound, slowQueryDisabledMessage)
		return false
	}
	return true
}

type slowQueryRollupRequest struct {
	From *time.Time `json:"from"`
	To   *time.Time `json:"to"`
}

// POST /dba-tools/slow-queries/jobs/rollup
// Body is optional: without from/to it recomputes the default lookback window.
// The run continues in the background; poll GET /jobs/runs for the result.
func (j *SlowQueryJobs) TriggerRollup(w http.ResponseWriter, r *http.Request) {
	if !j.ready(w) {
		return
	}
	var req slowQueryRollupRequest
	if r.ContentLength != 0 {
		if err := bindJSON(r, &req); err != nil {
			jsonErr(w, http.StatusBadRequest, "invalid request body")
			return
		}
	}
	window, err := manualRollupWindow(req)
	if err != nil {
		jsonErr(w, http.StatusBadRequest, err.Error())
		return
	}
	username := middleware.UsernameFromCtx(r.Context())
	now := j.now()
	periodKey := fmt.Sprintf("manual:%d", now.UnixNano())
	runID, started, err := j.runs.Start(r.Context(), model.SlowQueryJobRollup, periodKey, username, now)
	if err != nil {
		slog.Warn("slow query jobs: record manual rollup start failed", "err", err)
		jsonErr(w, http.StatusInternalServerError, "start rollup failed")
		return
	}
	if !started {
		jsonErr(w, http.StatusConflict, "a rollup was just started, try again")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), slowQueryManualRollupTimeout)
		defer cancel()
		j.executeRollup(ctx, runID, username, window)
	}()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_, _ = fmt.Fprintf(w, `{"run_id":%d}`, runID)
}

func manualRollupWindow(req slowQueryRollupRequest) (*slowQueryRollupWindow, error) {
	if req.From == nil && req.To == nil {
		return nil, nil
	}
	if req.From == nil || req.To == nil {
		return nil, errors.New("from and to must be given together")
	}
	from, to := req.From.UTC().Truncate(time.Hour), req.To.UTC()
	if !from.Before(to) {
		return nil, errors.New("from must be before to")
	}
	if to.Sub(from) > slowQueryManualRollupMaxRange {
		return nil, errors.New("rollup range must not exceed 30 days")
	}
	return &slowQueryRollupWindow{from: from, to: to}, nil
}

// GET /dba-tools/slow-queries/jobs/runs?job=rollup,daily_digest&limit=
// job is optional (comma separated); without it every job is listed.
func (j *SlowQueryJobs) ListRuns(w http.ResponseWriter, r *http.Request) {
	if !j.ready(w) {
		return
	}
	limit := slowQueryJobRunsDefaultLimit
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > slowQueryJobRunsMaxLimit {
			jsonErr(w, http.StatusBadRequest, "limit must be between 1 and 100")
			return
		}
		limit = n
	}
	var jobs []string
	if v := r.URL.Query().Get("job"); v != "" {
		for _, job := range strings.Split(v, ",") {
			switch job {
			case model.SlowQueryJobRollup, model.SlowQueryJobDailyDigest, model.SlowQueryJobWeeklyDigest:
				jobs = append(jobs, job)
			default:
				jsonErr(w, http.StatusBadRequest, "unknown job "+job)
				return
			}
		}
	}
	runs, err := j.runs.ListRecent(r.Context(), jobs, limit)
	if err != nil {
		slog.Warn("slow query jobs: list runs failed", "err", err)
		jsonErr(w, http.StatusInternalServerError, "list slow query job runs failed")
		return
	}
	jsonOK(w, map[string]any{"items": runs})
}

type slowQueryJobSettingsResponse struct {
	// Enabled is false when SLOW_QUERY_DSN is not configured; the toggles are
	// still stored but no job runs.
	Enabled bool `json:"enabled"`
	model.SlowQueryJobSettings
}

// GET /settings/slow-query
func (j *SlowQueryJobs) GetSettings(w http.ResponseWriter, r *http.Request) {
	settings, err := j.settings.GetSlowQueryJobSettings(r.Context())
	if err != nil {
		slog.Warn("slow query jobs: read settings failed", "err", err)
		jsonErr(w, http.StatusInternalServerError, "read slow query settings failed")
		return
	}
	jsonOK(w, slowQueryJobSettingsResponse{Enabled: j.enabled(), SlowQueryJobSettings: *settings})
}

// PUT /settings/slow-query
func (j *SlowQueryJobs) UpdateSettings(w http.ResponseWriter, r *http.Request) {
	var req model.SlowQueryJobSettings
	if err := bindJSON(r, &req); err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	old, err := j.settings.GetSlowQueryJobSettings(r.Context())
	if err != nil {
		slog.Warn("slow query jobs: read settings failed", "err", err)
		jsonErr(w, http.StatusInternalServerError, "read slow query settings failed")
		return
	}
	if err := j.settings.UpdateSlowQueryJobSettings(r.Context(), &req); err != nil {
		slog.Warn("slow query jobs: update settings failed", "err", err)
		jsonErr(w, http.StatusInternalServerError, "update slow query settings failed")
		return
	}
	actorID := middleware.UserIDFromCtx(r.Context())
	if j.logAudit != nil {
		if err := j.logAudit(r.Context(), repository.AuditEntry{
			ActorID:      &actorID,
			ActorName:    middleware.UsernameFromCtx(r.Context()),
			ActionType:   "slow_query_job_settings_update",
			ResourceType: "platform_settings",
			Details:      map[string]any{"old": old, "new": req},
			IPAddress:    clientIP(r),
		}); err != nil {
			slog.Warn("slow query settings audit log failed", "err", err)
		}
	}
	jsonOK(w, slowQueryJobSettingsResponse{Enabled: j.enabled(), SlowQueryJobSettings: req})
}
