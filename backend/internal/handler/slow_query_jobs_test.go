package handler

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
)

type rollupCall struct{ from, to time.Time }

type fakeSlowQueryJobStore struct {
	mu        sync.Mutex
	dbNow     time.Time
	rollups   []rollupCall
	rollupErr error
	regressed []string
	stats     []model.SlowQueryDigestStat
}

func (f *fakeSlowQueryJobStore) DBNow(context.Context) (time.Time, error) { return f.dbNow, nil }
func (f *fakeSlowQueryJobStore) Rollup(_ context.Context, from, to time.Time) (int64, int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rollups = append(f.rollups, rollupCall{from, to})
	return 2, 3, f.rollupErr
}
func (f *fakeSlowQueryJobStore) MarkRegressed(context.Context) ([]string, error) {
	return f.regressed, nil
}
func (f *fakeSlowQueryJobStore) DigestStats(context.Context, time.Time, time.Duration, []string, []string) ([]model.SlowQueryDigestStat, error) {
	return f.stats, nil
}
func (f *fakeSlowQueryJobStore) DigestTotals(context.Context, time.Time, []string, []string) (int64, float64, error) {
	return 42, 12.5, nil
}

type fakeJobRun struct {
	job, periodKey, triggeredBy, status, errMsg string
	result                                      any
	finishedAt                                  time.Time
}

type pruneCall struct {
	job    string
	before time.Time
}

type fakeSlowQueryJobRunStore struct {
	mu         sync.Mutex
	runs       []*fakeJobRun
	done       chan struct{}
	pruned     []pruneCall
	listedJobs []string
}

func (f *fakeSlowQueryJobRunStore) Start(_ context.Context, job, periodKey, triggeredBy string, _ time.Time) (uint64, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.runs {
		if r.job == job && r.periodKey == periodKey {
			return 0, false, nil
		}
	}
	f.runs = append(f.runs, &fakeJobRun{job: job, periodKey: periodKey, triggeredBy: triggeredBy, status: model.SlowQueryJobRunRunning})
	return uint64(len(f.runs)), true, nil
}
func (f *fakeSlowQueryJobRunStore) RestartFailed(_ context.Context, job, periodKey, triggeredBy string, _, failedBefore time.Time) (uint64, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, r := range f.runs {
		if r.job == job && r.periodKey == periodKey && r.status == model.SlowQueryJobRunFailed && !r.finishedAt.After(failedBefore) {
			r.status, r.triggeredBy, r.errMsg = model.SlowQueryJobRunRunning, triggeredBy, ""
			return uint64(i + 1), true, nil
		}
	}
	return 0, false, nil
}
func (f *fakeSlowQueryJobRunStore) Finish(_ context.Context, id uint64, status string, result any, errMsg string, finishedAt time.Time) error {
	f.mu.Lock()
	r := f.runs[id-1]
	r.status, r.result, r.errMsg, r.finishedAt = status, result, errMsg, finishedAt
	f.mu.Unlock()
	if f.done != nil {
		f.done <- struct{}{}
	}
	return nil
}
func (f *fakeSlowQueryJobRunStore) ListRecent(_ context.Context, jobs []string, _ int) ([]model.SlowQueryJobRun, error) {
	f.listedJobs = jobs
	return []model.SlowQueryJobRun{}, nil
}
func (f *fakeSlowQueryJobRunStore) DeleteBefore(_ context.Context, job string, before time.Time) (int64, error) {
	f.pruned = append(f.pruned, pruneCall{job, before})
	return 1, nil
}

type fakeSlowQueryJobSettings struct{ settings model.SlowQueryJobSettings }

func (f *fakeSlowQueryJobSettings) GetSlowQueryJobSettings(context.Context) (*model.SlowQueryJobSettings, error) {
	s := f.settings
	return &s, nil
}
func (f *fakeSlowQueryJobSettings) UpdateSlowQueryJobSettings(_ context.Context, s *model.SlowQueryJobSettings) error {
	f.settings = *s
	return nil
}

func newTestSlowQueryJobs(store *fakeSlowQueryJobStore, runs *fakeSlowQueryJobRunStore, rollupEnabled bool, now time.Time, audits *[]repository.AuditEntry) *SlowQueryJobs {
	j := &SlowQueryJobs{
		runs:     runs,
		settings: &fakeSlowQueryJobSettings{settings: model.SlowQueryJobSettings{RollupEnabled: rollupEnabled}},
		logAudit: func(_ context.Context, e repository.AuditEntry) error {
			if audits != nil {
				*audits = append(*audits, e)
			}
			return nil
		},
		now: func() time.Time { return now },
	}
	if store != nil {
		j.store = store
	}
	return j
}

var jobTestNow = time.Date(2026, 11, 26, 9, 10, 30, 0, time.UTC)

