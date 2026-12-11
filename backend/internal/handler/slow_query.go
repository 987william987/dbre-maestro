package handler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
	"github.com/go-chi/chi/v5"
)

const (
	larkSlowQueryActionStatus = "slow_query_status"

	slowQueryDisabledMessage = "slow query governance is not enabled"
	slowQueryMaxRange        = 90 * 24 * time.Hour
	slowQueryDefaultRange    = 24 * time.Hour
	slowQueryKnownMute       = 30 * 24 * time.Hour
	slowQueryWritePermission = "slow_query.write"
)

var slowQueryHashPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

type slowQueryStore interface {
	Summary(context.Context, repository.SlowQueryRange) (*model.SlowQuerySummary, error)
	Trend(context.Context, repository.SlowQueryRange, string) ([]model.SlowQueryTrendPoint, error)
	DailyNew(context.Context, repository.SlowQueryRange) ([]model.SlowQueryDailyNew, error)
	Clusters(context.Context, repository.SlowQueryRange) ([]string, error)
	ListPatterns(context.Context, repository.SlowQueryRange, repository.SlowQueryPatternFilter) ([]model.SlowQueryPattern, int64, error)
	GetPattern(context.Context, repository.SlowQueryRange, string) (*model.SlowQueryPatternDetail, error)
	PatternTrend(context.Context, repository.SlowQueryRange, string) ([]model.SlowQueryPatternTrendPoint, error)
	UpdateStatus(context.Context, string, repository.SlowQueryStatusUpdate) (string, error)
}

// SlowQueryHandler serves /api/dba-tools/slow-queries and the Lark
// slow_query_status card button. See docs/specs/active/slow-query-governance.md.
type SlowQueryHandler struct {
	store          slowQueryStore // nil when SLOW_QUERY_DSN is not configured
	getLarkUser    func(context.Context, string, string) (*model.User, error)
	getPermissions func(context.Context, uint64) ([]string, error)
	logAudit       func(context.Context, repository.AuditEntry) error
	now            func() time.Time
	// loadExclusions returns the DB accounts and clusters the governance settings leave out; nil means none.
	loadExclusions func(context.Context) (users, clusters []string)
}

// WithExclusions makes the governance page ignore the accounts and clusters configured in the slow query
// settings, the same ones the digests leave out. Without it nothing is excluded.
func (h *SlowQueryHandler) WithExclusions(settings *repository.SettingsRepo) *SlowQueryHandler {
	if h == nil || settings == nil {
		return h
	}
	h.loadExclusions = func(ctx context.Context) ([]string, []string) {
		jobSettings, err := settings.GetSlowQueryJobSettings(ctx)
		if err != nil || jobSettings == nil {
			// Showing everything is better than failing the page; the digests keep their own filter.
			slog.Warn("slow query exclusions could not be loaded; nothing is excluded", "err", err)
			return nil, nil
		}
		return jobSettings.ExcludedUsers, jobSettings.ExcludedClusters
	}
	return h
}

func NewSlowQueryHandler(store *repository.SlowQueryRepo, users *repository.UserRepo, audit *repository.AuditRepo) *SlowQueryHandler {
	h := &SlowQueryHandler{
		getLarkUser:    users.GetByLarkOperator,
		getPermissions: users.GetEffectivePermissionKeys,
		logAudit:       audit.Log,
		now:            time.Now,
	}
	if store != nil {
		h.store = store
	}
	return h
}

// ready answers 404 (not 5xx) when the feature is disabled: it is a deployment
// choice, not an outage, so it must not trigger the frontend's global
// "service unavailable" toast or 5xx alerts.
func (h *SlowQueryHandler) ready(w http.ResponseWriter) bool {
	if h == nil || h.store == nil {
		jsonErr(w, http.StatusNotFound, slowQueryDisabledMessage)
		return false
	}
	return true
}

// GET /dba-tools/slow-queries/status
func (h *SlowQueryHandler) Status(w http.ResponseWriter, r *http.Request) {
	jsonOK(w, map[string]bool{"enabled": h != nil && h.store != nil})
}

// parseSlowQueryRange reads from/to (RFC3339). Defaults: to=now, from=to-24h;
// the window must be positive and at most 90 days.
func parseSlowQueryRange(r *http.Request, now time.Time) (repository.SlowQueryRange, error) {
	now = now.UTC()
	rng := repository.SlowQueryRange{To: now, Now: now}
	q := r.URL.Query()
	if v := strings.TrimSpace(q.Get("to")); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			return rng, errors.New("invalid to")
		}
		rng.To = t.UTC()
	}
	rng.From = rng.To.Add(-slowQueryDefaultRange)
	if v := strings.TrimSpace(q.Get("from")); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			return rng, errors.New("invalid from")
		}
		rng.From = t.UTC()
	}
	if !rng.From.Before(rng.To) {
		return rng, errors.New("from must be before to")
	}
	if rng.To.Sub(rng.From) > slowQueryMaxRange {
		return rng, errors.New("time range must not exceed 90 days")
	}
	return rng, nil
}

