package handler

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
	"github.com/dbre-maestro/maestro/internal/sqlparse"
	"github.com/go-chi/chi/v5"
)

type SQLReviewRuleHandler struct {
	rules *repository.SQLReviewRuleRepo
	audit *repository.AuditRepo
}

func NewSQLReviewRuleHandler(rules *repository.SQLReviewRuleRepo, audit *repository.AuditRepo) *SQLReviewRuleHandler {
	return &SQLReviewRuleHandler{rules: rules, audit: audit}
}

// GET /sql-review-rules?engine=mysql|postgresql — DBA+. Without engine it returns the rules of every database type.
func (h *SQLReviewRuleHandler) List(w http.ResponseWriter, r *http.Request) {
	var (
		rules []model.SQLReviewRule
		err   error
	)
	if raw := r.URL.Query().Get("engine"); raw != "" {
		engine, ok := sqlReviewRuleEngine(raw)
		if !ok {
			planError(w, http.StatusUnprocessableEntity, "invalid_engine", fmt.Sprintf("engine %q is not a review rule database type: use mysql or postgresql", raw))
			return
		}
		rules, err = h.rules.ListForEngine(r.Context(), engine)
	} else {
		rules, err = h.rules.List(r.Context())
	}
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "list sql review rules failed")
		return
	}
	if rules == nil {
		rules = []model.SQLReviewRule{}
	}
	jsonOK(w, map[string]any{"rules": rules})
}

// PATCH /sql-review-rules/{name}?engine=mysql|postgresql — DBA+. engine defaults to mysql.
// Body: { "enabled": true, "threshold": 5000 }
// Both fields are optional; omit to leave unchanged.
func (h *SQLReviewRuleHandler) Patch(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	engine, ok := sqlReviewRuleEngine(r.URL.Query().Get("engine"))
	if !ok {
		planError(w, http.StatusUnprocessableEntity, "invalid_engine", fmt.Sprintf("engine %q is not a review rule database type: use mysql or postgresql", r.URL.Query().Get("engine")))
		return
	}

	existing, err := h.rules.GetByName(r.Context(), engine, name)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "lookup failed")
		return
	}
	if existing == nil {
		jsonErr(w, http.StatusNotFound, fmt.Sprintf("rule %q not found for %s", name, engine))
		return
	}

	var req struct {
		Enabled   *bool   `json:"enabled"`
		Threshold *int64  `json:"threshold"`
		Severity  *string `json:"severity"`
	}
	if err := bindJSON(r, &req); err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Enabled == nil && req.Threshold == nil && req.Severity == nil {
		jsonErr(w, http.StatusUnprocessableEntity, "at least one of enabled, threshold, or severity must be provided")
		return
	}
	if req.Threshold != nil && !sqlReviewRuleSupportsThreshold(name) {
		jsonErr(w, http.StatusUnprocessableEntity, fmt.Sprintf("rule %q does not support threshold", name))
		return
	}
	if req.Threshold != nil && *req.Threshold < 0 {
		jsonErr(w, http.StatusUnprocessableEntity, "threshold must be non-negative")
		return
	}
	if req.Severity != nil && *req.Severity != "error" && *req.Severity != "warning" {
		jsonErr(w, http.StatusUnprocessableEntity, "severity must be error or warning")
		return
	}
	userID := middleware.UserIDFromCtx(r.Context())
	if err := h.rules.Patch(r.Context(), engine, name, req.Enabled, req.Threshold, req.Severity, userID); err != nil {
		jsonErr(w, http.StatusInternalServerError, "update rule failed")
		return
	}

	h.audit.Log(r.Context(), repository.AuditEntry{
		ActorID:    &userID,
		ActorName:  middleware.UsernameFromCtx(r.Context()),
		ActionType: "setting_change",
		Details: map[string]any{
			"rule":      name,
			"engine":    engine,
			"enabled":   req.Enabled,
			"threshold": req.Threshold,
			"severity":  req.Severity,
		},
	})

	updated, _ := h.rules.GetByName(r.Context(), engine, name)
	jsonOK(w, updated)
}

// sqlReviewRuleEngine maps the engine query value to a rule database type; empty means mysql.
func sqlReviewRuleEngine(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", model.SQLReviewEngineMySQL:
		return model.SQLReviewEngineMySQL, true
	case model.SQLReviewEnginePostgres, "postgres":
		return model.SQLReviewEnginePostgres, true
	}
	return "", false
}

// reviewRuleEngineForDialect returns the rule database type a parsed statement is reviewed with.
func reviewRuleEngineForDialect(dialect sqlparse.Dialect) string {
	if dialect == sqlparse.DialectPostgres {
		return model.SQLReviewEnginePostgres
	}
	return model.SQLReviewEngineMySQL
}

func sqlReviewRuleSupportsThreshold(name string) bool {
	switch name {
	case "high_row_count", "ddl_table_rebuild", "max_index_count", "max_composite_index_columns", "max_text_index_prefix_length":
		return true
	}
	return false
}
