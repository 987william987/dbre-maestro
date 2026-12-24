package handler

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/pool"
	"github.com/dbre-maestro/maestro/internal/repository"
	"github.com/dbre-maestro/maestro/internal/sessionmanagement"
	"github.com/go-chi/chi/v5"
)

type sessionTargetRequest struct {
	ConnectionID uint64 `json:"connection_id"`
	Mode         string `json:"mode"`
	Region       string `json:"region"`
	ClusterID    string `json:"cluster_id"`
	NodeID       string `json:"node_id"`
	Host         string `json:"host"`
	Port         uint16 `json:"port"`
}

type sessionIdentityRequest struct {
	User         string `json:"user"`
	Database     string `json:"database"`
	Client       string `json:"client"`
	QueryHash    string `json:"query_hash"`
	BackendStart string `json:"backend_start"`
}

type sessionActionRequest struct {
	sessionTargetRequest
	Expected sessionIdentityRequest `json:"expected"`
}

func (h *SessionManagementHandler) Connections(w http.ResponseWriter, r *http.Request) {
	items, err := listAccessibleConnections(r.Context(), h.connections, h.users, middleware.UserIDFromCtx(r.Context()))
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "load accessible connections failed")
		return
	}
	result := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if item.DBType != "mysql" && item.DBType != "postgres" && item.DBType != "postgresql" && item.DBType != "redis" {
			continue
		}
		result = append(result, map[string]any{"id": item.ID, "name": item.Name, "db_type": item.DBType, "operations_configured": hasConfiguredCredentialRole(item.Credentials, model.DBCredentialRoleOperations)})
	}
	jsonOK(w, map[string]any{"items": result})
}

func (h *SessionManagementHandler) Sessions(w http.ResponseWriter, r *http.Request) {
	var req sessionTargetRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		jsonErr(w, http.StatusBadRequest, "request body must contain exactly one JSON object")
		return
	}
	conn, ok := h.loadScopedConnection(w, r, req.ConnectionID)
	if !ok {
		return
	}
	resolved, password, ok := h.resolveTarget(w, r, conn, req, false)
	if !ok {
		return
	}
	result, err := sessionmanagement.ListSessions(r.Context(), resolved, password)
	if err != nil {
		// The response stays generic; the cause (network, auth, privilege) is only visible here.
		writeSessionTargetError(w, conn, err, "read database sessions failed")
		return
	}
	jsonOK(w, result)
}

type SessionManagementHandler struct {
	connections *repository.DBConnectionRepo
	users       *repository.UserRepo
	settings    *repository.SettingsRepo
	topology    *sessionmanagement.Service
	audit       *repository.AuditRepo
	previews    *sessionmanagement.PreviewStore
	loopJobs    *repository.SessionLoopJobRepo
}

func NewSessionManagementHandler(connections *repository.DBConnectionRepo, users *repository.UserRepo, settings *repository.SettingsRepo, topology *sessionmanagement.Service, audit *repository.AuditRepo, loopJobs *repository.SessionLoopJobRepo) *SessionManagementHandler {
	return &SessionManagementHandler{connections: connections, users: users, settings: settings, topology: topology, audit: audit, previews: sessionmanagement.NewPreviewStore(), loopJobs: loopJobs}
}

func (h *SessionManagementHandler) CancelSession(w http.ResponseWriter, r *http.Request) {
	h.signalSession(w, r, "cancel")
}
func (h *SessionManagementHandler) TerminateSession(w http.ResponseWriter, r *http.Request) {
	h.signalSession(w, r, "terminate")
}