func (h *SlowQueryHandler) rangeOrError(w http.ResponseWriter, r *http.Request) (repository.SlowQueryRange, bool) {
	rng, err := parseSlowQueryRange(r, h.now())
	if err != nil {
		jsonErr(w, http.StatusBadRequest, err.Error())
		return rng, false
	}
	if h.loadExclusions != nil {
		rng.ExcludedUsers, rng.ExcludedClusters = h.loadExclusions(r.Context())
	}
	return rng, true
}

func (h *SlowQueryHandler) hashOrError(w http.ResponseWriter, r *http.Request) (string, bool) {
	hash := chi.URLParam(r, "hash")
	if !slowQueryHashPattern.MatchString(hash) {
		jsonErr(w, http.StatusBadRequest, "invalid pattern hash")
		return "", false
	}
	return hash, true
}

func (h *SlowQueryHandler) serverError(w http.ResponseWriter, op string, err error) {
	slog.Warn("slow query governance query failed", "op", op, "err", err)
	jsonErr(w, http.StatusInternalServerError, op+" failed")
}

// GET /dba-tools/slow-queries/summary
func (h *SlowQueryHandler) Summary(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w) {
		return
	}
	rng, ok := h.rangeOrError(w, r)
	if !ok {
		return
	}
	summary, err := h.store.Summary(r.Context(), rng)
	if err != nil {
		h.serverError(w, "load slow query summary", err)
		return
	}
	jsonOK(w, summary)
}

// GET /dba-tools/slow-queries/trend?pattern=<hash prefix>
func (h *SlowQueryHandler) Trend(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w) {
		return
	}
	rng, ok := h.rangeOrError(w, r)
	if !ok {
		return
	}
	prefix := strings.TrimSpace(r.URL.Query().Get("pattern"))
	if prefix != "" && !repository.SlowQueryHashPrefixPattern.MatchString(prefix) {
		jsonErr(w, http.StatusBadRequest, "invalid pattern")
		return
	}
	items, err := h.store.Trend(r.Context(), rng, prefix)
	if err != nil {
		h.serverError(w, "load slow query trend", err)
		return
	}
	jsonOK(w, map[string]any{"items": items})
}

// GET /dba-tools/slow-queries/daily-new
func (h *SlowQueryHandler) DailyNew(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w) {
		return
	}
	rng, ok := h.rangeOrError(w, r)
	if !ok {
		return
	}
	items, err := h.store.DailyNew(r.Context(), rng)
	if err != nil {
		h.serverError(w, "load slow query daily new", err)
		return
	}
	jsonOK(w, map[string]any{"items": items})
}

// GET /dba-tools/slow-queries/clusters
func (h *SlowQueryHandler) Clusters(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w) {
		return
	}
	rng, ok := h.rangeOrError(w, r)
	if !ok {
		return
	}
	items, err := h.store.Clusters(r.Context(), rng)
	if err != nil {
		h.serverError(w, "load slow query clusters", err)
		return
	}
	jsonOK(w, map[string]any{"items": items})
}

func parseSlowQueryPatternFilter(r *http.Request) (repository.SlowQueryPatternFilter, error) {
	q := r.URL.Query()
	f := repository.SlowQueryPatternFilter{
		Cluster: strings.TrimSpace(q.Get("cluster")),
		Query:   strings.TrimSpace(q.Get("q")),
		Sort:    strings.TrimSpace(q.Get("sort")),
		Limit:   50,
	}
	if f.Sort == "" {
		f.Sort = "total_sec"
	}
	if _, ok := repository.SlowQuerySortColumns[f.Sort]; !ok {
		return f, errors.New("invalid sort")
	}
	if raw := strings.TrimSpace(q.Get("status")); raw != "" {
		for _, part := range strings.Split(raw, ",") {
			status := strings.TrimSpace(part)
			if status == "" {
				continue
			}
			if !isSlowQueryDisplayStatus(status) {
				return f, errors.New("invalid status")
			}
			f.DisplayStatuses = append(f.DisplayStatuses, status)
		}
	}
	if v := q.Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			f.Limit = min(n, 200)
		}
	}
	if v := q.Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			f.Offset = n
		}
	}
	return f, nil
}

func isSlowQueryDisplayStatus(status string) bool {
	for _, known := range model.SlowQueryDisplayStatuses {
		if status == known {
			return true
		}
	}
	return false
}

