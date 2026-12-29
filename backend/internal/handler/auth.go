package handler

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image/png"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/dbre-maestro/maestro/internal/auth"
	"github.com/dbre-maestro/maestro/internal/config"
	"github.com/dbre-maestro/maestro/internal/larkoauth"
	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/notification"
	"github.com/dbre-maestro/maestro/internal/oidcsso"
	"github.com/dbre-maestro/maestro/internal/realtime"
	"github.com/dbre-maestro/maestro/internal/repository"
	"github.com/go-chi/chi/v5"
	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
	"golang.org/x/crypto/bcrypt"
)

type AuthHandler struct {
	users                  *repository.UserRepo
	sessions               *repository.SessionRepo
	audit                  *repository.AuditRepo
	settings               *repository.SettingsRepo
	mfaChallenges          *repository.MFAChallengeRepo
	larkLogins             *repository.LarkLoginRepo
	ssoLogins              *repository.SSOLoginRepo
	notifications          *NotificationRouter
	jwtSecret              []byte
	larkOAuth              config.LarkOAuthConfig
	larkOAuthClient        larkoauth.Client
	oidcSSO                config.OIDCSSOConfig
	cloudflareSSO          config.CloudflareSSOConfig
	oidcClient             oidcsso.Client
	refreshCookieSecure    bool
	loginRateLimiter       requestRateLimiter
	refreshRateLimiter     requestRateLimiter
	refreshUserRateLimiter requestRateLimiter
	mfaVerifyRateLimiter   requestRateLimiter
	larkLoginRateLimiter   requestRateLimiter
	ssoLoginRateLimiter    requestRateLimiter
	mfaEnforcement         MFAEnforcement
}

type MFAEnforcement string

const (
	MFAEnforcementDisabled          MFAEnforcement = "disabled"
	MFAEnforcementRequiredForAdmins MFAEnforcement = "required_for_admins"
)

const (
	refreshCookiePath       = "/api/auth/refresh"
	refreshReuseGraceWindow = 30 * time.Second
	sessionListLimit        = 20
	mfaMaxAttempts          = 5
	larkLoginStateTTL       = 10 * time.Minute
	larkLoginTicketTTL      = 2 * time.Minute
	ssoLoginStateTTL        = 10 * time.Minute
	ssoLoginTicketTTL       = 2 * time.Minute
	OIDCProviderKey         = "oidc"
	CloudflareProviderKey   = "cloudflare"
)

func NewAuthHandler(users *repository.UserRepo, sessions *repository.SessionRepo, audit *repository.AuditRepo, jwtSecret []byte, options ...any) *AuthHandler {
	secure := false
	enforcement := MFAEnforcementDisabled
	var mfaChallenges *repository.MFAChallengeRepo
	var settings *repository.SettingsRepo
	var larkLogins *repository.LarkLoginRepo
	var ssoLogins *repository.SSOLoginRepo
	var notifRepo *repository.NotificationRepo
	var broker *realtime.Broker
	var larkDispatcher *notification.Dispatcher
	var larkOAuth config.LarkOAuthConfig
	var larkOAuthClient larkoauth.Client
	var oidcSSO config.OIDCSSOConfig
	var cloudflareSSO config.CloudflareSSOConfig
	var oidcClient oidcsso.Client
	for _, option := range options {
		switch value := option.(type) {
		case bool:
			secure = value
		case string:
			enforcement = normalizeMFAEnforcement(value)
		case MFAEnforcement:
			enforcement = value
		case *repository.MFAChallengeRepo:
			mfaChallenges = value
		case *repository.SettingsRepo:
			settings = value
		case *repository.LarkLoginRepo:
			larkLogins = value
		case *repository.SSOLoginRepo:
			ssoLogins = value
		case *repository.NotificationRepo:
			notifRepo = value
		case *realtime.Broker:
			broker = value
		case *notification.Dispatcher:
			larkDispatcher = value
		case config.LarkOAuthConfig:
			larkOAuth = value
		case larkoauth.Client:
			larkOAuthClient = value
		case config.OIDCSSOConfig:
			oidcSSO = value
		case config.CloudflareSSOConfig:
			cloudflareSSO = value
		case oidcsso.Client:
			oidcClient = value
		}
	}
	h := &AuthHandler{
		users:               users,
		sessions:            sessions,
		audit:               audit,
		settings:            settings,
		mfaChallenges:       mfaChallenges,
		larkLogins:          larkLogins,
		ssoLogins:           ssoLogins,
		notifications:       NewNotificationRouter(notifRepo, audit, users, broker, larkDispatcher),
		jwtSecret:           jwtSecret,
		larkOAuth:           larkOAuth,
		larkOAuthClient:     larkOAuthClient,
		oidcSSO:             oidcSSO,
		cloudflareSSO:       cloudflareSSO,
		oidcClient:          oidcClient,
		refreshCookieSecure: secure,
		loginRateLimiter:    newRequestRateLimiter(5, time.Minute),
		// Everyone in an office reaches the platform from one address, and every
		// page load refreshes once, so the per-address limit is only a ceiling
		// against floods. The limit that matters is per user.
		refreshRateLimiter:     newRequestRateLimiter(600, time.Minute),
		refreshUserRateLimiter: newRequestRateLimiter(30, time.Minute),
		mfaVerifyRateLimiter:   newRequestRateLimiter(10, time.Minute),
		// Starting a Lark or SSO sign-in happens before the user is known, so it
		// can only be counted per address. The provider checks the credentials;
		// this only stops a flood of login-state rows, hence the same ceiling
		// as refreshRateLimiter.
		larkLoginRateLimiter: newRequestRateLimiter(600, time.Minute),
		ssoLoginRateLimiter:  newRequestRateLimiter(600, time.Minute),
		mfaEnforcement:       enforcement,
	}
	return h
}

// GET /setup/status
func (h *AuthHandler) SetupStatus(w http.ResponseWriter, r *http.Request) {
	count, err := h.users.CountUsers(r.Context())
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "internal error")
		return
	}

	jsonOK(w, map[string]any{
		"setup_completed": count > 0,
	})
}

