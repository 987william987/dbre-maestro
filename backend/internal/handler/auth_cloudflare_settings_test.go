package handler

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/dbre-maestro/maestro/internal/config"
	"github.com/dbre-maestro/maestro/internal/crypto"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
	"github.com/jmoiron/sqlx"
)

// pageSettings is a settings repository whose page holds rows and saved secrets, with the given environment
// overrides on top.
func pageSettings(t *testing.T, rows map[string]string, secrets map[string]string, env model.SettingsEnvOverrides) *repository.SettingsRepo {
	t.Helper()
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	mock.MatchExpectationsInOrder(false)
	key := make([]byte, 32)
	snapshot := sqlmock.NewRows([]string{"key_name", "value"})
	for name, value := range rows {
		snapshot.AddRow(name, value)
	}
	mock.ExpectQuery(`SELECT key_name, value FROM platform_settings`).WillReturnRows(snapshot)
	mock.ExpectQuery(`FROM workflow_rules`).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	for name, secret := range secrets {
		ciphertext, err := crypto.Encrypt(key, []byte(secret))
		if err != nil {
			t.Fatal(err)
		}
		mock.ExpectQuery(`SELECT value FROM platform_settings WHERE key_name = \?`).WithArgs(name).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(base64.StdEncoding.EncodeToString(ciphertext)))
	}
	repo := repository.NewSettingsRepo(sqlx.NewDb(db, "sqlmock"), key)
	repo.SetEnvOverrides(env)
	return repo
}

func overrides(strings map[string]string, secrets map[string]string, bools map[string]bool) model.SettingsEnvOverrides {
	return model.SettingsEnvOverrides{Bools: bools, Strings: strings, Lists: map[string][]string{}, Secrets: secrets}
}

