package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
	"github.com/go-chi/chi/v5"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
)

const testSlowQueryHash = "44c48623c8fc2a41bf642668cf010878"

type fakeSlowQueryStore struct {
	// ranges records the range of every list and cluster query, with the exclusions the handler applied.
	ranges     []repository.SlowQueryRange
	lastRange  repository.SlowQueryRange
	lastFilter repository.SlowQueryPatternFilter
	updates    []repository.SlowQueryStatusUpdate
	oldStatus  string
	updateErr  error
}

func (f *fakeSlowQueryStore) Summary(_ context.Context, rng repository.SlowQueryRange) (*model.SlowQuerySummary, error) {
	f.lastRange = rng
	return &model.SlowQuerySummary{Counts: map[string]int64{}}, nil
}
func (f *fakeSlowQueryStore) Trend(context.Context, repository.SlowQueryRange, string) ([]model.SlowQueryTrendPoint, error) {
	return []model.SlowQueryTrendPoint{}, nil
}
func (f *fakeSlowQueryStore) DailyNew(context.Context, repository.SlowQueryRange) ([]model.SlowQueryDailyNew, error) {
	return []model.SlowQueryDailyNew{}, nil
}
func (f *fakeSlowQueryStore) Clusters(_ context.Context, rng repository.SlowQueryRange) ([]string, error) {
	f.ranges = append(f.ranges, rng)
	return []string{}, nil
}
func (f *fakeSlowQueryStore) ListPatterns(_ context.Context, rng repository.SlowQueryRange, filter repository.SlowQueryPatternFilter) ([]model.SlowQueryPattern, int64, error) {
	f.ranges = append(f.ranges, rng)
	f.lastFilter = filter
	return []model.SlowQueryPattern{}, 0, nil
}
func (f *fakeSlowQueryStore) GetPattern(_ context.Context, _ repository.SlowQueryRange, hash string) (*model.SlowQueryPatternDetail, error) {
	return &model.SlowQueryPatternDetail{SlowQueryPattern: model.SlowQueryPattern{PatternHash: hash}}, nil
}
func (f *fakeSlowQueryStore) PatternTrend(context.Context, repository.SlowQueryRange, string) ([]model.SlowQueryPatternTrendPoint, error) {
	return []model.SlowQueryPatternTrendPoint{}, nil
}
func (f *fakeSlowQueryStore) UpdateStatus(_ context.Context, _ string, u repository.SlowQueryStatusUpdate) (string, error) {
	f.updates = append(f.updates, u)
	return f.oldStatus, f.updateErr
}

var slowQueryTestNow = time.Date(2026, 11, 17, 3, 0, 0, 0, time.UTC)

func newTestSlowQueryHandler(store *fakeSlowQueryStore, audits *[]repository.AuditEntry) *SlowQueryHandler {
	h := &SlowQueryHandler{
		now: func() time.Time { return slowQueryTestNow },
		logAudit: func(_ context.Context, e repository.AuditEntry) error {
			if audits != nil {
				*audits = append(*audits, e)
			}
			return nil
		},
	}
	if store != nil {
		h.store = store
	}
	return h
}

func serveSlowQuery(h *SlowQueryHandler, method, target, body string) *httptest.ResponseRecorder {
	r := chi.NewRouter()
	r.Get("/status", h.Status)
	r.Get("/summary", h.Summary)
	r.Get("/trend", h.Trend)
	r.Get("/daily-new", h.DailyNew)
	r.Get("/clusters", h.Clusters)
	r.Get("/patterns", h.ListPatterns)
	r.Get("/patterns/{hash}", h.GetPattern)
	r.Get("/patterns/{hash}/trend", h.PatternTrend)
	r.Patch("/patterns/{hash}", h.UpdatePattern)
	req := httptest.NewRequest(method, target, bytes.NewBufferString(body))
	ctx := context.WithValue(req.Context(), middleware.CtxUserID, uint64(7))
	ctx = context.WithValue(ctx, middleware.CtxUsername, "william")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req.WithContext(ctx))
	return rec
}