func (h *SessionManagementHandler) signalSession(w http.ResponseWriter, r *http.Request, action string) {
	startedAt := time.Now()
	var targetSnapshotResolve, sessionRevalidate, signalDuration, auditDuration time.Duration
	var poolHit bool
	outcome := "failed"
	defer func() {
		slog.Info("session management: signal completed", "action", action,
			"target_snapshot_resolve_ms", targetSnapshotResolve.Milliseconds(), "session_revalidate_ms", sessionRevalidate.Milliseconds(),
			"signal_ms", signalDuration.Milliseconds(), "audit_ms", auditDuration.Milliseconds(),
			"pool_hit", poolHit, "outcome", outcome, "total_duration_ms", time.Since(startedAt).Milliseconds())
	}()
	sessionID := strings.TrimSpace(chi.URLParam(r, "id"))
	if sessionID == "" {
		jsonErr(w, http.StatusBadRequest, "session id is required")
		return
	}
	var req sessionActionRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		jsonErr(w, http.StatusBadRequest, "request body must contain exactly one JSON object")
		return
	}
	conn, ok := h.loadScopedConnection(w, r, req.ConnectionID)
	if !ok {
		return
	}
	targetStartedAt := time.Now()
	resolved, password, ok := h.resolveTarget(w, r, conn, req.sessionTargetRequest, true)
	targetSnapshotResolve = time.Since(targetStartedAt)
	if !ok {
		return
	}
	audit := func(current *sessionmanagement.Session, result, reason string) {
		auditStartedAt := time.Now()
		h.auditSignal(r, conn, resolved, sessionID, action, current, result, reason, startedAt)
		auditDuration += time.Since(auditStartedAt)
	}
	if strings.EqualFold(conn.DBType, "redis") && action == "cancel" {
		outcome = "rejected"
		audit(nil, "rejected", "unsupported action")
		jsonErr(w, http.StatusUnprocessableEntity, "Redis sessions only support disconnect")
		return
	}
	sessionStartedAt := time.Now()
	var result sessionmanagement.SessionResult
	var sqlDB *sql.DB
	var err error
	if strings.EqualFold(conn.DBType, "redis") {
		result, err = sessionmanagement.ListSessions(r.Context(), resolved, password)
	} else {
		var stats pool.CredentialPoolStats
		sqlDB, stats, err = sessionmanagement.OperationsDB(r.Context(), conn.ID, resolved, password)
		poolHit = stats.Hit
		if err == nil {
			result, err = sessionmanagement.ListSQLSessions(r.Context(), sqlDB, resolved)
		}
	}
	sessionRevalidate = time.Since(sessionStartedAt)
	if err != nil {
		audit(nil, "failed", "revalidation failed")
		writeSessionTargetError(w, conn, err, "revalidate database session failed")
		return
	}
	current := findSession(result.Items, sessionID)
	if current == nil || !sessionIdentityMatches(*current, req.Expected) {
		outcome = "skipped"
		audit(current, "skipped", "stale session identity")
		jsonErr(w, http.StatusConflict, "session changed or no longer exists")
		return
	}
	if current.Protected {
		outcome = "rejected"
		audit(current, "rejected", current.ProtectedReason)
		jsonErr(w, http.StatusForbidden, "protected sessions cannot be modified")
		return
	}
	signalStartedAt := time.Now()
	if sqlDB != nil {
		err = sessionmanagement.SignalSQLSession(r.Context(), sqlDB, resolved, sessionID, action)
	} else {
		err = sessionmanagement.SignalSession(r.Context(), resolved, password, sessionID, action)
	}
	signalDuration = time.Since(signalStartedAt)
	if err != nil {
		if status, message, ended, ok := sessionSignalRefusal(err); ok {
			if ended {
				outcome = "skipped"
				audit(current, "skipped", "session already ended")
			} else {
				audit(current, "failed", "database refused the signal")
			}
			jsonErr(w, status, message)
			return
		}
		audit(current, "failed", "database signal failed")
		writeSessionTargetError(w, conn, err, "database session action failed")
		return
	}
	audit(current, "succeeded", "")
	outcome = "succeeded"
	jsonOK(w, map[string]any{"ok": true})
}

func (h *SessionManagementHandler) resolveTarget(w http.ResponseWriter, r *http.Request, conn *model.DBConnection, req sessionTargetRequest, _ bool) (*model.DBConnection, string, bool) {
	resolved, password, err := h.connections.ResolveCredential(conn, model.DBCredentialRoleOperations)
	if err != nil {
		jsonErr(w, http.StatusUnprocessableEntity, "operations credential is not configured")
		return nil, "", false
	}
	switch strings.ToLower(strings.TrimSpace(req.Mode)) {
	case "aws":
		settings, err := h.settings.Get(r.Context())
		if err != nil {
			jsonErr(w, http.StatusInternalServerError, "load AWS regions failed")
			return nil, "", false
		}
		var node *sessionmanagement.Node
		node, err = h.topology.ResolveOwnedNode(r.Context(), conn, settings.DBMetadataInventoryRegions, req.Region, req.ClusterID, req.NodeID)
		if errors.Is(err, sessionmanagement.ErrTargetNotOwned) {
			jsonErr(w, http.StatusForbidden, "AWS target is not owned by DB connection")
			return nil, "", false
		}
		if err != nil {
			jsonErr(w, http.StatusBadGateway, "load live AWS topology failed")
			return nil, "", false
		}
		resolved.Host, resolved.Port = node.Host, node.Port
	case "manual":
		if _, err := h.topology.ValidateManualTarget(r.Context(), req.Host, req.Port); err != nil {
			jsonErr(w, http.StatusUnprocessableEntity, "manual target is not allowed")
			return nil, "", false
		}
		resolved.Host, resolved.Port = strings.TrimSpace(req.Host), req.Port
	default:
		jsonErr(w, http.StatusUnprocessableEntity, "mode must be aws or manual")
		return nil, "", false
	}
	return resolved, password, true
}

func findSession(items []sessionmanagement.Session, id string) *sessionmanagement.Session {
	for i := range items {
		if items[i].ID == id {
			return &items[i]
		}
	}
	return nil
}
func sessionIdentityMatches(current sessionmanagement.Session, expected sessionIdentityRequest) bool {
	return expected.QueryHash != "" && current.User == expected.User && current.Database == expected.Database && current.Client == expected.Client && current.QueryHash == expected.QueryHash && current.BackendStart == expected.BackendStart
}

