package handler

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	_ "time/tzdata"

	"github.com/dbre-maestro/maestro/internal/dataarchive"
	"github.com/dbre-maestro/maestro/internal/job"
	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/onlineddl"
	"github.com/dbre-maestro/maestro/internal/repository"
)

type SettingsHandler struct {
	settings             *repository.SettingsRepo
	users                *repository.UserRepo
	auths                *repository.AuthGroupRepo
	dbConns              *repository.DBConnectionRepo
	audit                *repository.AuditRepo
	appEnv               string
	larkCallbackReloader settingsRuntimeReloader
	onlineDDLAdapters    map[string]onlineddl.Adapter
	ptArchiverPath       string
	// Versions baked into the image; see toolReadiness.
	bundledGhostVersion          string
	bundledPerconaToolkitVersion string
	toolReadinessOnce            sync.Once
	toolReadinessValue           settingsToolReadiness
}

type settingsToolReadiness struct {
	onlineDDL   map[string]onlineDDLToolReadiness
	dataArchive dataarchive.Readiness
}

type SettingsHandlerOption func(*SettingsHandler)

type onlineDDLToolReadiness struct {
	Available bool   `json:"available"`
	Version   string `json:"version,omitempty"`
}

type settingsResponse struct {
	*model.PlatformSettings
	OnlineDDLTools  map[string]onlineDDLToolReadiness `json:"online_ddl_tools"`
	DataArchiveTool dataarchive.Readiness             `json:"data_archive_tool"`
}

type settingsRuntimeReloader interface {
	Reload(context.Context) error
}

func WithSettingsHandlerAppEnv(appEnv string) SettingsHandlerOption {
	return func(h *SettingsHandler) {
		h.appEnv = strings.TrimSpace(appEnv)
	}
}

func WithSettingsHandlerLarkCallbackReloader(reloader settingsRuntimeReloader) SettingsHandlerOption {
	return func(h *SettingsHandler) {
		h.larkCallbackReloader = reloader
	}
}

func WithSettingsHandlerOnlineDDLAdapters(adapters map[string]onlineddl.Adapter) SettingsHandlerOption {
	return func(h *SettingsHandler) { h.onlineDDLAdapters = adapters }
}

func WithSettingsHandlerPTArchiverPath(path string) SettingsHandlerOption {
	return func(h *SettingsHandler) { h.ptArchiverPath = path }
}

// WithSettingsHandlerBundledToolVersions tells the handler which gh-ost and
// Percona Toolkit versions the image ships. The image build installs exactly
// these and checks they run, so the handler reports them without starting the
// tools.
func WithSettingsHandlerBundledToolVersions(ghost, perconaToolkit string) SettingsHandlerOption {
	return func(h *SettingsHandler) {
		h.bundledGhostVersion = ghost
		h.bundledPerconaToolkitVersion = perconaToolkit
	}
}

func normalizeOIDCScopes(scopes []string) []string {
	next := make([]string, 0, len(scopes))
	seen := map[string]struct{}{}
	for _, scope := range scopes {
		value := strings.TrimSpace(scope)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		next = append(next, value)
	}
	if len(next) == 0 {
		return []string{"openid", "profile", "email", "dbre"}
	}
	return next
}

func normalizeLarkCardCallbackMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "long_connection":
		return "long_connection"
	default:
		return "http"
	}
}

func NewSettingsHandler(settings *repository.SettingsRepo, users *repository.UserRepo, auths *repository.AuthGroupRepo, dbConns *repository.DBConnectionRepo, audit *repository.AuditRepo, opts ...SettingsHandlerOption) *SettingsHandler {
	h := &SettingsHandler{
		settings: settings,
		users:    users,
		auths:    auths,
		dbConns:  dbConns,
		audit:    audit,
	}
	for _, opt := range opts {
		opt(h)
	}
	return h
}

func (h *SettingsHandler) Get(w http.ResponseWriter, r *http.Request) {
	settings, err := h.settings.Get(r.Context())
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "load settings failed")
		return
	}
	h.writeSettingsResponse(w, r.Context(), settings)
}

func (h *SettingsHandler) writeSettingsResponse(w http.ResponseWriter, ctx context.Context, settings *model.PlatformSettings) {
	settings.AppEnv = h.appEnv
	// A secret is never sent back, only whether one is stored. A save request carries the secrets just typed;
	// they must not come back in its answer either.
	settings.LarkAppSecret = ""
	settings.LarkCardVerificationToken = ""
	settings.SSOOIDCClientSecret = ""
	settings.SSOCloudflareClientSecret = ""
	readiness := h.toolReadiness(ctx)
	jsonOK(w, settingsResponse{
		PlatformSettings: settings,
		OnlineDDLTools:   readiness.onlineDDL,
		DataArchiveTool:  readiness.dataArchive,
	})
}

// toolReadiness reports which external tools are usable and their versions.
// The tools are part of the image and cannot change while the process runs, so
// this is worked out once. Inside the image the versions come from the build;
// only a process running outside it (local development) has to start the tools
// to find out, and it does so a single time.
func (h *SettingsHandler) toolReadiness(ctx context.Context) settingsToolReadiness {
	h.toolReadinessOnce.Do(func() {
		// The answer is kept for the life of the process, so it must not
		// depend on whether the first caller's request gets cancelled.
		probeCtx := context.WithoutCancel(ctx)
		bundled := map[string]string{onlineddl.ModeGhost: h.bundledGhostVersion, onlineddl.ModePTOSC: h.bundledPerconaToolkitVersion}
		toProbe := map[string]onlineddl.Adapter{}
		known := map[string]onlineDDLToolReadiness{}
		for mode, adapter := range h.onlineDDLAdapters {
			if adapter != nil && bundled[mode] != "" {
				known[mode] = onlineDDLToolReadiness{Available: true, Version: bundled[mode]}
				continue
			}
			toProbe[mode] = adapter
		}
		tools := onlineDDLReadiness(probeCtx, toProbe)
		for mode, readiness := range known {
			tools[mode] = readiness
		}

		dataArchive := dataarchive.KnownReadiness(h.bundledPerconaToolkitVersion)(probeCtx, h.ptArchiverPath)
		h.toolReadinessValue = settingsToolReadiness{onlineDDL: tools, dataArchive: dataArchive}
	})
	return h.toolReadinessValue
}

func onlineDDLReadiness(ctx context.Context, adapters map[string]onlineddl.Adapter) map[string]onlineDDLToolReadiness {
	tools := map[string]onlineDDLToolReadiness{}
	for _, mode := range []string{onlineddl.ModeGhost, onlineddl.ModePTOSC} {
		adapter := adapters[mode]
		if adapter == nil {
			tools[mode] = onlineDDLToolReadiness{}
			continue
		}
		version, versionErr := adapter.Version(ctx)
		tools[mode] = onlineDDLToolReadiness{Available: versionErr == nil, Version: canonicalOnlineDDLToolVersion(mode, version)}
	}
	return tools
}

func (h *SettingsHandler) ListDBConnections(w http.ResponseWriter, r *http.Request) {
	connections, err := h.dbConns.List(r.Context())
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "list db connections failed")
		return
	}

	type item struct {
		ID     uint64 `json:"id"`
		Name   string `json:"name"`
		DBType string `json:"db_type"`
		Host   string `json:"host"`
		Port   uint16 `json:"port"`
	}

	items := make([]item, 0, len(connections))
	for _, connection := range connections {
		items = append(items, item{
			ID:     connection.ID,
			Name:   connection.Name,
			DBType: connection.DBType,
			Host:   connection.Host,
			Port:   connection.Port,
		})
	}

	jsonOK(w, map[string]any{
		"connections": items,
	})
}

