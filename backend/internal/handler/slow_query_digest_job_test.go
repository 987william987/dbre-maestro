package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/notification"
	"github.com/go-chi/chi/v5"
)

type sentDigest struct {
	chatID string
	card   map[string]any
}

type fakeDigestSender struct {
	mu   sync.Mutex
	sent []sentDigest
}

func (f *fakeDigestSender) SendToChat(_ context.Context, chatID string, msg notification.Message) notification.SendResult {
	var card map[string]any
	_ = json.Unmarshal(msg.RawCard, &card)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, sentDigest{chatID, card})
	return notification.SendResult{MessageID: "om_1"}
}

const (
	testDailyChat  = "oc_daily"
	testWeeklyChat = "oc_weekly"
)

func newTestDigestJobs(settings model.SlowQueryJobSettings, now time.Time) (*SlowQueryJobs, *fakeSlowQueryJobStore, *fakeSlowQueryJobRunStore, *fakeDigestSender) {
	store := &fakeSlowQueryJobStore{dbNow: now, stats: []model.SlowQueryDigestStat{
		digestGoldenStat("aa01", model.SlowQueryStatusRegressed, 30, 12, 34567, 9000, 3, 20),
	}}
	runs := &fakeSlowQueryJobRunStore{}
	sender := &fakeDigestSender{}
	j := newTestSlowQueryJobs(store, runs, false, now, nil)
	j.settings = &fakeSlowQueryJobSettings{settings: settings}
	j.sender = sender
	j.appBaseURL = "https://maestro.example"
	return j, store, runs, sender
}

func dailyDigestSettings() model.SlowQueryJobSettings {
	return model.SlowQueryJobSettings{DailyDigestEnabled: true, DailyChatID: testDailyChat, WeeklyChatID: testWeeklyChat}
}

// 每日摘要在台北 10:00 發一次：10:00 前不發、同一天不重發（每分鐘輪詢、重啟都一樣），
// 發送前先跑 rollup 讓最後一小時也算進去。
func TestDailyDigestSentOncePerTaipeiDayFromTen(t *testing.T) {
	before := time.Date(2026, 11, 26, 1, 59, 0, 0, time.UTC) // 09:59 台北
	j, store, runs, sender := newTestDigestJobs(dailyDigestSettings(), before)
	j.RunDue(context.Background())
	if len(sender.sent) != 0 {
		t.Fatalf("digest sent before 10:00 Taipei: %+v", sender.sent)
	}

	j.now = func() time.Time { return before.Add(time.Minute) }
	j.RunDue(context.Background())
	j.RunDue(context.Background())
	if len(sender.sent) != 1 || sender.sent[0].chatID != testDailyChat {
		t.Fatalf("sent = %+v, want one card to the daily chat", sender.sent)
	}
	if len(runs.runs) != 1 || runs.runs[0].periodKey != "2026-11-26" || runs.runs[0].status != model.SlowQueryJobRunSuccess {
		t.Fatalf("runs = %+v, want one successful run for 2026-11-26", runs.runs)
	}
	if len(store.rollups) != 1 {
		t.Fatalf("rollups = %v, want one rollup before the digest", store.rollups)
	}
	result := runs.runs[0].result.(*model.SlowQueryDigestResult)
	if result.Regressed != 1 || result.MessageID != "om_1" || result.TotalCount != 42 {
		t.Fatalf("result = %+v", result)
	}
	if header := sender.sent[0].card["header"].(map[string]any); header["template"] != "red" {
		t.Fatalf("regressed pattern must turn the card red, header = %v", header)
	}
}

// maestro 在排定時間停機時 6 小時內補發，超過就放棄，避免下午收到早上的摘要。
func TestDailyDigestCatchUpWindow(t *testing.T) {
	j, _, _, sender := newTestDigestJobs(dailyDigestSettings(), time.Date(2026, 11, 26, 7, 59, 0, 0, time.UTC)) // 15:59 台北
	j.RunDue(context.Background())
	if len(sender.sent) != 1 {
		t.Fatalf("digest not caught up within 6h: %+v", sender.sent)
	}

	j, _, _, sender = newTestDigestJobs(dailyDigestSettings(), time.Date(2026, 11, 26, 8, 0, 0, 0, time.UTC)) // 16:00 台北
	j.RunDue(context.Background())
	if len(sender.sent) != 0 {
		t.Fatalf("digest sent after the catch-up window: %+v", sender.sent)
	}
}

