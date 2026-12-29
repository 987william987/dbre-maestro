package config

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/dbre-maestro/maestro/internal/netguard"
	"github.com/dbre-maestro/maestro/internal/pool"
	"github.com/go-sql-driver/mysql"
)

func setRequiredEnv(t *testing.T) {
	t.Helper()
	t.Setenv("DB_DSN", "root:secret@tcp(localhost:3306)/maestro")
	t.Setenv("JWT_SECRET", "jwt-secret")
	t.Setenv("DBRE_ENCRYPTION_KEY", base64.StdEncoding.EncodeToString(make([]byte, 32)))
}

func TestLoadUsesDefaultPoolProfiles(t *testing.T) {
	setRequiredEnv(t)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if got := cfg.PoolProfiles[pool.ProfileQuery]; got != pool.DefaultConfigForProfile(pool.ProfileQuery) {
		t.Fatalf("query pool config = %#v, want %#v", got, pool.DefaultConfigForProfile(pool.ProfileQuery))
	}
	if got := cfg.PoolProfiles[pool.ProfileScopedPGQuery]; got != pool.DefaultConfigForProfile(pool.ProfileScopedPGQuery) {
		t.Fatalf("scoped pg query config = %#v, want %#v", got, pool.DefaultConfigForProfile(pool.ProfileScopedPGQuery))
	}
	if got := cfg.PoolProfiles[pool.ProfileShadowTarget]; got != pool.DefaultConfigForProfile(pool.ProfileShadowTarget) {
		t.Fatalf("shadow validation pool config = %#v, want %#v", got, pool.DefaultConfigForProfile(pool.ProfileShadowTarget))
	}
}

func TestLoadForcesSecureRefreshCookieInProduction(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("APP_ENV", "production")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if !cfg.RefreshCookieSecure {
		t.Fatal("RefreshCookieSecure = false, want true for production")
	}
}

func TestLoadDoesNotAllowDisablingSecureRefreshCookieInProduction(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("APP_ENV", "production")
	t.Setenv("REFRESH_COOKIE_SECURE", "false")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if !cfg.RefreshCookieSecure {
		t.Fatal("RefreshCookieSecure = false, want true because production forces secure cookies")
	}
}

func TestLoadAllowsForcingSecureRefreshCookieOutsideProduction(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("REFRESH_COOKIE_SECURE", "true")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if !cfg.RefreshCookieSecure {
		t.Fatal("RefreshCookieSecure = false, want true when explicitly enabled")
	}
}

func TestLoadDefaultsMFAEnforcementByEnvironment(t *testing.T) {
	setRequiredEnv(t)

	devCfg, err := Load()
	if err != nil {
		t.Fatalf("Load() development error = %v", err)
	}
	if devCfg.MFAEnforcement != "disabled" {
		t.Fatalf("development MFAEnforcement = %q, want disabled", devCfg.MFAEnforcement)
	}

	setRequiredEnv(t)
	t.Setenv("APP_ENV", "production")
	prodCfg, err := Load()
	if err != nil {
		t.Fatalf("Load() production error = %v", err)
	}
	if prodCfg.MFAEnforcement != "required_for_admins" {
		t.Fatalf("production MFAEnforcement = %q, want required_for_admins", prodCfg.MFAEnforcement)
	}
}

func TestLoadAllowsMFAEnforcementOverride(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("APP_ENV", "production")
	t.Setenv("MFA_ENFORCEMENT", "disabled")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.MFAEnforcement != "disabled" {
		t.Fatalf("MFAEnforcement = %q, want disabled", cfg.MFAEnforcement)
	}
}

func TestLoadRejectsInvalidMFAEnforcement(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("MFA_ENFORCEMENT", "optional")

	_, err := Load()
	if err == nil {
		t.Fatal("Load() error = nil, want invalid MFA_ENFORCEMENT error")
	}
}

// SLOW_QUERY_DSN 啟用慢查詢治理；repo 以 RFC3339 UTC 回傳時間，所以不論設定值為何，
// 都要強制 parseTime=true、loc=UTC，否則時間欄位會掃描失敗或時區錯位。
func TestLoadNormalizesSlowQueryDSN(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("SLOW_QUERY_DSN", " maestro_app:s3cr3t@tcp(db.example.com:3306)/mainnet_dbms?charset=utf8mb4&loc=Asia%2FTaipei ")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	parsed, err := mysql.ParseDSN(cfg.SlowQueryDSN)
	if err != nil {
		t.Fatalf("normalized DSN does not parse: %v", err)
	}
	if parsed.DBName != "mainnet_dbms" || !parsed.ParseTime || parsed.Loc != time.UTC || parsed.Passwd != "s3cr3t" {
		t.Fatalf("normalized DSN = db %q parseTime %v loc %v", parsed.DBName, parsed.ParseTime, parsed.Loc)
	}
}

