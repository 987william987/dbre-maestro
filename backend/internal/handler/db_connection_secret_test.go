package handler

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
	"github.com/dbre-maestro/maestro/internal/secrets"
)

type fakeHandlerSecretSource struct {
	secret secrets.CredentialSecret
	err    error
}

func (f fakeHandlerSecretSource) Resolve(context.Context, string) (secrets.CredentialSecret, error) {
	return f.secret, f.err
}

func (f fakeHandlerSecretSource) Fetch(ctx context.Context, ref string) (secrets.CredentialSecret, error) {
	return f.Resolve(ctx, ref)
}

func secretHandler(source repository.CredentialSecretSource) *DBConnectionHandler {
	return NewDBConnectionHandler(repository.NewDBConnectionRepo(nil, []byte("01234567890123456789012345678901"), repository.WithDBConnectionSecretSource(source)), nil, nil, nil)
}

func TestDBConnectionHandlerCreateRejectsUnreadableCredentialSecret(t *testing.T) {
	// 存了讀不到的 secret，要等到有人查詢時才失敗；儲存時就要擋下並說明是哪個角色、什麼原因。
	handler := secretHandler(fakeHandlerSecretSource{err: fmt.Errorf("example/db/readonly: %w", secrets.ErrCredentialSecretAccessDenied)})
	req := httptest.NewRequest(http.MethodPost, "/db-connections", strings.NewReader(`{
		"name":"analytics","db_type":"mysql","readonly_host":"db.internal","readonly_port":3306,
		"credentials":[{"credential_role":"readonly","secret_ref":"example/db/readonly"}]
	}`))
	rec := httptest.NewRecorder()

	handler.Create(rec, req)

	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422, body=%s", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); !strings.Contains(body, "readonly credential") || !strings.Contains(body, "access denied") {
		t.Fatalf("body = %s, want role and reason", body)
	}
}

func TestDBConnectionHandlerTestCredentialSecretReturnsUsernameOnly(t *testing.T) {
	// 「讀取測試」讓人確認 secret 對應哪個帳號；密碼絕不能出現在回應裡。
	handler := secretHandler(fakeHandlerSecretSource{secret: secrets.CredentialSecret{Username: "db_readonly_prod", Password: "do-not-leak"}})
	req := httptest.NewRequest(http.MethodPost, "/db-connections/credential-secrets/test", strings.NewReader(`{"secret_ref":"example/db/readonly"}`))
	rec := httptest.NewRecorder()

	handler.TestCredentialSecret(rec, req)

	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"username":"db_readonly_prod"`) {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "do-not-leak") {
		t.Fatalf("response leaked the password: %s", rec.Body.String())
	}
}

func TestEndpointChangeDoesNotRequirePasswordForSecretCredentials(t *testing.T) {
	// 帳密由 secret 提供時，換 endpoint 不需要也無法重新輸入密碼，不能因此擋下儲存。
	existing := &model.DBConnection{ReadonlyHost: "old.internal", ReadonlyPort: 3306, ReadwriteHost: "old.internal", ReadwritePort: 3306}
	credentials := []model.DBConnectionCredentialInput{
		{CredentialRole: model.DBCredentialRoleReadonly, SecretRef: "example/db/readonly"},
		{CredentialRole: model.DBCredentialRoleReadwrite, SecretRef: "example/db/readwrite"},
		{CredentialRole: model.DBCredentialRoleOperations, SecretRef: "example/db/operations"},
	}
	if err := validateEndpointCredentialRefresh(existing, "new.internal", 3306, "new.internal", 3306, nil, credentials); err != nil {
		t.Fatalf("validateEndpointCredentialRefresh() = %v", err)
	}
}

func TestSwitchingFromSecretToManualRequiresPassword(t *testing.T) {
	// 使用 secret 期間資料庫沒有存密碼，切回手動時若不填密碼，該角色就沒有可用的密碼。
	ref := "example/db/readonly"
	existing := &model.DBConnection{Credentials: []model.DBConnectionCredential{{CredentialRole: model.DBCredentialRoleReadonly, SecretRef: &ref}}}

	withoutPassword := []model.DBConnectionCredentialInput{{CredentialRole: model.DBCredentialRoleReadonly, Username: "db_readonly_prod"}}
	if err := validateCredentialSourceSwitch(existing, withoutPassword); err == nil || !strings.Contains(err.Error(), "readonly password is required") {
		t.Fatalf("err = %v, want readonly password required", err)
	}
	withPassword := []model.DBConnectionCredentialInput{{CredentialRole: model.DBCredentialRoleReadonly, Username: "db_readonly_prod", Password: "p"}}
	if err := validateCredentialSourceSwitch(existing, withPassword); err != nil {
		t.Fatalf("with password: %v", err)
	}
}

func TestPatchWithoutCredentialsKeepsExistingSecretRefs(t *testing.T) {
	// 只改名稱等欄位、沒有送 credentials 時，既有的 secret 設定要保留，不能被當成「沒有密碼」而消失。
	ref := "example/db/operations"
	existing := &model.DBConnection{Credentials: []model.DBConnectionCredential{{CredentialRole: model.DBCredentialRoleOperations, SecretRef: &ref}}}
	got := normalizeCredentialPayloads(existingCredentials(existing, nil))
	if len(got) != 1 || got[0].SecretRef != ref {
		t.Fatalf("credentials = %+v, want secret ref kept", got)
	}
}