// 未設定 SLOW_QUERY_DSN 是部署選擇而非故障：資料 API 要回 404 與固定訊息，
// 不可回 5xx（前端共用 apiClient 會跳全域「服務暫時無法使用」並可能觸發告警）。
func TestSlowQueryEndpointsReturn404WhenDisabled(t *testing.T) {
	h := newTestSlowQueryHandler(nil, nil)
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/summary"}, {http.MethodGet, "/trend"}, {http.MethodGet, "/daily-new"},
		{http.MethodGet, "/clusters"}, {http.MethodGet, "/patterns"},
		{http.MethodGet, "/patterns/" + testSlowQueryHash}, {http.MethodGet, "/patterns/" + testSlowQueryHash + "/trend"},
		{http.MethodPatch, "/patterns/" + testSlowQueryHash},
	} {
		rec := serveSlowQuery(h, tc.method, tc.path, `{"status":"known"}`)
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `"error":"slow query governance is not enabled"`) {
			t.Fatalf("%s %s = %d %s, want 404 not enabled", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
}

// 前端先呼叫 /status 決定是否顯示「未啟用」提示，未設定與已設定都必須回 200。
func TestSlowQueryStatusReportsEnabled(t *testing.T) {
	for _, tc := range []struct {
		store *fakeSlowQueryStore
		want  string
	}{{nil, `{"enabled":false}`}, {&fakeSlowQueryStore{}, `{"enabled":true}`}} {
		rec := serveSlowQuery(newTestSlowQueryHandler(tc.store, nil), http.MethodGet, "/status", "")
		if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != tc.want {
			t.Fatalf("GET /status = %d %s, want 200 %s", rec.Code, rec.Body.String(), tc.want)
		}
	}
}

// {hash} 只接受 32 碼小寫 hex，避免把任意字串送進查詢或稽核紀錄。
func TestSlowQueryRejectsInvalidHash(t *testing.T) {
	h := newTestSlowQueryHandler(&fakeSlowQueryStore{}, nil)
	for _, hash := range []string{"44C48623C8FC2A41BF642668CF010878", "44c48623", testSlowQueryHash + "0"} {
		rec := serveSlowQuery(h, http.MethodGet, "/patterns/"+hash, "")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("GET /patterns/%s = %d, want 400", hash, rec.Code)
		}
	}
}

// 預設看最近 24 小時，範圍上限 90 天，避免一次掃描過多 slow_query_hourly。
func TestSlowQueryRangeDefaultsAndLimit(t *testing.T) {
	store := &fakeSlowQueryStore{}
	h := newTestSlowQueryHandler(store, nil)
	rec := serveSlowQuery(h, http.MethodGet, "/summary", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("summary = %d %s", rec.Code, rec.Body.String())
	}
	if !store.lastRange.To.Equal(slowQueryTestNow) || !store.lastRange.From.Equal(slowQueryTestNow.Add(-24*time.Hour)) {
		t.Fatalf("default range = %v..%v", store.lastRange.From, store.lastRange.To)
	}
	rec = serveSlowQuery(h, http.MethodGet, "/summary?from=2026-01-01T00:00:00Z&to=2026-11-17T00:00:00Z", "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("range > 90 days = %d, want 400", rec.Code)
	}
}

// limit 上限 200，status 只接受定義過的 display_status。
func TestSlowQueryListPatternsValidatesFilters(t *testing.T) {
	store := &fakeSlowQueryStore{}
	h := newTestSlowQueryHandler(store, nil)
	rec := serveSlowQuery(h, http.MethodGet, "/patterns?limit=1000&status=new,regressed&sort=cnt", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("list = %d %s", rec.Code, rec.Body.String())
	}
	if store.lastFilter.Limit != 200 || len(store.lastFilter.DisplayStatuses) != 2 || store.lastFilter.Sort != "cnt" {
		t.Fatalf("filter = %+v", store.lastFilter)
	}
	if rec := serveSlowQuery(h, http.MethodGet, "/patterns?status=bogus", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid status = %d, want 400", rec.Code)
	}
}