// POST /setup — first-time admin creation (no auth required, blocked after setup)
func (h *AuthHandler) Setup(w http.ResponseWriter, r *http.Request) {
	count, err := h.users.CountUsers(r.Context())
	if err != nil {
		slog.Warn("setup failed: count users failed", "err", err)
		jsonErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	if count > 0 {
		slog.Warn("setup rejected: already completed", "ip", clientIP(r))
		h.logAudit(r, repository.AuditEntry{
			ActorName:    "System",
			ActionType:   "setup_admin_create_failed",
			ResourceType: "auth",
			Details:      map[string]any{"reason": "setup_already_completed"},
		})
		jsonErr(w, http.StatusConflict, "setup already completed")
		return
	}

	var req struct {
		Username string `json:"username"`
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := bindJSON(r, &req); err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if err := validatePassword(req.Password); err != nil {
		slog.Warn("setup rejected: invalid password policy", "username", strings.TrimSpace(req.Username), "ip", clientIP(r))
		h.logAudit(r, repository.AuditEntry{
			ActorName:    "System",
			ActionType:   "setup_admin_create_failed",
			ResourceType: "auth",
			Details:      map[string]any{"username": strings.TrimSpace(req.Username), "reason": "invalid_password_policy"},
		})
		jsonErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if req.Username == "" || req.Email == "" {
		slog.Warn("setup rejected: missing required fields", "username", strings.TrimSpace(req.Username), "email_present", strings.TrimSpace(req.Email) != "", "ip", clientIP(r))
		h.logAudit(r, repository.AuditEntry{
			ActorName:    "System",
			ActionType:   "setup_admin_create_failed",
			ResourceType: "auth",
			Details:      map[string]any{"username": strings.TrimSpace(req.Username), "email_present": strings.TrimSpace(req.Email) != "", "reason": "missing_required_fields"},
		})
		jsonErr(w, http.StatusUnprocessableEntity, "username and email are required")
		return
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil {
		slog.Warn("setup failed: hash password failed", "username", strings.TrimSpace(req.Username), "err", err)
		jsonErr(w, http.StatusInternalServerError, "internal error")
		return
	}

	user, err := h.users.Create(r.Context(), req.Username, req.Email, "", "open_id", "", string(hash), true)
	if err != nil {
		slog.Warn("setup failed: create admin user failed", "username", strings.TrimSpace(req.Username), "email", strings.TrimSpace(req.Email), "err", err)
		h.logAudit(r, repository.AuditEntry{
			ActorName:    "System",
			ActionType:   "setup_admin_create_failed",
			ResourceType: "auth",
			Details:      map[string]any{"username": strings.TrimSpace(req.Username), "email": strings.TrimSpace(req.Email), "reason": "create_user_failed"},
		})
		jsonErr(w, http.StatusInternalServerError, "create user failed")
		return
	}

	// Grant admin group
	if err := h.users.AddMembership(r.Context(), user.ID, model.AuthGroupAdmin, nil, nil); err != nil {
		slog.Warn("setup failed: grant admin failed", "user_id", user.ID, "username", user.Username, "err", err)
		h.logAudit(r, repository.AuditEntry{
			ActorName:    "System",
			ActionType:   "setup_admin_create_failed",
			ResourceType: "auth",
			ResourceID:   &user.ID,
			Details:      map[string]any{"username": user.Username, "email": user.Email, "reason": "grant_admin_failed"},
		})
		jsonErr(w, http.StatusInternalServerError, "grant admin failed")
		return
	}
	slog.Info("setup admin created", "user_id", user.ID, "username", user.Username, "email", user.Email, "ip", clientIP(r))
	h.logAudit(r, repository.AuditEntry{
		ActorName:    "System",
		ActionType:   "setup_admin_create",
		ResourceType: "user",
		ResourceID:   &user.ID,
		Details:      map[string]any{"username": user.Username, "email": user.Email},
	})

	jsonCreated(w, map[string]any{"id": user.ID, "username": user.Username})
}

func (h *AuthHandler) setupCompleted(ctx context.Context) (bool, error) {
	count, err := h.users.CountUsers(ctx)
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

func (h *AuthHandler) requireSetupCompleted(w http.ResponseWriter, r *http.Request) bool {
	completed, err := h.setupCompleted(r.Context())
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "setup status check failed")
		return false
	}
	if !completed {
		jsonErr(w, http.StatusConflict, "setup is required before login")
		return false
	}
	return true
}

// POST /auth/login
func (h *AuthHandler) Login(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := bindJSON(r, &req); err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	username := strings.TrimSpace(req.Username)
	if !h.allowAuthAttempt(w, r, h.loginRateLimiter, "login", strings.ToLower(username)) {
		return
	}
	if !h.requireSetupCompleted(w, r) {
		return
	}

	user, err := h.users.GetByUsername(r.Context(), username)
	if err != nil || user == nil {
		h.logLoginFailed(r, nil, username, "invalid_credentials")
		jsonErr(w, http.StatusUnauthorized, "invalid credentials")
		return
	}
	if !user.IsActive {
		h.logLoginFailed(r, &user.ID, user.Username, "disabled_user")
		jsonErr(w, http.StatusForbidden, "user is disabled")
		return
	}
	if user.PasswordLoginDisabled {
		h.logLoginFailed(r, &user.ID, user.Username, "password_login_disabled")
		jsonErr(w, http.StatusUnauthorized, "invalid credentials")
		return
	}

	if err := bcrypt.CompareHashAndPassword([]byte(user.Password), []byte(req.Password)); err != nil {
		h.logLoginFailed(r, &user.ID, user.Username, "invalid_credentials")
		jsonErr(w, http.StatusUnauthorized, "invalid credentials")
		return
	}

	requiresMFA, err := h.requiresMFA(r.Context(), user)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "mfa policy check failed")
		return
	}
	if requiresMFA {
		if !user.MFAEnabled || len(user.MFASecret) == 0 {
			h.startMFASetup(w, r, user, "password", "")
			return
		}
		mfaToken, err := h.newMFAChallenge(r.Context(), r, user, false, "password", "")
		if err != nil {
			jsonErr(w, http.StatusInternalServerError, "token error")
			return
		}
		jsonOK(w, map[string]any{
			"mfa_required": true,
			"mfa_token":    mfaToken,
		})
		return
	}

	h.completeLogin(w, r, user)
}

// GET /auth/lark/login/start
func (h *AuthHandler) StartLarkLogin(w http.ResponseWriter, r *http.Request) {
	if !h.requireSetupCompleted(w, r) {
		return
	}
	cfg, err := h.resolveLarkOAuthConfig(r.Context())
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "lark login config error")
		return
	}
	if !cfg.Configured() || h.larkLogins == nil {
		jsonErr(w, http.StatusServiceUnavailable, "lark login is not configured")
		return
	}
	if !h.allowAuthAttempt(w, r, h.larkLoginRateLimiter, "lark_login_start", clientIP(r)) {
		return
	}
	state, err := auth.NewTokenID()
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "token error")
		return
	}
	returnTo := sanitizeReturnTo(r.URL.Query().Get("returnTo"))
	if err := h.larkLogins.Create(r.Context(), state, returnTo, time.Now().Add(larkLoginStateTTL)); err != nil {
		jsonErr(w, http.StatusInternalServerError, "lark login state error")
		return
	}
	jsonOK(w, map[string]string{"url": larkoauth.AuthorizeURL(cfg, state)})
}

// GET /auth/lark/login/callback
func (h *AuthHandler) CompleteLarkLogin(w http.ResponseWriter, r *http.Request) {
	completed, err := h.setupCompleted(r.Context())
	if err != nil || !completed {
		http.Redirect(w, r, larkLoginRedirect("", "setup_required"), http.StatusFound)
		return
	}
	cfg, err := h.resolveLarkOAuthConfig(r.Context())
	if err != nil {
		http.Redirect(w, r, larkLoginRedirect("", "login_failed"), http.StatusFound)
		return
	}
	if !cfg.Configured() || h.larkLogins == nil {
		http.Redirect(w, r, larkLoginRedirect("", "login_failed"), http.StatusFound)
		return
	}
	now := time.Now()
	state, ok, err := h.larkLogins.ClaimState(r.Context(), strings.TrimSpace(r.URL.Query().Get("state")), now)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "lark login state error")
		return
	}
	if !ok || state == nil {
		http.Redirect(w, r, larkLoginRedirect("", "login_failed"), http.StatusFound)
		return
	}
	if code := strings.TrimSpace(r.URL.Query().Get("error")); code != "" {
		errCode := larkLoginOAuthErrorCode(code)
		_ = h.larkLogins.MarkFailed(r.Context(), state.ID, errCode)
		http.Redirect(w, r, larkLoginRedirect("", errCode), http.StatusFound)
		return
	}
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if code == "" {
		_ = h.larkLogins.MarkFailed(r.Context(), state.ID, "login_failed")
		http.Redirect(w, r, larkLoginRedirect("", "login_failed"), http.StatusFound)
		return
	}
	client := h.larkOAuthClient
	if client == nil {
		defaultClient := larkoauth.NewHTTPClient()
		client = defaultClient
	}
	identity, err := client.ExchangeCode(r.Context(), cfg, code)
	if err != nil || strings.TrimSpace(identity.OpenID) == "" {
		_ = h.larkLogins.MarkFailed(r.Context(), state.ID, "invalid_lark_identity")
		slog.Warn("lark oauth login failed",
			"stage", "exchange_code",
			"err", err,
			"open_id_present", strings.TrimSpace(identity.OpenID) != "",
			"enterprise_email_present", strings.TrimSpace(identity.EnterpriseEmail) != "",
			"enterprise_email_domain", emailDomainForLog(identity.EnterpriseEmail),
			"personal_email_present", strings.TrimSpace(identity.Email) != "",
		)
		h.logLoginFailed(r, nil, "", "lark_oauth_failed")
		http.Redirect(w, r, larkLoginRedirect("", "login_failed"), http.StatusFound)
		return
	}
	user, err := h.findOrCreateLarkUser(r.Context(), identity)
	if err != nil {
		_ = h.larkLogins.MarkFailed(r.Context(), state.ID, "resolve_user_failed")
		slog.Warn("lark oauth login failed",
			"stage", "resolve_user",
			"err", err,
			"open_id_present", strings.TrimSpace(identity.OpenID) != "",
			"union_id_present", strings.TrimSpace(identity.UnionID) != "",
			"enterprise_email_present", strings.TrimSpace(identity.EnterpriseEmail) != "",
			"enterprise_email_domain", emailDomainForLog(identity.EnterpriseEmail),
			"personal_email_present", strings.TrimSpace(identity.Email) != "",
		)
		h.logLoginFailed(r, nil, firstNonEmptyString(identity.EnterpriseEmail, identity.Email), "lark_user_resolve_failed")
		http.Redirect(w, r, larkLoginRedirect("", "login_failed"), http.StatusFound)
		return
	}
	if !user.IsActive {
		h.logLoginFailed(r, &user.ID, user.Username, "disabled_user")
		http.Redirect(w, r, larkLoginRedirect("", "user_disabled"), http.StatusFound)
		return
	}
	ticket, err := auth.NewTokenID()
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "token error")
		return
	}
	if err := h.larkLogins.StoreTicket(r.Context(), state.ID, user.ID, ticket, time.Now().Add(larkLoginTicketTTL)); err != nil {
		jsonErr(w, http.StatusInternalServerError, "lark login ticket error")
		return
	}
	http.Redirect(w, r, larkLoginRedirect(ticket, ""), http.StatusFound)
}