func sessionSignalAuditDetails(conn, target *model.DBConnection, sessionID string, current *sessionmanagement.Session, result, reason string, duration time.Duration) map[string]any {
	details := map[string]any{"engine": conn.DBType, "target_host": target.Host, "target_port": target.Port, "session_id": sessionID, "result": result, "reason": reason, "duration_ms": duration.Milliseconds()}
	if current != nil {
		details["db_user"] = current.User
		details["database"] = current.Database
		details["client"] = current.Client
		details["query_hash"] = current.QueryHash
		details["backend_start"] = current.BackendStart
		details["query_shape"] = sessionmanagement.SanitizeSQLShape(current.Query)
	}
	return details
}

func (h *SessionManagementHandler) auditSignal(r *http.Request, conn, target *model.DBConnection, sessionID, action string, current *sessionmanagement.Session, result, reason string, startedAt time.Time) {
	if h.audit == nil {
		return
	}
	actorID := middleware.UserIDFromCtx(r.Context())
	err := h.audit.Log(r.Context(), repository.AuditEntry{ActorID: &actorID, ActorName: middleware.UsernameFromCtx(r.Context()), ActionType: "db_session_" + action, ResourceType: "db_connection", ResourceID: &conn.ID, IPAddress: clientIP(r), Details: sessionSignalAuditDetails(conn, target, sessionID, current, result, reason, time.Since(startedAt))})
	if err != nil {
		slog.Warn("session management audit failed", "connection_id", conn.ID, "action", action, "err", err)
	}
}

func (h *SessionManagementHandler) AWSClusters(w http.ResponseWriter, r *http.Request) {
	conn, regions, ok := h.scopedConnection(w, r)
	if !ok {
		return
	}
	var items []sessionmanagement.Cluster
	var err error
	if r.URL.Query().Get("refresh") == "true" {
		items, err = h.topology.RefreshOwnedClusters(r.Context(), conn, regions)
	} else {
		items, err = h.topology.OwnedClusters(r.Context(), conn, regions)
	}
	if err != nil {
		jsonErr(w, http.StatusBadGateway, "load live AWS clusters failed")
		return
	}
	jsonOK(w, map[string]any{"items": items})
}

func (h *SessionManagementHandler) AWSTopology(w http.ResponseWriter, r *http.Request) {
	conn, regions, ok := h.scopedConnection(w, r)
	if !ok {
		return
	}
	cluster, err := h.topology.OwnedTopology(r.Context(), conn, regions, r.URL.Query().Get("region"), r.URL.Query().Get("cluster_id"))
	if errors.Is(err, sessionmanagement.ErrTargetNotOwned) {
		jsonErr(w, http.StatusForbidden, "AWS target is not owned by DB connection")
		return
	}
	if err != nil {
		jsonErr(w, http.StatusBadGateway, "load live AWS topology failed")
		return
	}
	jsonOK(w, cluster)
}

func (h *SessionManagementHandler) scopedConnection(w http.ResponseWriter, r *http.Request) (*model.DBConnection, []string, bool) {
	id, err := strconv.ParseUint(strings.TrimSpace(r.URL.Query().Get("connection_id")), 10, 64)
	if err != nil || id == 0 {
		jsonErr(w, http.StatusBadRequest, "connection_id is required")
		return nil, nil, false
	}
	conn, ok := h.loadScopedConnection(w, r, id)
	if !ok {
		return nil, nil, false
	}
	settings, err := h.settings.Get(r.Context())
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "load AWS regions failed")
		return nil, nil, false
	}
	if len(settings.DBMetadataInventoryRegions) == 0 {
		jsonErr(w, http.StatusUnprocessableEntity, "no AWS regions configured")
		return nil, nil, false
	}
	return conn, settings.DBMetadataInventoryRegions, true
}

func (h *SessionManagementHandler) loadScopedConnection(w http.ResponseWriter, r *http.Request, id uint64) (*model.DBConnection, bool) {
	if id == 0 {
		jsonErr(w, http.StatusBadRequest, "connection_id is required")
		return nil, false
	}
	ids, err := h.users.GetEffectiveDBConnectionIDs(r.Context(), middleware.UserIDFromCtx(r.Context()))
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "db scope check failed")
		return nil, false
	}
	if !containsUint64(ids, id) {
		jsonErr(w, http.StatusForbidden, "DB connection is outside current scope")
		return nil, false
	}
	conn, err := h.connections.GetByID(r.Context(), id)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "load DB connection failed")
		return nil, false
	}
	if conn == nil {
		jsonErr(w, http.StatusNotFound, "DB connection not found")
		return nil, false
	}
	return conn, true
}

// writeSessionTargetError answers a failure reading or signalling sessions on the target: the connection
// problem when that is the cause, what the database refused, otherwise a server error with the cause logged.
func writeSessionTargetError(w http.ResponseWriter, conn *model.DBConnection, err error, fallback string) {
	if writeConnectFailure(w, conn, model.DBCredentialRoleOperations, err) {
		return
	}
	if status, message, ok := targetRefusal(err); ok {
		jsonErr(w, status, message)
		return
	}
	slog.Warn(fallback, "connection_id", conn.ID, "err", err)
	jsonErr(w, http.StatusInternalServerError, fallback)
}