// regressed 只能由 Lambda 設定；人工改成 regressed 會讓復發偵測失真，必須拒絕且不寫 DB。
func TestSlowQueryPatchRejectsRegressed(t *testing.T) {
	store := &fakeSlowQueryStore{}
	h := newTestSlowQueryHandler(store, nil)
	rec := serveSlowQuery(h, http.MethodPatch, "/patterns/"+testSlowQueryHash, `{"status":"regressed"}`)
	if rec.Code != http.StatusBadRequest || len(store.updates) != 0 {
		t.Fatalf("regressed = %d updates=%d, want 400 and no update", rec.Code, len(store.updates))
	}
	for _, body := range []string{`{}`, `{"status":"known","ticket_url":"javascript:alert(1)"}`, `{"status":"new","owner":"` + strings.Repeat("a", 65) + `"}`} {
		if rec := serveSlowQuery(h, http.MethodPatch, "/patterns/"+testSlowQueryHash, body); rec.Code != http.StatusBadRequest {
			t.Fatalf("PATCH %s = %d, want 400", body, rec.Code)
		}
	}
}

// known 沒帶 mute_until 時預設靜音 30 天，且一律記錄更新人並寫稽核（含新舊狀態）。
func TestSlowQueryPatchKnownDefaultsMuteAndAudits(t *testing.T) {
	store := &fakeSlowQueryStore{oldStatus: "new"}
	var audits []repository.AuditEntry
	h := newTestSlowQueryHandler(store, &audits)
	rec := serveSlowQuery(h, http.MethodPatch, "/patterns/"+testSlowQueryHash, `{"status":"known","note":"批次報表"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH known = %d %s", rec.Code, rec.Body.String())
	}
	u := store.updates[0]
	if u.MuteUntil == nil || !u.MuteUntil.Equal(slowQueryTestNow.Add(30*24*time.Hour)) {
		t.Fatalf("mute_until = %v, want now+30d", u.MuteUntil)
	}
	if u.UpdatedBy != "william" || u.Note == nil || *u.Note != "批次報表" {
		t.Fatalf("update = %+v", u)
	}
	if len(audits) != 1 {
		t.Fatalf("audits = %d, want 1", len(audits))
	}
	details, _ := audits[0].Details.(map[string]any)
	if details["pattern_hash"] != testSlowQueryHash || details["old_status"] != "new" || details["new_status"] != "known" {
		t.Fatalf("audit details = %v", details)
	}

	explicit := `{"status":"known","mute_until":"2026-12-17T00:00:00Z"}`
	serveSlowQuery(h, http.MethodPatch, "/patterns/"+testSlowQueryHash, explicit)
	if got := store.updates[1].MuteUntil; got == nil || !got.Equal(time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("explicit mute_until = %v", got)
	}

	store.updateErr = repository.ErrSlowQueryPatternNotFound
	if rec := serveSlowQuery(h, http.MethodPatch, "/patterns/"+testSlowQueryHash, `{"status":"resolved"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("missing pattern = %d, want 404", rec.Code)
	}
}

func newLarkSlowQueryHandler(store *fakeSlowQueryStore, user *model.User, permissions []string, audits *[]repository.AuditEntry) *SlowQueryHandler {
	h := newTestSlowQueryHandler(store, audits)
	h.getLarkUser = func(context.Context, string, string) (*model.User, error) { return user, nil }
	h.getPermissions = func(context.Context, uint64) ([]string, error) { return permissions, nil }
	return h
}

func slowQueryLarkAction(status string) larkCardActionRequest {
	return larkCardActionRequest{Action: larkSlowQueryActionStatus, PatternHash: testSlowQueryHash, Status: status, OpenID: "ou_x"}
}

func toastOf(t *testing.T, resp map[string]any) (string, string) {
	t.Helper()
	toast, ok := resp["toast"].(map[string]string)
	if !ok {
		t.Fatalf("response has no toast: %v", resp)
	}
	return toast["type"], toast["content"]
}

// 卡片按鈕「處理中」= 認領：owner 設為 maestro 使用者名稱、寫稽核，
// 只回 toast 不回 card（卡片內容維持 Lambda 發出的樣子）。
// TicketHandler 其他欄位全是 nil：若誤走工單流程會 panic，藉此證明不碰工單路徑。
func TestLarkSlowQueryStatusClaimsPatternWithoutTicketPath(t *testing.T) {
	store := &fakeSlowQueryStore{oldStatus: "new"}
	var audits []repository.AuditEntry
	user := &model.User{ID: 9, Username: "william", IsActive: true}
	tickets := &TicketHandler{slowQuery: newLarkSlowQueryHandler(store, user, []string{"slow_query.read", "slow_query.write"}, &audits)}

	resp, err := tickets.HandleLarkCardAction(context.Background(), slowQueryLarkAction("optimizing"))
	if err != nil {
		t.Fatalf("HandleLarkCardAction: %v", err)
	}
	tone, content := toastOf(t, resp)
	if tone != "success" || content != "已將 pattern 44c48623c8fc 標記為處理中" {
		t.Fatalf("toast = %s %q", tone, content)
	}
	if _, hasCard := resp["card"]; hasCard {
		t.Fatal("slow query action must not return a card")
	}
	if len(store.updates) != 1 || store.updates[0].Owner == nil || *store.updates[0].Owner != "william" || store.updates[0].UpdatedBy != "william" {
		t.Fatalf("updates = %+v", store.updates)
	}
	if len(audits) != 1 || audits[0].ActorID == nil || *audits[0].ActorID != 9 {
		t.Fatalf("audits = %+v", audits)
	}

	// 長連線路徑：toast-only 回應必須轉成沒有 Card 的 trigger response。
	trigger := larkCardTriggerResponseFromMap(resp)
	if trigger.Card != nil || trigger.Toast == nil || trigger.Toast.Type != "success" {
		t.Fatalf("trigger response = %+v", trigger)
	}
}

// 沒綁定 Lark、沒有 slow_query.write、或 payload 不合法時只回錯誤 toast，絕不改資料。
func TestLarkSlowQueryStatusRejectsWithoutUpdate(t *testing.T) {
	writer := []string{"slow_query.write"}
	active := &model.User{ID: 9, Username: "william", IsActive: true}
	cases := []struct {
		name    string
		user    *model.User
		perms   []string
		action  larkCardActionRequest
		message string
	}{
		{"unlinked", nil, writer, slowQueryLarkAction("known"), "請先在 maestro 綁定 Lark 帳號。"},
		{"no permission", active, []string{"slow_query.read"}, slowQueryLarkAction("known"), "沒有權限。"},
		{"regressed", active, writer, slowQueryLarkAction("regressed"), "無效的慢查詢操作。"},
		{"bad hash", active, writer, larkCardActionRequest{Action: larkSlowQueryActionStatus, PatternHash: "zz", Status: "known"}, "無效的慢查詢操作。"},
		// overflow 選單：value 不帶 status，選項不合法或缺漏都不能落到任何狀態。
		{"overflow bad option", active, writer, larkCardActionRequest{Action: larkSlowQueryActionStatus, PatternHash: testSlowQueryHash, Option: "regressed"}, "無效的慢查詢操作。"},
		{"overflow missing option", active, writer, larkCardActionRequest{Action: larkSlowQueryActionStatus, PatternHash: testSlowQueryHash}, "無效的慢查詢操作。"},
	}
	for _, tc := range cases {
		store := &fakeSlowQueryStore{}
		tickets := &TicketHandler{slowQuery: newLarkSlowQueryHandler(store, tc.user, tc.perms, nil)}
		resp, err := tickets.HandleLarkCardAction(context.Background(), tc.action)
		if err == nil {
			t.Fatalf("%s: err = nil, want error", tc.name)
		}
		tone, content := toastOf(t, resp)
		if tone != "error" || content != tc.message || len(store.updates) != 0 {
			t.Fatalf("%s: toast = %s %q updates=%d", tc.name, tone, content, len(store.updates))
		}
	}

	// 功能未啟用（handler 未注入）也要回錯誤 toast，不能 panic。
	resp, err := (&TicketHandler{}).HandleLarkCardAction(context.Background(), slowQueryLarkAction("known"))
	if err == nil {
		t.Fatal("disabled: err = nil")
	}
	if tone, _ := toastOf(t, resp); tone != "error" {
		t.Fatalf("disabled toast = %s", tone)
	}
}

// known 按鈕靜音 30 天；resolved 由 repo 寫 resolved_at（只需傳 status）。
func TestLarkSlowQueryStatusKnownMutes30Days(t *testing.T) {
	store := &fakeSlowQueryStore{}
	user := &model.User{ID: 9, Username: "william", IsActive: true}
	h := newLarkSlowQueryHandler(store, user, []string{"slow_query.write"}, nil)
	if _, err := h.HandleLarkStatusAction(context.Background(), slowQueryLarkAction("known")); err != nil {
		t.Fatalf("known: %v", err)
	}
	if u := store.updates[0]; u.MuteUntil == nil || !u.MuteUntil.Equal(slowQueryTestNow.Add(30*24*time.Hour)) || u.Owner != nil {
		t.Fatalf("known update = %+v", u)
	}
	store.updateErr = errors.New("db down")
	resp, err := h.HandleLarkStatusAction(context.Background(), slowQueryLarkAction("resolved"))
	if err == nil {
		t.Fatal("db error must surface")
	}
	if tone, _ := toastOf(t, resp); tone != "error" {
		t.Fatalf("db error toast = %s", tone)
	}
}

// 工單按鈕仍必須帶 ticket；只有 slow_query_status 可以不帶 ticket。
// 兩條入口（HTTP callback 與長連線）都用同一個判斷。
func TestLarkCardActionMissingTarget(t *testing.T) {
	if !larkCardActionMissingTarget(larkCardActionRequest{Action: larkTicketActionApprove}) {
		t.Fatal("ticket action without ticket must be rejected")
	}
	if larkCardActionMissingTarget(larkCardActionRequest{Action: larkTicketActionApprove, Ticket: "T-1"}) {
		t.Fatal("ticket action with ticket must pass")
	}
	if larkCardActionMissingTarget(larkCardActionRequest{Action: larkSlowQueryActionStatus}) {
		t.Fatal("slow query action does not need a ticket")
	}
	if !larkCardActionMissingTarget(larkCardActionRequest{}) {
		t.Fatal("empty action must be rejected")
	}
}

func TestParseLarkCardActionReadsSlowQueryFields(t *testing.T) {
	var payload map[string]any
	raw := `{"event":{"operator":{"open_id":"ou_x"},"action":{"value":{"action":"slow_query_status","pattern_hash":"` + testSlowQueryHash + `","status":"resolved"}}}}`
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		t.Fatal(err)
	}
	got := parseLarkCardAction(payload)
	if got.Action != larkSlowQueryActionStatus || got.PatternHash != testSlowQueryHash || got.Status != "resolved" || got.OpenID != "ou_x" || got.Ticket != "" {
		t.Fatalf("parsed = %+v", got)
	}
}

