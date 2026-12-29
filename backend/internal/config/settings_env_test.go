package config

import (
	"strings"
	"testing"
)

// Environment variables win over the settings page field by field. Only what a deployment actually sets
// counts: a switch left off and a value equal to the built-in default leave the field to the page. Local
// docker-compose passes SSO_OIDC_ENABLED=false and the default display name and scopes; locking those would
// leave nothing editable on a developer's page.
func TestSettingsEnvOverridesCountOnlyWhatIsActuallySet(t *testing.T) {
	c := &Config{
		OIDCSSO:       OIDCSSOConfig{Enabled: false, DisplayName: "Authentik", Scopes: []string{"openid", "profile", "email", "dbre"}, ClientID: "test-client", ClientSecret: "test-secret"},
		CloudflareSSO: CloudflareSSOConfig{Enabled: true, IssuerURL: "https://team.cloudflareaccess.com/sso/oidc/abc/", DisplayName: "Cloudflare"},
		LarkOAuth:     LarkOAuthConfig{Site: "lark", AppID: "cli_sm", AppSecret: "sm-secret"},
	}
	o := c.SettingsEnvOverrides()
	want := "lark_app_id,lark_app_secret,sso_cloudflare_enabled,sso_cloudflare_issuer_url,sso_oidc_client_id,sso_oidc_client_secret"
	if got := strings.Join(o.Keys(), ","); got != want {
		t.Fatalf("overridden = %s\nwant       %s", got, want)
	}
	if o.Strings["sso_cloudflare_issuer_url"] != "https://team.cloudflareaccess.com/sso/oidc/abc" || o.Secrets["lark_app_secret"] != "sm-secret" {
		t.Fatalf("values = %+v", o)
	}

	c.OIDCSSO.Scopes, c.OIDCSSO.DisplayName, c.LarkOAuth.Site = []string{"openid", "profile", "email"}, "Company SSO", "feishu"
	o = c.SettingsEnvOverrides()
	if !o.Has("sso_oidc_scopes") || !o.Has("sso_oidc_display_name") || !o.Has("lark_oauth_site") {
		t.Fatalf("values different from the defaults must count: %v", o.Keys())
	}
}
