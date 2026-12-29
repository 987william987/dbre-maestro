package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/dbre-maestro/maestro/internal/auth"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
	"github.com/jmoiron/sqlx"
	"github.com/pquerna/otp/totp"
)

// A sign-in that needs a TOTP code is still the sign-in it started as. An admin who signed in with
// Cloudflare (never trusted for MFA), Authentik without trusted MFA, or Lark was recorded as a password
// sign-in once the code was accepted, in the account menu, the sessions page and the audit trail.
func TestVerifyMFAKeepsHowTheSignInStarted(t *testing.T) {
	for _, tc := range []struct{ name, method, provider, wantMethod string }{
		{"cloudflare", "sso", "cloudflare", "sso"},
		{"authentik", "sso", "oidc", "sso"},
		{"lark", "lark", "lark", "lark"},
		{"password", "password", "", "password"},
		// A challenge row written before the columns existed.
		{"legacy row", "", "", "password"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			sqlxDB := sqlx.NewDb(db, "sqlmock")
			encKey := []byte("01234567890123456789012345678901")
			jwtSecret := []byte("secret")
			secret := "JBSWY3DPEHPK3PXP"
			code, err := totp.GenerateCode(secret, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			mfaToken, err := auth.NewMFAChallengeTokenWithID(7, "alice", false, "challenge-"+tc.name, jwtSecret)
			if err != nil {
				t.Fatal(err)
			}
			handler := NewAuthHandler(repository.NewUserRepo(sqlxDB, encKey), repository.NewSessionRepo(sqlxDB), nil, jwtSecret,
				MFAEnforcementRequiredForAdmins, repository.NewMFAChallengeRepo(sqlxDB))

			now := time.Now()
			mock.ExpectQuery(`SELECT \* FROM mfa_challenges WHERE token_id = \?`).WithArgs("challenge-" + tc.name).
				WillReturnRows(sqlmock.NewRows([]string{"id", "token_id", "user_id", "setup", "auth_method", "auth_provider", "expires_at", "attempt_count", "used_at", "revoked_at", "created_ip", "created_at"}).
					AddRow(3, "challenge-"+tc.name, 7, false, tc.method, tc.provider, now.Add(time.Minute), 0, nil, nil, "10.0.0.1", now))
			mock.ExpectQuery(`SELECT \* FROM users WHERE id = \?`).WithArgs(uint64(7)).WillReturnRows(mfaUserRows(t, encKey, secret, true))
			mock.ExpectExec(`UPDATE mfa_challenges\s+SET used_at = \?`).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectExec(`INSERT INTO sessions`).
				WithArgs(uint64(7), sqlmock.AnyArg(), nil, sqlmock.AnyArg(), tc.wantMethod, tc.provider, true, "platform_totp", sqlmock.AnyArg(), sqlmock.AnyArg()).
				WillReturnResult(sqlmock.NewResult(33, 1))
			mock.ExpectQuery(`SELECT \* FROM sessions WHERE id = \?`).WithArgs(int64(33)).WillReturnRows(sessionRows(33, 7))

			rec := httptest.NewRecorder()
			handler.VerifyMFA(rec, httptest.NewRequest(http.MethodPost, "/auth/mfa/verify", strings.NewReader(`{"mfa_token":"`+mfaToken+`","code":"`+code+`"}`)))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatalf("the session must record %s/%s: %v", tc.wantMethod, tc.provider, err)
			}
		})
	}
}

// The challenge itself must carry the sign-in it belongs to, or VerifyMFA has nothing to keep.
func TestNewMFAChallengeRecordsTheSignIn(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sqlxDB := sqlx.NewDb(db, "sqlmock")
	handler := NewAuthHandler(nil, nil, nil, []byte("secret"), repository.NewMFAChallengeRepo(sqlxDB))
	mock.ExpectExec(`INSERT INTO mfa_challenges`).
		WithArgs(sqlmock.AnyArg(), uint64(7), false, "sso", "cloudflare", sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))
	if _, err := handler.newMFAChallenge(context.Background(), httptest.NewRequest(http.MethodGet, "/", nil), &model.User{ID: 7, Username: "alice"}, false, "sso", "cloudflare"); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
