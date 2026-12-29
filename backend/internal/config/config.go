package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"github.com/dbre-maestro/maestro/internal/model"
	"log/slog"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/dbre-maestro/maestro/internal/netguard"
	"github.com/dbre-maestro/maestro/internal/pool"
	"github.com/go-sql-driver/mysql"
)

type Config struct {
	Port   string
	AppEnv string
	// Versions of the tools the image was built with (set by the Dockerfile).
	// Empty outside the image: the tools are then probed instead.
	BundledGhostVersion          string
	BundledPerconaToolkitVersion string
	MFAEnforcement               string
	DBDSN                        string
	MigrationDSN                 string
	JWTSecret                    []byte
	EncryptionKey                []byte
	AppBaseURL                   string
	StaticDir                    string
	RunMigrationsOnStartup       bool
	AWSSecretsManagerEnabled     bool
	AWSSecretsManagerRegion      string
	AWSSecretsManagerSecretID    string
	RefreshCookieSecure          bool
	LarkWebhookURL               string // optional; empty = Lark notifications disabled
	LarkOAuth                    LarkOAuthConfig
	OIDCSSO                      OIDCSSOConfig
	OIDCBearer                   OIDCBearerConfig
	CloudflareSSO                CloudflareSSOConfig
	CloudflareBearer             OIDCBearerConfig
	PoolProfiles                 map[pool.Profile]pool.ProfileConfig
	ShadowReadonlyPoolEnabled    bool
	DBConnectionHostPolicy       netguard.Config
	// SlowQueryDSN connects to the aurora_monitor schema (e.g. mainnet_dbms)
	// read by slow query governance; empty disables the feature.
	SlowQueryDSN string
}

type LarkOAuthConfig struct {
	Enabled                bool
	Site                   string
	AppID                  string
	AppSecret              string
	RedirectURL            string
	Scopes                 []string
	RequireEnterpriseEmail bool
	EnterpriseEmailDomains []string
}

func (c LarkOAuthConfig) Configured() bool {
	return c.Enabled && c.AppID != "" && c.AppSecret != "" && c.RedirectURL != ""
}

type OIDCSSOConfig struct {
	Enabled                bool
	DisplayName            string
	IssuerURL              string
	ClientID               string
	ClientSecret           string
	RedirectURL            string
	Scopes                 []string
	TrustMFA               bool
	RequireEnterpriseEmail bool
	EnterpriseEmailDomains []string
}

func (c OIDCSSOConfig) Configured() bool {
	return c.Enabled && c.IssuerURL != "" && c.ClientID != "" && c.ClientSecret != "" && c.RedirectURL != ""
}

// CloudflareSSOConfig is the Cloudflare Access login offered next to OIDCSSO. It
// uses the same flow, but signs in to existing users by email only and never
// satisfies the platform MFA policy (TrustMFA stays false).
type CloudflareSSOConfig OIDCSSOConfig

func (c CloudflareSSOConfig) Configured() bool {
	return OIDCSSOConfig(c).Configured()
}

// OIDCBearerConfig accepts IdP-issued tokens as `Authorization: Bearer`, for
// CLI use without a browser session. IssuerURL must equal the issuer in the
// provider's discovery document verbatim (Authentik's ends with a slash);
// Audiences lists the client ids whose tokens are accepted.
type OIDCBearerConfig struct {
	IssuerURL string
	Audiences []string
}

func (c OIDCBearerConfig) Configured() bool {
	return c.IssuerURL != "" && len(c.Audiences) > 0
}

func validateBearer(prefix string, c OIDCBearerConfig) error {
	if (c.IssuerURL == "") != (len(c.Audiences) == 0) {
		return fmt.Errorf("%s_ISSUER_URL and %s_AUDIENCES must be set together", prefix, prefix)
	}
	if c.IssuerURL != "" {
		if u, err := url.Parse(c.IssuerURL); err != nil || u.Scheme != "https" || u.Host == "" {
			return fmt.Errorf("%s_ISSUER_URL must be an https URL", prefix)
		}
	}
	return nil
}