// GET /dba-tools/slow-queries/patterns
func (h *SlowQueryHandler) ListPatterns(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w) {
		return
	}
	rng, ok := h.rangeOrError(w, r)
	if !ok {
		return
	}
	f, err := parseSlowQueryPatternFilter(r)
	if err != nil {
		jsonErr(w, http.StatusBadRequest, err.Error())
		return
	}
	items, total, err := h.store.ListPatterns(r.Context(), rng, f)
	if err != nil {
		h.serverError(w, "list slow query patterns", err)
		return
	}
	jsonOK(w, map[string]any{"total": total, "items": items})
}

// GET /dba-tools/slow-queries/patterns/{hash}
func (h *SlowQueryHandler) GetPattern(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w) {
		return
	}
	hash, ok := h.hashOrError(w, r)
	if !ok {
		return
	}
	rng, ok := h.rangeOrError(w, r)
	if !ok {
		return
	}
	h.writePattern(w, r, rng, hash)
}

func (h *SlowQueryHandler) writePattern(w http.ResponseWriter, r *http.Request, rng repository.SlowQueryRange, hash string) {
	detail, err := h.store.GetPattern(r.Context(), rng, hash)
	if err != nil {
		h.serverError(w, "load slow query pattern", err)
		return
	}
	if detail == nil {
		jsonErr(w, http.StatusNotFound, "slow query pattern not found")
		return
	}
	jsonOK(w, detail)
}

// GET /dba-tools/slow-queries/patterns/{hash}/trend
func (h *SlowQueryHandler) PatternTrend(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w) {
		return
	}
	hash, ok := h.hashOrError(w, r)
	if !ok {
		return
	}
	rng, ok := h.rangeOrError(w, r)
	if !ok {
		return
	}
	items, err := h.store.PatternTrend(r.Context(), rng, hash)
	if err != nil {
		h.serverError(w, "load slow query pattern trend", err)
		return
	}
	jsonOK(w, map[string]any{"items": items})
}

type slowQueryPatchRequest struct {
	Status    string     `json:"status"`
	Owner     *string    `json:"owner"`
	TicketURL *string    `json:"ticket_url"`
	Note      *string    `json:"note"`
	MuteUntil *time.Time `json:"mute_until"`
}

// slowQueryStatusUpdate applies the governance rules shared by PATCH and the
// Lark button: regressed is Lambda-only; known defaults to a 30-day mute;
// other statuses clear mute_until; resolved_at is set by the repo for resolved.
func slowQueryStatusUpdate(req slowQueryPatchRequest, username string, now time.Time) (repository.SlowQueryStatusUpdate, error) {
	now = now.UTC()
	u := repository.SlowQueryStatusUpdate{UpdatedBy: username, Now: now}
	switch req.Status {
	case model.SlowQueryStatusNew, model.SlowQueryStatusOptimizing, model.SlowQueryStatusKnown, model.SlowQueryStatusResolved:
		u.Status = req.Status
	case "":
		return u, errors.New("status is required")
	default:
		return u, errors.New("status must be one of new, optimizing, known, resolved")
	}
	if req.Owner != nil {
		owner := strings.TrimSpace(*req.Owner)
		if utf8.RuneCountInString(owner) > 64 {
			return u, errors.New("owner must be at most 64 characters")
		}
		u.Owner = &owner
	}
	if req.TicketURL != nil {
		ticketURL := strings.TrimSpace(*req.TicketURL)
		if utf8.RuneCountInString(ticketURL) > 512 {
			return u, errors.New("ticket_url must be at most 512 characters")
		}
		if ticketURL != "" {
			parsed, err := url.Parse(ticketURL)
			if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
				return u, errors.New("ticket_url must be an http or https URL")
			}
		}
		u.TicketURL = &ticketURL
	}
	if req.Note != nil {
		note := strings.TrimSpace(*req.Note)
		if utf8.RuneCountInString(note) > 1024 {
			return u, errors.New("note must be at most 1024 characters")
		}
		u.Note = &note
	}
	if u.Status == model.SlowQueryStatusKnown {
		muteUntil := now.Add(slowQueryKnownMute)
		if req.MuteUntil != nil {
			muteUntil = req.MuteUntil.UTC()
		}
		u.MuteUntil = &muteUntil
	}
	return u, nil
}