// The test environment today: the client id and secret come from a Kubernetes secret, everything else is on
// the settings page. Field by field, the login uses both and works; with "the environment owns the whole
// login" it broke, since the environment has no issuer.
func TestOIDCLoginTakesEachFieldFromTheEnvironmentWhenSetAndFromThePageOtherwise(t *testing.T) {
	env := config.OIDCSSOConfig{DisplayName: "Authentik", Scopes: []string{"openid", "profile", "email", "dbre"}, ClientID: "env-client", ClientSecret: "env-secret",
		RequireEnterpriseEmail: true, EnterpriseEmailDomains: []string{"example.com"}}
	handler := NewAuthHandler(nil, nil, nil, []byte("secret"), env)
	handler.settings = pageSettings(t, map[string]string{
		"sso_oidc_enabled": "true", "sso_oidc_issuer_url": `"https://auth.example.com/o/page"`, "sso_oidc_client_id": `"stale-page-client"`,
		"sso_oidc_redirect_url": `"https://dbre.example.com/api/auth/sso/callback"`,
	}, nil, overrides(map[string]string{"sso_oidc_client_id": "env-client"}, map[string]string{"sso_oidc_client_secret": "env-secret"}, nil))
	cfg, err := handler.resolveOIDCSSOConfig(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Configured() || cfg.IssuerURL != "https://auth.example.com/o/page" || cfg.ClientID != "env-client" || cfg.ClientSecret != "env-secret" {
		t.Fatalf("cfg = %+v", cfg)
	}
	if !cfg.RequireEnterpriseEmail || cfg.EnterpriseEmailDomains[0] != "example.com" {
		t.Fatalf("the enterprise-email policy comes from the environment: %+v", cfg)
	}
}

// Production today: the Cloudflare login is set entirely by the environment (secret from Secrets Manager).
// Whatever the page holds, the environment wins, and the provider's MFA is never trusted.
func TestCloudflareLoginFromTheEnvironmentWinsOverThePage(t *testing.T) {
	handler := NewAuthHandler(nil, nil, nil, []byte("secret"), configuredOIDCSSOConfig())
	handler.settings = pageSettings(t, map[string]string{"sso_cloudflare_enabled": "false", "sso_cloudflare_client_id": `"page-client"`}, nil,
		overrides(map[string]string{"sso_cloudflare_issuer_url": "https://env.cloudflareaccess.com/sso/oidc/env", "sso_cloudflare_client_id": "env-client",
			"sso_cloudflare_redirect_url": "https://dbre.example.com/api/auth/sso/callback"}, map[string]string{"sso_cloudflare_client_secret": "env-secret"}, map[string]bool{"sso_cloudflare_enabled": true}))
	cfg, err := handler.resolveCloudflareSSOConfig(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Configured() || cfg.ClientID != "env-client" || cfg.ClientSecret != "env-secret" || cfg.TrustMFA || len(cfg.Scopes) != 3 {
		t.Fatalf("cfg = %+v", cfg)
	}
}

// Lark follows the same rule. Its app id and secret now come from the same place for the login and for the
// notifications (both read the settings), instead of the login preferring the environment and the
// notifications reading only the page.
func TestLarkLoginUsesTheEnvironmentAppCredentialsAndThePageForTheRest(t *testing.T) {
	handler := NewAuthHandler(nil, nil, nil, []byte("secret"), configuredOIDCSSOConfig())
	handler.larkOAuth = config.LarkOAuthConfig{Site: "lark", AppID: "cli_env", AppSecret: "env-secret", Scopes: []string{"directory:employee.base.enterprise_email:read"}}
	handler.settings = pageSettings(t, map[string]string{"lark_oauth_enabled": "true", "lark_app_id": `"cli_page"`, "lark_oauth_redirect_url": `"https://dbre.example.com/api/auth/lark/login/callback"`}, nil,
		overrides(map[string]string{"lark_app_id": "cli_env"}, map[string]string{"lark_app_secret": "env-secret"}, nil))
	cfg, err := handler.resolveLarkOAuthConfig(context.Background())
	if err != nil || !cfg.Enabled || cfg.AppID != "cli_env" || cfg.AppSecret != "env-secret" || cfg.RedirectURL != "https://dbre.example.com/api/auth/lark/login/callback" || len(cfg.Scopes) != 1 {
		t.Fatalf("cfg = %+v, err = %v", cfg, err)
	}
	secret, err := handler.settings.GetLarkAppSecret(context.Background())
	if err != nil || secret != "env-secret" {
		t.Fatalf("notifications read the same secret: %q, %v", secret, err)
	}
}

// The settings page shows which fields the environment sets, with the environment's values, and no answer
// carries a secret, including the ones a save request just sent.
func TestSettingsShowEnvironmentFieldsAndNoSecrets(t *testing.T) {
	repo := pageSettings(t, map[string]string{"sso_oidc_issuer_url": `"https://auth.example.com/o/page"`}, nil,
		overrides(map[string]string{"sso_oidc_client_id": "env-client"}, map[string]string{"sso_oidc_client_secret": "env-secret"}, nil))
	settings, err := repo.Get(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(settings.EnvLockedFields, ",") != "sso_oidc_client_id,sso_oidc_client_secret" || settings.SSOOIDCClientID != "env-client" || !settings.SSOOIDCClientSecretConfigured || settings.SSOOIDCIssuerURL != "https://auth.example.com/o/page" {
		t.Fatalf("settings = %+v", settings)
	}

	h := NewSettingsHandler(nil, nil, nil, nil, nil)
	h.toolReadinessOnce.Do(func() {})
	settings.LarkAppSecret, settings.LarkCardVerificationToken, settings.SSOOIDCClientSecret, settings.SSOCloudflareClientSecret = "lark-secret", "card-token", "oidc-secret", "cf-secret"
	recorder := httptest.NewRecorder()
	h.writeSettingsResponse(recorder, context.Background(), settings)
	for _, secret := range []string{"lark-secret", "card-token", "oidc-secret", "cf-secret", "env-secret"} {
		if strings.Contains(recorder.Body.String(), secret) {
			t.Fatalf("the response carries %q", secret)
		}
	}
	var got model.PlatformSettings
	if err := json.Unmarshal(recorder.Body.Bytes(), &got); err != nil || len(got.EnvLockedFields) != 2 {
		t.Fatalf("locked fields in the response: %+v, %v", got.EnvLockedFields, err)
	}
}

// Saving the page must not change a field the environment sets: whatever was sent for it is replaced with
// the value in effect (so validation sees what will be used), and a secret typed into it is dropped.
func TestSaveKeepsEnvironmentFieldsAsTheEnvironmentHasThem(t *testing.T) {
	current := &model.PlatformSettings{EnvLockedFields: []string{"lark_app_id", "lark_app_secret", "sso_oidc_client_id"}, LarkAppID: "cli_env", SSOOIDCClientID: "env-client"}
	req := model.PlatformSettings{LarkAppID: "typed", LarkAppSecret: "typed-secret", SSOOIDCClientID: "typed", SSOOIDCIssuerURL: "https://auth.example.com/o/page"}
	keepEnvLockedSettings(&req, current)
	if req.LarkAppID != "cli_env" || req.LarkAppSecret != "" || !req.LarkAppSecretConfigured || req.SSOOIDCClientID != "env-client" || req.SSOOIDCIssuerURL != "https://auth.example.com/o/page" {
		t.Fatalf("req = %+v", req)
	}
}