// 每週摘要只在週一 09:00（台北）發到週報群，period 用 ISO 週。
func TestWeeklyDigestSentMondayToWeeklyChat(t *testing.T) {
	settings := model.SlowQueryJobSettings{WeeklyDigestEnabled: true, DailyChatID: testDailyChat, WeeklyChatID: testWeeklyChat}
	thursday := time.Date(2026, 11, 26, 1, 0, 0, 0, time.UTC)
	j, _, _, sender := newTestDigestJobs(settings, thursday)
	j.RunDue(context.Background())
	if len(sender.sent) != 0 {
		t.Fatalf("weekly digest sent on Thursday: %+v", sender.sent)
	}

	monday := time.Date(2026, 11, 30, 1, 0, 0, 0, time.UTC) // 週一 09:00 台北
	j, _, runs, sender := newTestDigestJobs(settings, monday)
	j.RunDue(context.Background())
	if len(sender.sent) != 1 || sender.sent[0].chatID != testWeeklyChat {
		t.Fatalf("sent = %+v, want one card to the weekly chat", sender.sent)
	}
	if runs.runs[0].periodKey != "2026-W49" || runs.runs[0].job != model.SlowQueryJobWeeklyDigest {
		t.Fatalf("run = %+v, want weekly_digest 2026-W49", runs.runs[0])
	}
	title := sender.sent[0].card["header"].(map[string]any)["title"].(map[string]any)["content"]
	if title != "📅 慢查詢每週摘要" {
		t.Fatalf("title = %v", title)
	}
}

// 發送失敗（例如 chat id 沒填）要記成 failed 讓設定頁看得到，並在補發窗口內每 15 分鐘重試。
func TestDailyDigestFailureIsRecordedAndRetried(t *testing.T) {
	settings := dailyDigestSettings()
	settings.DailyChatID = ""
	start := time.Date(2026, 11, 26, 2, 0, 0, 0, time.UTC)
	j, _, runs, sender := newTestDigestJobs(settings, start)
	j.RunDue(context.Background())
	if len(runs.runs) != 1 || runs.runs[0].status != model.SlowQueryJobRunFailed || !strings.Contains(runs.runs[0].errMsg, "chat id") {
		t.Fatalf("runs = %+v, want one failed run mentioning chat id", runs.runs)
	}

	j.settings = &fakeSlowQueryJobSettings{settings: dailyDigestSettings()}
	j.now = func() time.Time { return start.Add(10 * time.Minute) }
	j.RunDue(context.Background())
	if len(sender.sent) != 0 {
		t.Fatalf("retried before 15 minutes: %+v", sender.sent)
	}
	j.now = func() time.Time { return start.Add(15 * time.Minute) }
	j.RunDue(context.Background())
	if len(sender.sent) != 1 || len(runs.runs) != 1 || runs.runs[0].status != model.SlowQueryJobRunSuccess {
		t.Fatalf("sent=%+v runs=%+v, want the failed run retried once and succeeded", sender.sent, runs.runs)
	}
}

func digestRequest(method, kind, body string) *http.Request {
	req := httptest.NewRequest(method, "/dba-tools/slow-queries/jobs/digest/"+kind+"/x", bytes.NewBufferString(body))
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("kind", kind)
	return req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
}

// 手動發送預設算本期：本期已發就拒絕，避免群裡重複收到；要重發必須明確帶 force。
func TestManualDigestSendRespectsPeriodUnlessForced(t *testing.T) {
	now := time.Date(2026, 11, 26, 2, 0, 0, 0, time.UTC)
	j, _, runs, sender := newTestDigestJobs(dailyDigestSettings(), now)
	j.RunDue(context.Background())

	rec := httptest.NewRecorder()
	j.SendDigest(rec, digestRequest(http.MethodPost, "daily", ""))
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409 for an already-sent period", rec.Code)
	}

	runs.done = make(chan struct{}, 1)
	rec = httptest.NewRecorder()
	j.SendDigest(rec, digestRequest(http.MethodPost, "daily", `{"force":true}`))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d body=%s, want 202", rec.Code, rec.Body)
	}
	<-runs.done
	if len(sender.sent) != 2 || !strings.HasPrefix(runs.runs[1].periodKey, "manual:") {
		t.Fatalf("sent=%d runs=%+v, want a forced manual run", len(sender.sent), runs.runs)
	}

	rec = httptest.NewRecorder()
	j.SendDigest(rec, digestRequest(http.MethodPost, "monthly", ""))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 for an unknown digest", rec.Code)
	}
}

// 預覽只讀現有彙總表、不發卡也不重算，給設定頁確認卡片內容。
func TestDigestPreviewDoesNotSend(t *testing.T) {
	j, store, runs, sender := newTestDigestJobs(dailyDigestSettings(), time.Date(2026, 11, 26, 2, 0, 0, 0, time.UTC))
	rec := httptest.NewRecorder()
	j.PreviewDigest(rec, digestRequest(http.MethodGet, "weekly", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body)
	}
	var body struct {
		Card   map[string]any              `json:"card"`
		Result model.SlowQueryDigestResult `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Card["schema"] != "2.0" || body.Result.Regressed != 1 || body.Result.ChatID != testWeeklyChat {
		t.Fatalf("preview = %+v", body)
	}
	if len(sender.sent) != 0 || len(runs.runs) != 0 || len(store.rollups) != 0 {
		t.Fatalf("preview had side effects: sent=%d runs=%d rollups=%d", len(sender.sent), len(runs.runs), len(store.rollups))
	}
}