func (h *SettingsHandler) ListUsers(w http.ResponseWriter, r *http.Request) {
	users, err := h.users.List(r.Context())
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "list settings users failed")
		return
	}
	type item struct {
		ID       uint64 `json:"id"`
		Username string `json:"username"`
	}
	items := make([]item, 0, len(users))
	for _, user := range users {
		if user.IsActive {
			items = append(items, item{ID: user.ID, Username: user.Username})
		}
	}
	jsonOK(w, map[string]any{"users": items})
}

func (h *SettingsHandler) ApprovalResolution(w http.ResponseWriter, r *http.Request) {
	settings, err := h.settings.Get(r.Context())
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "load settings failed")
		return
	}
	resolution, err := h.resolveApprovalPolicies(r.Context(), settings.ApprovalPolicies)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "resolve approval policies failed")
		return
	}
	jsonOK(w, map[string]any{"workflows": resolution})
}

func (h *SettingsHandler) ListWorkflowRules(w http.ResponseWriter, r *http.Request) {
	rules, err := h.settings.ListWorkflowRules(r.Context())
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "list workflow rules failed")
		return
	}
	jsonOK(w, map[string]any{"workflow_rules": rules})
}

func (h *SettingsHandler) ReplaceWorkflowRules(w http.ResponseWriter, r *http.Request) {
	var req struct {
		WorkflowRules []model.WorkflowRule `json:"workflow_rules"`
	}
	if err := bindJSON(r, &req); err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if err := h.validateWorkflowRules(r.Context(), req.WorkflowRules); err != nil {
		jsonErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if err := h.settings.ReplaceWorkflowRules(r.Context(), req.WorkflowRules); err != nil {
		jsonErr(w, http.StatusInternalServerError, "replace workflow rules failed")
		return
	}
	actorID := middleware.UserIDFromCtx(r.Context())
	h.audit.Log(r.Context(), repository.AuditEntry{
		ActorID:      &actorID,
		ActorName:    middleware.UsernameFromCtx(r.Context()),
		ActionType:   "workflow_rules_update",
		ResourceType: "settings",
		Details:      map[string]any{"workflow_rules": req.WorkflowRules},
		IPAddress:    clientIP(r),
	})
	jsonOK(w, map[string]any{"workflow_rules": req.WorkflowRules})
}

func (h *SettingsHandler) PreviewWorkflowRule(w http.ResponseWriter, r *http.Request) {
	var req model.WorkflowRule
	if err := bindJSON(r, &req); err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if err := h.validateWorkflowRuleShape(r.Context(), req); err != nil {
		jsonErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	resolution, err := resolveWorkflowWithMatcher(r.Context(), &workflowRulePreviewSettings{rule: req}, h.users, req.TicketType, req.DBConnectionID, req.ExportSensitivity)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "preview workflow rule failed")
		return
	}
	jsonOK(w, map[string]any{"workflow_resolution": resolution})
}

func (h *SettingsHandler) PreviewWorkflowRules(w http.ResponseWriter, r *http.Request) {
	var req struct {
		WorkflowRules []model.WorkflowRule `json:"workflow_rules"`
	}
	if err := bindJSON(r, &req); err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	rules := withWorkflowPreviewIDs(req.WorkflowRules)
	previews := make([]model.WorkflowRulePreview, 0, len(rules))
	matcher := &workflowRuleSetPreviewSettings{rules: rules}
	// Rules mostly name the same groups and permissions; ask about each once.
	directory := newRequestWorkflowUserDirectory(h.users)
	userIDSet := map[uint64]struct{}{}
	for _, rule := range rules {
		resolution, err := resolveWorkflowWithDirectory(r.Context(), &workflowRulePreviewSettings{rule: rule}, directory, rule.TicketType, rule.DBConnectionID, rule.ExportSensitivity)
		if err != nil {
			jsonErr(w, http.StatusInternalServerError, "preview workflow rule failed")
			return
		}
		if resolution == nil {
			resolution = &model.WorkflowResolution{TicketType: rule.TicketType, DBConnectionID: rule.DBConnectionID, ExportSensitivity: rule.ExportSensitivity}
		}
		selected, err := matcher.MatchWorkflowRule(r.Context(), rule.TicketType, rule.DBConnectionID, rule.ExportSensitivity)
		if err != nil {
			jsonErr(w, http.StatusInternalServerError, "preview workflow rule conflicts failed")
			return
		}
		for _, ids := range [][]uint64{resolution.ApprovalUserIDs, resolution.ExecutorUserIDs, resolution.AdminUserIDs} {
			for _, id := range ids {
				userIDSet[id] = struct{}{}
			}
		}
		preview := model.WorkflowRulePreview{
			Rule:              rule,
			Resolution:        *resolution,
			Effective:         rule.Enabled && selected != nil && selected.ID == rule.ID,
			ConflictRuleIDs:   []uint64{},
			ConflictRuleNames: []string{},
		}
		if rule.Enabled && selected != nil && selected.ID != rule.ID {
			preview.ShadowedByRuleID = &selected.ID
			preview.ShadowedByRuleName = selected.RuleName
		}
		for _, other := range rules {
			if other.ID == rule.ID || !other.Enabled || !rule.Enabled {
				continue
			}
			if workflowRulesConflict(rule, other) {
				preview.ConflictRuleIDs = append(preview.ConflictRuleIDs, other.ID)
				preview.ConflictRuleNames = append(preview.ConflictRuleNames, other.RuleName)
			}
		}
		previews = append(previews, preview)
	}
	// One lookup names the users of every rule.
	names := h.workflowRulePreviewUserIndex(r.Context(), sortedUint64Keys(userIDSet))
	for i := range previews {
		previews[i].ApprovalUsers = workflowRulePreviewUsersFrom(names, previews[i].Resolution.ApprovalUserIDs)
		previews[i].ExecutorUsers = workflowRulePreviewUsersFrom(names, previews[i].Resolution.ExecutorUserIDs)
		previews[i].AdminUsers = workflowRulePreviewUsersFrom(names, previews[i].Resolution.AdminUserIDs)
	}
	jsonOK(w, map[string]any{"previews": previews})
}

func (h *SettingsHandler) SimulateWorkflowRule(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TicketType        model.TicketType `json:"ticket_type"`
		DBConnectionID    *uint64          `json:"db_connection_id"`
		ExportSensitivity *string          `json:"export_sensitivity"`
	}
	if err := bindJSON(r, &req); err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.TicketType == "" {
		jsonErr(w, http.StatusUnprocessableEntity, "ticket_type is required")
		return
	}
	if req.TicketType == model.TicketTypeSQLExport {
		if req.ExportSensitivity == nil || (*req.ExportSensitivity != "normal" && *req.ExportSensitivity != "sensitive") {
			jsonErr(w, http.StatusUnprocessableEntity, "sql_export simulation requires export_sensitivity normal or sensitive")
			return
		}
	} else {
		req.ExportSensitivity = nil
	}
	resolution, err := resolveWorkflow(r.Context(), h.settings, h.users, req.TicketType, req.DBConnectionID, req.ExportSensitivity)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "simulate workflow rule failed")
		return
	}
	jsonOK(w, map[string]any{"workflow_resolution": resolution})
}