// POST /auth/lark/login/result/consume
func (h *AuthHandler) ConsumeLarkLoginResult(w http.ResponseWriter, r *http.Request) {
	if !h.requireSetupCompleted(w, r) {
		return
	}
	if h.larkLogins == nil {
		jsonErr(w, http.StatusServiceUnavailable, "lark login is not configured")
		return
	}
	var req struct {
		Ticket string `json:"ticket"`
	}
	if err := bindJSON(r, &req); err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	state, ok, err := h.larkLogins.ConsumeTicket(r.Context(), strings.TrimSpace(req.Ticket), time.Now())
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "lark login ticket error")
		return
	}
	if !ok || state == nil {
		jsonErr(w, http.StatusUnauthorized, "invalid lark login ticket")
		return
	}
	userID, err := state.RequiredUserID()
	if err != nil {
		jsonErr(w, http.StatusUnauthorized, "invalid lark login ticket")
		return
	}
	user, err := h.users.GetByID(r.Context(), userID)
	if err != nil || user == nil {
		jsonErr(w, http.StatusUnauthorized, "invalid lark login ticket")
		return
	}
	if !user.IsActive {
		jsonErr(w, http.StatusForbidden, "user is disabled")
		return
	}
	requiresMFA, err := h.requiresMFA(r.Context(), user)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "mfa policy check failed")
		return
	}
	if requiresMFA {
		if !user.MFAEnabled || len(user.MFASecret) == 0 {
			h.startMFASetup(w, r, user, "lark", "lark")
			return
		}
		mfaToken, err := h.newMFAChallenge(r.Context(), r, user, false, "lark", "lark")
		if err != nil {
			jsonErr(w, http.StatusInternalServerError, "token error")
			return
		}
		jsonOK(w, map[string]any{"mfa_required": true, "mfa_token": mfaToken})
		return
	}
	h.completeLoginWithPayloadAndSession(w, r, user, map[string]string{"return_to": sanitizeReturnTo(state.ReturnTo)}, repository.SessionCreateOptions{AuthMethod: "lark", AuthProvider: "lark"})
}

// GET /auth/sso/providers
func (h *AuthHandler) ListSSOProviders(w http.ResponseWriter, r *http.Request) {
	cfg, err := h.resolveOIDCSSOConfig(r.Context())
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "sso config error")
		return
	}
	providers := []map[string]any{}
	if cfg.Configured() && h.ssoLogins != nil {
		displayName := strings.TrimSpace(cfg.DisplayName)
		if displayName == "" {
			displayName = "SSO"
		}
		providers = append(providers, map[string]any{
			"key":          OIDCProviderKey,
			"display_name": displayName,
			"start_url":    "/api/auth/sso/start",
		})
	}
	cloudflare, err := h.resolveCloudflareSSOConfig(r.Context())
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "sso config error")
		return
	}
	if cloudflare.Configured() && h.ssoLogins != nil {
		providers = append(providers, map[string]any{
			"key":          CloudflareProviderKey,
			"display_name": cloudflare.DisplayName,
			"start_url":    "/api/auth/sso/start?provider=" + CloudflareProviderKey,
		})
	}
	jsonOK(w, map[string]any{"providers": providers})
}

// GET /auth/sso/start
func (h *AuthHandler) StartSSOLogin(w http.ResponseWriter, r *http.Request) {
	if !h.requireSetupCompleted(w, r) {
		return
	}
	provider := OIDCProviderKey
	switch r.URL.Query().Get("provider") {
	case "", OIDCProviderKey:
	case CloudflareProviderKey:
		provider = CloudflareProviderKey
	default:
		jsonErr(w, http.StatusBadRequest, "unknown sso provider")
		return
	}
	cfg, err := h.ssoConfig(r.Context(), provider)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "sso config error")
		return
	}
	if !cfg.Configured() || h.ssoLogins == nil {
		jsonErr(w, http.StatusServiceUnavailable, "sso login is not configured")
		return
	}
	if !h.allowAuthAttempt(w, r, h.ssoLoginRateLimiter, "sso_login_start", clientIP(r)) {
		return
	}
	state, err := auth.NewTokenID()
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "token error")
		return
	}
	if provider == CloudflareProviderKey {
		state = cloudflareStatePrefix + state
	}
	returnTo := sanitizeReturnTo(r.URL.Query().Get("returnTo"))
	if err := h.ssoLogins.Create(r.Context(), state, returnTo, time.Now().Add(ssoLoginStateTTL)); err != nil {
		jsonErr(w, http.StatusInternalServerError, "sso login state error")
		return
	}
	redirectURL, err := h.ssoClient(provider).AuthorizeURL(r.Context(), cfg, state)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "sso authorize error")
		return
	}
	http.Redirect(w, r, redirectURL, http.StatusFound)
}

// GET /auth/sso/callback
func (h *AuthHandler) CompleteSSOLogin(w http.ResponseWriter, r *http.Request) {
	completed, err := h.setupCompleted(r.Context())
	if err != nil || !completed {
		http.Redirect(w, r, ssoLoginRedirect("", "setup_required"), http.StatusFound)
		return
	}
	if h.ssoLogins == nil {
		http.Redirect(w, r, ssoLoginRedirect("", "login_failed"), http.StatusFound)
		return
	}
	now := time.Now()
	state, ok, err := h.ssoLogins.ClaimState(r.Context(), strings.TrimSpace(r.URL.Query().Get("state")), now)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "sso login state error")
		return
	}
	if !ok || state == nil {
		http.Redirect(w, r, ssoLoginRedirect("", "login_failed"), http.StatusFound)
		return
	}
	provider := ssoProviderOf(state)
	cfg, err := h.ssoConfig(r.Context(), provider)
	if err != nil || !cfg.Configured() {
		_ = h.ssoLogins.MarkFailed(r.Context(), state.ID, "login_failed")
		http.Redirect(w, r, ssoLoginRedirect("", "login_failed"), http.StatusFound)
		return
	}
	if code := strings.TrimSpace(r.URL.Query().Get("error")); code != "" {
		errCode := ssoOAuthErrorCode(code)
		_ = h.ssoLogins.MarkFailed(r.Context(), state.ID, errCode)
		http.Redirect(w, r, ssoLoginRedirect("", errCode), http.StatusFound)
		return
	}
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if code == "" {
		_ = h.ssoLogins.MarkFailed(r.Context(), state.ID, "login_failed")
		http.Redirect(w, r, ssoLoginRedirect("", "login_failed"), http.StatusFound)
		return
	}
	identity, err := h.ssoClient(provider).ExchangeCode(r.Context(), cfg, code)
	if err != nil || strings.TrimSpace(identity.Subject) == "" {
		_ = h.ssoLogins.MarkFailed(r.Context(), state.ID, "invalid_sso_identity")
		slog.Warn("sso oidc login failed",
			"stage", "exchange_code",
			"provider", provider,
			"err", err,
			"subject_present", strings.TrimSpace(identity.Subject) != "",
			"email_domain", emailDomainForLog(identity.Email),
			"lark_open_id_present", strings.TrimSpace(identity.LarkOpenID) != "",
		)
		h.logLoginFailed(r, nil, firstNonEmptyString(identity.Email, identity.Subject), "sso_oidc_failed")
		http.Redirect(w, r, ssoLoginRedirect("", "login_failed"), http.StatusFound)
		return
	}
	var user *model.User
	if provider == CloudflareProviderKey {
		user, err = h.findCloudflareUser(r.Context(), identity)
	} else {
		user, err = h.findOrCreateSSOUser(r.Context(), identity)
	}
	if err != nil {
		_ = h.ssoLogins.MarkFailed(r.Context(), state.ID, "resolve_user_failed")
		slog.Warn("sso oidc login failed",
			"stage", "resolve_user",
			"provider", provider,
			"err", err,
			"subject_present", strings.TrimSpace(identity.Subject) != "",
			"email_domain", emailDomainForLog(identity.Email),
			"lark_open_id_present", strings.TrimSpace(identity.LarkOpenID) != "",
		)
		h.logLoginFailed(r, nil, firstNonEmptyString(identity.Email, identity.Subject), "sso_user_resolve_failed")
		errCode := "login_failed"
		if errors.Is(err, errSSOAccountNotFound) {
			errCode = "account_not_found"
		}
		http.Redirect(w, r, ssoLoginRedirect("", errCode), http.StatusFound)
		return
	}
	if !user.IsActive {
		h.logLoginFailed(r, &user.ID, user.Username, "disabled_user")
		http.Redirect(w, r, ssoLoginRedirect("", "user_disabled"), http.StatusFound)
		return
	}
	if provider != CloudflareProviderKey {
		h.handleSSOLarkRecipient(r.Context(), user, identity)
	}
	ticket, err := auth.NewTokenID()
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "token error")
		return
	}
	if err := h.ssoLogins.StoreTicket(r.Context(), state.ID, user.ID, ticket, identity, time.Now().Add(ssoLoginTicketTTL)); err != nil {
		jsonErr(w, http.StatusInternalServerError, "sso login ticket error")
		return
	}
	http.Redirect(w, r, ssoLoginRedirect(ticket, ""), http.StatusFound)
}