// DSN 帶密碼：格式錯誤或缺 database name 必須在啟動時擋下，且錯誤訊息不能洩漏 DSN 或密碼。
func TestLoadRejectsInvalidSlowQueryDSNWithoutLeakingSecret(t *testing.T) {
	setRequiredEnv(t)
	for _, dsn := range []string{
		"maestro_app:s3cr3t@tcp(db.example.com:3306",
		"maestro_app:s3cr3t@tcp(db.example.com:3306)/",
	} {
		t.Setenv("SLOW_QUERY_DSN", dsn)
		_, err := Load()
		if err == nil {
			t.Fatalf("Load() error = nil for %q, want invalid SLOW_QUERY_DSN error", dsn)
		}
		if !strings.Contains(err.Error(), "SLOW_QUERY_DSN") || strings.Contains(err.Error(), "s3cr3t") || strings.Contains(err.Error(), "db.example.com") {
			t.Fatalf("error = %q, want SLOW_QUERY_DSN error without DSN content", err)
		}
	}
}

func TestLoadReadsStaticDir(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("STATIC_DIR", " /app/public ")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.StaticDir != "/app/public" {
		t.Fatalf("StaticDir = %q, want /app/public", cfg.StaticDir)
	}
}

func TestLoadReadsDBConnectionHostPolicy(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("DB_CONNECTION_HOST_POLICY_ENFORCEMENT", "warn")
	t.Setenv("DB_CONNECTION_HOST_ALLOWLIST", "*.rds.amazonaws.com,*.cache.amazonaws.com")
	t.Setenv("DB_CONNECTION_CIDR_ALLOWLIST", "10.183.0.0/16,10.222.38.0/24")
	t.Setenv("DB_CONNECTION_CIDR_DENYLIST", "127.0.0.0/8,169.254.0.0/16,::1/128")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.DBConnectionHostPolicy.Enforcement != "warn" {
		t.Fatalf("Enforcement = %q, want warn", cfg.DBConnectionHostPolicy.Enforcement)
	}
	if got := len(cfg.DBConnectionHostPolicy.HostAllowlist); got != 2 {
		t.Fatalf("HostAllowlist length = %d, want 2", got)
	}
	if _, err := netguard.NewPolicy(cfg.DBConnectionHostPolicy); err != nil {
		t.Fatalf("NewPolicy() error = %v", err)
	}
}

func TestLoadDefaultsLarkOAuthEnterpriseEmailScope(t *testing.T) {
	setRequiredEnv(t)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if len(cfg.LarkOAuth.Scopes) != 1 {
		t.Fatalf("LarkOAuth.Scopes length = %d, want 1", len(cfg.LarkOAuth.Scopes))
	}
	if cfg.LarkOAuth.Scopes[0] != "directory:employee.base.enterprise_email:read" {
		t.Fatalf("LarkOAuth.Scopes[0] = %q, want enterprise email scope", cfg.LarkOAuth.Scopes[0])
	}
}

func TestLoadOverridesLarkOAuthScopes(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("LARK_OAUTH_SCOPES", "directory:employee.base.enterprise_email:read,contact:user.email:readonly")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if len(cfg.LarkOAuth.Scopes) != 2 {
		t.Fatalf("LarkOAuth.Scopes length = %d, want 2", len(cfg.LarkOAuth.Scopes))
	}
	if cfg.LarkOAuth.Scopes[1] != "contact:user.email:readonly" {
		t.Fatalf("LarkOAuth.Scopes[1] = %q, want contact:user.email:readonly", cfg.LarkOAuth.Scopes[1])
	}
}

func TestLoadDefaultsOIDCSSOEnterpriseEmailPolicy(t *testing.T) {
	setRequiredEnv(t)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !cfg.OIDCSSO.RequireEnterpriseEmail {
		t.Fatal("OIDCSSO.RequireEnterpriseEmail = false, want true")
	}
	if len(cfg.OIDCSSO.EnterpriseEmailDomains) != 0 {
		t.Fatalf("OIDCSSO.EnterpriseEmailDomains = %#v, want empty default allowlist", cfg.OIDCSSO.EnterpriseEmailDomains)
	}
}

