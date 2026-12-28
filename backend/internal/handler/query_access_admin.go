package handler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
	"github.com/go-chi/chi/v5"
)

type QueryAccessAdminHandler struct {
	queryAccess *repository.QueryAccessRepo
	users       *repository.UserRepo
	auths       *repository.AuthGroupRepo
	dbConns     *repository.DBConnectionRepo
	audit       *repository.AuditRepo
}

func NewQueryAccessAdminHandler(queryAccess *repository.QueryAccessRepo, users *repository.UserRepo, auths *repository.AuthGroupRepo, dbConns *repository.DBConnectionRepo, audit *repository.AuditRepo) *QueryAccessAdminHandler {
	return &QueryAccessAdminHandler{queryAccess: queryAccess, users: users, auths: auths, dbConns: dbConns, audit: audit}
}

func (h *QueryAccessAdminHandler) List(w http.ResponseWriter, r *http.Request) {
	rules, err := h.queryAccess.ListRules(r.Context())
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "list query access rules failed")
		return
	}
	if rules == nil {
		rules = []model.QueryAccessRule{}
	}
	jsonOK(w, map[string]any{"rules": rules})
}

func (h *QueryAccessAdminHandler) Create(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SubjectType     model.QueryAccessSubjectType `json:"subject_type"`
		SubjectID       uint64                       `json:"subject_id"`
		Effect          model.QueryAccessEffect      `json:"effect"`
		ConnectionID    uint64                       `json:"connection_id"`
		DatabasePattern string                       `json:"database_pattern"`
		TablePattern    string                       `json:"table_pattern"`
		DurationMinutes int                          `json:"duration_minutes"`
	}
	if err := bindJSON(r, &req); err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Effect != model.QueryAccessEffectAllow && req.Effect != model.QueryAccessEffectDeny {
		jsonErr(w, http.StatusUnprocessableEntity, "effect must be allow or deny")
		return
	}
	durationMinutes, err := normalizeQueryAccessDurationMinutes(req.DurationMinutes)
	if err != nil {
		jsonErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if err := h.validateSubjectDBScope(r.Context(), req.SubjectType, req.SubjectID, req.ConnectionID); err != nil {
		jsonErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}

	expiresAt := time.Now().UTC().Add(time.Duration(durationMinutes) * time.Minute)
	actorID := middleware.UserIDFromCtx(r.Context())
	rule, err := h.queryAccess.CreateManualRule(r.Context(), model.QueryAccessRule{
		SubjectType:     req.SubjectType,
		SubjectID:       req.SubjectID,
		Effect:          req.Effect,
		ConnectionID:    req.ConnectionID,
		DatabasePattern: req.DatabasePattern,
		TablePattern:    req.TablePattern,
		ExpiresAt:       &expiresAt,
	}, actorID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "create query access rule failed")
		return
	}
	details := h.queryAccessRuleAuditDetails(r.Context(), *rule, expiresAt)
	h.audit.Log(r.Context(), repository.AuditEntry{
		ActorID:      &actorID,
		ActorName:    middleware.UsernameFromCtx(r.Context()),
		ActionType:   "query_access_rule_create",
		ResourceType: "query_access_rule",
		ResourceID:   &rule.ID,
		Details:      details,
		IPAddress:    clientIP(r),
	})
	jsonCreated(w, rule)
}

// maxQueryAccessRulesPerBatch bounds one batch: subjects x scopes x tables multiplies quickly, and a slip
// of the hand should not create thousands of rules.
const maxQueryAccessRulesPerBatch = 200

type queryAccessBatchScope struct {
	ConnectionID    uint64   `json:"connection_id"`
	DatabasePattern string   `json:"database_pattern"`
	TablePatterns   []string `json:"table_patterns"`
}

type queryAccessBatchRequest struct {
	SubjectType     model.QueryAccessSubjectType `json:"subject_type"`
	SubjectIDs      []uint64                     `json:"subject_ids"`
	Effect          model.QueryAccessEffect      `json:"effect"`
	DurationMinutes int                          `json:"duration_minutes"`
	Scopes          []queryAccessBatchScope      `json:"scopes"`
}