// POST /auth/sso/login/result/consume
func (h *AuthHandler) ConsumeSSOLoginResult(w http.ResponseWriter, r *http.Request) {
	if !h.requireSetupCompleted(w, r) {
		return
	}
	if h.ssoLogins == nil {
		jsonErr(w, http.StatusServiceUnavailable, "sso login is not configured")
		return
	}
	var req struct {
		Ticket string `json:"ticket"`
	}
	if err := bindJSON(r, &req); err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	state, ok, err := h.ssoLogins.ConsumeTicket(r.Context(), strings.TrimSpace(req.Ticket), time.Now())
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "sso login ticket error")
		return
	}
	if !ok || state == nil || state.UserID == nil || *state.UserID == 0 {
		jsonErr(w, http.StatusUnauthorized, "invalid sso login ticket")
		return
	}
	user, err := h.users.GetByID(r.Context(), *state.UserID)
	if err != nil || user == nil {
		jsonErr(w, http.StatusUnauthorized, "invalid sso login ticket")
		return
	}
	if !user.IsActive {
		jsonErr(w, http.StatusForbidden, "user is disabled")
		return
	}
	provider := ssoProviderOf(state)
	cfg, err := h.ssoConfig(r.Context(), provider)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "sso config error")
		return
	}
	requiresMFA, err := h.requiresMFA(r.Context(), user)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "mfa policy check failed")
		return
	}
	if requiresMFA && !cfg.TrustMFA {
		if !user.MFAEnabled || len(user.MFASecret) == 0 {
			h.startMFASetup(w, r, user, "sso", provider)
			return
		}
		mfaToken, err := h.newMFAChallenge(r.Context(), r, user, false, "sso", provider)
		if err != nil {
			jsonErr(w, http.StatusInternalServerError, "token error")
			return
		}
		jsonOK(w, map[string]any{"mfa_required": true, "mfa_token": mfaToken})
		return
	}
	options := repository.SessionCreateOptions{AuthMethod: "sso", AuthProvider: provider}
	if requiresMFA && cfg.TrustMFA {
		options.MFASatisfied = true
		options.MFASource = "trusted_oidc_provider"
	}
	h.completeLoginWithPayloadAndSession(w, r, user, map[string]string{"return_to": sanitizeReturnTo(state.ReturnTo)}, options)
}

func (h *AuthHandler) findOrCreateLarkUser(ctx context.Context, identity larkoauth.Identity) (*model.User, error) {
	enterpriseEmail := strings.TrimSpace(identity.EnterpriseEmail)
	if h.larkOAuth.RequireEnterpriseEmail && enterpriseEmail == "" {
		return nil, fmt.Errorf("lark enterprise_email is required")
	}
	if enterpriseEmail != "" && !larkEnterpriseEmailAllowed(enterpriseEmail, h.larkOAuth.EnterpriseEmailDomains) {
		return nil, fmt.Errorf("lark enterprise_email domain is not allowed")
	}

	input := repository.LarkIdentityInput{
		OpenID:      strings.TrimSpace(identity.OpenID),
		UnionID:     strings.TrimSpace(identity.UnionID),
		Email:       enterpriseEmail,
		DisplayName: strings.TrimSpace(identity.DisplayName),
		AvatarURL:   strings.TrimSpace(identity.AvatarURL),
	}
	if input.OpenID == "" {
		return nil, fmt.Errorf("lark identity missing open_id")
	}

	user, err := h.users.GetByLarkLoginIdentity(ctx, input.OpenID, input.UnionID)
	if err != nil {
		return nil, err
	}
	if user != nil {
		if err := h.users.BindLarkIdentity(ctx, user.ID, input); err != nil {
			return nil, err
		}
		return h.users.GetByID(ctx, user.ID)
	}

	if input.Email != "" {
		user, err = h.users.GetByEmail(ctx, input.Email)
		if err != nil {
			return nil, err
		}
		if user != nil {
			if user.IsProtected {
				return nil, fmt.Errorf("protected user cannot be auto-bound to lark")
			}
			if err := h.users.BindLarkIdentity(ctx, user.ID, input); err != nil {
				return nil, err
			}
			return h.users.GetByID(ctx, user.ID)
		}
	}

	passwordSeed, err := auth.NewTokenID()
	if err != nil {
		return nil, err
	}
	passwordHash, err := bcrypt.GenerateFromPassword([]byte(passwordSeed), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}
	input.PasswordHash = string(passwordHash)
	return h.users.CreateLarkDeveloper(ctx, h.uniqueLarkUsername(ctx, identity), input)
}

func (h *AuthHandler) findOrCreateSSOUser(ctx context.Context, identity oidcsso.Identity) (*model.User, error) {
	input := repository.SSOIdentityInput{
		Provider:    OIDCProviderKey,
		Subject:     strings.TrimSpace(identity.Subject),
		Email:       strings.TrimSpace(identity.Email),
		DisplayName: strings.TrimSpace(identity.Name),
		LarkOpenID:  strings.TrimSpace(identity.LarkOpenID),
		LarkUnionID: strings.TrimSpace(identity.LarkUnionID),
	}
	if input.Subject == "" {
		return nil, fmt.Errorf("sso identity missing subject")
	}
	if input.Email == "" {
		return nil, fmt.Errorf("sso identity missing email")
	}

	user, err := h.users.GetByExternalIdentity(ctx, input.Provider, input.Subject)
	if err != nil {
		return nil, err
	}
	if user != nil {
		return user, nil
	}
	if h.oidcSSO.RequireEnterpriseEmail && !larkEnterpriseEmailAllowed(input.Email, h.oidcSSO.EnterpriseEmailDomains) {
		slog.Warn("sso identity email domain is not allowed",
			"subject_present", input.Subject != "",
			"email_domain", emailDomainForLog(input.Email),
		)
		return nil, fmt.Errorf("sso identity email domain is not allowed")
	}
	if identity.EmailVerifiedClaimPresent && !identity.EmailVerified {
		slog.Warn("sso identity email is not verified",
			"subject_present", input.Subject != "",
			"email_domain", emailDomainForLog(input.Email),
			"email_verified_claim_present", identity.EmailVerifiedClaimPresent,
		)
	}
	if !identity.EmailVerifiedClaimPresent {
		slog.Warn("sso identity email_verified claim is missing",
			"subject_present", input.Subject != "",
			"email_domain", emailDomainForLog(input.Email),
		)
	}

	user, err = h.users.GetByEmail(ctx, input.Email)
	if err != nil {
		return nil, err
	}
	if user != nil {
		if user.IsProtected {
			return nil, fmt.Errorf("protected user cannot be auto-bound to sso")
		}
		if err := h.users.BindExternalIdentity(ctx, user.ID, input.Provider, input.Subject); err != nil {
			return nil, err
		}
		return h.users.GetByID(ctx, user.ID)
	}

	passwordSeed, err := auth.NewTokenID()
	if err != nil {
		return nil, err
	}
	passwordHash, err := bcrypt.GenerateFromPassword([]byte(passwordSeed), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}
	input.PasswordHash = string(passwordHash)
	return h.users.CreateSSODeveloper(ctx, h.uniqueSSOUsername(ctx, identity), input)
}

// cloudflareStatePrefix marks a login state as started with Cloudflare, so the
// shared callback and ticket endpoints know which provider it belongs to. The
// server writes it into the stored state, and only the stored value is read.
const cloudflareStatePrefix = "cf-"

var errSSOAccountNotFound = errors.New("no account with this email")

func ssoProviderOf(state *model.SSOLoginState) string {
	if strings.HasPrefix(state.State, cloudflareStatePrefix) {
		return CloudflareProviderKey
	}
	return OIDCProviderKey
}

func (h *AuthHandler) ssoConfig(ctx context.Context, provider string) (config.OIDCSSOConfig, error) {
	if provider == CloudflareProviderKey {
		return h.resolveCloudflareSSOConfig(ctx)
	}
	return h.resolveOIDCSSOConfig(ctx)
}

// resolveCloudflareSSOConfig works like resolveOIDCSSOConfig: each field from the environment when it sets
// it, otherwise from the settings page. Scopes are fixed and the provider's MFA is never trusted.
func (h *AuthHandler) resolveCloudflareSSOConfig(ctx context.Context) (config.OIDCSSOConfig, error) {
	cfg := config.OIDCSSOConfig(h.cloudflareSSO)
	cfg.Scopes = []string{"openid", "email", "profile"}
	cfg.TrustMFA = false
	if strings.TrimSpace(cfg.DisplayName) == "" {
		cfg.DisplayName = "Cloudflare"
	}
	if h.settings == nil {
		return cfg, nil
	}
	settings, err := h.settings.Get(ctx)
	if err != nil {
		return config.OIDCSSOConfig{}, err
	}
	secret, err := h.settings.GetSSOCloudflareClientSecret(ctx)
	if err != nil {
		return config.OIDCSSOConfig{}, err
	}
	return config.OIDCSSOConfig{
		Enabled:      settings.SSOCloudflareEnabled,
		DisplayName:  firstNonEmptyString(strings.TrimSpace(settings.SSOCloudflareDisplayName), "Cloudflare"),
		IssuerURL:    strings.TrimRight(strings.TrimSpace(settings.SSOCloudflareIssuerURL), "/"),
		ClientID:     strings.TrimSpace(settings.SSOCloudflareClientID),
		ClientSecret: strings.TrimSpace(secret),
		RedirectURL:  strings.TrimSpace(settings.SSOCloudflareRedirectURL),
		Scopes:       cfg.Scopes,
	}, nil
}

