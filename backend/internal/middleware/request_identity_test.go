package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
)

func activeUserRow(id int, protected, active bool) *sqlmock.Rows {
	now := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	return sqlmock.NewRows([]string{"id", "username", "email", "password", "is_setup", "is_protected", "is_active", "created_at", "updated_at"}).
		AddRow(id, "alice", "alice@example.com", "hash", 1, protected, active, now, now)
}

type identitySeen struct {
	hit         bool
	permissions []string
	hasAll      bool
	hasAllKnown bool
	otherKnown  bool
}

// throughBothChecks sends one request for user 7 through RequireActiveUser and InjectPermissions, the order
// every route uses.
func throughBothChecks(t *testing.T, mock sqlmock.Sqlmock, chain func(http.Handler) http.Handler) (int, string, identitySeen) {
	t.Helper()
	var got identitySeen
	handler := chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.hit = true
		got.permissions = PermissionsFromCtx(r.Context())
		got.hasAll, got.hasAllKnown = KnownHasAllPermissions(r.Context(), 7)
		_, got.otherKnown = KnownHasAllPermissions(r.Context(), 8)
	}))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	handler.ServeHTTP(rec, req.WithContext(context.WithValue(req.Context(), CtxUserID, uint64(7))))
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("queries: %v", err)
	}
	return rec.Code, rec.Body.String(), got
}

// Every authenticated request passes both checks. The second one used to read the same user row again a
// moment after the first; the row is now handed over. What the request is allowed to do must not change.
func TestActiveUserRowIsReadOnceForBothChecks(t *testing.T) {
	users, mock := newUserRepo(t)
	chain := func(next http.Handler) http.Handler { return RequireActiveUser(users)(InjectPermissions(users)(next)) }

	mock.ExpectQuery("SELECT \\* FROM users WHERE id = \\?").WithArgs(uint64(7)).WillReturnRows(activeUserRow(7, false, true))
	mock.ExpectQuery("SELECT EXISTS").WillReturnRows(sqlmock.NewRows([]string{"e"}).AddRow(false))
	mock.ExpectQuery("SELECT DISTINCT permission_key").WillReturnRows(sqlmock.NewRows([]string{"permission_key"}).AddRow("tickets.read"))

	code, _, got := throughBothChecks(t, mock, chain)
	if code != http.StatusOK || !got.hit {
		t.Fatalf("code=%d hit=%v", code, got.hit)
	}
	if len(got.permissions) != 1 || got.permissions[0] != "tickets.read" {
		t.Fatalf("permissions = %v", got.permissions)
	}
	if !got.hasAllKnown || got.hasAll {
		t.Fatalf("all-permissions answer = %v known=%v, want false and known", got.hasAll, got.hasAllKnown)
	}
	// Another user's answer is never taken from this request's own identity.
	if got.otherKnown {
		t.Fatal("answer for a different user must not be known")
	}
}

func TestProtectedUserGetsEveryPermissionWithOneUserRead(t *testing.T) {
	users, mock := newUserRepo(t)
	chain := func(next http.Handler) http.Handler { return RequireActiveUser(users)(InjectPermissions(users)(next)) }

	mock.ExpectQuery("SELECT \\* FROM users WHERE id = \\?").WithArgs(uint64(7)).WillReturnRows(activeUserRow(7, true, true))
	mock.ExpectQuery("SELECT permission_key FROM permissions").WillReturnRows(sqlmock.NewRows([]string{"permission_key"}).AddRow("a").AddRow("b"))

	code, _, got := throughBothChecks(t, mock, chain)
	if code != http.StatusOK || len(got.permissions) != 2 || !got.hasAllKnown || !got.hasAll {
		t.Fatalf("code=%d permissions=%v hasAll=%v known=%v", code, got.permissions, got.hasAll, got.hasAllKnown)
	}
}

// A disabled or deleted account must be stopped at the first check with the same answer as before, and the
// permission queries must not run at all.
func TestDisabledAndMissingUsersAreStillRejected(t *testing.T) {
	for _, tc := range []struct {
		name string
		rows *sqlmock.Rows
		code int
		body string
	}{
		{"disabled", activeUserRow(7, false, false), http.StatusForbidden, `{"error":"user is disabled"}`},
		{"missing", sqlmock.NewRows([]string{"id"}), http.StatusUnauthorized, `{"error":"unauthorized"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			users, mock := newUserRepo(t)
			chain := func(next http.Handler) http.Handler { return RequireActiveUser(users)(InjectPermissions(users)(next)) }
			mock.ExpectQuery("SELECT \\* FROM users WHERE id = \\?").WithArgs(uint64(7)).WillReturnRows(tc.rows)
			code, body, got := throughBothChecks(t, mock, chain)
			if code != tc.code || got.hit {
				t.Fatalf("code=%d hit=%v, want %d and not reached", code, got.hit, tc.code)
			}
			if want := tc.body + "\n"; body != want {
				t.Fatalf("body = %q, want %q", body, want)
			}
		})
	}
}

// A route that only injects permissions (no active-user check before it) reads everything itself as before,
// and leaves no all-permissions answer behind for handlers to trust.
func TestInjectPermissionsAloneReadsTheUserItself(t *testing.T) {
	users, mock := newUserRepo(t)
	mock.ExpectQuery("SELECT \\* FROM users WHERE id = \\?").WithArgs(uint64(7)).WillReturnRows(activeUserRow(7, false, true))
	mock.ExpectQuery("SELECT EXISTS").WillReturnRows(sqlmock.NewRows([]string{"e"}).AddRow(true))
	mock.ExpectQuery("SELECT permission_key FROM permissions").WillReturnRows(sqlmock.NewRows([]string{"permission_key"}).AddRow("a"))

	code, _, got := throughBothChecks(t, mock, InjectPermissions(users))
	if code != http.StatusOK || len(got.permissions) != 1 || got.hasAllKnown {
		t.Fatalf("code=%d permissions=%v known=%v", code, got.permissions, got.hasAllKnown)
	}
}