// workflowRulePreviewUserIndex loads the given users once, keyed by id.
func (h *SettingsHandler) workflowRulePreviewUserIndex(ctx context.Context, userIDs []uint64) map[uint64]model.WorkflowRuleUser {
	index := map[uint64]model.WorkflowRuleUser{}
	for _, user := range h.workflowRulePreviewUsers(ctx, userIDs) {
		index[user.ID] = user
	}
	return index
}

// workflowRulePreviewUsersFrom picks userIDs out of the index, ordered by id
// and skipping unknown ids, which is what a direct lookup returns.
func workflowRulePreviewUsersFrom(index map[uint64]model.WorkflowRuleUser, userIDs []uint64) []model.WorkflowRuleUser {
	ids := slices.Clone(userIDs)
	slices.Sort(ids)
	items := make([]model.WorkflowRuleUser, 0, len(ids))
	for _, id := range slices.Compact(ids) {
		if user, ok := index[id]; ok {
			items = append(items, user)
		}
	}
	return items
}

func (h *SettingsHandler) workflowRulePreviewUsers(ctx context.Context, userIDs []uint64) []model.WorkflowRuleUser {
	if h.users == nil || len(userIDs) == 0 {
		return []model.WorkflowRuleUser{}
	}
	users, err := h.users.ListByIDs(ctx, userIDs)
	if err != nil {
		return []model.WorkflowRuleUser{}
	}
	items := make([]model.WorkflowRuleUser, 0, len(users))
	for _, user := range users {
		items = append(items, model.WorkflowRuleUser{ID: user.ID, Username: user.Username})
	}
	return items
}