// expandQueryAccessBatch turns "these subjects, these scopes" into one rule per subject, scope and table.
func expandQueryAccessBatch(req queryAccessBatchRequest, expiresAt time.Time) []model.QueryAccessRule {
	rules := []model.QueryAccessRule{}
	for _, subjectID := range req.SubjectIDs {
		for _, scope := range req.Scopes {
			tables := scope.TablePatterns
			if len(tables) == 0 {
				tables = []string{"*"}
			}
			for _, table := range tables {
				expires := expiresAt
				rules = append(rules, model.QueryAccessRule{SubjectType: req.SubjectType, SubjectID: subjectID, Effect: req.Effect, ConnectionID: scope.ConnectionID,
					DatabasePattern: scope.DatabasePattern, TablePattern: table, ExpiresAt: &expires})
			}
		}
	}
	return rules
}

// POST /users/query-access-rules/batch: the same grant for several subjects and several scopes at once.
// Either every rule is created or none is; rules the subject already holds are skipped and reported.
func (h *QueryAccessAdminHandler) CreateBatch(w http.ResponseWriter, r *http.Request) {
	var req queryAccessBatchRequest
	if err := bindJSON(r, &req); err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Effect != model.QueryAccessEffectAllow && req.Effect != model.QueryAccessEffectDeny {
		jsonErr(w, http.StatusUnprocessableEntity, "effect must be allow or deny")
		return
	}
	durationMinutes, err := normalizeQueryAccessDurationMinutes(req.DurationMinutes)
	if err != nil {
		jsonErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if len(req.SubjectIDs) == 0 || len(req.Scopes) == 0 {
		jsonErrCode(w, http.StatusUnprocessableEntity, "empty_batch", "Pick at least one subject and one scope (connection, database and table).")
		return
	}
	expiresAt := time.Now().UTC().Add(time.Duration(durationMinutes) * time.Minute)
	rules := expandQueryAccessBatch(req, expiresAt)
	if len(rules) > maxQueryAccessRulesPerBatch {
		jsonErrCode(w, http.StatusUnprocessableEntity, "too_many_rules", fmt.Sprintf(
			"This would create %d rules; one request can create at most %d. Select fewer subjects or tables, or use \"all tables\" for a database.", len(rules), maxQueryAccessRulesPerBatch))
		return
	}
	// Each subject must be allowed the connection at all; one that is not fails the whole batch, by name.
	checked := map[string]bool{}
	for _, rule := range rules {
		pair := fmt.Sprintf("%d|%d", rule.SubjectID, rule.ConnectionID)
		if checked[pair] {
			continue
		}
		checked[pair] = true
		if err := h.validateSubjectDBScope(r.Context(), rule.SubjectType, rule.SubjectID, rule.ConnectionID); err != nil {
			var invalid errInvalidQueryAccessRule
			if !errors.As(err, &invalid) {
				jsonErr(w, http.StatusInternalServerError, "check subject db scope failed")
				return
			}
			subject := h.queryAccessSubjectName(r.Context(), rule.SubjectType, rule.SubjectID)
			if subject == "" {
				subject = fmt.Sprintf("#%d", rule.SubjectID)
			}
			connection := fmt.Sprintf("#%d", rule.ConnectionID)
			if conn, connErr := h.dbConns.GetByID(r.Context(), rule.ConnectionID); connErr == nil && conn != nil {
				connection = conn.Name
			}
			jsonErrCode(w, http.StatusUnprocessableEntity, "invalid_rule", fmt.Sprintf("%s on connection %s: %s. Nothing was created; fix or remove this entry and save again.", subject, connection, err.Error()))
			return
		}
	}
	actorID := middleware.UserIDFromCtx(r.Context())
	created, skipped, err := h.queryAccess.CreateManualRules(r.Context(), rules, actorID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "create query access rules failed")
		return
	}
	for index := range created {
		expires := expiresAt
		if created[index].ExpiresAt != nil {
			expires = *created[index].ExpiresAt
		}
		h.audit.Log(r.Context(), repository.AuditEntry{
			ActorID: &actorID, ActorName: middleware.UsernameFromCtx(r.Context()), ActionType: "query_access_rule_create", ResourceType: "query_access_rule",
			ResourceID: &created[index].ID, Details: h.queryAccessRuleAuditDetails(r.Context(), created[index], expires), IPAddress: clientIP(r),
		})
	}
	jsonCreated(w, map[string]any{"created": created, "skipped": skipped})
}