func TestLoadOverridesOIDCSSOEnterpriseEmailPolicy(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("SSO_OIDC_REQUIRE_ENTERPRISE_EMAIL", "false")
	t.Setenv("SSO_OIDC_ENTERPRISE_EMAIL_DOMAINS", "example.com,example.org")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.OIDCSSO.RequireEnterpriseEmail {
		t.Fatal("OIDCSSO.RequireEnterpriseEmail = true, want false")
	}
	if len(cfg.OIDCSSO.EnterpriseEmailDomains) != 2 || cfg.OIDCSSO.EnterpriseEmailDomains[0] != "example.com" || cfg.OIDCSSO.EnterpriseEmailDomains[1] != "example.org" {
		t.Fatalf("OIDCSSO.EnterpriseEmailDomains = %#v, want example.com, example.org", cfg.OIDCSSO.EnterpriseEmailDomains)
	}
}

func TestLoadRejectsInvalidDBConnectionHostPolicy(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("DB_CONNECTION_HOST_POLICY_ENFORCEMENT", "enforce")
	t.Setenv("DB_CONNECTION_CIDR_DENYLIST", "not-a-cidr")

	_, err := Load()
	if err == nil {
		t.Fatal("Load() error = nil, want invalid CIDR error")
	}
}

func TestLoadDefaultsRunMigrationsOnStartup(t *testing.T) {
	setRequiredEnv(t)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !cfg.RunMigrationsOnStartup {
		t.Fatal("RunMigrationsOnStartup = false, want true")
	}
}

func TestLoadAllowsDisablingStartupMigrations(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("RUN_MIGRATIONS_ON_STARTUP", "false")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.RunMigrationsOnStartup {
		t.Fatal("RunMigrationsOnStartup = true, want false")
	}
}

func TestLoadRejectsInvalidRunMigrationsOnStartup(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("RUN_MIGRATIONS_ON_STARTUP", "sometimes")

	_, err := Load()
	if err == nil {
		t.Fatal("Load() error = nil, want invalid RUN_MIGRATIONS_ON_STARTUP error")
	}
}

func TestLoadRejectsInvalidAWSSecretsManagerEnable(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("AWS_SM_ENABLE", "sometimes")

	_, err := Load()
	if err == nil {
		t.Fatal("Load() error = nil, want invalid AWS_SM_ENABLE error")
	}
}

func TestLoadDefersRequiredSecretsWhenAWSSecretsManagerEnabled(t *testing.T) {
	t.Setenv("AWS_SM_ENABLE", "true")
	t.Setenv("AWS_SM_REGION", "ap-northeast-1")
	t.Setenv("AWS_SM_SECRET_ID", "/staging/maestro")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !cfg.AWSSecretsManagerEnabled {
		t.Fatal("AWSSecretsManagerEnabled = false, want true")
	}
	if cfg.AWSSecretsManagerRegion != "ap-northeast-1" {
		t.Fatalf("AWSSecretsManagerRegion = %q, want ap-northeast-1", cfg.AWSSecretsManagerRegion)
	}
	if cfg.AWSSecretsManagerSecretID != "/staging/maestro" {
		t.Fatalf("AWSSecretsManagerSecretID = %q, want /staging/maestro", cfg.AWSSecretsManagerSecretID)
	}
}

func TestValidateRequiredSecretsRequiresDBDSNOutsideAWSSecretsManager(t *testing.T) {
	t.Setenv("JWT_SECRET", "jwt-secret")
	t.Setenv("DBRE_ENCRYPTION_KEY", base64.StdEncoding.EncodeToString(make([]byte, 32)))

	_, err := Load()
	if err == nil {
		t.Fatal("Load() error = nil, want DB_DSN required")
	}
}

func TestLoadOverridesPoolProfilesFromEnv(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("DB_POOL_QUERY_MAX_OPEN", "20")
	t.Setenv("DB_POOL_QUERY_MAX_IDLE", "8")
	t.Setenv("DB_POOL_QUERY_CONN_MAX_LIFETIME", "7m")
	t.Setenv("DB_POOL_QUERY_CONN_MAX_IDLE_TIME", "3m")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	got := cfg.PoolProfiles[pool.ProfileQuery]
	want := pool.ProfileConfig{
		MaxOpenConns:    20,
		MaxIdleConns:    8,
		ConnMaxLifetime: 7 * time.Minute,
		ConnMaxIdleTime: 3 * time.Minute,
	}
	if got != want {
		t.Fatalf("query pool config = %#v, want %#v", got, want)
	}
}