func (h *SettingsHandler) Patch(w http.ResponseWriter, r *http.Request) {
	var req model.PlatformSettings
	if err := bindJSON(r, &req); err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	currentSettings, err := h.settings.Get(r.Context())
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "load settings failed")
		return
	}
	// Fields an environment variable sets are read-only on the page: take them as the environment has them
	// (for validation), whatever the request carried. The repository does not store them.
	keepEnvLockedSettings(&req, currentSettings)

	for _, userID := range append([]uint64{}, req.SensitiveExportReviewerUserIDs...) {
		if err := h.validateUserExists(r, userID); err != nil {
			jsonErr(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
	}
	for _, userID := range append([]uint64{}, req.SensitiveQueryAccessReviewerUserIDs...) {
		if err := h.validateUserExists(r, userID); err != nil {
			jsonErr(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
	}
	larkSecretConfigured, larkSecretRequired := resolveSecretState(req.LarkAppID, req.LarkAppSecret, req.LarkAppSecretConfigured, currentSettings.LarkAppSecretConfigured)
	req.LarkAppSecretConfigured = larkSecretConfigured
	if larkSecretRequired {
		jsonErr(w, http.StatusUnprocessableEntity, "lark_app_secret is required when configuring lark for the first time")
		return
	}
	req.LarkCardCallbackMode = normalizeLarkCardCallbackMode(req.LarkCardCallbackMode)
	larkCardTokenConfigured, larkCardTokenRequired := resolveSecretState(
		req.LarkAppID,
		req.LarkCardVerificationToken,
		req.LarkCardVerificationTokenConfigured,
		currentSettings.LarkCardVerificationTokenConfigured,
	)
	req.LarkCardVerificationTokenConfigured = larkCardTokenConfigured
	if req.LarkInteractiveCardsEnabled && strings.TrimSpace(req.LarkAppID) == "" {
		jsonErr(w, http.StatusUnprocessableEntity, "lark_app_id is required when lark interactive cards are enabled")
		return
	}
	if req.LarkInteractiveCardsEnabled && !req.LarkAppSecretConfigured {
		jsonErr(w, http.StatusUnprocessableEntity, "lark_app_secret is required when lark interactive cards are enabled")
		return
	}
	if req.LarkInteractiveCardsEnabled && req.LarkCardCallbackMode == "http" && !req.LarkCardVerificationTokenConfigured {
		jsonErr(w, http.StatusUnprocessableEntity, "lark_card_verification_token is required when lark interactive cards are enabled")
		return
	}
	if req.LarkInteractiveCardsEnabled && req.LarkCardCallbackMode == "http" && larkCardTokenRequired {
		jsonErr(w, http.StatusUnprocessableEntity, "lark_card_verification_token is required when configuring lark interactive cards for the first time")
		return
	}
	req.LarkOAuthSite = normalizeLarkOAuthSite(req.LarkOAuthSite)
	req.LarkOAuthRedirectURL = strings.TrimSpace(req.LarkOAuthRedirectURL)
	if req.LarkOAuthEnabled && strings.TrimSpace(req.LarkAppID) == "" {
		jsonErr(w, http.StatusUnprocessableEntity, "lark_app_id is required when lark oauth login is enabled")
		return
	}
	if req.LarkOAuthEnabled && !req.LarkAppSecretConfigured {
		jsonErr(w, http.StatusUnprocessableEntity, "lark_app_secret is required when lark oauth login is enabled")
		return
	}
	if req.LarkOAuthEnabled && req.LarkOAuthRedirectURL == "" {
		jsonErr(w, http.StatusUnprocessableEntity, "lark_oauth_redirect_url is required when lark oauth login is enabled")
		return
	}
	cloudflareSecretConfigured, cloudflareSecretRequired := resolveSecretState(req.SSOCloudflareClientID, req.SSOCloudflareClientSecret, req.SSOCloudflareClientSecretConfigured, currentSettings.SSOCloudflareClientSecretConfigured)
	req.SSOCloudflareClientSecretConfigured = cloudflareSecretConfigured
	req.SSOCloudflareDisplayName = strings.TrimSpace(req.SSOCloudflareDisplayName)
	if req.SSOCloudflareDisplayName == "" {
		req.SSOCloudflareDisplayName = "Cloudflare"
	}
	req.SSOCloudflareIssuerURL = strings.TrimRight(strings.TrimSpace(req.SSOCloudflareIssuerURL), "/")
	req.SSOCloudflareClientID = strings.TrimSpace(req.SSOCloudflareClientID)
	req.SSOCloudflareRedirectURL = strings.TrimSpace(req.SSOCloudflareRedirectURL)
	if req.SSOCloudflareEnabled {
		switch {
		case req.SSOCloudflareIssuerURL == "":
			jsonErr(w, http.StatusUnprocessableEntity, "sso_cloudflare_issuer_url is required when cloudflare login is enabled")
			return
		case !strings.HasPrefix(req.SSOCloudflareIssuerURL, "https://"):
			jsonErr(w, http.StatusUnprocessableEntity, "sso_cloudflare_issuer_url must be an https URL")
			return
		case req.SSOCloudflareClientID == "":
			jsonErr(w, http.StatusUnprocessableEntity, "sso_cloudflare_client_id is required when cloudflare login is enabled")
			return
		case cloudflareSecretRequired || !req.SSOCloudflareClientSecretConfigured:
			jsonErr(w, http.StatusUnprocessableEntity, "sso_cloudflare_client_secret is required when cloudflare login is enabled")
			return
		case req.SSOCloudflareRedirectURL == "":
			jsonErr(w, http.StatusUnprocessableEntity, "sso_cloudflare_redirect_url is required when cloudflare login is enabled")
			return
		}
	}
	ssoSecretConfigured, ssoSecretRequired := resolveSecretState(req.SSOOIDCClientID, req.SSOOIDCClientSecret, req.SSOOIDCClientSecretConfigured, currentSettings.SSOOIDCClientSecretConfigured)
	req.SSOOIDCClientSecretConfigured = ssoSecretConfigured
	req.SSOOIDCDisplayName = strings.TrimSpace(req.SSOOIDCDisplayName)
	if req.SSOOIDCDisplayName == "" {
		req.SSOOIDCDisplayName = "Authentik"
	}
	req.SSOOIDCIssuerURL = strings.TrimRight(strings.TrimSpace(req.SSOOIDCIssuerURL), "/")
	req.SSOOIDCClientID = strings.TrimSpace(req.SSOOIDCClientID)
	req.SSOOIDCRedirectURL = strings.TrimSpace(req.SSOOIDCRedirectURL)
	req.SSOOIDCScopes = normalizeOIDCScopes(req.SSOOIDCScopes)
	if req.SSOOIDCEnabled && req.SSOOIDCIssuerURL == "" {
		jsonErr(w, http.StatusUnprocessableEntity, "sso_oidc_issuer_url is required when sso oidc is enabled")
		return
	}
	if req.SSOOIDCEnabled && req.SSOOIDCClientID == "" {
		jsonErr(w, http.StatusUnprocessableEntity, "sso_oidc_client_id is required when sso oidc is enabled")
		return
	}
	if req.SSOOIDCEnabled && !req.SSOOIDCClientSecretConfigured {
		jsonErr(w, http.StatusUnprocessableEntity, "sso_oidc_client_secret is required when sso oidc is enabled")
		return
	}
	if req.SSOOIDCEnabled && ssoSecretRequired {
		jsonErr(w, http.StatusUnprocessableEntity, "sso_oidc_client_secret is required when configuring sso oidc for the first time")
		return
	}
	if req.SSOOIDCEnabled && req.SSOOIDCRedirectURL == "" {
		jsonErr(w, http.StatusUnprocessableEntity, "sso_oidc_redirect_url is required when sso oidc is enabled")
		return
	}
	for _, connectionID := range append([]uint64{}, req.DBMetadataObjectEnabledConnectionIDs...) {
		if err := h.validateConnectionExists(r, connectionID); err != nil {
			jsonErr(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
	}
	for _, connectionID := range append([]uint64{}, req.DBMetadataAccountEnabledConnectionIDs...) {
		conn, err := h.dbConns.GetByID(r.Context(), connectionID)
		if err != nil || conn == nil {
			jsonErr(w, http.StatusUnprocessableEntity, fmt.Sprintf("db connection %d does not exist", connectionID))
			return
		}
		if conn.DBType != "mysql" && conn.DBType != "postgres" {
			jsonErr(w, http.StatusUnprocessableEntity, fmt.Sprintf("db connection %d does not support account scanning", connectionID))
			return
		}
	}
	for _, userID := range append(append(append([]uint64{}, req.WorkflowMultiStepBypassUserIDs...), req.WorkflowSelfReviewBypassUserIDs...), req.WorkflowSelfExecuteBypassUserIDs...) {
		if err := h.validateUserExists(r, userID); err != nil {
			jsonErr(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
	}
	for _, group := range append(append(append([]model.AuthGroup{}, req.WorkflowMultiStepBypassAuthGroups...), req.WorkflowSelfReviewBypassAuthGroups...), req.WorkflowSelfExecuteBypassAuthGroups...) {
		if err := h.validateAuthGroupExists(r, group); err != nil {
			jsonErr(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
	}
	if req.SQLEditorAppTimeoutSeconds <= 0 {
		jsonErr(w, http.StatusUnprocessableEntity, "sql_editor_app_timeout_seconds must be greater than 0")
		return
	}
	if req.SQLEditorAdminAppTimeoutSeconds <= 0 {
		jsonErr(w, http.StatusUnprocessableEntity, "sql_editor_admin_app_timeout_seconds must be greater than 0")
		return
	}
	if req.SQLEditorMaxConcurrentQueriesPerUser <= 0 {
		jsonErr(w, http.StatusUnprocessableEntity, "sql_editor_max_concurrent_queries_per_user must be greater than 0")
		return
	}
	if req.SQLEditorQueriesPerMinutePerUser <= 0 {
		jsonErr(w, http.StatusUnprocessableEntity, "sql_editor_queries_per_minute_per_user must be greater than 0")
		return
	}
	// A client that predates the agent limits does not send them: keep what is stored rather than fail the save.
	if req.SQLEditorMaxConcurrentQueriesPerAgent == 0 {
		req.SQLEditorMaxConcurrentQueriesPerAgent = currentSettings.SQLEditorMaxConcurrentQueriesPerAgent
	}
	if req.SQLEditorQueriesPerMinutePerAgent == 0 {
		req.SQLEditorQueriesPerMinutePerAgent = currentSettings.SQLEditorQueriesPerMinutePerAgent
	}
	if req.AgentUnmaskedRetentionMinutes == 0 {
		req.AgentUnmaskedRetentionMinutes = currentSettings.AgentUnmaskedRetentionMinutes
	}
	if req.AgentUnmaskedRetentionMinutes <= 0 || req.AgentUnmaskedRetentionMinutes > 7*24*60 {
		jsonErr(w, http.StatusUnprocessableEntity, "agent_unmasked_retention_minutes must be between 1 and 10080 (7 days)")
		return
	}
	if req.SQLEditorMaxConcurrentQueriesPerAgent <= 0 {
		jsonErr(w, http.StatusUnprocessableEntity, "sql_editor_max_concurrent_queries_per_agent must be greater than 0")
		return
	}
	if req.SQLEditorQueriesPerMinutePerAgent <= 0 {
		jsonErr(w, http.StatusUnprocessableEntity, "sql_editor_queries_per_minute_per_agent must be greater than 0")
		return
	}
	if req.SQLEditorMySQLMaxExecutionTimeMs <= 0 {
		jsonErr(w, http.StatusUnprocessableEntity, "sql_editor_mysql_max_execution_time_ms must be greater than 0")
		return
	}
	if req.SQLEditorPostgresStatementTimeoutMs <= 0 {
		jsonErr(w, http.StatusUnprocessableEntity, "sql_editor_postgres_statement_timeout_ms must be greater than 0")
		return
	}
	if req.SQLExportAppTimeoutSeconds <= 0 {
		jsonErr(w, http.StatusUnprocessableEntity, "sql_export_app_timeout_seconds must be greater than 0")
		return
	}
	if req.SQLExportMySQLMaxExecutionTimeMs <= 0 {
		jsonErr(w, http.StatusUnprocessableEntity, "sql_export_mysql_max_execution_time_ms must be greater than 0")
		return
	}
	if req.SQLExportPostgresStatementTimeoutMs <= 0 {
		jsonErr(w, http.StatusUnprocessableEntity, "sql_export_postgres_statement_timeout_ms must be greater than 0")
		return
	}
	req.MySQLRollbackEngine = model.NormalizeMySQLRollbackEngine(req.MySQLRollbackEngine)
	req.MySQLRollbackMy2SQLPath = strings.TrimSpace(req.MySQLRollbackMy2SQLPath)
	if req.MySQLRollbackMy2SQLPath == "" {
		req.MySQLRollbackMy2SQLPath = "my2sql"
	}
	if req.MySQLRollbackGenerationTimeoutSeconds <= 0 {
		req.MySQLRollbackGenerationTimeoutSeconds = 30
	}
	if req.MySQLRollbackMaxSQLBytes <= 0 {
		req.MySQLRollbackMaxSQLBytes = 5 * 1024 * 1024
	}
	if req.DDLNativeLockWaitTimeoutSeconds == 0 {
		req.DDLNativeLockWaitTimeoutSeconds = model.DefaultDDLNativeLockWaitTimeoutSeconds
	}
	if req.DDLNativeLockWaitTimeoutSeconds < 1 || req.DDLNativeLockWaitTimeoutSeconds > model.MaxDDLNativeLockWaitTimeoutSeconds {
		jsonErr(w, http.StatusUnprocessableEntity, fmt.Sprintf("ddl_native_lock_wait_timeout_seconds must be between 1 and %d", model.MaxDDLNativeLockWaitTimeoutSeconds))
		return
	}
	if req.DDLNativeLockWaitMaxRetries == 0 {
		req.DDLNativeLockWaitMaxRetries = model.DefaultDDLNativeLockWaitMaxRetries
	}
	if req.DDLNativeLockWaitMaxRetries < 1 || req.DDLNativeLockWaitMaxRetries > model.MaxDDLNativeLockWaitMaxRetries {
		jsonErr(w, http.StatusUnprocessableEntity, fmt.Sprintf("ddl_native_lock_wait_max_retries must be between 1 and %d", model.MaxDDLNativeLockWaitMaxRetries))
		return
	}
	if req.DDLNativePrecheckLongTrxSeconds == 0 {
		req.DDLNativePrecheckLongTrxSeconds = model.DefaultDDLNativePrecheckLongTrxSeconds
	}
	if req.DDLNativePrecheckLongTrxSeconds < 1 || req.DDLNativePrecheckLongTrxSeconds > model.MaxDDLNativePrecheckLongTrxSeconds {
		jsonErr(w, http.StatusUnprocessableEntity, fmt.Sprintf("ddl_native_precheck_long_trx_seconds must be between 1 and %d", model.MaxDDLNativePrecheckLongTrxSeconds))
		return
	}
	if req.DBMetadataInventorySyncIntervalMins <= 0 {
		jsonErr(w, http.StatusUnprocessableEntity, "db_metadata_inventory_sync_interval_minutes must be greater than 0")
		return
	}
	if err := job.ValidateCronExpression(req.DBMetadataInventoryCron); err != nil {
		jsonErr(w, http.StatusUnprocessableEntity, "db_metadata_inventory_cron is invalid: "+err.Error())
		return
	}
	if req.DBMetadataObjectSyncIntervalMins <= 0 {
		jsonErr(w, http.StatusUnprocessableEntity, "db_metadata_object_sync_interval_minutes must be greater than 0")
		return
	}
	if req.DBMetadataPartitionAlertDays == 0 {
		req.DBMetadataPartitionAlertDays = model.DefaultDBMetadataPartitionAlertDays
	}
	if req.DBMetadataPartitionAlertDays < 1 || req.DBMetadataPartitionAlertDays > model.MaxDBMetadataPartitionAlertDays {
		jsonErr(w, http.StatusUnprocessableEntity, fmt.Sprintf("db_metadata_partition_alert_days must be between 1 and %d", model.MaxDBMetadataPartitionAlertDays))
		return
	}
	if req.DBMetadataPartitionSuggestCount == 0 {
		req.DBMetadataPartitionSuggestCount = model.DefaultDBMetadataPartitionSuggestCount
	}
	if req.DBMetadataPartitionSuggestCount < 1 || req.DBMetadataPartitionSuggestCount > model.MaxDBMetadataPartitionSuggestCount {
		jsonErr(w, http.StatusUnprocessableEntity, fmt.Sprintf("db_metadata_partition_suggest_count must be between 1 and %d", model.MaxDBMetadataPartitionSuggestCount))
		return
	}
	if req.DBMetadataSnowflakeEpochMs == 0 {
		req.DBMetadataSnowflakeEpochMs = model.DefaultDBMetadataSnowflakeEpochMs
	}
	if req.DBMetadataSnowflakeEpochMs < 0 {
		jsonErr(w, http.StatusUnprocessableEntity, "db_metadata_snowflake_epoch_ms must be greater than 0")
		return
	}
	if req.DBMetadataSnowflakeShift == 0 {
		req.DBMetadataSnowflakeShift = model.DefaultDBMetadataSnowflakeShift
	}
	if req.DBMetadataSnowflakeShift < 1 || req.DBMetadataSnowflakeShift > model.MaxDBMetadataSnowflakeShift {
		jsonErr(w, http.StatusUnprocessableEntity, fmt.Sprintf("db_metadata_snowflake_shift must be between 1 and %d", model.MaxDBMetadataSnowflakeShift))
		return
	}
	if err := job.ValidateCronExpression(req.DBMetadataObjectCron); err != nil {
		jsonErr(w, http.StatusUnprocessableEntity, "db_metadata_object_cron is invalid: "+err.Error())
		return
	}
	if req.DBMetadataAccountSyncIntervalMins <= 0 {
		jsonErr(w, http.StatusUnprocessableEntity, "db_metadata_account_sync_interval_minutes must be greater than 0")
		return
	}
	if err := job.ValidateCronExpression(req.DBMetadataAccountCron); err != nil {
		jsonErr(w, http.StatusUnprocessableEntity, "db_metadata_account_cron is invalid: "+err.Error())
		return
	}
	if strings.TrimSpace(req.DBMetadataCronTimezone) == "" {
		jsonErr(w, http.StatusUnprocessableEntity, "db_metadata_cron_timezone is required")
		return
	}
	if _, err := time.LoadLocation(strings.TrimSpace(req.DBMetadataCronTimezone)); err != nil {
		jsonErr(w, http.StatusUnprocessableEntity, "db_metadata_cron_timezone is invalid")
		return
	}
	if len(req.ApprovalPolicies) == 0 {
		req.ApprovalPolicies = currentSettings.ApprovalPolicies
	}
	if req.WorkflowRules == nil {
		req.WorkflowRules = currentSettings.WorkflowRules
	}
	if err := h.validateWorkflowRules(r.Context(), req.WorkflowRules); err != nil {
		jsonErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}

	if err := h.settings.Replace(r.Context(), &req); err != nil {
		jsonErr(w, http.StatusInternalServerError, "update settings failed")
		return
	}
	if h.larkCallbackReloader != nil {
		if err := h.larkCallbackReloader.Reload(r.Context()); err != nil {
			jsonErr(w, http.StatusInternalServerError, "reload lark card callback failed")
			return
		}
	}
	actorID := middleware.UserIDFromCtx(r.Context())
	h.audit.Log(r.Context(), repository.AuditEntry{
		ActorID:      &actorID,
		ActorName:    middleware.UsernameFromCtx(r.Context()),
		ActionType:   "settings_update",
		ResourceType: "settings",
		Details: map[string]any{
			"sensitive_export_reviewer_user_ids":          req.SensitiveExportReviewerUserIDs,
			"sensitive_query_access_reviewer_user_ids":    req.SensitiveQueryAccessReviewerUserIDs,
			"deprecated_reviewer_settings":                true,
			"require_non_sensitive_export_review":         req.RequireNonSensitiveExportReview,
			"lark_app_id":                                 req.LarkAppID,
			"lark_app_secret_configured":                  req.LarkAppSecretConfigured || req.LarkAppSecret != "",
			"lark_interactive_cards_enabled":              req.LarkInteractiveCardsEnabled,
			"lark_card_callback_mode":                     req.LarkCardCallbackMode,
			"lark_card_verification_token_configured":     req.LarkCardVerificationTokenConfigured || req.LarkCardVerificationToken != "",
			"lark_oauth_enabled":                          req.LarkOAuthEnabled,
			"lark_oauth_site":                             req.LarkOAuthSite,
			"lark_oauth_redirect_url_configured":          req.LarkOAuthRedirectURL != "",
			"sso_oidc_enabled":                            req.SSOOIDCEnabled,
			"sso_oidc_display_name":                       req.SSOOIDCDisplayName,
			"sso_oidc_issuer_url_configured":              req.SSOOIDCIssuerURL != "",
			"sso_oidc_client_id_configured":               req.SSOOIDCClientID != "",
			"sso_oidc_client_secret_configured":           req.SSOOIDCClientSecretConfigured || req.SSOOIDCClientSecret != "",
			"sso_oidc_redirect_url_configured":            req.SSOOIDCRedirectURL != "",
			"sso_oidc_scopes":                             req.SSOOIDCScopes,
			"sso_oidc_trust_mfa":                          req.SSOOIDCTrustMFA,
			"sso_cloudflare_enabled":                      req.SSOCloudflareEnabled,
			"sso_cloudflare_display_name":                 req.SSOCloudflareDisplayName,
			"sso_cloudflare_issuer_url_configured":        req.SSOCloudflareIssuerURL != "",
			"sso_cloudflare_client_id_configured":         req.SSOCloudflareClientID != "",
			"sso_cloudflare_client_secret_configured":     req.SSOCloudflareClientSecretConfigured || req.SSOCloudflareClientSecret != "",
			"sso_cloudflare_redirect_url_configured":      req.SSOCloudflareRedirectURL != "",
			"sql_editor_app_timeout_seconds":              req.SQLEditorAppTimeoutSeconds,
			"sql_editor_admin_app_timeout_seconds":        req.SQLEditorAdminAppTimeoutSeconds,
			"sql_editor_mysql_max_execution_time_ms":      req.SQLEditorMySQLMaxExecutionTimeMs,
			"sql_editor_postgres_statement_timeout_ms":    req.SQLEditorPostgresStatementTimeoutMs,
			"sql_editor_max_concurrent_queries_per_user":  req.SQLEditorMaxConcurrentQueriesPerUser,
			"sql_editor_queries_per_minute_per_user":      req.SQLEditorQueriesPerMinutePerUser,
			"sql_editor_max_concurrent_queries_per_agent": req.SQLEditorMaxConcurrentQueriesPerAgent,
			"sql_editor_queries_per_minute_per_agent":     req.SQLEditorQueriesPerMinutePerAgent,
			"agent_unmasked_retention_minutes":            req.AgentUnmaskedRetentionMinutes,
			"sql_export_app_timeout_seconds":              req.SQLExportAppTimeoutSeconds,
			"sql_export_mysql_max_execution_time_ms":      req.SQLExportMySQLMaxExecutionTimeMs,
			"sql_export_postgres_statement_timeout_ms":    req.SQLExportPostgresStatementTimeoutMs,
			"ddl_ghost_enabled":                           req.DDLGhostEnabled,
			"ddl_ptosc_enabled":                           req.DDLPTOSCEnabled,
			"ddl_native_lock_wait_timeout_seconds":        req.DDLNativeLockWaitTimeoutSeconds,
			"ddl_native_lock_wait_max_retries":            req.DDLNativeLockWaitMaxRetries,
			"ddl_native_precheck_long_trx_seconds":        req.DDLNativePrecheckLongTrxSeconds,
			"data_archive_enabled":                        req.DataArchiveEnabled,
			"change_plan_creation_enabled":                req.ChangePlanCreationEnabled,
			"db_metadata_inventory_enabled":               req.DBMetadataInventoryEnabled,
			"db_metadata_inventory_regions":               req.DBMetadataInventoryRegions,
			"db_metadata_inventory_engines":               req.DBMetadataInventoryEngines,
			"db_metadata_inventory_cron":                  req.DBMetadataInventoryCron,
			"db_metadata_inventory_sync_interval_minutes": req.DBMetadataInventorySyncIntervalMins,
			"db_metadata_object_enabled":                  req.DBMetadataObjectEnabled,
			"db_metadata_object_enabled_connection_ids":   req.DBMetadataObjectEnabledConnectionIDs,
			"db_metadata_object_cron":                     req.DBMetadataObjectCron,
			"db_metadata_object_sync_interval_minutes":    req.DBMetadataObjectSyncIntervalMins,
			"db_metadata_partition_alert_days":            req.DBMetadataPartitionAlertDays,
			"db_metadata_partition_suggest_count":         req.DBMetadataPartitionSuggestCount,
			"db_metadata_snowflake_epoch_ms":              req.DBMetadataSnowflakeEpochMs,
			"db_metadata_snowflake_shift":                 req.DBMetadataSnowflakeShift,
			"db_metadata_account_enabled":                 req.DBMetadataAccountEnabled,
			"db_metadata_account_enabled_connection_ids":  req.DBMetadataAccountEnabledConnectionIDs,
			"db_metadata_account_cron":                    req.DBMetadataAccountCron,
			"db_metadata_account_sync_interval_minutes":   req.DBMetadataAccountSyncIntervalMins,
			"db_metadata_cron_timezone":                   req.DBMetadataCronTimezone,
			"approval_policies":                           req.ApprovalPolicies,
			"workflow_multi_step_bypass_user_ids":         req.WorkflowMultiStepBypassUserIDs,
			"workflow_multi_step_bypass_auth_groups":      req.WorkflowMultiStepBypassAuthGroups,
			"workflow_self_review_bypass_user_ids":        req.WorkflowSelfReviewBypassUserIDs,
			"workflow_self_review_bypass_auth_groups":     req.WorkflowSelfReviewBypassAuthGroups,
			"workflow_self_execute_bypass_user_ids":       req.WorkflowSelfExecuteBypassUserIDs,
			"workflow_self_execute_bypass_auth_groups":    req.WorkflowSelfExecuteBypassAuthGroups,
		},
		IPAddress: clientIP(r),
	})

	h.writeSettingsResponse(w, r.Context(), &req)
}

func (h *SettingsHandler) validateUserExists(r *http.Request, userID uint64) error {
	user, err := h.users.GetByID(r.Context(), userID)
	if err != nil {
		return err
	}
	if user == nil {
		return fmt.Errorf("user %d does not exist", userID)
	}
	return nil
}

func resolveSecretState(appID string, appSecret string, requestConfigured bool, currentConfigured bool) (configured bool, required bool) {
	if strings.TrimSpace(appSecret) != "" {
		return true, false
	}
	if strings.TrimSpace(appID) == "" {
		return requestConfigured || currentConfigured, false
	}
	if requestConfigured || currentConfigured {
		return true, false
	}
	return false, true
}

func normalizeLarkOAuthSite(site string) string {
	switch strings.ToLower(strings.TrimSpace(site)) {
	case "feishu":
		return "feishu"
	default:
		return "lark"
	}
}

type approvalResolutionUser struct {
	ID       uint64   `json:"id"`
	Username string   `json:"username"`
	Sources  []string `json:"sources,omitempty"`
	Reason   string   `json:"reason,omitempty"`
}

type approvalResolutionWorkflow struct {
	WorkflowType           model.ApprovalWorkflowType `json:"workflow_type"`
	Enabled                bool                       `json:"enabled"`
	RequiredPermissions    []string                   `json:"required_permissions"`
	ReviewerUserIDs        []uint64                   `json:"reviewer_user_ids"`
	ReviewerAuthGroups     []model.AuthGroup          `json:"reviewer_auth_groups"`
	CandidateReviewers     []approvalResolutionUser   `json:"candidate_reviewers"`
	EffectiveReviewers     []approvalResolutionUser   `json:"effective_reviewers"`
	ExcludedReviewers      []approvalResolutionUser   `json:"excluded_reviewers"`
	MissingReviewerUserIDs []uint64                   `json:"missing_reviewer_user_ids"`
}

func (h *SettingsHandler) resolveApprovalPolicies(ctx context.Context, policies []model.ApprovalPolicy) ([]approvalResolutionWorkflow, error) {
	items := make([]approvalResolutionWorkflow, 0, len(policies))
	for _, policy := range policies {
		requiredPermissions := reviewPermissionsForWorkflow(policy.WorkflowType)
		candidatesByID := make(map[uint64]approvalResolutionUser)
		missingUserIDs := []uint64{}
		addSource := func(user model.User, source string) {
			item := candidatesByID[user.ID]
			if item.ID == 0 {
				item = approvalResolutionUser{ID: user.ID, Username: user.Username}
			}
			if !containsString(item.Sources, source) {
				item.Sources = append(item.Sources, source)
			}
			candidatesByID[user.ID] = item
		}

		for _, userID := range policy.ReviewerUserIDs {
			user, err := h.users.GetByID(ctx, userID)
			if err != nil {
				return nil, err
			}
			if user == nil {
				missingUserIDs = append(missingUserIDs, userID)
				continue
			}
			addSource(*user, "user")
		}
		for _, authGroup := range policy.ReviewerAuthGroups {
			users, err := h.users.ListUsersByAuthGroup(ctx, authGroup)
			if err != nil {
				return nil, err
			}
			for _, user := range users {
				addSource(user, "group:"+string(authGroup))
			}
		}

		candidateIDs := make([]uint64, 0, len(candidatesByID))
		for userID := range candidatesByID {
			candidateIDs = append(candidateIDs, userID)
		}
		sort.Slice(candidateIDs, func(i, j int) bool { return candidateIDs[i] < candidateIDs[j] })

		candidates := make([]approvalResolutionUser, 0, len(candidateIDs))
		effective := []approvalResolutionUser{}
		excluded := []approvalResolutionUser{}
		for _, userID := range candidateIDs {
			item := candidatesByID[userID]
			sort.Strings(item.Sources)
			candidates = append(candidates, item)

			user, err := h.users.GetByID(ctx, userID)
			if err != nil {
				return nil, err
			}
			if user == nil {
				item.Reason = "missing"
				excluded = append(excluded, item)
				continue
			}
			if !user.IsActive {
				item.Reason = "inactive"
				excluded = append(excluded, item)
				continue
			}
			permissions, err := h.users.GetEffectivePermissionKeys(ctx, userID)
			if err != nil {
				return nil, err
			}
			if !hasAnyString(permissions, requiredPermissions) {
				item.Reason = "missing_required_permission"
				excluded = append(excluded, item)
				continue
			}
			effective = append(effective, item)
		}

		items = append(items, approvalResolutionWorkflow{
			WorkflowType:           policy.WorkflowType,
			Enabled:                policy.Enabled,
			RequiredPermissions:    requiredPermissions,
			ReviewerUserIDs:        policy.ReviewerUserIDs,
			ReviewerAuthGroups:     policy.ReviewerAuthGroups,
			CandidateReviewers:     candidates,
			EffectiveReviewers:     effective,
			ExcludedReviewers:      excluded,
			MissingReviewerUserIDs: missingUserIDs,
		})
	}
	return items, nil
}

func containsString(items []string, target string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}

func hasAnyString(items []string, targets []string) bool {
	for _, item := range items {
		for _, target := range targets {
			if item == target {
				return true
			}
		}
	}
	return false
}

func (h *SettingsHandler) validateConnectionExists(r *http.Request, connectionID uint64) error {
	conn, err := h.dbConns.GetByID(r.Context(), connectionID)
	if err != nil {
		return err
	}
	if conn == nil {
		return fmt.Errorf("db connection %d does not exist", connectionID)
	}
	return nil
}

func (h *SettingsHandler) validateAuthGroupExists(r *http.Request, authGroup model.AuthGroup) error {
	if h.auths == nil {
		return fmt.Errorf("auth group validation is not configured")
	}
	group, err := h.auths.GetByKey(r.Context(), string(authGroup))
	if err != nil {
		return err
	}
	if group == nil {
		return fmt.Errorf("auth group %s does not exist", authGroup)
	}
	return nil
}

type workflowRulePreviewSettings struct {
	rule model.WorkflowRule
}

func (s *workflowRulePreviewSettings) MatchWorkflowRule(ctx context.Context, ticketType model.TicketType, dbConnectionID *uint64, exportSensitivity *string) (*model.WorkflowRule, error) {
	_ = ctx
	if s.rule.TicketType != ticketType {
		return nil, nil
	}
	if !workflowConnectionMatches(s.rule.DBConnectionID, dbConnectionID) {
		return nil, nil
	}
	if !workflowSensitivityMatches(s.rule.ExportSensitivity, exportSensitivity) {
		return nil, nil
	}
	if s.rule.ID == 0 {
		s.rule.ID = 1
	}
	return &s.rule, nil
}

type workflowRuleSetPreviewSettings struct {
	rules []model.WorkflowRule
}

func (s *workflowRuleSetPreviewSettings) MatchWorkflowRule(ctx context.Context, ticketType model.TicketType, dbConnectionID *uint64, exportSensitivity *string) (*model.WorkflowRule, error) {
	_ = ctx
	var best *model.WorkflowRule
	bestScore := -1
	for i := range s.rules {
		rule := &s.rules[i]
		if !rule.Enabled || rule.TicketType != ticketType {
			continue
		}
		if !workflowConnectionMatches(rule.DBConnectionID, dbConnectionID) {
			continue
		}
		if !workflowSensitivityPreviewMatches(rule.ExportSensitivity, exportSensitivity) {
			continue
		}
		score := 0
		if rule.DBConnectionID != nil {
			score += 2
		}
		if rule.ExportSensitivity != nil {
			score++
		}
		if best == nil || score > bestScore || (score == bestScore && (rule.Priority < best.Priority || (rule.Priority == best.Priority && rule.ID < best.ID))) {
			copyRule := *rule
			best = &copyRule
			bestScore = score
		}
	}
	return best, nil
}

func withWorkflowPreviewIDs(rules []model.WorkflowRule) []model.WorkflowRule {
	next := make([]model.WorkflowRule, len(rules))
	copy(next, rules)
	maxID := uint64(0)
	for _, rule := range next {
		if rule.ID > maxID {
			maxID = rule.ID
		}
	}
	for i := range next {
		if next[i].ID == 0 {
			maxID++
			next[i].ID = maxID
		}
	}
	return next
}

func workflowConnectionMatches(ruleConnID *uint64, ticketConnID *uint64) bool {
	if ruleConnID == nil {
		return true
	}
	if ticketConnID == nil {
		return false
	}
	return *ruleConnID == *ticketConnID
}

func workflowSensitivityMatches(ruleSensitivity *string, ticketSensitivity *string) bool {
	if ruleSensitivity == nil && ticketSensitivity == nil {
		return true
	}
	if ruleSensitivity == nil || ticketSensitivity == nil {
		return false
	}
	return *ruleSensitivity == *ticketSensitivity
}

func workflowSensitivityPreviewMatches(ruleSensitivity *string, ticketSensitivity *string) bool {
	if ruleSensitivity == nil {
		return true
	}
	return ticketSensitivity != nil && *ruleSensitivity == *ticketSensitivity
}

func workflowRulesConflict(a model.WorkflowRule, b model.WorkflowRule) bool {
	if a.TicketType != b.TicketType || a.Priority != b.Priority {
		return false
	}
	if !uint64PtrEqual(a.DBConnectionID, b.DBConnectionID) {
		return false
	}
	return stringPtrEqual(a.ExportSensitivity, b.ExportSensitivity)
}

func uint64PtrEqual(a *uint64, b *uint64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func stringPtrEqual(a *string, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func (h *SettingsHandler) validateWorkflowRules(ctx context.Context, rules []model.WorkflowRule) error {
	if len(rules) == 0 {
		return fmt.Errorf("workflow_rules is required")
	}
	for i, rule := range rules {
		if err := h.validateWorkflowRuleShape(ctx, rule); err != nil {
			return fmt.Errorf("workflow rule %d is invalid: %w", i+1, err)
		}
		if !rule.Enabled {
			continue
		}
		resolution, err := resolveWorkflowWithMatcher(ctx, &workflowRulePreviewSettings{rule: rule}, h.users, rule.TicketType, rule.DBConnectionID, rule.ExportSensitivity)
		if err != nil {
			return err
		}
		if resolution == nil || resolution.ErrorCode != "" {
			if resolution != nil && resolution.ErrorMessage != "" {
				return fmt.Errorf("workflow rule %q is invalid: %s", rule.RuleName, resolution.ErrorMessage)
			}
			return fmt.Errorf("workflow rule %q is invalid", rule.RuleName)
		}
	}
	return nil
}

func (h *SettingsHandler) validateWorkflowRuleShape(ctx context.Context, rule model.WorkflowRule) error {
	if strings.TrimSpace(rule.RuleName) == "" {
		return fmt.Errorf("rule_name is required")
	}
	rule.ExecutionMode = normalizeWorkflowExecutionMode(rule.ExecutionMode)
	if rule.TicketType == "" {
		return fmt.Errorf("ticket_type is required")
	}
	if h.appEnv == "production" && !rule.ApprovalEnabled {
		return fmt.Errorf("approval_enabled cannot be disabled in production")
	}
	if rule.ExecutionMode == workflowExecutionModeAutoApproval {
		if h.appEnv == "production" {
			return fmt.Errorf("auto_after_approval execution mode is not allowed in production")
		}
		if rule.TicketType != model.TicketTypeDDL && rule.TicketType != model.TicketTypeDML && rule.TicketType != model.TicketTypeRedisCommand {
			return fmt.Errorf("auto_after_approval execution mode is only allowed for ddl, dml, and redis_command workflow rules")
		}
	}
	if rule.DBConnectionID != nil {
		conn, err := h.dbConns.GetByID(ctx, *rule.DBConnectionID)
		if err != nil {
			return err
		}
		if conn == nil {
			return fmt.Errorf("db connection %d does not exist", *rule.DBConnectionID)
		}
		if err := validateTicketDBType(rule.TicketType, conn.DBType); err != nil {
			return err
		}
	}
	if rule.TicketType == model.TicketTypeSQLExport {
		if rule.ExportSensitivity == nil || (*rule.ExportSensitivity != "normal" && *rule.ExportSensitivity != "sensitive") {
			return fmt.Errorf("sql_export workflow rule requires export_sensitivity normal or sensitive")
		}
	} else if rule.ExportSensitivity != nil {
		return fmt.Errorf("export_sensitivity is only allowed for sql_export workflow rules")
	}
	for _, group := range append(append([]model.AuthGroup{}, rule.ApprovalAuthGroups...), rule.ExecutorAuthGroups...) {
		if err := h.validateAuthGroupExistsContext(ctx, group); err != nil {
			return err
		}
	}
	return nil
}

func (h *SettingsHandler) validateAuthGroupExistsContext(ctx context.Context, authGroup model.AuthGroup) error {
	if h.auths == nil {
		return fmt.Errorf("auth group validation is not configured")
	}
	group, err := h.auths.GetByKey(ctx, string(authGroup))
	if err != nil {
		return err
	}
	if group == nil {
		return fmt.Errorf("auth group %s does not exist", authGroup)
	}
	return nil
}

// keepEnvLockedSettings replaces, in a save request, every field the environment sets with the value in
// effect, and drops any secret typed into such a field.
func keepEnvLockedSettings(req *model.PlatformSettings, current *model.PlatformSettings) {
	req.EnvLockedFields = current.EnvLockedFields
	for _, key := range current.EnvLockedFields {
		switch key {
		case "sso_oidc_enabled":
			req.SSOOIDCEnabled = current.SSOOIDCEnabled
		case "sso_oidc_display_name":
			req.SSOOIDCDisplayName = current.SSOOIDCDisplayName
		case "sso_oidc_issuer_url":
			req.SSOOIDCIssuerURL = current.SSOOIDCIssuerURL
		case "sso_oidc_client_id":
			req.SSOOIDCClientID = current.SSOOIDCClientID
		case "sso_oidc_client_secret":
			req.SSOOIDCClientSecret, req.SSOOIDCClientSecretConfigured = "", true
		case "sso_oidc_redirect_url":
			req.SSOOIDCRedirectURL = current.SSOOIDCRedirectURL
		case "sso_oidc_scopes":
			req.SSOOIDCScopes = current.SSOOIDCScopes
		case "sso_oidc_trust_mfa":
			req.SSOOIDCTrustMFA = current.SSOOIDCTrustMFA
		case "sso_cloudflare_enabled":
			req.SSOCloudflareEnabled = current.SSOCloudflareEnabled
		case "sso_cloudflare_issuer_url":
			req.SSOCloudflareIssuerURL = current.SSOCloudflareIssuerURL
		case "sso_cloudflare_client_id":
			req.SSOCloudflareClientID = current.SSOCloudflareClientID
		case "sso_cloudflare_client_secret":
			req.SSOCloudflareClientSecret, req.SSOCloudflareClientSecretConfigured = "", true
		case "sso_cloudflare_redirect_url":
			req.SSOCloudflareRedirectURL = current.SSOCloudflareRedirectURL
		case "lark_oauth_enabled":
			req.LarkOAuthEnabled = current.LarkOAuthEnabled
		case "lark_oauth_site":
			req.LarkOAuthSite = current.LarkOAuthSite
		case "lark_app_id":
			req.LarkAppID = current.LarkAppID
		case "lark_app_secret":
			req.LarkAppSecret, req.LarkAppSecretConfigured = "", true
		case "lark_oauth_redirect_url":
			req.LarkOAuthRedirectURL = current.LarkOAuthRedirectURL
		}
	}
}