func (c OIDCSSOConfig) ScopesOrDefault() []string {
	if len(c.Scopes) > 0 {
		return c.Scopes
	}
	return []string{"openid", "profile", "email", "dbre"}
}

func Load() (*Config, error) {
	c := &Config{
		Port:                         getEnv("PORT", "8080"),
		AppEnv:                       normalizeAppEnv(getEnv("APP_ENV", "development")),
		BundledGhostVersion:          strings.TrimSpace(getEnv("GH_OST_VERSION", "")),
		BundledPerconaToolkitVersion: strings.TrimSpace(getEnv("PERCONA_TOOLKIT_VERSION", "")),
		DBDSN:                        os.Getenv("DB_DSN"),
		MigrationDSN:                 os.Getenv("MIGRATION_DSN"),
		AppBaseURL:                   strings.TrimRight(os.Getenv("APP_BASE_URL"), "/"),
		StaticDir:                    strings.TrimSpace(os.Getenv("STATIC_DIR")),
		RunMigrationsOnStartup:       true,
		AWSSecretsManagerRegion:      strings.TrimSpace(os.Getenv("AWS_SM_REGION")),
		AWSSecretsManagerSecretID:    strings.TrimSpace(os.Getenv("AWS_SM_SECRET_ID")),
		DBConnectionHostPolicy: netguard.Config{
			Enforcement:   os.Getenv("DB_CONNECTION_HOST_POLICY_ENFORCEMENT"),
			HostAllowlist: netguard.SplitCSV(os.Getenv("DB_CONNECTION_HOST_ALLOWLIST")),
			CIDRAllowlist: netguard.SplitCSV(os.Getenv("DB_CONNECTION_CIDR_ALLOWLIST")),
			CIDRDenylist:  netguard.SplitCSV(os.Getenv("DB_CONNECTION_CIDR_DENYLIST")),
		},
		PoolProfiles: map[pool.Profile]pool.ProfileConfig{
			pool.ProfileQuery:         pool.DefaultConfigForProfile(pool.ProfileQuery),
			pool.ProfileExec:          pool.DefaultConfigForProfile(pool.ProfileExec),
			pool.ProfileMetadata:      pool.DefaultConfigForProfile(pool.ProfileMetadata),
			pool.ProfileScopedPGQuery: pool.DefaultConfigForProfile(pool.ProfileScopedPGQuery),
			pool.ProfileShadowTarget:  pool.DefaultConfigForProfile(pool.ProfileShadowTarget),
			pool.ProfileShadowMeta:    pool.DefaultConfigForProfile(pool.ProfileShadowMeta),
		},
	}
	c.MFAEnforcement = defaultMFAEnforcement(c.AppEnv)

	if raw := os.Getenv("AWS_SM_ENABLE"); raw != "" {
		enabled, err := strconv.ParseBool(raw)
		if err != nil {
			return nil, fmt.Errorf("AWS_SM_ENABLE must be a boolean: %w", err)
		}
		c.AWSSecretsManagerEnabled = enabled
	}
	if raw := os.Getenv("DB_SHADOW_READONLY_POOL_ENABLED"); raw != "" {
		enabled, err := strconv.ParseBool(raw)
		if err != nil {
			return nil, fmt.Errorf("DB_SHADOW_READONLY_POOL_ENABLED must be a boolean: %w", err)
		}
		c.ShadowReadonlyPoolEnabled = enabled
	}

	jwtSecret := os.Getenv("JWT_SECRET")
	if jwtSecret != "" {
		c.JWTSecret = []byte(jwtSecret)
	}

	encKey := os.Getenv("DBRE_ENCRYPTION_KEY")
	if encKey != "" {
		if err := c.SetEncryptionKey(encKey); err != nil {
			return nil, err
		}
	}

	if c.MigrationDSN == "" && !c.AWSSecretsManagerEnabled {
		c.MigrationDSN = c.DBDSN
	}

	c.LarkWebhookURL = os.Getenv("LARK_WEBHOOK_URL")
	c.LarkOAuth = LarkOAuthConfig{
		Enabled:                truthyEnv(os.Getenv("LARK_OAUTH_ENABLE")),
		Site:                   normalizeLarkSite(getEnv("LARK_SITE", "lark")),
		AppID:                  strings.TrimSpace(os.Getenv("LARK_APP_ID")),
		AppSecret:              strings.TrimSpace(os.Getenv("LARK_APP_SECRET")),
		RedirectURL:            strings.TrimSpace(os.Getenv("LARK_OAUTH_REDIRECT_URL")),
		Scopes:                 splitCSV(getEnv("LARK_OAUTH_SCOPES", "directory:employee.base.enterprise_email:read")),
		RequireEnterpriseEmail: truthyEnv(getEnv("LARK_OAUTH_REQUIRE_ENTERPRISE_EMAIL", "true")),
		EnterpriseEmailDomains: splitCSV(getEnv("LARK_OAUTH_ENTERPRISE_EMAIL_DOMAINS", "")),
	}
	c.OIDCSSO = OIDCSSOConfig{
		Enabled:                truthyEnv(os.Getenv("SSO_OIDC_ENABLED")),
		DisplayName:            strings.TrimSpace(getEnv("SSO_OIDC_DISPLAY_NAME", "Authentik")),
		IssuerURL:              strings.TrimRight(strings.TrimSpace(os.Getenv("SSO_OIDC_ISSUER_URL")), "/"),
		ClientID:               strings.TrimSpace(os.Getenv("SSO_OIDC_CLIENT_ID")),
		ClientSecret:           strings.TrimSpace(os.Getenv("SSO_OIDC_CLIENT_SECRET")),
		RedirectURL:            strings.TrimSpace(os.Getenv("SSO_OIDC_REDIRECT_URL")),
		Scopes:                 splitCSV(getEnv("SSO_OIDC_SCOPES", "openid,profile,email,dbre")),
		TrustMFA:               truthyEnv(os.Getenv("SSO_OIDC_TRUST_MFA")),
		RequireEnterpriseEmail: truthyEnv(getEnv("SSO_OIDC_REQUIRE_ENTERPRISE_EMAIL", "true")),
		EnterpriseEmailDomains: splitCSV(getEnv("SSO_OIDC_ENTERPRISE_EMAIL_DOMAINS", "")),
	}
	c.OIDCBearer = OIDCBearerConfig{
		IssuerURL: strings.TrimSpace(os.Getenv("SSO_OIDC_BEARER_ISSUER_URL")),
		Audiences: splitCSV(getEnv("SSO_OIDC_BEARER_AUDIENCES", "")),
	}
	if err := validateBearer("SSO_OIDC_BEARER", c.OIDCBearer); err != nil {
		return nil, err
	}
	c.CloudflareSSO = CloudflareSSOConfig{
		Enabled:      truthyEnv(os.Getenv("SSO_CLOUDFLARE_ENABLED")),
		DisplayName:  "Cloudflare",
		IssuerURL:    strings.TrimRight(strings.TrimSpace(os.Getenv("SSO_CLOUDFLARE_ISSUER_URL")), "/"),
		ClientID:     strings.TrimSpace(os.Getenv("SSO_CLOUDFLARE_CLIENT_ID")),
		ClientSecret: strings.TrimSpace(os.Getenv("SSO_CLOUDFLARE_CLIENT_SECRET")),
		RedirectURL:  strings.TrimSpace(os.Getenv("SSO_CLOUDFLARE_REDIRECT_URL")),
		Scopes:       []string{"openid", "email", "profile"},
	}
	c.CloudflareBearer = OIDCBearerConfig{
		IssuerURL: strings.TrimSpace(os.Getenv("SSO_CLOUDFLARE_BEARER_ISSUER_URL")),
		Audiences: splitCSV(getEnv("SSO_CLOUDFLARE_BEARER_AUDIENCES", "")),
	}
	if err := validateBearer("SSO_CLOUDFLARE_BEARER", c.CloudflareBearer); err != nil {
		// An additional login must not keep the server from starting.
		slog.Warn("cloudflare bearer auth stays off", "err", err)
		c.CloudflareBearer = OIDCBearerConfig{}
	}
	if err := c.SetSlowQueryDSN(os.Getenv("SLOW_QUERY_DSN")); err != nil {
		return nil, err
	}
	if raw := os.Getenv("RUN_MIGRATIONS_ON_STARTUP"); raw != "" {
		runMigrations, err := strconv.ParseBool(raw)
		if err != nil {
			return nil, fmt.Errorf("RUN_MIGRATIONS_ON_STARTUP must be a boolean: %w", err)
		}
		c.RunMigrationsOnStartup = runMigrations
	}
	if raw := os.Getenv("MFA_ENFORCEMENT"); raw != "" {
		c.MFAEnforcement = normalizeMFAEnforcement(raw)
		if c.MFAEnforcement == "" {
			return nil, errors.New("MFA_ENFORCEMENT must be disabled or required_for_admins")
		}
	}
	c.RefreshCookieSecure = c.AppEnv == "production"
	if raw := os.Getenv("REFRESH_COOKIE_SECURE"); raw != "" {
		secure, err := strconv.ParseBool(raw)
		if err != nil {
			return nil, fmt.Errorf("REFRESH_COOKIE_SECURE must be a boolean: %w", err)
		}
		c.RefreshCookieSecure = c.RefreshCookieSecure || secure
	}

	if err := loadPoolProfileConfig(c); err != nil {
		return nil, err
	}
	if _, err := netguard.NewPolicy(c.DBConnectionHostPolicy); err != nil {
		return nil, err
	}
	if !c.AWSSecretsManagerEnabled {
		if err := c.ValidateRequiredSecrets(); err != nil {
			return nil, err
		}
	}

	return c, nil
}