// Lambda 改用 overflow 選單後，value 由三個選項共用、不帶 status，選到的狀態只在
// action.option。兩條入口（HTTP callback 與長連線）都必須讀到 option，並且套用為
// 狀態更新；否則使用者點選單會一律收到「無效的慢查詢操作」。
func TestLarkSlowQueryOverflowOptionAppliedFromBothTransports(t *testing.T) {
	var payload map[string]any
	raw := `{"event":{"operator":{"open_id":"ou_x"},"action":{"tag":"overflow","option":"known","value":{"action":"slow_query_status","pattern_hash":"` + testSlowQueryHash + `"}}}}`
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		t.Fatal(err)
	}
	fromHTTP := parseLarkCardAction(payload)
	fromWS := larkCardActionRequestFromTrigger(&callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
		Operator: &callback.Operator{OpenID: "ou_x"},
		Action: &callback.CallBackAction{Tag: "overflow", Option: "known", Value: map[string]any{
			"action": "slow_query_status", "pattern_hash": testSlowQueryHash,
		}},
	}})
	for name, action := range map[string]larkCardActionRequest{"http": fromHTTP, "long_connection": fromWS} {
		if action.Status != "" || action.Option != "known" || larkCardActionMissingTarget(action) {
			t.Fatalf("%s parsed = %+v", name, action)
		}
		store := &fakeSlowQueryStore{oldStatus: "new"}
		user := &model.User{ID: 9, Username: "william", IsActive: true}
		tickets := &TicketHandler{slowQuery: newLarkSlowQueryHandler(store, user, []string{"slow_query.write"}, nil)}
		resp, err := tickets.HandleLarkCardAction(context.Background(), action)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if tone, content := toastOf(t, resp); tone != "success" || content != "已將 pattern 44c48623c8fc 標記為已知可忽略（靜音 30 天）" {
			t.Fatalf("%s toast = %s %q", name, tone, content)
		}
		if len(store.updates) != 1 || store.updates[0].Status != "known" {
			t.Fatalf("%s updates = %+v", name, store.updates)
		}
	}
}

