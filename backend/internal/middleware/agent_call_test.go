package middleware

import (
	"context"
	"strings"
	"testing"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
)

func agentCallFixture(mode string, requester *model.User, given bool) *AgentCall {
	return &AgentCall{
		Agent:     &model.User{ID: 50, Username: "andy-the-bot", AccountType: model.AccountTypeAgent, AgentRequesterMode: mode, IsActive: true},
		Given:     given || requester != nil,
		Requester: requester,
		UnionID:   map[bool]string{true: "on_someone"}[given || requester != nil],
		ChatType:  AgentChatPrivate, ChatID: "oc_1", MessageID: "om_1",
	}
}

// Tickets, change plans, sensitive-access requests and exports are done in the asker's name: the request goes
// on as the asker, so their permissions are checked and what is created is theirs, while the record still
// names the agent. Queries and listings stay with the agent, where the handler adds the asker's access.
func TestActAsRequesterHandsTheRequestToTheAsker(t *testing.T) {
	asker := &model.User{ID: 7, Username: "ben", IsActive: true}
	call := agentCallFixture(model.AgentRequesterModeEnforce, asker, true)
	base := context.WithValue(context.WithValue(context.Background(), CtxUserID, uint64(50)), ctxActiveUser, call.Agent)

	for _, path := range []string{"/api/tickets", "/api/tickets/42/withdraw", "/api/change-plans/7/submit", "/api/exports", "/api/exports/9/download", "/api/query/sensitive-access",
		"/api/query/history", "/api/query/saved-queries", "/api/query/saved-queries/3", "/api/db-connections"} {
		ctx, reason := actAsRequester(base, call, path)
		if reason != "" {
			t.Fatalf("%s refused: %s", path, reason)
		}
		if UserIDFromCtx(ctx) != 7 || UsernameFromCtx(ctx) != "ben" || ActiveUserFromCtx(ctx).ID != 7 {
			t.Fatalf("%s: handled as user %d (%s), want the asker", path, UserIDFromCtx(ctx), UsernameFromCtx(ctx))
		}
		if via, ok := repository.AgentViaFromCtx(ctx); !ok || via.AgentID != 50 || via.AgentName != "andy-the-bot" || via.MessageID != "om_1" {
			t.Fatalf("%s: via = %+v, %v; want the agent recorded", path, via, ok)
		}
	}
	for _, path := range []string{"/api/query", "/api/query/connections", "/api/query/agent/access", "/api/db-connections/3/metadata"} {
		ctx, reason := actAsRequester(base, call, path)
		if reason != "" || UserIDFromCtx(ctx) != 50 {
			t.Fatalf("%s: user %d, reason %q; want it left with the agent", path, UserIDFromCtx(ctx), reason)
		}
		if _, ok := repository.AgentViaFromCtx(ctx); ok {
			t.Fatalf("%s: marked as done in the asker's name", path)
		}
	}
}

// With nobody to act for: sensitive access and exports are always refused (there is no one to request them
// for). Tickets and change plans are refused in enforce mode; in observe mode the agent still files them as
// itself, so marking an existing bot as an agent does not stop what it was already doing.
func TestActAsRequesterWithoutAnAsker(t *testing.T) {
	base := context.Background()
	cases := []struct {
		name, mode, path string
		given            bool
		refused          bool
		says             string
	}{
		{"observe, ticket", model.AgentRequesterModeObserve, "/api/tickets", false, false, ""},
		{"observe, change plan", model.AgentRequesterModeObserve, "/api/change-plans", false, false, ""},
		{"observe, export", model.AgentRequesterModeObserve, "/api/exports", false, true, "does not say who that is"},
		{"observe, sensitive access", model.AgentRequesterModeObserve, "/api/query/sensitive-access", false, true, "does not say who that is"},
		{"enforce, ticket", model.AgentRequesterModeEnforce, "/api/tickets", false, true, HeaderRequesterUnionID},
		{"enforce, asker not matched", model.AgentRequesterModeEnforce, "/api/tickets", true, true, "sign in to the platform with Lark once"},
		{"enforce, query", model.AgentRequesterModeEnforce, "/api/query", false, false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			call := agentCallFixture(tc.mode, nil, tc.given)
			ctx, reason := actAsRequester(base, call, tc.path)
			if (reason != "") != tc.refused || !strings.Contains(reason, tc.says) {
				t.Fatalf("reason = %q, want refused=%v mentioning %q", reason, tc.refused, tc.says)
			}
			if !tc.refused {
				if _, ok := repository.AgentViaFromCtx(ctx); ok {
					t.Fatal("acting as itself must not be recorded as done in someone's name")
				}
			}
		})
	}
}