// SetSlowQueryDSN validates the aurora_monitor DSN and forces parseTime=true and
// loc=UTC, because the slow query repo returns RFC3339 UTC timestamps. Used for
// both the env var and AWS Secrets Manager; errors never include the DSN since
// it carries a password.
func (c *Config) SetSlowQueryDSN(value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		c.SlowQueryDSN = ""
		return nil
	}
	parsed, err := mysql.ParseDSN(value)
	if err != nil {
		return errors.New("SLOW_QUERY_DSN is not a valid MySQL DSN")
	}
	if parsed.DBName == "" {
		return errors.New("SLOW_QUERY_DSN must include a database name")
	}
	parsed.ParseTime = true
	parsed.Loc = time.UTC
	c.SlowQueryDSN = parsed.FormatDSN()
	return nil
}

func (c *Config) SetEncryptionKey(value string) error {
	key, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		return errors.New("DBRE_ENCRYPTION_KEY must be base64-encoded 32 bytes")
	}
	if len(key) != 32 {
		return errors.New("DBRE_ENCRYPTION_KEY must decode to exactly 32 bytes")
	}
	c.EncryptionKey = key
	return nil
}

func (c *Config) ValidateRequiredSecrets() error {
	if c.DBDSN == "" {
		return errors.New("DB_DSN is required")
	}
	if len(c.JWTSecret) == 0 {
		return errors.New("JWT_SECRET is required")
	}
	if len(c.EncryptionKey) == 0 {
		return errors.New("DBRE_ENCRYPTION_KEY is required")
	}
	if len(c.EncryptionKey) != 32 {
		return errors.New("DBRE_ENCRYPTION_KEY must decode to exactly 32 bytes")
	}
	if c.MigrationDSN == "" {
		c.MigrationDSN = c.DBDSN
	}
	return nil
}

