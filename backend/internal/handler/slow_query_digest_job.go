package handler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/notification"
	"github.com/go-chi/chi/v5"
)

// Daily / weekly digest jobs, moved from the aurora_monitor Lambda
// (lark_hourly_report.run_daily_digest, lark_weekly_report.run_report).
const (
	slowQueryDailyDigestHour  = 10 // every day, Asia/Taipei
	slowQueryWeeklyDigestHour = 9  // Mondays, Asia/Taipei
	// If maestro was down or the send failed at the scheduled time, the
	// scheduler keeps trying for this long, then gives up on that period.
	slowQueryDigestCatchUp    = 6 * time.Hour
	slowQueryDigestRetryAfter = 15 * time.Minute
	slowQueryDigestTimeout    = 10 * time.Minute
)

// Taiwan has no DST; a fixed zone avoids depending on tzdata in the image.
var slowQueryDigestZone = time.FixedZone("Asia/Taipei", 8*60*60)

type slowQueryDigestSender interface {
	SendToChat(ctx context.Context, chatID string, msg notification.Message) notification.SendResult
}

type slowQueryDigestKind struct {
	job    string
	period slowQueryDigestPeriod
}

var (
	slowQueryDailyDigestKind  = slowQueryDigestKind{model.SlowQueryJobDailyDigest, slowQueryDailyDigest}
	slowQueryWeeklyDigestKind = slowQueryDigestKind{model.SlowQueryJobWeeklyDigest, slowQueryWeeklyDigest}
)

func slowQueryDigestKindByName(name string) (slowQueryDigestKind, bool) {
	switch name {
	case "daily":
		return slowQueryDailyDigestKind, true
	case "weekly":
		return slowQueryWeeklyDigestKind, true
	}
	return slowQueryDigestKind{}, false
}

// schedule returns the period now falls in (daily: Taipei date, weekly: ISO
// week such as 2026-W48) and when that period's digest is due.
func (k slowQueryDigestKind) schedule(now time.Time) (string, time.Time) {
	local := now.In(slowQueryDigestZone)
	day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, slowQueryDigestZone)
	if k.job == model.SlowQueryJobDailyDigest {
		return day.Format("2006-01-02"), day.Add(slowQueryDailyDigestHour * time.Hour)
	}
	year, week := local.ISOWeek()
	monday := day.AddDate(0, 0, -((int(local.Weekday()) + 6) % 7))
	return fmt.Sprintf("%d-W%02d", year, week), monday.Add(slowQueryWeeklyDigestHour * time.Hour)
}

func (k slowQueryDigestKind) chatID(s *model.SlowQueryJobSettings) string {
	if k.job == model.SlowQueryJobDailyDigest {
		return s.DailyChatID
	}
	return s.WeeklyChatID
}

// runDueDigests sends each enabled digest once per period, from its due time
// until slowQueryDigestCatchUp later; a failed send is retried every
// slowQueryDigestRetryAfter within that window.
func (j *SlowQueryJobs) runDueDigests(ctx context.Context, settings *model.SlowQueryJobSettings, now time.Time) {
	for _, d := range []struct {
		kind    slowQueryDigestKind
		enabled bool
	}{
		{slowQueryDailyDigestKind, settings.DailyDigestEnabled},
		{slowQueryWeeklyDigestKind, settings.WeeklyDigestEnabled},
	} {
		if !d.enabled {
			continue
		}
		periodKey, due := d.kind.schedule(now)
		if now.Before(due) || !now.Before(due.Add(slowQueryDigestCatchUp)) {
			continue
		}
		runID, started, err := j.startDigestRun(ctx, d.kind.job, periodKey, slowQueryJobSchedulerActor, now, now.Add(-slowQueryDigestRetryAfter))
		if err != nil {
			slog.Warn("slow query jobs: record digest start failed", "job", d.kind.job, "period", periodKey, "err", err)
			continue
		}
		if !started {
			continue
		}
		digestCtx, cancel := context.WithTimeout(ctx, slowQueryDigestTimeout)
		j.executeDigest(digestCtx, runID, slowQueryJobSchedulerActor, d.kind)
		cancel()
	}
}

// startDigestRun claims (job, periodKey), or takes over a run of it that
// failed at or before failedBefore.
func (j *SlowQueryJobs) startDigestRun(ctx context.Context, job, periodKey, actor string, now, failedBefore time.Time) (uint64, bool, error) {
	runID, started, err := j.runs.Start(ctx, job, periodKey, actor, now)
	if err != nil || started {
		return runID, started, err
	}
	return j.runs.RestartFailed(ctx, job, periodKey, actor, now, failedBefore)
}

func (j *SlowQueryJobs) executeDigest(ctx context.Context, runID uint64, actor string, kind slowQueryDigestKind) {
	result, err := j.sendDigest(ctx, actor, kind)
	status, errMsg := model.SlowQueryJobRunSuccess, ""
	if err != nil {
		status, errMsg = model.SlowQueryJobRunFailed, err.Error()
		slog.Warn("slow query digest failed", "job", kind.job, "run_id", runID, "err", err)
	}
	if ferr := j.runs.Finish(context.WithoutCancel(ctx), runID, status, result, errMsg, j.now()); ferr != nil {
		slog.Warn("slow query jobs: record digest result failed", "run_id", runID, "err", ferr)
	}
}

