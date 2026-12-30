package middleware

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/dbre-maestro/maestro/internal/auth"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/oidcbearer"
	"github.com/dbre-maestro/maestro/internal/repository"
	"github.com/jmoiron/sqlx"
)

type fakeBearer struct {
	user   *model.User
	err    error
	called int
}

func (f *fakeBearer) Authenticate(ctx context.Context, rawToken string) (*model.User, error) {
	f.called++
	return f.user, f.err
}

type seen struct {
	userID    uint64
	username  string
	sessionID uint64
	hit       bool
}

func serve(t *testing.T, secret []byte, bearer BearerAuthenticator, authz string) (int, seen) {
	t.Helper()
	var got seen
	h := RequireAuth(secret, bearer)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = seen{UserIDFromCtx(r.Context()), UsernameFromCtx(r.Context()), SessionIDFromCtx(r.Context()), true}
	}))
	req := httptest.NewRequest(http.MethodGet, "/api/x", nil)
	if authz != "" {
		req.Header.Set("Authorization", authz)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code, got
}

func TestRequireAuthSessionTokenDoesNotConsultBearer(t *testing.T) {
	secret := []byte("s")
	tok, err := auth.NewAccessToken(1, "alice", 5, secret)
	if err != nil {
		t.Fatal(err)
	}
	fb := &fakeBearer{err: errors.New("must not be called")}
	code, got := serve(t, secret, fb, "Bearer "+tok)
	if code != http.StatusOK || got != (seen{1, "alice", 5, true}) {
		t.Fatalf("code=%d ctx=%+v", code, got)
	}
	if fb.called != 0 {
		t.Fatal("bearer authenticator consulted for a valid session token")
	}
}

func TestRequireAuthFallsBackToBearer(t *testing.T) {
	fb := &fakeBearer{user: &model.User{ID: 7, Username: "brian"}}
	code, got := serve(t, []byte("s"), fb, "Bearer eyJ.not-a-session-token.x")
	if code != http.StatusOK || got != (seen{7, "brian", 0, true}) {
		t.Fatalf("code=%d ctx=%+v", code, got)
	}
}

func TestRequireAuthRejectsWhenBearerFails(t *testing.T) {
	for name, fb := range map[string]*fakeBearer{
		"error":   {err: errors.New("bad token")},
		"no user": {},
	} {
		t.Run(name, func(t *testing.T) {
			code, got := serve(t, []byte("s"), fb, "Bearer eyJ.x.y")
			if code != http.StatusUnauthorized || got.hit {
				t.Fatalf("code=%d ctx=%+v", code, got)
			}
		})
	}
}

func TestRequireAuthWithoutBearerKeepsOldBehaviour(t *testing.T) {
	if code, got := serve(t, []byte("s"), nil, "Bearer eyJ.x.y"); code != http.StatusUnauthorized || got.hit {
		t.Fatalf("code=%d ctx=%+v", code, got)
	}
	if code, _ := serve(t, []byte("s"), nil, ""); code != http.StatusUnauthorized {
		t.Fatalf("code=%d without header", code)
	}
}

type fakeVerifier struct {
	id  oidcbearer.Identity
	err error
}

func (f fakeVerifier) Verify(ctx context.Context, rawToken string) (oidcbearer.Identity, error) {
	return f.id, f.err
}

func newUserRepo(t *testing.T) (*repository.UserRepo, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return repository.NewUserRepo(sqlx.NewDb(db, "sqlmock")), mock
}

func stubMFA(required, trusted bool) (func(context.Context, *model.User) (bool, error), func(context.Context) (bool, error)) {
	return func(context.Context, *model.User) (bool, error) { return required, nil },
		func(context.Context) (bool, error) { return trusted, nil }
}

func userRow(id int, username string, protected bool) *sqlmock.Rows {
	return sqlmock.NewRows([]string{"id", "username", "email", "is_active", "is_protected"}).AddRow(id, username, username+"@example.com", true, protected)
}