func defaultMFAEnforcement(appEnv string) string {
	if appEnv == "production" {
		return "required_for_admins"
	}
	return "disabled"
}

func normalizeMFAEnforcement(value string) string {
	normalized := strings.ToLower(strings.TrimSpace(value))
	switch normalized {
	case "disabled", "required_for_admins":
		return normalized
	default:
		return ""
	}
}

func truthyEnv(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "true", "1", "yes", "y":
		return true
	default:
		return false
	}
}

func splitCSV(value string) []string {
	parts := strings.Split(value, ",")
	values := make([]string, 0, len(parts))
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed != "" {
			values = append(values, trimmed)
		}
	}
	return values
}

func normalizeLarkSite(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "feishu", "cn", "china":
		return "feishu"
	default:
		return "lark"
	}
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func normalizeAppEnv(value string) string {
	normalized := strings.ToLower(strings.TrimSpace(value))
	if normalized == "prod" {
		return "production"
	}
	if normalized == "" {
		return "development"
	}
	return normalized
}

func loadPoolProfileConfig(c *Config) error {
	profiles := []pool.Profile{
		pool.ProfileQuery,
		pool.ProfileExec,
		pool.ProfileMetadata,
		pool.ProfileScopedPGQuery,
		pool.ProfileShadowTarget,
		pool.ProfileShadowMeta,
	}

	for _, profile := range profiles {
		config := c.PoolProfiles[profile]
		maxOpenKey := poolEnvKeyWithLegacy(profile, "MAX_OPEN")
		maxIdleKey := poolEnvKeyWithLegacy(profile, "MAX_IDLE")
		maxLifetimeKey := poolEnvKeyWithLegacy(profile, "CONN_MAX_LIFETIME")
		maxIdleTimeKey := poolEnvKeyWithLegacy(profile, "CONN_MAX_IDLE_TIME")

		maxOpen, err := getEnvInt(maxOpenKey, config.MaxOpenConns)
		if err != nil {
			return err
		}
		maxIdle, err := getEnvInt(maxIdleKey, config.MaxIdleConns)
		if err != nil {
			return err
		}
		maxLifetime, err := getEnvDuration(maxLifetimeKey, config.ConnMaxLifetime)
		if err != nil {
			return err
		}
		maxIdleTime, err := getEnvDuration(maxIdleTimeKey, config.ConnMaxIdleTime)
		if err != nil {
			return err
		}

		if maxOpen <= 0 {
			return fmt.Errorf("%s must be greater than 0", maxOpenKey)
		}
		if limit, ok := poolMaxOpenLimits[profile]; ok && maxOpen > limit {
			return fmt.Errorf("%s must be at most %d", maxOpenKey, limit)
		}
		if maxIdle <= 0 {
			return fmt.Errorf("%s must be greater than 0", maxIdleKey)
		}
		if maxIdle > maxOpen {
			return fmt.Errorf("%s cannot be greater than %s", maxIdleKey, maxOpenKey)
		}
		if maxLifetime <= 0 {
			return fmt.Errorf("%s must be greater than 0", maxLifetimeKey)
		}
		if maxIdleTime <= 0 {
			return fmt.Errorf("%s must be greater than 0", maxIdleTimeKey)
		}

		c.PoolProfiles[profile] = pool.ProfileConfig{
			MaxOpenConns:    maxOpen,
			MaxIdleConns:    maxIdle,
			ConnMaxLifetime: maxLifetime,
			ConnMaxIdleTime: maxIdleTime,
		}
	}

	return nil
}