// sendDigest refreshes the rollup tables so the last hour is included, builds
// the card and posts it to the configured Lark chat.
func (j *SlowQueryJobs) sendDigest(ctx context.Context, actor string, kind slowQueryDigestKind) (*model.SlowQueryDigestResult, error) {
	settings, err := j.settings.GetSlowQueryJobSettings(ctx)
	if err != nil {
		return nil, err
	}
	chatID := kind.chatID(settings)
	if chatID == "" {
		return nil, errors.New("lark chat id is not configured")
	}
	if j.sender == nil {
		return nil, errors.New("lark notification is not configured")
	}
	j.rollupMu.Lock()
	_, err = j.rollup(ctx, actor, nil)
	j.rollupMu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("rollup before digest: %w", err)
	}
	card, result, err := j.buildDigest(ctx, settings, kind)
	if err != nil {
		return nil, err
	}
	result.ChatID = chatID
	raw, err := marshalSlowQueryCard(card)
	if err != nil {
		return result, err
	}
	sent := j.sender.SendToChat(ctx, chatID, notification.Message{RawCard: raw})
	if sent.Err != nil {
		return result, fmt.Errorf("send lark card: %w", sent.Err)
	}
	if sent.SkippedReason != "" {
		return result, fmt.Errorf("lark card not sent: %s", sent.SkippedReason)
	}
	result.MessageID = sent.MessageID
	return result, nil
}

// buildDigest reads the rollup tables over the window ending at the DB clock
// (the Lambda used the same clock) and renders the card.
func (j *SlowQueryJobs) buildDigest(ctx context.Context, settings *model.SlowQueryJobSettings, kind slowQueryDigestKind) (map[string]any, *model.SlowQueryDigestResult, error) {
	now, err := j.store.DBNow(ctx)
	if err != nil {
		return nil, nil, err
	}
	window := kind.period.window
	stats, err := j.store.DigestStats(ctx, now, window, settings.ExcludedUsers, settings.ExcludedClusters)
	if err != nil {
		return nil, nil, err
	}
	totalCnt, totalSec, err := j.store.DigestTotals(ctx, now.Add(-window), settings.ExcludedUsers, settings.ExcludedClusters)
	if err != nil {
		return nil, nil, err
	}
	sections := classifySlowQueryDigest(stats, now, window)
	links := slowQueryCardLinks{maestroBase: j.appBaseURL, grafanaDatasource: settings.GrafanaDatasourceUID}
	card := links.formatDigest(sections, totalCnt, totalSec, kind.period)
	return card, &model.SlowQueryDigestResult{
		From:        now.Add(-window),
		To:          now,
		TotalCount:  totalCnt,
		Regressed:   len(sections.regressed),
		New:         len(sections.newPatterns),
		Untriaged:   len(sections.untriaged),
		MuteExpired: len(sections.muteExpired),
		Optimizing:  len(sections.optimizing),
		Known:       len(sections.known),
	}, nil
}

func (j *SlowQueryJobs) digestKind(w http.ResponseWriter, r *http.Request) (slowQueryDigestKind, bool) {
	if !j.ready(w) {
		return slowQueryDigestKind{}, false
	}
	kind, ok := slowQueryDigestKindByName(chi.URLParam(r, "kind"))
	if !ok {
		jsonErr(w, http.StatusNotFound, "digest must be daily or weekly")
	}
	return kind, ok
}

// GET /dba-tools/slow-queries/jobs/digest/{daily|weekly}/preview
// Renders the card from the current rollup tables without sending it.
func (j *SlowQueryJobs) PreviewDigest(w http.ResponseWriter, r *http.Request) {
	kind, ok := j.digestKind(w, r)
	if !ok {
		return
	}
	settings, err := j.settings.GetSlowQueryJobSettings(r.Context())
	if err != nil {
		slog.Warn("slow query jobs: read settings failed", "err", err)
		jsonErr(w, http.StatusInternalServerError, "read slow query settings failed")
		return
	}
	card, result, err := j.buildDigest(r.Context(), settings, kind)
	if err != nil {
		slog.Warn("slow query digest preview failed", "job", kind.job, "err", err)
		jsonErr(w, http.StatusInternalServerError, "build slow query digest failed")
		return
	}
	result.ChatID = kind.chatID(settings)
	jsonOK(w, map[string]any{"card": card, "result": result})
}

type slowQueryDigestSendRequest struct {
	// Force sends even when this period's digest was already sent.
	Force bool `json:"force"`
}

// POST /dba-tools/slow-queries/jobs/digest/{daily|weekly}/send
// Without force the send counts as this period's digest (the scheduler then
// skips it) and is refused if the period was already sent. The send runs in
// the background; poll GET /jobs/runs for the result.
func (j *SlowQueryJobs) SendDigest(w http.ResponseWriter, r *http.Request) {
	kind, ok := j.digestKind(w, r)
	if !ok {
		return
	}
	var req slowQueryDigestSendRequest
	if r.ContentLength != 0 {
		if err := bindJSON(r, &req); err != nil {
			jsonErr(w, http.StatusBadRequest, "invalid request body")
			return
		}
	}
	username := middleware.UsernameFromCtx(r.Context())
	now := j.now()
	var (
		runID   uint64
		started bool
		err     error
	)
	if req.Force {
		runID, started, err = j.runs.Start(r.Context(), kind.job, fmt.Sprintf("manual:%d", now.UnixNano()), username, now)
	} else {
		periodKey, _ := kind.schedule(now)
		runID, started, err = j.startDigestRun(r.Context(), kind.job, periodKey, username, now, now)
	}
	if err != nil {
		slog.Warn("slow query jobs: record manual digest start failed", "job", kind.job, "err", err)
		jsonErr(w, http.StatusInternalServerError, "start digest failed")
		return
	}
	if !started {
		jsonErr(w, http.StatusConflict, "this period's digest was already sent or is being sent")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), slowQueryDigestTimeout)
		defer cancel()
		j.executeDigest(ctx, runID, username, kind)
	}()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_, _ = fmt.Fprintf(w, `{"run_id":%d}`, runID)
}
