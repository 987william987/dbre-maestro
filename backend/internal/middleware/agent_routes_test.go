package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/jmoiron/sqlx"

	"github.com/dbre-maestro/maestro/internal/repository"
)

// An agent account acts for other people, so what it may do is a short list and everything else is refused,
// with a reason the agent can pass on. The list is the contract: an entry here is a decision, not a default.
func TestAgentRouteAllowedIsAnExplicitList(t *testing.T) {
	allowed := []struct{ method, path string }{
		{"POST", "/api/query"},
		{"POST", "/api/query/"},
		{"POST", "/api/query/cancel"},
		{"GET", "/api/query/connections"},
		{"GET", "/api/query/constraints"},
		{"GET", "/api/query/agent/access"},
		{"GET", "/api/query/agent/disclosures"},
		{"POST", "/api/query/agent/disclosures/12/recalled"},
		{"GET", "/api/db-connections/12/metadata"},
		{"GET", "/api/db-connections/12/metadata/shop/orders/columns"},
		{"GET", "/api/db-metadata/inventory"},
		{"GET", "/api/tickets"},
		{"POST", "/api/tickets"},
		{"POST", "/api/tickets/review"},
		{"GET", "/api/tickets/connections"},
		{"GET", "/api/tickets/connections/3/databases"},
		{"GET", "/api/tickets/42"},
		{"GET", "/api/tickets/TK-20261230-101010000-ABCDEF/progress"},
		{"POST", "/api/tickets/42/withdraw"},
		{"GET", "/api/change-plans"},
		{"POST", "/api/change-plans"},
		{"POST", "/api/change-plans/preview"},
		{"GET", "/api/change-plans/7"},
		{"GET", "/api/change-plans/7/continuation"},
		{"PATCH", "/api/change-plans/7"},
		{"POST", "/api/change-plans/7/submit"},
		{"POST", "/api/change-plans/7/withdraw"},
		{"GET", "/api/query/history"},
		{"GET", "/api/query/saved-queries"},
		{"POST", "/api/query/saved-queries"},
		{"DELETE", "/api/query/saved-queries/3"},
		{"GET", "/api/db-connections"},
		{"POST", "/api/query/sensitive-access"},
		{"POST", "/api/exports"},
		{"GET", "/api/exports/9/download"},
		{"GET", "/api/exports/download/abc123"},
		{"GET", "/api/auth/me"},
		{"POST", "/api/auth/logout"},
	}
	for _, c := range allowed {
		if ok, reason := AgentRouteAllowed(c.method, c.path); !ok {
			t.Errorf("%s %s refused (%s), want allowed", c.method, c.path, reason)
		}
	}

	refused := []struct{ method, path, says string }{
		// Decisions and execution stay with people.
		{"POST", "/api/tickets/42/approve", "cannot review tickets"},
		{"POST", "/api/tickets/42/reject", "cannot review tickets"},
		{"POST", "/api/tickets/42/execute", "cannot execute"},
		{"POST", "/api/tickets/42/executions/7/execute", "cannot execute"},
		{"POST", "/api/tickets/42/stop", "cannot execute"},
		{"POST", "/api/change-plans/7/retry", "retry or cancel"},
		{"POST", "/api/change-plans/7/cancel", "retry or cancel"},
		{"DELETE", "/api/change-plans/7", "can only"},
		{"POST", "/api/query/admin/activate", "admin mode"},
		{"POST", "/api/query/admin/execute", "admin mode"},
		{"DELETE", "/api/exports/9", "can only"},
		{"POST", "/api/scheduled-sql-reports", "scheduled reports"},
		// Management pages.
		{"GET", "/api/users", "can only"},
		{"PATCH", "/api/users/3", "can only"},
		{"GET", "/api/settings", "can only"},
		{"PATCH", "/api/settings", "can only"},
		{"GET", "/api/audit-logs", "can only"},
		{"POST", "/api/db-connections", "can only"},
		{"PATCH", "/api/db-connections/3", "can only"},
		{"DELETE", "/api/db-connections/3", "can only"},
		{"GET", "/api/db-connections/3/accounts", "can only"},
		{"POST", "/api/masking-rules", "can only"},
		{"GET", "/api/dba-tools/session-management/connections", "can only"},
		{"PUT", "/api/query/saved-queries/3", "can only"},
		// The right path with the wrong method is not on the list either.
		{"DELETE", "/api/tickets/42", "can only"},
		{"POST", "/api/db-connections/12/metadata", "can only"},
		{"GET", "/api/tickets/workflow-dashboard-summary", "can only"},
		// A route nobody has written yet is refused too.
		{"POST", "/api/something-new", "can only"},
	}
	for _, c := range refused {
		ok, reason := AgentRouteAllowed(c.method, c.path)
		if ok || !strings.Contains(reason, c.says) {
			t.Errorf("%s %s: allowed=%v reason=%q, want refused mentioning %q", c.method, c.path, ok, reason, c.says)
		}
	}
}

// The list is enforced where every authenticated request passes, so a route does not have to opt in, and it
// applies to agent accounts only.
func TestRequireActiveUserAppliesTheListToAgentAccountsOnly(t *testing.T) {
	cases := []struct {
		name, accountType, method, path string
		want                            int
	}{
		{"agent on the list", "agent", "POST", "/api/query", http.StatusNoContent},
		{"agent off the list", "agent", "PATCH", "/api/settings", http.StatusForbidden},
		{"person on the same route", "user", "PATCH", "/api/settings", http.StatusNoContent},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			mock.ExpectQuery(`FROM users`).WillReturnRows(sqlmock.NewRows([]string{"id", "username", "is_active", "account_type", "agent_requester_mode"}).
				AddRow(5, "someone", true, tc.accountType, "observe"))
			users := repository.NewUserRepo(sqlx.NewDb(db, "mysql"))

			next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
			request := httptest.NewRequest(tc.method, tc.path, nil)
			request = request.WithContext(context.WithValue(request.Context(), CtxUserID, uint64(5)))
			recorder := httptest.NewRecorder()
			RequireActiveUser(users)(next).ServeHTTP(recorder, request)
			if recorder.Code != tc.want {
				t.Fatalf("status = %d, body = %s; want %d", recorder.Code, recorder.Body.String(), tc.want)
			}
			if tc.want == http.StatusForbidden && !strings.Contains(recorder.Body.String(), `"code":"agent_not_allowed"`) {
				t.Fatalf("body = %s, want the agent_not_allowed code", recorder.Body.String())
			}
		})
	}
}