// PATCH /dba-tools/slow-queries/patterns/{hash}
func (h *SlowQueryHandler) UpdatePattern(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w) {
		return
	}
	hash, ok := h.hashOrError(w, r)
	if !ok {
		return
	}
	rng, ok := h.rangeOrError(w, r)
	if !ok {
		return
	}
	var req slowQueryPatchRequest
	if err := bindJSON(r, &req); err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	username := middleware.UsernameFromCtx(r.Context())
	update, err := slowQueryStatusUpdate(req, username, h.now())
	if err != nil {
		jsonErr(w, http.StatusBadRequest, err.Error())
		return
	}
	oldStatus, err := h.store.UpdateStatus(r.Context(), hash, update)
	if errors.Is(err, repository.ErrSlowQueryPatternNotFound) {
		jsonErr(w, http.StatusNotFound, "slow query pattern not found")
		return
	}
	if err != nil {
		h.serverError(w, "update slow query pattern", err)
		return
	}
	actorID := middleware.UserIDFromCtx(r.Context())
	h.audit(r.Context(), actorID, username, hash, oldStatus, update, "web", clientIP(r))
	h.writePattern(w, r, rng, hash)
}

func (h *SlowQueryHandler) audit(ctx context.Context, actorID uint64, username, hash, oldStatus string, update repository.SlowQueryStatusUpdate, source, ip string) {
	if h.logAudit == nil {
		return
	}
	details := map[string]any{
		"pattern_hash": hash,
		"old_status":   oldStatus,
		"new_status":   update.Status,
		"source":       source,
	}
	if update.Owner != nil {
		details["owner"] = *update.Owner
	}
	if update.MuteUntil != nil {
		details["mute_until"] = update.MuteUntil.Format(time.RFC3339)
	}
	if err := h.logAudit(ctx, repository.AuditEntry{
		ActorID:      &actorID,
		ActorName:    username,
		ActionType:   "slow_query_status_update",
		ResourceType: "slow_query_pattern",
		Details:      details,
		IPAddress:    ip,
	}); err != nil {
		slog.Warn("slow query audit log failed", "pattern_hash", hash, "err", err)
	}
}

var slowQueryLarkStatusLabels = map[string]string{
	model.SlowQueryStatusOptimizing: "處理中",
	model.SlowQueryStatusKnown:      "已知可忽略（靜音 30 天）",
	model.SlowQueryStatusResolved:   "已修復",
}

// HandleLarkStatusAction handles the slow_query_status card action. Buttons
// carry the status in value; overflow menus share one value and send the chosen
// option instead. It always returns a toast-only response so the card content
// stays unchanged.
func (h *SlowQueryHandler) HandleLarkStatusAction(ctx context.Context, action larkCardActionRequest) (map[string]any, error) {
	if h == nil || h.store == nil {
		return larkCardToast("error", "慢查詢治理未啟用。"), errors.New(slowQueryDisabledMessage)
	}
	status := action.Status
	if status == "" {
		status = action.Option
	}
	label, validStatus := slowQueryLarkStatusLabels[status]
	if !validStatus || !slowQueryHashPattern.MatchString(action.PatternHash) {
		return larkCardToast("error", "無效的慢查詢操作。"), fmt.Errorf("invalid slow query action status=%q hash=%q", status, action.PatternHash)
	}
	user, err := h.getLarkUser(ctx, action.OpenID, action.UnionID)
	if err != nil {
		return larkCardToast("error", "查詢 maestro 使用者失敗，請稍後再試。"), err
	}
	if user == nil {
		return larkCardToast("error", "請先在 maestro 綁定 Lark 帳號。"), errors.New("lark operator is not linked")
	}
	if !user.IsActive {
		return larkCardToast("error", "maestro 帳號已停用。"), errors.New("lark operator user is disabled")
	}
	permissions, err := h.getPermissions(ctx, user.ID)
	if err != nil {
		return larkCardToast("error", "讀取權限失敗，請稍後再試。"), err
	}
	if !containsString(permissions, slowQueryWritePermission) {
		return larkCardToast("error", "沒有權限。"), errors.New("lark operator lacks slow_query.write")
	}

	req := slowQueryPatchRequest{Status: status}
	if status == model.SlowQueryStatusOptimizing {
		owner := user.Username
		req.Owner = &owner
	}
	update, err := slowQueryStatusUpdate(req, user.Username, h.now())
	if err != nil {
		return larkCardToast("error", "無效的慢查詢操作。"), err
	}
	shortHash := action.PatternHash[:12]
	oldStatus, err := h.store.UpdateStatus(ctx, action.PatternHash, update)
	if errors.Is(err, repository.ErrSlowQueryPatternNotFound) {
		return larkCardToast("error", "找不到 pattern "+shortHash+"。"), err
	}
	if err != nil {
		return larkCardToast("error", "更新失敗，請稍後再試。"), err
	}
	h.audit(ctx, user.ID, user.Username, action.PatternHash, oldStatus, update, "lark", "")
	return larkCardToast("success", "已將 pattern "+shortHash+" 標記為"+label), nil
}