func (h *AuthHandler) ssoClient(provider string) oidcsso.Client {
	if h.oidcClient != nil {
		return h.oidcClient
	}
	client := oidcsso.NewHTTPClient()
	if provider == CloudflareProviderKey {
		// Cloudflare answers a refused code with a redirect to the callback.
		client.Client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	return client
}

// findCloudflareUser signs in to an existing account by email. A user has one
// external identity and the Authentik login and CLI tokens rely on it, so this
// never binds, creates or updates an account.
func (h *AuthHandler) findCloudflareUser(ctx context.Context, identity oidcsso.Identity) (*model.User, error) {
	if identity.EmailVerifiedClaimPresent && !identity.EmailVerified {
		return nil, fmt.Errorf("cloudflare identity email is not verified")
	}
	user, err := h.users.FindByExactEmail(ctx, identity.Email)
	if err != nil {
		return nil, err
	}
	if user == nil {
		return nil, errSSOAccountNotFound
	}
	if user.IsProtected {
		return nil, fmt.Errorf("protected user cannot sign in with cloudflare")
	}
	return user, nil
}

func (h *AuthHandler) handleSSOLarkRecipient(ctx context.Context, user *model.User, identity oidcsso.Identity) {
	if user == nil {
		return
	}
	larkUnionID := strings.TrimSpace(identity.LarkUnionID)
	if larkUnionID == "" {
		slog.Warn("sso identity missing lark_union_id", "user_id", user.ID, "username", user.Username, "email_domain", emailDomainForLog(identity.Email), "lark_open_id_present", strings.TrimSpace(identity.LarkOpenID) != "")
		h.notifyAdminsAboutSSOLarkIssue(ctx, "sso_lark_union_id_missing", "SSO login missing Lark Union ID", fmt.Sprintf("SSO login for %s (%s) did not include lark_union_id. Please check Authentik scope mapping or set the user's Lark Union ID manually.", user.Username, user.Email), user)
		return
	}
	currentUnionID := strings.TrimSpace(user.LarkUnionID)
	if currentUnionID != "" && currentUnionID != larkUnionID {
		slog.Warn("sso lark union id conflict", "user_id", user.ID, "username", user.Username, "existing_present", true, "claim_present", true)
		h.notifyAdminsAboutSSOLarkIssue(ctx, "sso_lark_union_id_conflict", "SSO Lark Union ID conflict", fmt.Sprintf("SSO login for %s (%s) returned a lark_union_id that differs from the existing value. DBRE kept the existing value. Please verify the user mapping.", user.Username, user.Email), user)
		return
	}
	updated, err := h.users.UpdateLarkUnionID(ctx, user.ID, larkUnionID)
	if err != nil {
		slog.Warn("sso lark union id auto-bind failed", "user_id", user.ID, "err", err)
		return
	}
	if updated {
		slog.Info("sso lark union id auto-bound", "user_id", user.ID, "username", user.Username)
	}
}

func (h *AuthHandler) notifyAdminsAboutSSOLarkIssue(ctx context.Context, notifType, title, body string, user *model.User) {
	if h.notifications == nil || h.users == nil {
		return
	}
	admins, err := h.users.ListUsersByAuthGroup(ctx, model.AuthGroupAdmin)
	if err != nil {
		slog.Warn("load sso alert admins failed", "err", err)
		return
	}
	adminIDs := make([]uint64, 0, len(admins))
	for _, admin := range admins {
		if admin.IsActive {
			adminIDs = append(adminIDs, admin.ID)
		}
	}
	var resourceID uint64
	if user != nil {
		resourceID = user.ID
	}
	h.notifications.Send(ctx, NotificationRoute{
		RecipientIDs: adminIDs,
		NotifyActor:  true,
		NotifType:    notifType,
		Title:        title,
		Body:         body,
		ResourceType: "user",
		ResourceID:   resourceID,
	})
}

func (h *AuthHandler) uniqueSSOUsername(ctx context.Context, identity oidcsso.Identity) string {
	base := ssoUsernameBase(identity)
	for suffix := 1; ; suffix++ {
		candidate := base
		if suffix > 1 {
			candidate = fmt.Sprintf("%s-%d", base, suffix)
		}
		existing, err := h.users.GetByUsername(ctx, candidate)
		if err != nil || existing == nil {
			return candidate
		}
	}
}

func ssoUsernameBase(identity oidcsso.Identity) string {
	source := strings.TrimSpace(identity.Email)
	if at := strings.Index(source, "@"); at > 0 {
		source = source[:at]
	}
	if source == "" {
		source = strings.TrimSpace(identity.Name)
	}
	if source == "" {
		source = firstNonEmptyString(identity.Subject, "sso-user")
	}
	var builder strings.Builder
	for _, char := range source {
		if unicode.IsLetter(char) || unicode.IsDigit(char) || char == '-' || char == '_' || char == '.' {
			builder.WriteRune(char)
		} else if unicode.IsSpace(char) {
			builder.WriteRune('-')
		}
	}
	base := strings.Trim(builder.String(), "-_.")
	if base == "" {
		return "sso-user"
	}
	return strings.ToLower(base)
}

func larkEnterpriseEmailAllowed(email string, allowedDomains []string) bool {
	normalizedEmail := strings.ToLower(strings.TrimSpace(email))
	at := strings.LastIndex(normalizedEmail, "@")
	if at < 0 || at == len(normalizedEmail)-1 {
		return false
	}
	if len(allowedDomains) == 0 {
		return true
	}
	domain := normalizedEmail[at+1:]
	for _, allowed := range allowedDomains {
		normalizedAllowed := strings.ToLower(strings.TrimSpace(allowed))
		if normalizedAllowed == "" {
			continue
		}
		if domain == normalizedAllowed || strings.HasSuffix(domain, "."+normalizedAllowed) {
			return true
		}
	}
	return false
}

func emailDomainForLog(email string) string {
	normalizedEmail := strings.ToLower(strings.TrimSpace(email))
	at := strings.LastIndex(normalizedEmail, "@")
	if at < 0 || at == len(normalizedEmail)-1 {
		return ""
	}
	return normalizedEmail[at+1:]
}

func (h *AuthHandler) resolveLarkOAuthConfig(ctx context.Context) (config.LarkOAuthConfig, error) {
	cfg := h.larkOAuth
	if h.settings == nil {
		return cfg, nil
	}

	settings, err := h.settings.Get(ctx)
	if err != nil {
		return config.LarkOAuthConfig{}, err
	}
	// The repository has put each field the environment sets over the page's value; the scopes and the
	// enterprise-email policy are not on the page and stay as the environment has them.
	cfg.Enabled = settings.LarkOAuthEnabled
	cfg.Site = firstNonEmptyString(strings.TrimSpace(settings.LarkOAuthSite), cfg.Site, "lark")
	cfg.RedirectURL = strings.TrimSpace(settings.LarkOAuthRedirectURL)
	cfg.AppID = strings.TrimSpace(settings.LarkAppID)
	secret, err := h.settings.GetLarkAppSecret(ctx)
	if err != nil {
		return config.LarkOAuthConfig{}, err
	}
	cfg.AppSecret = strings.TrimSpace(secret)
	return cfg, nil
}

// resolveOIDCSSOConfig gives the OIDC (Authentik) login. The settings repository already puts every field
// the environment sets over the page's value (env first, field by field); without a repository (tests) the
// environment alone is used. The enterprise-email policy is not on the page and comes from the environment.
func (h *AuthHandler) resolveOIDCSSOConfig(ctx context.Context) (config.OIDCSSOConfig, error) {
	cfg := h.oidcSSO
	if len(cfg.Scopes) == 0 {
		cfg.Scopes = []string{"openid", "profile", "email", "dbre"}
	}
	if strings.TrimSpace(cfg.DisplayName) == "" {
		cfg.DisplayName = "Authentik"
	}
	if h.settings == nil {
		return cfg, nil
	}
	settings, err := h.settings.Get(ctx)
	if err != nil {
		return config.OIDCSSOConfig{}, err
	}
	secret, err := h.settings.GetSSOOIDCClientSecret(ctx)
	if err != nil {
		return config.OIDCSSOConfig{}, err
	}
	fromPage := config.OIDCSSOConfig{
		Enabled:                settings.SSOOIDCEnabled,
		DisplayName:            firstNonEmptyString(strings.TrimSpace(settings.SSOOIDCDisplayName), "Authentik"),
		IssuerURL:              strings.TrimRight(strings.TrimSpace(settings.SSOOIDCIssuerURL), "/"),
		ClientID:               strings.TrimSpace(settings.SSOOIDCClientID),
		ClientSecret:           strings.TrimSpace(secret),
		RedirectURL:            strings.TrimSpace(settings.SSOOIDCRedirectURL),
		Scopes:                 cfg.Scopes,
		TrustMFA:               settings.SSOOIDCTrustMFA,
		RequireEnterpriseEmail: cfg.RequireEnterpriseEmail,
		EnterpriseEmailDomains: cfg.EnterpriseEmailDomains,
	}
	if len(settings.SSOOIDCScopes) > 0 {
		fromPage.Scopes = settings.SSOOIDCScopes
	}
	return fromPage, nil
}

func (h *AuthHandler) uniqueLarkUsername(ctx context.Context, identity larkoauth.Identity) string {
	base := larkUsernameBase(identity)
	for suffix := 1; ; suffix++ {
		candidate := base
		if suffix > 1 {
			candidate = fmt.Sprintf("%s-%d", base, suffix)
		}
		existing, err := h.users.GetByUsername(ctx, candidate)
		if err != nil || existing == nil {
			return candidate
		}
	}
}

func larkUsernameBase(identity larkoauth.Identity) string {
	source := strings.TrimSpace(identity.EnterpriseEmail)
	if at := strings.Index(source, "@"); at > 0 {
		source = source[:at]
	}
	if source == "" {
		source = strings.TrimSpace(identity.Email)
		if at := strings.Index(source, "@"); at > 0 {
			source = source[:at]
		}
	}
	if source == "" {
		source = strings.TrimSpace(identity.DisplayName)
	}
	if source == "" {
		source = firstNonEmptyString(identity.UnionID, identity.OpenID, "lark-user")
	}

	var builder strings.Builder
	for _, char := range source {
		if unicode.IsLetter(char) || unicode.IsDigit(char) || char == '-' || char == '_' || char == '.' {
			builder.WriteRune(char)
		} else if unicode.IsSpace(char) {
			builder.WriteRune('-')
		}
	}
	base := strings.Trim(builder.String(), "-_.")
	if base == "" {
		return "lark-user"
	}
	return strings.ToLower(base)
}

func sanitizeReturnTo(value string) string {
	value = strings.TrimSpace(value)
	if value == "" || !strings.HasPrefix(value, "/") || strings.HasPrefix(value, "//") || strings.Contains(value, "://") {
		return "/"
	}
	return value
}

func larkLoginRedirect(ticket string, errorCode string) string {
	values := url.Values{}
	if strings.TrimSpace(ticket) != "" {
		values.Set("lark_ticket", strings.TrimSpace(ticket))
	} else if strings.TrimSpace(errorCode) != "" {
		values.Set("lark_error", strings.TrimSpace(errorCode))
	}
	if encoded := values.Encode(); encoded != "" {
		return "/login?" + encoded
	}
	return "/login"
}

func larkLoginOAuthErrorCode(value string) string {
	if strings.TrimSpace(value) == "access_denied" {
		return "access_denied"
	}
	return "login_failed"
}

func ssoLoginRedirect(ticket string, errorCode string) string {
	values := url.Values{}
	if strings.TrimSpace(ticket) != "" {
		values.Set("sso_ticket", strings.TrimSpace(ticket))
	} else if strings.TrimSpace(errorCode) != "" {
		values.Set("sso_error", strings.TrimSpace(errorCode))
	}
	if encoded := values.Encode(); encoded != "" {
		return "/login?" + encoded
	}
	return "/login"
}

func ssoOAuthErrorCode(value string) string {
	if strings.TrimSpace(value) == "access_denied" {
		return "access_denied"
	}
	return "login_failed"
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func (h *AuthHandler) completeLogin(w http.ResponseWriter, r *http.Request, user *model.User) {
	h.completeLoginWithPayload(w, r, user, nil)
}

func (h *AuthHandler) completeLoginWithPayload(w http.ResponseWriter, r *http.Request, user *model.User, extra map[string]string) {
	h.completeLoginWithPayloadAndSession(w, r, user, extra, repository.SessionCreateOptions{AuthMethod: "password"})
}

func (h *AuthHandler) completeLoginWithPayloadAndSession(w http.ResponseWriter, r *http.Request, user *model.User, extra map[string]string, sessionOptions repository.SessionCreateOptions) {
	rawRefresh, hashRefresh, err := auth.NewRefreshToken()
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "token error")
		return
	}

	expiresAt := time.Now().Add(auth.RefreshTokenTTL)
	session, err := h.sessions.CreateWithOptions(r.Context(), user.ID, hashRefresh,
		r.Header.Get("User-Agent"), clientIP(r), expiresAt, sessionOptions)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "session error")
		return
	}

	accessToken, err := auth.NewAccessToken(user.ID, user.Username, session.ID, h.jwtSecret)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "token error")
		return
	}

	http.SetCookie(w, h.refreshCookie(r, rawRefresh, expiresAt))

	h.logAudit(r, repository.AuditEntry{
		ActorID:    &user.ID,
		ActorName:  user.Username,
		ActionType: "login",
	})

	payload := map[string]string{"access_token": accessToken}
	for key, value := range extra {
		payload[key] = value
	}
	jsonOK(w, payload)
}