func TestLoadShadowReadonlyPoolFeatureFlag(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("DB_SHADOW_READONLY_POOL_ENABLED", "true")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !cfg.ShadowReadonlyPoolEnabled {
		t.Fatal("ShadowReadonlyPoolEnabled = false, want true")
	}
}

func TestLoadRejectsInvalidShadowReadonlyPoolFeatureFlag(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("DB_SHADOW_READONLY_POOL_ENABLED", "sometimes")
	if _, err := Load(); err == nil {
		t.Fatal("Load() accepted invalid DB_SHADOW_READONLY_POOL_ENABLED")
	}
}

func TestLoadOIDCBearerKeepsIssuerVerbatim(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("SSO_OIDC_BEARER_ISSUER_URL", " https://idp.example.com/application/o/example-cli/ ")
	t.Setenv("SSO_OIDC_BEARER_AUDIENCES", "example-cli, other-cli")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !cfg.OIDCBearer.Configured() {
		t.Fatal("OIDCBearer.Configured() = false, want true")
	}
	if cfg.OIDCBearer.IssuerURL != "https://idp.example.com/application/o/example-cli/" {
		t.Fatalf("OIDCBearer.IssuerURL = %q, want the trailing slash kept", cfg.OIDCBearer.IssuerURL)
	}
	if len(cfg.OIDCBearer.Audiences) != 2 || cfg.OIDCBearer.Audiences[1] != "other-cli" {
		t.Fatalf("OIDCBearer.Audiences = %#v", cfg.OIDCBearer.Audiences)
	}
}

func TestLoadOIDCBearerDefaultsOff(t *testing.T) {
	setRequiredEnv(t)
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.OIDCBearer.Configured() {
		t.Fatal("OIDCBearer.Configured() = true with no env, want false")
	}
}

func TestLoadRejectsHalfConfiguredOIDCBearer(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("SSO_OIDC_BEARER_ISSUER_URL", "https://idp.example.com/application/o/example-cli/")
	if _, err := Load(); err == nil {
		t.Fatal("Load() accepted an issuer without audiences")
	}
}

func TestLoadRejectsNonHTTPSOIDCBearerIssuer(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("SSO_OIDC_BEARER_ISSUER_URL", "http://idp.example.com/application/o/example-cli/")
	t.Setenv("SSO_OIDC_BEARER_AUDIENCES", "example-cli")
	if _, err := Load(); err == nil {
		t.Fatal("Load() accepted an http issuer")
	}
}

// shadow_target opens connections to every reviewed target database and shadow_meta to the shared
// Meta DB, so their sizes are capped: a typo such as 80 must stop startup instead of flooding them.
func TestLoadCapsShadowPoolSizes(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		wantErr string
		check   func(*testing.T, *Config)
	}{
		{name: "defaults", check: func(t *testing.T, cfg *Config) {
			if got := cfg.PoolProfiles[pool.ProfileShadowTarget].MaxOpenConns; got != 1 {
				t.Fatalf("shadow_target max open = %d, want 1", got)
			}
			if got := cfg.PoolProfiles[pool.ProfileShadowMeta].MaxOpenConns; got != 4 {
				t.Fatalf("shadow_meta max open = %d, want 4", got)
			}
		}},
		{name: "at the caps", env: map[string]string{"DB_POOL_SHADOW_TARGET_MAX_OPEN": "8", "DB_POOL_SHADOW_META_MAX_OPEN": "16"}, check: func(t *testing.T, cfg *Config) {
			if cfg.PoolProfiles[pool.ProfileShadowTarget].MaxOpenConns != 8 || cfg.PoolProfiles[pool.ProfileShadowMeta].MaxOpenConns != 16 {
				t.Fatalf("pool sizes = %+v / %+v, want 8 / 16", cfg.PoolProfiles[pool.ProfileShadowTarget], cfg.PoolProfiles[pool.ProfileShadowMeta])
			}
		}},
		{name: "target above cap", env: map[string]string{"DB_POOL_SHADOW_TARGET_MAX_OPEN": "9"}, wantErr: "DB_POOL_SHADOW_TARGET_MAX_OPEN must be at most 8"},
		{name: "meta above cap", env: map[string]string{"DB_POOL_SHADOW_META_MAX_OPEN": "17"}, wantErr: "DB_POOL_SHADOW_META_MAX_OPEN must be at most 16"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setRequiredEnv(t)
			for key, value := range tt.env {
				t.Setenv(key, value)
			}
			cfg, err := Load()
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("Load() error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			tt.check(t, cfg)
		})
	}
}