// 排程每 10 分鐘跑一次，治理頁最多落後約 10 分鐘；每分鐘輪詢或重啟都不能讓同一個 10 分鐘重算兩次。
func TestSlowQueryRollupRunsOncePerTenMinutes(t *testing.T) {
	store := &fakeSlowQueryJobStore{dbNow: jobTestNow}
	runs := &fakeSlowQueryJobRunStore{}

	j := newTestSlowQueryJobs(store, runs, true, jobTestNow, nil)
	j.RunDue(context.Background())
	j.RunDue(context.Background())
	j.now = func() time.Time { return jobTestNow.Add(8 * time.Minute) } // 09:18，仍在 09:10 這一格
	j.RunDue(context.Background())
	if len(runs.runs) != 1 || runs.runs[0].periodKey != "2026-11-26T09:10" || runs.runs[0].triggeredBy != "scheduler" {
		t.Fatalf("runs = %+v, want one scheduler run for 2026-11-26T09:10", runs.runs)
	}
	j.now = func() time.Time { return jobTestNow.Add(10 * time.Minute) } // 09:20，下一格
	j.RunDue(context.Background())
	if len(runs.runs) != 2 || runs.runs[1].periodKey != "2026-11-26T09:20" {
		t.Fatalf("runs = %+v, want a second run for 2026-11-26T09:20", runs.runs)
	}
	// 彙總紀錄每天 144 筆，只留 7 天；摘要紀錄不刪。
	if len(runs.pruned) != 2 || runs.pruned[0] != (pruneCall{model.SlowQueryJobRollup, jobTestNow.Add(-7 * 24 * time.Hour)}) {
		t.Fatalf("pruned = %+v, want rollup runs older than 7 days", runs.pruned)
	}
	if runs.runs[0].status != model.SlowQueryJobRunSuccess {
		t.Fatalf("status = %q, want success", runs.runs[0].status)
	}
	// 預設區間 = 往回 3 個整點小時 + 目前這一小時（CloudWatch 可能延遲或重送）
	want := rollupCall{time.Date(2026, 11, 26, 6, 0, 0, 0, time.UTC), time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)}
	if len(store.rollups) != 2 || store.rollups[0] != want {
		t.Fatalf("rollups = %v, first want %v", store.rollups, want)
	}
}

// 執行紀錄可依工作篩選（Settings 頁摘要、彙總分開列）；未知的工作名稱直接 400，不默默回全部。
func TestListRunsFiltersByJob(t *testing.T) {
	runs := &fakeSlowQueryJobRunStore{}
	j := newTestSlowQueryJobs(&fakeSlowQueryJobStore{}, runs, false, jobTestNow, nil)

	rec := httptest.NewRecorder()
	j.ListRuns(rec, httptest.NewRequest(http.MethodGet, "/jobs/runs?job=daily_digest,weekly_digest&limit=10", nil))
	if rec.Code != http.StatusOK || len(runs.listedJobs) != 2 || runs.listedJobs[1] != model.SlowQueryJobWeeklyDigest {
		t.Fatalf("status=%d jobs=%v", rec.Code, runs.listedJobs)
	}

	rec = httptest.NewRecorder()
	j.ListRuns(rec, httptest.NewRequest(http.MethodGet, "/jobs/runs?job=partition", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for an unknown job", rec.Code)
	}
}

// 開關預設關閉：搬遷期間沒打開就不能動 Lambda 也在寫的彙總表；未設定 DSN 時也不能跑。
func TestSlowQueryRollupSkippedWhenDisabledOrNotConfigured(t *testing.T) {
	store := &fakeSlowQueryJobStore{dbNow: jobTestNow}
	runs := &fakeSlowQueryJobRunStore{}
	newTestSlowQueryJobs(store, runs, false, jobTestNow, nil).RunDue(context.Background())
	newTestSlowQueryJobs(nil, runs, true, jobTestNow, nil).RunDue(context.Background())
	if len(runs.runs) != 0 || len(store.rollups) != 0 {
		t.Fatalf("disabled jobs ran: runs=%+v rollups=%v", runs.runs, store.rollups)
	}
}

// 已修復又出現的 pattern 要轉成復發並留稽核紀錄；這原本由 Lambda 的 mark_notified 負責。
func TestSlowQueryRollupMarksRegressedAndAudits(t *testing.T) {
	store := &fakeSlowQueryJobStore{dbNow: jobTestNow, regressed: []string{"abc123"}}
	runs := &fakeSlowQueryJobRunStore{}
	var audits []repository.AuditEntry
	newTestSlowQueryJobs(store, runs, true, jobTestNow, &audits).RunDue(context.Background())

	result, ok := runs.runs[0].result.(*model.SlowQueryRollupResult)
	if !ok || len(result.Regressed) != 1 || result.Regressed[0] != "abc123" || result.PatternsAffected != 2 || result.HourlyAffected != 3 {
		t.Fatalf("result = %+v", runs.runs[0].result)
	}
	if len(audits) != 1 {
		t.Fatalf("audits = %d, want 1", len(audits))
	}
	details := audits[0].Details.(map[string]any)
	if audits[0].ActorName != "scheduler" || details["pattern_hash"] != "abc123" || details["new_status"] != model.SlowQueryStatusRegressed {
		t.Fatalf("audit = %+v", audits[0])
	}
}

// 彙總失敗要記在執行紀錄裡，Settings 頁才看得到；失敗時不能繼續做復發判定。
func TestSlowQueryRollupFailureIsRecorded(t *testing.T) {
	store := &fakeSlowQueryJobStore{dbNow: jobTestNow, rollupErr: errors.New("INSERT command denied"), regressed: []string{"abc123"}}
	runs := &fakeSlowQueryJobRunStore{}
	var audits []repository.AuditEntry
	newTestSlowQueryJobs(store, runs, true, jobTestNow, &audits).RunDue(context.Background())
	if runs.runs[0].status != model.SlowQueryJobRunFailed || runs.runs[0].errMsg == "" {
		t.Fatalf("run = %+v, want failed with error", runs.runs[0])
	}
	if len(audits) != 0 {
		t.Fatalf("regressed marked after failed rollup: %+v", audits)
	}
}

func serveSlowQueryJobs(handler http.HandlerFunc, method, target, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, bytes.NewBufferString(body))
	ctx := context.WithValue(req.Context(), middleware.CtxUserID, uint64(7))
	ctx = context.WithValue(ctx, middleware.CtxUsername, "william")
	rec := httptest.NewRecorder()
	handler(rec, req.WithContext(ctx))
	return rec
}

