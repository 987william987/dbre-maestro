package handler

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dbre-maestro/maestro/internal/middleware"
)

// A bot keeping several heavy queries in flight saturated a prod replica even though each
// statement stayed under max_execution_time, so one user must not exceed the concurrency cap.
func TestUserQueryLimiterCapsConcurrentQueriesPerUser(t *testing.T) {
	l := newUserQueryLimiter()
	limits := sqlEditorQueryLimits{MaxConcurrent: 2, PerMinute: 100}
	now := time.Now()

	release1, reason, _ := l.admit(7, limits, now)
	if reason != "" {
		t.Fatalf("first query rejected: %s", reason)
	}
	if _, reason, _ := l.admit(7, limits, now); reason != "" {
		t.Fatalf("second query rejected: %s", reason)
	}
	if _, reason, _ := l.admit(7, limits, now); reason != "query_concurrency_limit" {
		t.Fatalf("third concurrent query reason = %q, want query_concurrency_limit", reason)
	}
	// Other users keep their own budget.
	if _, reason, _ := l.admit(8, limits, now); reason != "" {
		t.Fatalf("other user rejected: %s", reason)
	}
	// Finishing a query frees its slot; double release must not free extra slots.
	release1()
	release1()
	if _, reason, _ := l.admit(7, limits, now); reason != "" {
		t.Fatalf("query after release rejected: %s", reason)
	}
	if _, reason, _ := l.admit(7, limits, now); reason != "query_concurrency_limit" {
		t.Fatalf("double release freed an extra slot, reason = %q", reason)
	}
}

// Short-but-heavy queries sent back to back also overload the replica, so the per-minute
// rate is capped even when each query finishes before the next one starts.
func TestUserQueryLimiterCapsQueriesPerMinutePerUser(t *testing.T) {
	l := newUserQueryLimiter()
	limits := sqlEditorQueryLimits{MaxConcurrent: 2, PerMinute: 3}
	now := time.Now()

	for i := 0; i < 3; i++ {
		release, reason, _ := l.admit(7, limits, now)
		if reason != "" {
			t.Fatalf("query %d rejected: %s", i+1, reason)
		}
		release()
	}
	if _, reason, _ := l.admit(7, limits, now); reason != "query_rate_limit" {
		t.Fatalf("4th query reason = %q, want query_rate_limit", reason)
	}
	// A rate rejection must not leak a concurrency slot.
	if got := l.active[7]; got != 0 {
		t.Fatalf("active slots after rate rejection = %d, want 0", got)
	}
	// Once the window passes the user can query again.
	if _, reason, _ := l.admit(7, limits, now.Add(sqlEditorQueryRateWindow+time.Second)); reason != "" {
		t.Fatalf("query after window rejected: %s", reason)
	}
}

// Admins tune the limits in Settings; a lowered limit must apply to the very next request.
func TestUserQueryLimiterAppliesLimitsPassedPerRequest(t *testing.T) {
	l := newUserQueryLimiter()
	now := time.Now()
	if _, reason, _ := l.admit(7, sqlEditorQueryLimits{MaxConcurrent: 5, PerMinute: 100}, now); reason != "" {
		t.Fatalf("first query rejected: %s", reason)
	}
	if _, reason, _ := l.admit(7, sqlEditorQueryLimits{MaxConcurrent: 1, PerMinute: 100}, now); reason != "query_concurrency_limit" {
		t.Fatalf("lowered limit not applied, reason = %q", reason)
	}
}

func TestQueryHandlerExecuteReturns429WhenUserIsOverLimit(t *testing.T) {
	// No settings repo: Execute falls back to the default limits.
	h := &QueryHandler{queryLimiter: newUserQueryLimiter()}
	userID := uint64(7)
	defaults := sqlEditorQueryLimits{MaxConcurrent: defaultSQLEditorMaxConcurrentQueriesPerUser, PerMinute: defaultSQLEditorQueriesPerMinutePerUser}
	for i := 0; i < defaults.MaxConcurrent; i++ {
		if _, reason, _ := h.queryLimiter.admit(userID, defaults, time.Now()); reason != "" {
			t.Fatalf("setup admit rejected: %s", reason)
		}
	}

	req := httptest.NewRequest(http.MethodPost, "/api/query/execute", bytes.NewBufferString(`{"db_connection_id": 2, "sql": "SELECT 1"}`))
	req = req.WithContext(context.WithValue(req.Context(), middleware.CtxUserID, userID))
	rec := httptest.NewRecorder()
	h.Execute(rec, req)

	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429; body = %s", rec.Code, rec.Body.String())
	}
}

// An agent account's limit is shared by everyone asking through it. The person who hits it did not use it up
// alone, so the message has to say whose limit it is; otherwise the agent tells them they queried too much.
func TestUserQueryLimiterSaysWhenTheLimitBelongsToAnAgent(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name   string
		limits sqlEditorQueryLimits
		reason string
	}{
		{"concurrency", sqlEditorQueryLimits{MaxConcurrent: 1, PerMinute: 100, Agent: true}, "query_concurrency_limit"},
		{"rate", sqlEditorQueryLimits{MaxConcurrent: 100, PerMinute: 1, Agent: true}, "query_rate_limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newUserQueryLimiter()
			if _, reason, _ := l.admit(50, tc.limits, now); reason != "" {
				t.Fatalf("first query rejected: %s", reason)
			}
			_, reason, message := l.admit(50, tc.limits, now)
			if reason != tc.reason || !strings.Contains(message, "this agent account") || !strings.Contains(message, "shared by everyone asking through it") {
				t.Fatalf("reason = %q, message = %q", reason, message)
			}
			person := tc.limits
			person.Agent = false
			l = newUserQueryLimiter()
			l.admit(7, person, now)
			if _, _, message := l.admit(7, person, now); strings.Contains(message, "agent") {
				t.Fatalf("a person's message mentions an agent: %q", message)
			}
		})
	}
}

// With no settings to read, an agent gets the same defaults a person does: marking an account as an agent
// must not change how much it can query.
func TestLoadSQLEditorQueryLimitsDefaultsAreTheSameForAgents(t *testing.T) {
	h := &QueryHandler{}
	person, agent := h.loadSQLEditorQueryLimits(context.Background(), false), h.loadSQLEditorQueryLimits(context.Background(), true)
	if agent.MaxConcurrent != person.MaxConcurrent || agent.PerMinute != person.PerMinute || !agent.Agent || person.Agent {
		t.Fatalf("person = %+v, agent = %+v", person, agent)
	}
}