func (h *AuthHandler) startMFASetup(w http.ResponseWriter, r *http.Request, user *model.User, authMethod, authProvider string) {
	key, err := totp.Generate(totp.GenerateOpts{
		Issuer:      "DBRE Maestro",
		AccountName: user.Username,
	})
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "mfa setup failed")
		return
	}
	if err := h.users.StoreMFASecret(r.Context(), user.ID, key.Secret()); err != nil {
		jsonErr(w, http.StatusInternalServerError, "mfa setup failed")
		return
	}
	mfaToken, err := h.newMFAChallenge(r.Context(), r, user, true, authMethod, authProvider)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "token error")
		return
	}
	qrDataURL, err := totpQRCodeDataURL(key)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "mfa setup failed")
		return
	}
	jsonOK(w, map[string]any{
		"mfa_setup_required": true,
		"mfa_token":          mfaToken,
		"otp_auth_url":       key.URL(),
		"mfa_secret":         key.Secret(),
		"qr_data_url":        qrDataURL,
	})
}

// newMFAChallenge records that user must enter a TOTP code to finish a sign-in that started with authMethod
// (and authProvider for SSO), so the session created afterwards says how the user really signed in.
func (h *AuthHandler) newMFAChallenge(ctx context.Context, r *http.Request, user *model.User, setup bool, authMethod, authProvider string) (string, error) {
	if h.mfaChallenges == nil {
		return "", fmt.Errorf("mfa challenge repository is not configured")
	}
	tokenID, err := auth.NewTokenID()
	if err != nil {
		return "", err
	}
	createdIP := clientIP(r)
	expiresAt := time.Now().Add(auth.MFAChallengeTTL)
	if err := h.mfaChallenges.Create(ctx, model.MFAChallenge{
		TokenID:      tokenID,
		UserID:       user.ID,
		Setup:        setup,
		AuthMethod:   authMethod,
		AuthProvider: authProvider,
		ExpiresAt:    expiresAt,
		CreatedIP:    &createdIP,
	}); err != nil {
		return "", err
	}
	return auth.NewMFAChallengeTokenWithID(user.ID, user.Username, setup, tokenID, h.jwtSecret)
}

// POST /auth/mfa/verify
func (h *AuthHandler) VerifyMFA(w http.ResponseWriter, r *http.Request) {
	var req struct {
		MFAToken string `json:"mfa_token"`
		Code     string `json:"code"`
	}
	if err := bindJSON(r, &req); err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	claims, err := auth.ParseMFAChallengeToken(strings.TrimSpace(req.MFAToken), h.jwtSecret)
	if err != nil {
		jsonErr(w, http.StatusUnauthorized, "invalid mfa token")
		return
	}
	if claims.ID == "" || h.mfaChallenges == nil {
		jsonErr(w, http.StatusUnauthorized, "invalid mfa challenge")
		return
	}
	if !h.allowMFAVerifyAttempt(w, r, claims) {
		return
	}
	challenge, err := h.mfaChallenges.GetByTokenID(r.Context(), claims.ID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "mfa challenge check failed")
		return
	}
	if !validMFAChallenge(challenge, claims) {
		jsonErr(w, http.StatusUnauthorized, "invalid mfa challenge")
		return
	}
	user, err := h.users.GetByID(r.Context(), claims.UserID)
	if err != nil || user == nil {
		jsonErr(w, http.StatusUnauthorized, "user not found")
		return
	}
	if !user.IsActive {
		jsonErr(w, http.StatusUnauthorized, "user is disabled")
		return
	}
	requiresMFA, err := h.requiresMFA(r.Context(), user)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "mfa policy check failed")
		return
	}
	if !requiresMFA {
		jsonErr(w, http.StatusBadRequest, "mfa is not required")
		return
	}
	secret, err := h.users.DecryptMFASecret(user)
	if err != nil || secret == "" {
		jsonErr(w, http.StatusUnauthorized, "mfa is not configured")
		return
	}
	if !totp.Validate(strings.TrimSpace(req.Code), secret) {
		if err := h.mfaChallenges.RecordFailedAttempt(r.Context(), challenge.ID, mfaMaxAttempts); err != nil {
			jsonErr(w, http.StatusInternalServerError, "mfa challenge update failed")
			return
		}
		h.logAudit(r, repository.AuditEntry{
			ActorID:      &user.ID,
			ActorName:    user.Username,
			ActionType:   "mfa_failed",
			ResourceType: "auth",
		})
		jsonErr(w, http.StatusUnauthorized, "invalid mfa code")
		return
	}
	used, err := h.mfaChallenges.MarkUsed(r.Context(), challenge.ID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "mfa challenge update failed")
		return
	}
	if !used {
		jsonErr(w, http.StatusUnauthorized, "invalid mfa challenge")
		return
	}
	if claims.Setup || !user.MFAEnabled {
		if err := h.users.EnableMFA(r.Context(), user.ID); err != nil {
			jsonErr(w, http.StatusInternalServerError, "enable mfa failed")
			return
		}
		h.logAudit(r, repository.AuditEntry{
			ActorID:      &user.ID,
			ActorName:    user.Username,
			ActionType:   "mfa_enable",
			ResourceType: "auth",
		})
	}
	// The session records how the sign-in started, not that a code was typed: a Cloudflare, Authentik or Lark
	// sign-in that needed a code is still that sign-in. Challenges from before the columns existed say password.
	authMethod := strings.TrimSpace(challenge.AuthMethod)
	if authMethod == "" {
		authMethod = "password"
	}
	h.completeLoginWithPayloadAndSession(w, r, user, nil, repository.SessionCreateOptions{
		AuthMethod:   authMethod,
		AuthProvider: strings.TrimSpace(challenge.AuthProvider),
		MFASatisfied: true,
		MFASource:    "platform_totp",
	})
}