func TestOIDCBearerAuthFindsTheBoundIdentityOnly(t *testing.T) {
	users, mock := newUserRepo(t)
	mock.ExpectQuery(`SELECT \* FROM users WHERE external_identity_source`).WithArgs("oidc", "uuid-1").WillReturnRows(userRow(7, "brian", false))

	requires, trusts := stubMFA(false, false)
	a := OIDCBearerAuth{Verifier: fakeVerifier{id: oidcbearer.Identity{Subject: "uuid-1", Email: "other@example.com"}}, Users: users, Provider: "oidc", RequiresMFA: requires, TrustsMFA: trusts}
	user, err := a.Authenticate(context.Background(), "raw")
	if err != nil || user == nil || user.ID != 7 {
		t.Fatalf("user=%+v err=%v", user, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestOIDCBearerAuthNeverFallsBackToEmailOrCreates(t *testing.T) {
	users, mock := newUserRepo(t)
	mock.ExpectQuery(`SELECT \* FROM users WHERE external_identity_source`).WithArgs("oidc", "uuid-1").WillReturnError(sql.ErrNoRows)

	requires, trusts := stubMFA(false, false)
	a := OIDCBearerAuth{Verifier: fakeVerifier{id: oidcbearer.Identity{Subject: "uuid-1", Email: "admin@example.com"}}, Users: users, Provider: "oidc", RequiresMFA: requires, TrustsMFA: trusts}
	user, err := a.Authenticate(context.Background(), "raw")
	if err == nil || user != nil {
		t.Fatalf("user=%+v err=%v, want denial without any email query", user, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestOIDCBearerAuthDeniesProtectedUsers(t *testing.T) {
	users, mock := newUserRepo(t)
	mock.ExpectQuery(`SELECT \* FROM users WHERE external_identity_source`).WithArgs("oidc", "uuid-1").WillReturnRows(userRow(1, "admin", true))

	requires, trusts := stubMFA(true, true)
	a := OIDCBearerAuth{Verifier: fakeVerifier{id: oidcbearer.Identity{Subject: "uuid-1"}}, Users: users, Provider: "oidc", RequiresMFA: requires, TrustsMFA: trusts}
	if user, err := a.Authenticate(context.Background(), "raw"); err == nil || user != nil {
		t.Fatalf("protected user accepted: user=%+v err=%v", user, err)
	}
}

func TestOIDCBearerAuthAppliesTheMFAPolicy(t *testing.T) {
	for name, tc := range map[string]struct {
		required, trusted, want bool
	}{
		"no MFA required":       {false, false, true},
		"required, IdP trusted": {true, true, true},
		"required, not trusted": {true, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			users, mock := newUserRepo(t)
			mock.ExpectQuery(`SELECT \* FROM users WHERE external_identity_source`).WithArgs("oidc", "uuid-1").WillReturnRows(userRow(7, "brian", false))
			requires, trusts := stubMFA(tc.required, tc.trusted)
			a := OIDCBearerAuth{Verifier: fakeVerifier{id: oidcbearer.Identity{Subject: "uuid-1"}}, Users: users, Provider: "oidc", RequiresMFA: requires, TrustsMFA: trusts}
			user, err := a.Authenticate(context.Background(), "raw")
			if got := err == nil && user != nil; got != tc.want {
				t.Fatalf("accepted=%v want %v (err=%v)", got, tc.want, err)
			}
		})
	}
}

func TestOIDCBearerAuthRejectsVerifierError(t *testing.T) {
	users, mock := newUserRepo(t)
	requires, trusts := stubMFA(false, false)
	a := OIDCBearerAuth{Verifier: fakeVerifier{err: errors.New("expired")}, Users: users, Provider: "oidc", RequiresMFA: requires, TrustsMFA: trusts}
	if user, err := a.Authenticate(context.Background(), "raw"); err == nil || user != nil {
		t.Fatalf("user=%+v err=%v", user, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRequireAuthPassesTheRawTokenToTheAuthenticator(t *testing.T) {
	var got string
	fb := bearerFunc(func(ctx context.Context, raw string) (*model.User, error) {
		got = raw
		return &model.User{ID: 1, Username: "x"}, nil
	})
	if code, _ := serve(t, []byte("s"), fb, "Bearer a.b.c"); code != http.StatusOK || got != "a.b.c" {
		t.Fatalf("code=%d raw=%q", code, got)
	}
}

type bearerFunc func(ctx context.Context, raw string) (*model.User, error)

func (f bearerFunc) Authenticate(ctx context.Context, raw string) (*model.User, error) {
	return f(ctx, raw)
}

func TestRequireAuthRejectsOversizedTokensBeforeAnyParser(t *testing.T) {
	fb := &fakeBearer{user: &model.User{ID: 1, Username: "x"}}
	code, got := serve(t, []byte("s"), fb, "Bearer "+strings.Repeat("a", oidcbearer.MaxTokenBytes+1))
	if code != http.StatusUnauthorized || got.hit || fb.called != 0 {
		t.Fatalf("code=%d hit=%v bearerCalled=%d", code, got.hit, fb.called)
	}
}

func TestOIDCBearerAuthDeniesADifferentSubjectAndUnwiredPolicy(t *testing.T) {
	users, mock := newUserRepo(t)
	mock.ExpectQuery(`SELECT \* FROM users WHERE external_identity_source`).WithArgs("oidc", "uuid-2").WillReturnError(sql.ErrNoRows)
	requires, trusts := stubMFA(false, false)
	a := OIDCBearerAuth{Verifier: fakeVerifier{id: oidcbearer.Identity{Subject: "uuid-2"}}, Users: users, Provider: "oidc", RequiresMFA: requires, TrustsMFA: trusts}
	if user, err := a.Authenticate(context.Background(), "raw"); err == nil || user != nil {
		t.Fatalf("different subject accepted: user=%+v err=%v", user, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}

	unwired := OIDCBearerAuth{Verifier: fakeVerifier{id: oidcbearer.Identity{Subject: "uuid-1"}}, Users: users, Provider: "oidc"}
	if user, err := unwired.Authenticate(context.Background(), "raw"); err == nil || user != nil {
		t.Fatalf("nil MFA callbacks did not fail closed: user=%+v err=%v", user, err)
	}
}

func TestOIDCBearerAuthFlagsBackendFailures(t *testing.T) {
	users, mock := newUserRepo(t)
	mock.ExpectQuery(`SELECT \* FROM users WHERE external_identity_source`).WithArgs("oidc", "uuid-1").WillReturnError(errors.New("db down"))
	requires, trusts := stubMFA(false, false)
	a := OIDCBearerAuth{Verifier: fakeVerifier{id: oidcbearer.Identity{Subject: "uuid-1"}}, Users: users, Provider: "oidc", RequiresMFA: requires, TrustsMFA: trusts}
	_, err := a.Authenticate(context.Background(), "raw")
	if !errors.Is(err, ErrBearerBackend) {
		t.Fatalf("err = %v, want ErrBearerBackend", err)
	}
}

func TestOIDCBearerAuthMatchEmail(t *testing.T) {
	for name, tc := range map[string]struct {
		tokenEmail, storedEmail string
		protected, required     bool
		want                    bool
	}{
		"same address":          {"whit@example.com", "Whit@example.com", false, false, true},
		"collation lookalike":   {"whít@example.com", "whit@example.com", false, false, false},
		"protected user":        {"admin@example.com", "admin@example.com", true, false, false},
		"MFA required for user": {"whit@example.com", "whit@example.com", false, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			users, mock := newUserRepo(t)
			mock.ExpectQuery(`SELECT \* FROM users WHERE email`).WithArgs(tc.tokenEmail).WillReturnRows(
				sqlmock.NewRows([]string{"id", "username", "email", "is_active", "is_protected"}).AddRow(7, "whit", tc.storedEmail, true, tc.protected))
			requires, trusts := stubMFA(tc.required, false)
			a := OIDCBearerAuth{Verifier: fakeVerifier{id: oidcbearer.Identity{Subject: "cf-1", Email: tc.tokenEmail}}, Users: users, MatchEmail: true, RequiresMFA: requires, TrustsMFA: trusts}
			user, err := a.Authenticate(context.Background(), "raw")
			if got := err == nil && user != nil; got != tc.want {
				t.Fatalf("accepted=%v want %v (err=%v)", got, tc.want, err)
			}
		})
	}
}

func TestOIDCBearerAuthMatchEmailRejectsTokenWithoutEmail(t *testing.T) {
	users, mock := newUserRepo(t)
	requires, trusts := stubMFA(false, false)
	a := OIDCBearerAuth{Verifier: fakeVerifier{id: oidcbearer.Identity{Subject: "cf-1"}}, Users: users, MatchEmail: true, RequiresMFA: requires, TrustsMFA: trusts}
	if user, err := a.Authenticate(context.Background(), "raw"); err == nil || user != nil {
		t.Fatalf("user=%+v err=%v", user, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestBearerAuthenticatorsMoveOnOnlyForForeignIssuer(t *testing.T) {
	second := 0
	pick := func(first error) error {
		second = 0
		list := BearerAuthenticators{
			bearerFunc(func(context.Context, string) (*model.User, error) { return nil, first }),
			bearerFunc(func(context.Context, string) (*model.User, error) { second++; return &model.User{ID: 7}, nil }),
		}
		_, err := list.Authenticate(context.Background(), "raw")
		return err
	}
	if err := pick(oidcbearer.ErrForeignIssuer); err != nil || second != 1 {
		t.Fatalf("foreign issuer: err=%v second=%d", err, second)
	}
	if err := pick(errors.New("expired")); err == nil || second != 0 {
		t.Fatalf("own issuer: err=%v second=%d, want a final refusal", err, second)
	}
	if _, err := (BearerAuthenticators)(nil).Authenticate(context.Background(), "raw"); !errors.Is(err, oidcbearer.ErrForeignIssuer) {
		t.Fatalf("empty list: err=%v", err)
	}
}

// An agent's queries are checked against whoever asked. Features that cannot make that check (export, admin
// mode, scheduled reports) refuse agent accounts outright, with a reason the agent can pass on, and leave
// everyone else alone.
func TestRejectAgentAccountsOnlyStopsAgents(t *testing.T) {
	guard := RejectAgentAccounts("Agent accounts cannot export data.")
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })

	cases := []struct {
		name string
		user *model.User
		want int
	}{
		{"agent", &model.User{ID: 5, AccountType: model.AccountTypeAgent, IsActive: true}, http.StatusForbidden},
		{"ordinary user", &model.User{ID: 6, AccountType: model.AccountTypeUser, IsActive: true}, http.StatusNoContent},
		{"account from before the column existed", &model.User{ID: 7, IsActive: true}, http.StatusNoContent},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, "/exports", nil)
			request = request.WithContext(WithActiveUser(request.Context(), tc.user))
			recorder := httptest.NewRecorder()
			guard(next).ServeHTTP(recorder, request)
			if recorder.Code != tc.want {
				t.Fatalf("status = %d, want %d", recorder.Code, tc.want)
			}
			if tc.want == http.StatusForbidden && (!strings.Contains(recorder.Body.String(), `"code":"agent_not_allowed"`) || !strings.Contains(recorder.Body.String(), "cannot export data")) {
				t.Fatalf("body = %s", recorder.Body.String())
			}
		})
	}
}