// 手動重算長區間要分天執行（單句 INSERT ... SELECT 不能掃太多明細），且由觸發者具名記錄。
func TestSlowQueryManualRollupSplitsByDay(t *testing.T) {
	store := &fakeSlowQueryJobStore{dbNow: jobTestNow}
	runs := &fakeSlowQueryJobRunStore{done: make(chan struct{}, 1)}
	j := newTestSlowQueryJobs(store, runs, false, jobTestNow, nil)

	rec := serveSlowQueryJobs(j.TriggerRollup, http.MethodPost, "/jobs/rollup",
		`{"from":"2026-11-20T00:30:00Z","to":"2026-11-22T12:00:00Z"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	select {
	case <-runs.done:
	case <-time.After(2 * time.Second):
		t.Fatal("manual rollup did not finish")
	}
	if runs.runs[0].triggeredBy != "william" {
		t.Fatalf("triggered_by = %q, want william", runs.runs[0].triggeredBy)
	}
	day := func(d, h int) time.Time { return time.Date(2026, 11, d, h, 0, 0, 0, time.UTC) }
	want := []rollupCall{{day(20, 0), day(21, 0)}, {day(21, 0), day(22, 0)}, {day(22, 0), day(22, 12)}}
	if len(store.rollups) != len(want) {
		t.Fatalf("rollups = %v, want %v", store.rollups, want)
	}
	for i := range want {
		if store.rollups[i] != want[i] {
			t.Fatalf("rollups[%d] = %v, want %v", i, store.rollups[i], want[i])
		}
	}
}

func TestSlowQueryManualRollupValidatesRange(t *testing.T) {
	j := newTestSlowQueryJobs(&fakeSlowQueryJobStore{}, &fakeSlowQueryJobRunStore{}, false, jobTestNow, nil)
	for _, body := range []string{
		`{"from":"2026-11-20T00:00:00Z"}`,
		`{"from":"2026-11-22T00:00:00Z","to":"2026-11-20T00:00:00Z"}`,
		`{"from":"2026-10-01T00:00:00Z","to":"2026-11-20T00:00:00Z"}`,
	} {
		if rec := serveSlowQueryJobs(j.TriggerRollup, http.MethodPost, "/jobs/rollup", body); rec.Code != http.StatusBadRequest {
			t.Fatalf("body %s: status = %d, want 400", body, rec.Code)
		}
	}
	disabled := newTestSlowQueryJobs(nil, &fakeSlowQueryJobRunStore{}, false, jobTestNow, nil)
	if rec := serveSlowQueryJobs(disabled.TriggerRollup, http.MethodPost, "/jobs/rollup", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("disabled: status = %d, want 404", rec.Code)
	}
}

// 改設定要留稽核紀錄（誰把排程打開 / 關掉）。
func TestSlowQueryJobSettingsUpdateAudits(t *testing.T) {
	var audits []repository.AuditEntry
	j := newTestSlowQueryJobs(&fakeSlowQueryJobStore{}, &fakeSlowQueryJobRunStore{}, false, jobTestNow, &audits)
	rec := serveSlowQueryJobs(j.UpdateSettings, http.MethodPut, "/settings/slow-query", `{"rollup_enabled":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	got, _ := j.settings.GetSlowQueryJobSettings(context.Background())
	if !got.RollupEnabled {
		t.Fatal("rollup_enabled not saved")
	}
	if len(audits) != 1 || audits[0].ActionType != "slow_query_job_settings_update" {
		t.Fatalf("audits = %+v", audits)
	}
}