func (h *QueryAccessAdminHandler) Update(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseUint(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id == 0 {
		jsonErr(w, http.StatusBadRequest, "invalid query access rule id")
		return
	}
	var req struct {
		SubjectType     model.QueryAccessSubjectType `json:"subject_type"`
		SubjectID       uint64                       `json:"subject_id"`
		Effect          model.QueryAccessEffect      `json:"effect"`
		ConnectionID    uint64                       `json:"connection_id"`
		DatabasePattern string                       `json:"database_pattern"`
		TablePattern    string                       `json:"table_pattern"`
		DurationMinutes int                          `json:"duration_minutes"`
	}
	if err := bindJSON(r, &req); err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Effect != model.QueryAccessEffectAllow && req.Effect != model.QueryAccessEffectDeny {
		jsonErr(w, http.StatusUnprocessableEntity, "effect must be allow or deny")
		return
	}
	durationMinutes, err := normalizeQueryAccessDurationMinutes(req.DurationMinutes)
	if err != nil {
		jsonErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if err := h.validateSubjectDBScope(r.Context(), req.SubjectType, req.SubjectID, req.ConnectionID); err != nil {
		jsonErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	oldRule, err := h.queryAccess.GetRule(r.Context(), id)
	if err != nil {
		jsonErr(w, http.StatusNotFound, "query access rule not found")
		return
	}
	if oldRule.RevokedAt != nil {
		jsonErr(w, http.StatusUnprocessableEntity, "query access rule is already revoked")
		return
	}

	expiresAt := time.Now().UTC().Add(time.Duration(durationMinutes) * time.Minute)
	actorID := middleware.UserIDFromCtx(r.Context())
	rule, err := h.queryAccess.ReplaceManualRule(r.Context(), id, model.QueryAccessRule{
		SubjectType:     req.SubjectType,
		SubjectID:       req.SubjectID,
		Effect:          req.Effect,
		ConnectionID:    req.ConnectionID,
		DatabasePattern: req.DatabasePattern,
		TablePattern:    req.TablePattern,
		ExpiresAt:       &expiresAt,
	}, actorID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "update query access rule failed")
		return
	}
	oldDetails := h.queryAccessRuleAuditDetails(r.Context(), *oldRule, time.Time{})
	newDetails := h.queryAccessRuleAuditDetails(r.Context(), *rule, expiresAt)
	h.audit.Log(r.Context(), repository.AuditEntry{
		ActorID:      &actorID,
		ActorName:    middleware.UsernameFromCtx(r.Context()),
		ActionType:   "query_access_rule_update",
		ResourceType: "query_access_rule",
		ResourceID:   &rule.ID,
		Details: map[string]any{
			"replaced_rule_id": id,
			"old":              oldDetails,
			"new":              newDetails,
		},
		IPAddress: clientIP(r),
	})
	jsonOK(w, rule)
}

func (h *QueryAccessAdminHandler) Revoke(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseUint(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id == 0 {
		jsonErr(w, http.StatusBadRequest, "invalid query access rule id")
		return
	}
	actorID := middleware.UserIDFromCtx(r.Context())
	ok, err := h.queryAccess.RevokeRule(r.Context(), id, actorID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "revoke query access rule failed")
		return
	}
	if !ok {
		jsonErr(w, http.StatusNotFound, "query access rule not found or already revoked")
		return
	}
	h.audit.Log(r.Context(), repository.AuditEntry{
		ActorID:      &actorID,
		ActorName:    middleware.UsernameFromCtx(r.Context()),
		ActionType:   "query_access_rule_revoke",
		ResourceType: "query_access_rule",
		ResourceID:   &id,
		IPAddress:    clientIP(r),
	})
	jsonOK(w, map[string]any{"ok": true})
}

func (h *QueryAccessAdminHandler) queryAccessRuleAuditDetails(ctx context.Context, rule model.QueryAccessRule, expiresAt time.Time) map[string]any {
	details := map[string]any{
		"subject_type":     rule.SubjectType,
		"subject_id":       rule.SubjectID,
		"effect":           rule.Effect,
		"connection_id":    rule.ConnectionID,
		"database_pattern": rule.DatabasePattern,
		"table_pattern":    rule.TablePattern,
	}
	if !expiresAt.IsZero() {
		details["expires_at"] = expiresAt
	} else if rule.ExpiresAt != nil {
		details["expires_at"] = rule.ExpiresAt
	}
	if name := h.queryAccessSubjectName(ctx, rule.SubjectType, rule.SubjectID); name != "" {
		details["subject_name"] = name
	}
	if h.dbConns != nil {
		conn, err := h.dbConns.GetAnyByID(ctx, rule.ConnectionID)
		if err == nil && conn != nil {
			addAuditConnectionDetails(details, conn)
		}
	}
	return details
}

func (h *QueryAccessAdminHandler) queryAccessSubjectName(ctx context.Context, subjectType model.QueryAccessSubjectType, subjectID uint64) string {
	switch subjectType {
	case model.QueryAccessSubjectTypeUser:
		if h.users == nil {
			return ""
		}
		user, err := h.users.GetByID(ctx, subjectID)
		if err == nil && user != nil {
			return user.Username
		}
	case model.QueryAccessSubjectTypeAuthGroup:
		if h.auths == nil {
			return ""
		}
		groups, err := h.auths.List(ctx)
		if err != nil {
			return ""
		}
		for _, group := range groups {
			if group.ID == subjectID {
				if strings.TrimSpace(group.Name) != "" {
					return group.Name
				}
				return group.GroupKey
			}
		}
	}
	return ""
}

func (h *QueryAccessAdminHandler) validateSubjectDBScope(ctx context.Context, subjectType model.QueryAccessSubjectType, subjectID, connectionID uint64) error {
	if subjectID == 0 || connectionID == 0 {
		return errInvalidQueryAccessRule("subject_id and connection_id are required")
	}
	switch subjectType {
	case model.QueryAccessSubjectTypeUser:
		user, err := h.users.GetByID(ctx, subjectID)
		if err != nil {
			return err
		}
		if user == nil {
			return errInvalidQueryAccessRule("user not found")
		}
		ids, err := h.users.GetEffectiveDBConnectionIDs(ctx, subjectID)
		if err != nil {
			return err
		}
		if !containsUint64(ids, connectionID) {
			return errInvalidQueryAccessRule("subject does not have DB Scope for this connection")
		}
		return nil
	case model.QueryAccessSubjectTypeAuthGroup:
		groups, err := h.auths.List(ctx)
		if err != nil {
			return err
		}
		found := false
		allPermissions := false
		for _, group := range groups {
			if group.ID == subjectID {
				found = true
				allPermissions = group.IsAllPermissions
				break
			}
		}
		if !found {
			return errInvalidQueryAccessRule("auth group not found")
		}
		if allPermissions {
			return nil
		}
		ids, err := h.auths.ListDBConnectionIDs(ctx, subjectID)
		if err != nil {
			return err
		}
		if !containsUint64(ids, connectionID) {
			return errInvalidQueryAccessRule("subject does not have DB Scope for this connection")
		}
		return nil
	default:
		return errInvalidQueryAccessRule("subject_type must be user or auth_group")
	}
}

type errInvalidQueryAccessRule string

func (e errInvalidQueryAccessRule) Error() string {
	return string(e)
}

func containsUint64(values []uint64, target uint64) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