func poolEnvKey(profile pool.Profile, suffix string) string {
	return "DB_POOL_" + strings.ToUpper(string(profile)) + "_" + suffix
}

// poolMaxOpenLimits caps pools whose size multiplies load on a shared database: shadow_target opens
// connections to each reviewed target database, shadow_meta to the platform Meta DB.
var poolMaxOpenLimits = map[pool.Profile]int{
	pool.ProfileShadowTarget: 8,
	pool.ProfileShadowMeta:   16,
}

// legacyPoolEnvProfiles keeps the environment prefix of renamed profiles readable, so existing
// deployments that still set the old variables keep their pool sizes.
var legacyPoolEnvProfiles = map[pool.Profile]pool.Profile{
	pool.ProfileShadowTarget: "shadow_validation",
}

// poolEnvKeyWithLegacy returns the variable to read: the current name, or the legacy name when only that one is set.
func poolEnvKeyWithLegacy(profile pool.Profile, suffix string) string {
	key := poolEnvKey(profile, suffix)
	legacy, ok := legacyPoolEnvProfiles[profile]
	if !ok {
		return key
	}
	if _, set := os.LookupEnv(key); set {
		return key
	}
	legacyKey := poolEnvKey(legacy, suffix)
	if _, set := os.LookupEnv(legacyKey); !set {
		return key
	}
	slog.Warn("deprecated environment variable", "variable", legacyKey, "replacement", key)
	return legacyKey
}