// 舊卡片按鈕的 value 自帶 status，必須優先於 option，維持原行為。
func TestLarkSlowQueryButtonStatusWinsOverOption(t *testing.T) {
	store := &fakeSlowQueryStore{}
	user := &model.User{ID: 9, Username: "william", IsActive: true}
	h := newLarkSlowQueryHandler(store, user, []string{"slow_query.write"}, nil)
	action := slowQueryLarkAction("resolved")
	action.Option = "optimizing"
	if _, err := h.HandleLarkStatusAction(context.Background(), action); err != nil {
		t.Fatalf("button: %v", err)
	}
	if len(store.updates) != 1 || store.updates[0].Status != "resolved" || store.updates[0].Owner != nil {
		t.Fatalf("updates = %+v", store.updates)
	}
}

// The accounts and clusters excluded in the governance settings (maintenance accounts, clusters nobody
// triages) were left out of the digests only: the governance page still listed their slow queries, so the
// DBA kept seeing exactly what the setting was meant to hide. Every query of the page must apply them.
func TestSlowQueryPageAppliesConfiguredExclusions(t *testing.T) {
	store := &fakeSlowQueryStore{}
	h := newTestSlowQueryHandler(store, nil)
	h.loadExclusions = func(context.Context) ([]string, []string) {
		return []string{"dbadmin", "db_readonly_prod"}, []string{"aws-tyo-middleware-mysql-prod"}
	}
	for _, target := range []string{"/patterns", "/clusters"} {
		if rec := serveSlowQuery(h, http.MethodGet, target, ""); rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d %s", target, rec.Code, rec.Body.String())
		}
	}
	if len(store.ranges) != 2 {
		t.Fatalf("ranges = %+v", store.ranges)
	}
	for _, rng := range store.ranges {
		if strings.Join(rng.ExcludedUsers, ",") != "dbadmin,db_readonly_prod" || strings.Join(rng.ExcludedClusters, ",") != "aws-tyo-middleware-mysql-prod" {
			t.Errorf("the query ran without the configured exclusions: %+v", rng)
		}
	}

	// Without the loader (feature built without settings) nothing is excluded and the page still works.
	plain := &fakeSlowQueryStore{}
	if rec := serveSlowQuery(newTestSlowQueryHandler(plain, nil), http.MethodGet, "/patterns", ""); rec.Code != http.StatusOK || len(plain.ranges) != 1 || len(plain.ranges[0].ExcludedUsers) != 0 {
		t.Fatalf("status %d ranges %+v", rec.Code, plain.ranges)
	}
}