// shadow_target was named shadow_validation; deployments that still set DB_POOL_SHADOW_VALIDATION_*
// must keep their sizes (and limits), while the new name wins when both are set.
func TestLoadReadsLegacyShadowValidationPoolVariables(t *testing.T) {
	t.Run("legacy only", func(t *testing.T) {
		setRequiredEnv(t)
		t.Setenv("DB_POOL_SHADOW_VALIDATION_MAX_OPEN", "3")
		t.Setenv("DB_POOL_SHADOW_VALIDATION_MAX_IDLE", "2")
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load() error = %v", err)
		}
		if got := cfg.PoolProfiles[pool.ProfileShadowTarget]; got.MaxOpenConns != 3 || got.MaxIdleConns != 2 {
			t.Fatalf("shadow_target = %+v, want max open 3 / idle 2 from legacy variables", got)
		}
	})
	t.Run("new name wins", func(t *testing.T) {
		setRequiredEnv(t)
		t.Setenv("DB_POOL_SHADOW_VALIDATION_MAX_OPEN", "3")
		t.Setenv("DB_POOL_SHADOW_TARGET_MAX_OPEN", "5")
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load() error = %v", err)
		}
		if got := cfg.PoolProfiles[pool.ProfileShadowTarget].MaxOpenConns; got != 5 {
			t.Fatalf("shadow_target max open = %d, want 5 from DB_POOL_SHADOW_TARGET_MAX_OPEN", got)
		}
	})
	t.Run("legacy above cap names the legacy variable", func(t *testing.T) {
		setRequiredEnv(t)
		t.Setenv("DB_POOL_SHADOW_VALIDATION_MAX_OPEN", "9")
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "DB_POOL_SHADOW_VALIDATION_MAX_OPEN must be at most 8") {
			t.Fatalf("Load() error = %v, want legacy variable over cap", err)
		}
	})
}

func TestLoadCloudflareLoginDefaultsOff(t *testing.T) {
	setRequiredEnv(t)
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.CloudflareSSO.Configured() || cfg.CloudflareBearer.Configured() {
		t.Fatal("cloudflare login is on with no env, want off")
	}
}

func TestLoadCloudflareLogin(t *testing.T) {
	setRequiredEnv(t)
	issuer := "https://team.example.com/cdn-cgi/access/sso/oidc/app"
	t.Setenv("SSO_CLOUDFLARE_ENABLED", "true")
	t.Setenv("SSO_CLOUDFLARE_ISSUER_URL", issuer)
	t.Setenv("SSO_CLOUDFLARE_CLIENT_ID", "app")
	t.Setenv("SSO_CLOUDFLARE_REDIRECT_URL", "https://dbre.example.com/api/auth/sso/callback")
	t.Setenv("SSO_CLOUDFLARE_BEARER_ISSUER_URL", issuer)
	t.Setenv("SSO_CLOUDFLARE_BEARER_AUDIENCES", "app")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.CloudflareSSO.Configured() {
		t.Fatal("cloudflare login is on without a client secret")
	}
	cfg.CloudflareSSO.ClientSecret = "secret"
	if !cfg.CloudflareSSO.Configured() || cfg.CloudflareSSO.TrustMFA || !cfg.CloudflareBearer.Configured() {
		t.Fatalf("CloudflareSSO = %#v, CloudflareBearer = %#v", cfg.CloudflareSSO, cfg.CloudflareBearer)
	}
	if cfg.OIDCSSO.Configured() || cfg.OIDCBearer.Configured() {
		t.Fatal("cloudflare settings leaked into the OIDC provider")
	}
}

func TestLoadIgnoresInvalidCloudflareBearer(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("SSO_CLOUDFLARE_BEARER_ISSUER_URL", "http://team.example.com/app")
	t.Setenv("SSO_CLOUDFLARE_BEARER_AUDIENCES", "app")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v, want the server to start without it", err)
	}
	if cfg.CloudflareBearer.Configured() {
		t.Fatal("CloudflareBearer accepted an http issuer")
	}
}