func getEnvInt(key string, fallback int) (int, error) {
	raw := os.Getenv(key)
	if raw == "" {
		return fallback, nil
	}
	parsed, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer: %w", key, err)
	}
	return parsed, nil
}

func getEnvDuration(key string, fallback time.Duration) (time.Duration, error) {
	raw := os.Getenv(key)
	if raw == "" {
		return fallback, nil
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("%s must be a valid duration: %w", key, err)
	}
	return parsed, nil
}

// SettingsEnvOverrides lists the settings-page fields that the environment (or the Secrets Manager payload)
// sets. Each wins over the page, field by field. A switch counts only when it is on, and a value equal to the
// built-in default does not count, so deployments that only carry defaults leave those fields to the page.
func (c *Config) SettingsEnvOverrides() model.SettingsEnvOverrides {
	o := model.SettingsEnvOverrides{Bools: map[string]bool{}, Strings: map[string]string{}, Lists: map[string][]string{}, Secrets: map[string]string{}}
	setString := func(key, value string) {
		if value = strings.TrimSpace(value); value != "" {
			o.Strings[key] = value
		}
	}
	setSecret := func(key, value string) {
		if value = strings.TrimSpace(value); value != "" {
			o.Secrets[key] = value
		}
	}
	if c.OIDCSSO.Enabled {
		o.Bools["sso_oidc_enabled"] = true
	}
	if name := strings.TrimSpace(c.OIDCSSO.DisplayName); name != "" && name != "Authentik" {
		o.Strings["sso_oidc_display_name"] = name
	}
	setString("sso_oidc_issuer_url", strings.TrimRight(strings.TrimSpace(c.OIDCSSO.IssuerURL), "/"))
	setString("sso_oidc_client_id", c.OIDCSSO.ClientID)
	setSecret("sso_oidc_client_secret", c.OIDCSSO.ClientSecret)
	setString("sso_oidc_redirect_url", c.OIDCSSO.RedirectURL)
	if len(c.OIDCSSO.Scopes) > 0 && strings.Join(c.OIDCSSO.Scopes, ",") != "openid,profile,email,dbre" {
		o.Lists["sso_oidc_scopes"] = c.OIDCSSO.Scopes
	}
	if c.OIDCSSO.TrustMFA {
		o.Bools["sso_oidc_trust_mfa"] = true
	}
	if c.CloudflareSSO.Enabled {
		o.Bools["sso_cloudflare_enabled"] = true
	}
	setString("sso_cloudflare_issuer_url", strings.TrimRight(strings.TrimSpace(c.CloudflareSSO.IssuerURL), "/"))
	setString("sso_cloudflare_client_id", c.CloudflareSSO.ClientID)
	setSecret("sso_cloudflare_client_secret", c.CloudflareSSO.ClientSecret)
	setString("sso_cloudflare_redirect_url", c.CloudflareSSO.RedirectURL)
	if c.LarkOAuth.Enabled {
		o.Bools["lark_oauth_enabled"] = true
	}
	if site := strings.TrimSpace(c.LarkOAuth.Site); site != "" && site != "lark" {
		o.Strings["lark_oauth_site"] = site
	}
	setString("lark_app_id", c.LarkOAuth.AppID)
	setSecret("lark_app_secret", c.LarkOAuth.AppSecret)
	setString("lark_oauth_redirect_url", c.LarkOAuth.RedirectURL)
	return o
}