func validMFAChallenge(challenge *model.MFAChallenge, claims *auth.MFAChallengeClaims) bool {
	if challenge == nil || claims == nil {
		return false
	}
	if challenge.UserID != claims.UserID || challenge.Setup != claims.Setup {
		return false
	}
	if challenge.UsedAt != nil || challenge.RevokedAt != nil {
		return false
	}
	return time.Now().Before(challenge.ExpiresAt)
}

// POST /auth/refresh
func (h *AuthHandler) Refresh(w http.ResponseWriter, r *http.Request) {
	if !h.allowAuthAttempt(w, r, h.refreshRateLimiter, "refresh", "") {
		return
	}
	cookie, err := r.Cookie("refresh_token")
	if err != nil {
		jsonErr(w, http.StatusUnauthorized, "missing refresh token")
		return
	}

	hash := auth.HashRefreshToken(cookie.Value)
	session, err := h.sessions.GetByTokenHash(r.Context(), hash)
	if err != nil || session == nil {
		jsonErr(w, http.StatusUnauthorized, "invalid refresh token")
		return
	}
	if !h.allowRefreshForUser(w, r, session.UserID) {
		return
	}
	if session.RevokedAt != nil {
		if time.Since(*session.RevokedAt) <= refreshReuseGraceWindow {
			// Benign multi-tab race: another tab (e.g. one opened from a
			// Lark ticket link) already rotated this same shared cookie.
			// Don't clear it — the browser's current cookie is that tab's
			// valid new one. Just fail this request; the client retries.
			jsonErr(w, http.StatusUnauthorized, "stale refresh token")
			return
		}
		h.sessions.RevokeAllForUser(r.Context(), session.UserID)
		http.SetCookie(w, h.clearRefreshCookie(r))
		h.logAudit(r, repository.AuditEntry{
			ActorID:      &session.UserID,
			ActionType:   "refresh_token_reuse_detected",
			ResourceType: "session",
			ResourceID:   &session.ID,
			Details: map[string]any{
				"session_id": session.ID,
				"revoked_at": session.RevokedAt,
			},
		})
		jsonErr(w, http.StatusUnauthorized, "refresh token reuse detected")
		return
	}
	if time.Now().After(session.ExpiresAt) {
		jsonErr(w, http.StatusUnauthorized, "refresh token expired or revoked")
		return
	}

	// Rotate: revoke old, issue new
	h.sessions.Revoke(r.Context(), hash)

	user, err := h.users.GetByID(r.Context(), session.UserID)
	if err != nil || user == nil {
		jsonErr(w, http.StatusUnauthorized, "user not found")
		return
	}
	if !user.IsActive {
		h.sessions.RevokeAllForUser(r.Context(), user.ID)
		jsonErr(w, http.StatusUnauthorized, "user is disabled")
		return
	}
	requiresMFA, err := h.requiresMFA(r.Context(), user)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "mfa policy check failed")
		return
	}
	if requiresMFA && (!user.MFAEnabled || len(user.MFASecret) == 0) && !(session.MFASatisfied && session.MFASource == "trusted_oidc_provider") {
		h.sessions.RevokeAllForUser(r.Context(), user.ID)
		jsonErr(w, http.StatusUnauthorized, "mfa required")
		return
	}

	rawRefresh, hashRefresh, err := auth.NewRefreshToken()
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "token error")
		return
	}

	expiresAt := time.Now().Add(auth.RefreshTokenTTL)
	newSession, err := h.sessions.CreateWithOptions(r.Context(), user.ID, hashRefresh,
		r.Header.Get("User-Agent"), clientIP(r), expiresAt, repository.SessionCreateOptions{
			AuthMethod:   session.AuthMethod,
			AuthProvider: session.AuthProvider,
			MFASatisfied: session.MFASatisfied,
			MFASource:    session.MFASource,
		})
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "session error")
		return
	}

	accessToken, err := auth.NewAccessToken(user.ID, user.Username, newSession.ID, h.jwtSecret)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "token error")
		return
	}

	http.SetCookie(w, h.refreshCookie(r, rawRefresh, expiresAt))

	// The page boot always follows a refresh with GET /auth/me; returning the
	// same payload here saves that round trip. A failure to build it must not
	// fail the refresh: the client falls back to /auth/me when "user" is absent.
	response := map[string]any{"access_token": accessToken}
	if view, errMessage := h.currentUserView(r.Context(), currentUserViewInput{
		UserID:       user.ID,
		Username:     user.Username,
		IsProtected:  user.IsProtected,
		IsActive:     user.IsActive,
		AuthMethod:   session.AuthMethod,
		AuthProvider: session.AuthProvider,
	}); errMessage == "" {
		response["user"] = view
	}
	jsonOK(w, response)
}

// POST /auth/logout
func (h *AuthHandler) Logout(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie("refresh_token")
	if err == nil {
		hash := auth.HashRefreshToken(cookie.Value)
		h.sessions.Revoke(r.Context(), hash)
	}

	http.SetCookie(w, h.clearRefreshCookie(r))

	userID := middleware.UserIDFromCtx(r.Context())
	username := middleware.UsernameFromCtx(r.Context())
	if userID != 0 {
		h.logAudit(r, repository.AuditEntry{
			ActorID:    &userID,
			ActorName:  username,
			ActionType: "logout",
		})
	}

	w.WriteHeader(http.StatusNoContent)
}

func (h *AuthHandler) ListSessions(w http.ResponseWriter, r *http.Request) {
	userID := middleware.UserIDFromCtx(r.Context())
	sessions, err := h.sessions.ListForUserLimit(r.Context(), userID, sessionListLimit)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "load sessions failed")
		return
	}
	if sessions == nil {
		sessions = []model.Session{}
	}
	jsonOK(w, map[string]any{
		"sessions":           sessions,
		"current_session_id": middleware.SessionIDFromCtx(r.Context()),
	})
}

func (h *AuthHandler) RevokeSession(w http.ResponseWriter, r *http.Request) {
	userID := middleware.UserIDFromCtx(r.Context())
	sessionID, ok := parseAuthUintParam(w, r, "id")
	if !ok {
		return
	}
	revoked, err := h.sessions.RevokeByIDForUser(r.Context(), sessionID, userID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "revoke session failed")
		return
	}
	if !revoked {
		jsonErr(w, http.StatusNotFound, "session not found")
		return
	}
	h.logAudit(r, repository.AuditEntry{
		ActorID:      &userID,
		ActorName:    middleware.UsernameFromCtx(r.Context()),
		ActionType:   "session_revoke",
		ResourceType: "session",
		ResourceID:   &sessionID,
	})
	w.WriteHeader(http.StatusNoContent)
}

func (h *AuthHandler) RevokeSessions(w http.ResponseWriter, r *http.Request) {
	userID := middleware.UserIDFromCtx(r.Context())
	if err := h.sessions.RevokeAllForUser(r.Context(), userID); err != nil {
		jsonErr(w, http.StatusInternalServerError, "revoke sessions failed")
		return
	}
	http.SetCookie(w, h.clearRefreshCookie(r))
	h.logAudit(r, repository.AuditEntry{
		ActorID:      &userID,
		ActorName:    middleware.UsernameFromCtx(r.Context()),
		ActionType:   "session_revoke_all",
		ResourceType: "session",
	})
	w.WriteHeader(http.StatusNoContent)
}

// GET /auth/me
func (h *AuthHandler) Me(w http.ResponseWriter, r *http.Request) {
	userID := middleware.UserIDFromCtx(r.Context())
	if userID == 0 {
		jsonErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	user, err := h.users.GetByID(r.Context(), userID)
	if err != nil || user == nil {
		jsonErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	authMethod := ""
	authProvider := ""
	if h.sessions != nil {
		session, err := h.sessions.GetByID(r.Context(), middleware.SessionIDFromCtx(r.Context()))
		if err != nil {
			jsonErr(w, http.StatusInternalServerError, "load session failed")
			return
		}
		if session != nil {
			authMethod = session.AuthMethod
			authProvider = session.AuthProvider
		}
	}

	view, errMessage := h.currentUserView(r.Context(), currentUserViewInput{
		UserID:       userID,
		Username:     middleware.UsernameFromCtx(r.Context()),
		IsProtected:  user.IsProtected,
		IsActive:     user.IsActive,
		AuthMethod:   authMethod,
		AuthProvider: authProvider,
	})
	if errMessage != "" {
		jsonErr(w, http.StatusInternalServerError, errMessage)
		return
	}
	jsonOK(w, view)
}

type currentUserViewInput struct {
	UserID       uint64
	Username     string
	IsProtected  bool
	IsActive     bool
	AuthMethod   string
	AuthProvider string
}

// currentUserView builds the "who am I" payload. GET /auth/me and POST
// /auth/refresh both return it, so the frontend can skip the /auth/me round
// trip when it boots from a refresh. Returns a non-empty message on failure.
func (h *AuthHandler) currentUserView(ctx context.Context, in currentUserViewInput) (map[string]any, string) {
	authGroupRecords, err := h.users.GetAuthGroupRecords(ctx, in.UserID)
	if err != nil {
		return nil, "load auth groups failed"
	}

	permissions, err := h.users.GetEffectivePermissionKeys(ctx, in.UserID)
	if err != nil {
		return nil, "load permissions failed"
	}
	if permissions == nil {
		permissions = []string{}
	}

	dbConnectionIDs, err := h.users.GetEffectiveDBConnectionIDs(ctx, in.UserID)
	if err != nil {
		return nil, "load db scopes failed"
	}
	if dbConnectionIDs == nil {
		dbConnectionIDs = []uint64{}
	}

	type authGroupView struct {
		ID          uint64 `json:"id"`
		GroupKey    string `json:"group_key"`
		Name        string `json:"name"`
		IsSystem    bool   `json:"is_system"`
		IsProtected bool   `json:"is_protected"`
	}

	authGroupViews := make([]authGroupView, 0, len(authGroupRecords))
	for _, record := range authGroupRecords {
		authGroupViews = append(authGroupViews, authGroupView{
			ID:          record.ID,
			GroupKey:    record.GroupKey,
			Name:        record.Name,
			IsSystem:    record.IsSystem,
			IsProtected: record.IsProtected,
		})
	}

	return map[string]any{
		"id":                in.UserID,
		"username":          in.Username,
		"protected":         in.IsProtected,
		"is_active":         in.IsActive,
		"auth_groups":       authGroupViews,
		"permissions":       permissions,
		"db_connection_ids": dbConnectionIDs,
		"auth_method":       in.AuthMethod,
		"auth_provider":     in.AuthProvider,
	}, ""
}

func validatePassword(pw string) error {
	if len(pw) < 8 {
		return errStr("password must be at least 8 characters")
	}
	var hasUpper, hasLower, hasDigit bool
	for _, c := range pw {
		switch {
		case unicode.IsUpper(c):
			hasUpper = true
		case unicode.IsLower(c):
			hasLower = true
		case unicode.IsDigit(c):
			hasDigit = true
		}
	}
	if !hasUpper || !hasLower || !hasDigit {
		return errStr("password must contain uppercase, lowercase, and digit characters")
	}
	return nil
}

func (h *AuthHandler) allowAuthAttempt(w http.ResponseWriter, r *http.Request, limiter requestRateLimiter, action string, subject string) bool {
	key := clientIP(r)
	if subject != "" {
		key += ":" + subject
	}
	if limiter == nil || limiter.Allow(key, time.Now()) {
		return true
	}
	h.logAudit(r, repository.AuditEntry{
		ActionType:   "auth_rate_limited",
		ResourceType: "auth",
		Details: map[string]any{
			"action":  action,
			"subject": subject,
		},
	})
	jsonErr(w, http.StatusTooManyRequests, fmt.Sprintf("%s rate limit exceeded", action))
	return false
}

// allowRefreshForUser limits how often one user may refresh, wherever the
// requests come from. It runs after the session lookup because the user is
// only known from the refresh token.
func (h *AuthHandler) allowRefreshForUser(w http.ResponseWriter, r *http.Request, userID uint64) bool {
	if h.refreshUserRateLimiter == nil || h.refreshUserRateLimiter.Allow(fmt.Sprintf("user:%d", userID), time.Now()) {
		return true
	}
	h.logAudit(r, repository.AuditEntry{
		ActorID:      &userID,
		ActionType:   "auth_rate_limited",
		ResourceType: "auth",
		Details: map[string]any{
			"action":  "refresh",
			"subject": fmt.Sprintf("user:%d", userID),
		},
	})
	jsonErr(w, http.StatusTooManyRequests, "refresh rate limit exceeded")
	return false
}

func (h *AuthHandler) allowMFAVerifyAttempt(w http.ResponseWriter, r *http.Request, claims *auth.MFAChallengeClaims) bool {
	if h.mfaVerifyRateLimiter == nil || claims == nil {
		return true
	}
	now := time.Now()
	keys := []string{
		"ip:" + clientIP(r),
		fmt.Sprintf("user:%d", claims.UserID),
		"token:" + claims.ID,
	}
	for _, key := range keys {
		if h.mfaVerifyRateLimiter.Allow(key, now) {
			continue
		}
		h.logAudit(r, repository.AuditEntry{
			ActorID:      &claims.UserID,
			ActorName:    claims.Username,
			ActionType:   "auth_rate_limited",
			ResourceType: "auth",
			Details: map[string]any{
				"action": "mfa_verify",
			},
		})
		jsonErr(w, http.StatusTooManyRequests, "mfa verify rate limit exceeded")
		return false
	}
	return true
}

// RequiresMFA reports whether the MFA policy applies to user; the bearer auth
// path uses it to mirror the browser SSO rule.
func (h *AuthHandler) RequiresMFA(ctx context.Context, user *model.User) (bool, error) {
	return h.requiresMFA(ctx, user)
}

// OIDCTrustsMFA reports the effective SSO "trust the IdP for MFA" setting,
// env overridden by the Settings UI, the same value the browser SSO login uses.
func (h *AuthHandler) OIDCTrustsMFA(ctx context.Context) (bool, error) {
	cfg, err := h.resolveOIDCSSOConfig(ctx)
	if err != nil {
		return false, err
	}
	return cfg.TrustMFA, nil
}

func (h *AuthHandler) requiresMFA(ctx context.Context, user *model.User) (bool, error) {
	if h.mfaEnforcement == MFAEnforcementDisabled {
		return false, nil
	}
	if h.mfaEnforcement == MFAEnforcementRequiredForAdmins {
		return h.users.RequiresMFA(ctx, user)
	}
	return false, nil
}

func normalizeMFAEnforcement(value string) MFAEnforcement {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case string(MFAEnforcementRequiredForAdmins):
		return MFAEnforcementRequiredForAdmins
	default:
		return MFAEnforcementDisabled
	}
}

func (h *AuthHandler) refreshCookie(r *http.Request, value string, expiresAt time.Time) *http.Cookie {
	return &http.Cookie{
		Name:     "refresh_token",
		Value:    value,
		Path:     refreshCookiePath,
		Expires:  expiresAt,
		HttpOnly: true,
		Secure:   h.refreshCookieSecure || r.TLS != nil,
		SameSite: http.SameSiteStrictMode,
	}
}

func (h *AuthHandler) clearRefreshCookie(r *http.Request) *http.Cookie {
	return &http.Cookie{
		Name:     "refresh_token",
		Value:    "",
		Path:     refreshCookiePath,
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   h.refreshCookieSecure || r.TLS != nil,
		SameSite: http.SameSiteStrictMode,
	}
}

func (h *AuthHandler) logAudit(r *http.Request, entry repository.AuditEntry) {
	if h.audit == nil {
		return
	}
	if entry.IPAddress == "" {
		entry.IPAddress = clientIP(r)
	}
	_ = h.audit.Log(r.Context(), entry)
}

func (h *AuthHandler) logLoginFailed(r *http.Request, actorID *uint64, username string, reason string) {
	h.logAudit(r, repository.AuditEntry{
		ActorID:      actorID,
		ActorName:    username,
		ActionType:   "login_failed",
		ResourceType: "auth",
		Details: map[string]any{
			"reason": reason,
		},
	})
}

func totpQRCodeDataURL(key *otp.Key) (string, error) {
	img, err := key.Image(220, 220)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}

func parseAuthUintParam(w http.ResponseWriter, r *http.Request, name string) (uint64, bool) {
	value := strings.TrimSpace(chi.URLParam(r, name))
	id, err := strconv.ParseUint(value, 10, 64)
	if err != nil || id == 0 {
		jsonErr(w, http.StatusBadRequest, "invalid "+name)
		return 0, false
	}
	return id, true
}

type errStr string

func (e errStr) Error() string { return string(e) }

func clientIP(r *http.Request) string {
	if ip := r.Header.Get("X-Real-IP"); ip != "" {
		return normalizeClientIP(ip)
	}
	if ip := r.Header.Get("X-Forwarded-For"); ip != "" {
		return normalizeClientIP(strings.SplitN(ip, ",", 2)[0])
	}
	return normalizeClientIP(r.RemoteAddr)
}

func normalizeClientIP(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(value); err == nil {
		return strings.Trim(host, "[]")
	}
	return strings.Trim(value, "[]")
}
