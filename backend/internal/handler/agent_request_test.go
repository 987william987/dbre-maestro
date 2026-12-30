package handler

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/queryaccess"
)

func agentFixture(mode string, requester *model.User) *agentRequest {
	return &agentRequest{
		Agent:     &model.User{ID: 50, Username: "andy-the-bot", AccountType: model.AccountTypeAgent, IsActive: true},
		Mode:      mode,
		Given:     requester != nil,
		Requester: requester,
	}
}

// Who may read a table through an agent: the agent's own rules (its public scope) or the asker's. A deny
// rule on the agent is a ceiling nobody gets past. Observe mode must refuse nothing the agent could read
// before it was marked as an agent; it only records what the asker lacks.
func TestAgentCombineDecidesFromAgentAndRequester(t *testing.T) {
	asker := &model.User{ID: 7, Username: "ben", IsActive: true}
	ref := []queryaccess.ObjectRef{{ConnectionID: 1, DatabaseName: "shop", TableName: "orders"}}
	const none, allow, deny = queryaccess.DecisionNone, queryaccess.DecisionAllow, queryaccess.DecisionDeny
	cases := []struct {
		name              string
		mode              string
		requester         *model.User
		agent, asker      queryaccess.Decision
		runs, askerHasOwn bool
	}{
		{"asker has access, agent has none", model.AgentRequesterModeEnforce, asker, none, allow, true, true},
		{"table is in the agent's public scope, asker has none", model.AgentRequesterModeEnforce, asker, allow, none, true, false},
		{"neither has access", model.AgentRequesterModeEnforce, asker, none, none, false, false},
		{"agent is denied: nobody reads it through an agent", model.AgentRequesterModeEnforce, asker, deny, allow, false, true},
		{"asker is denied: enforce refuses even a public table", model.AgentRequesterModeEnforce, asker, allow, deny, false, false},
		{"asker is denied: observe still runs and reports", model.AgentRequesterModeObserve, asker, allow, deny, true, false},
		{"observe keeps what the agent could read before", model.AgentRequesterModeObserve, asker, allow, none, true, false},
		{"observe still refuses what the agent cannot read", model.AgentRequesterModeObserve, asker, none, none, false, false},
		{"nobody is named: only the public scope", model.AgentRequesterModeEnforce, nil, allow, allow, true, false},
		{"nobody is named and the table is not public", model.AgentRequesterModeEnforce, nil, none, allow, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			request := agentFixture(tc.mode, tc.requester)
			access := request.combine(ref, []queryaccess.Decision{tc.agent}, []queryaccess.Decision{tc.asker})
			if runs := len(access.Missing) == 0; runs != tc.runs {
				t.Fatalf("runs = %v, want %v", runs, tc.runs)
			}
			own := access.requesterHasAccess(request)
			if tc.requester == nil {
				// Nobody to speak of: the record must not say an unnamed asker "lacks" the table.
				if own != nil || len(access.RequesterMissing) != 0 {
					t.Fatalf("no asker: has access = %v, missing = %v; want neither recorded", own, access.RequesterMissing)
				}
			} else if own == nil || *own != tc.askerHasOwn {
				t.Fatalf("asker has own access = %v, want %v", own, tc.askerHasOwn)
			}
		})
	}
}

// Enforce mode counts only rules granted to the agent account itself, and an asker with all permissions is
// still checked rule by rule: a blanket privilege must not be reachable by naming its holder.
func TestAgentSubjectsDropBlanketPrivileges(t *testing.T) {
	asker := &model.User{ID: 7, Username: "root-admin", IsActive: true}
	agent, requester := agentFixture(model.AgentRequesterModeEnforce, asker).agentSubjects()
	if !agent.IgnoreAllPermissions || !agent.DirectRulesOnly {
		t.Fatalf("enforce agent subject = %+v, want direct rules only without all-permissions", agent)
	}
	if !requester.IgnoreAllPermissions || requester.UserID != 7 {
		t.Fatalf("requester subject = %+v, want all-permissions ignored", requester)
	}
	agent, requester = agentFixture(model.AgentRequesterModeObserve, asker).agentSubjects()
	if agent.IgnoreAllPermissions || agent.DirectRulesOnly {
		t.Fatalf("observe agent subject = %+v, want the agent's access unchanged", agent)
	}
	if !requester.IgnoreAllPermissions {
		t.Fatalf("observe requester subject = %+v, want all-permissions ignored", requester)
	}
}

// The headers are read only from an agent account. Sent by anyone else they are ignored, so they cannot be
// used to borrow another person's access.
func TestAgentRequestFromIgnoresHeadersOfOrdinaryUsers(t *testing.T) {
	h := &QueryHandler{}
	request := httptest.NewRequest("POST", "/query", strings.NewReader("{}"))
	request.Header.Set(headerRequesterUnionID, "on_someone_else")
	request.Header.Set(headerChatType, "p2p")

	for _, user := range []*model.User{nil, {ID: 3, Username: "ben", AccountType: model.AccountTypeUser, IsActive: true}} {
		got, err := h.agentRequestFrom(request.WithContext(middleware.WithActiveUser(request.Context(), user)))
		if err != nil || got != nil {
			t.Fatalf("agentRequestFrom(%v) = %+v, %v; want nil for a non-agent", user, got, err)
		}
	}

	agent := &model.User{ID: 50, Username: "andy-the-bot", AccountType: model.AccountTypeAgent, AgentRequesterMode: model.AgentRequesterModeEnforce, IsActive: true}
	plain := httptest.NewRequest("POST", "/query", strings.NewReader("{}"))
	plain.Header.Set(headerChatType, "GROUP")
	plain.Header.Set(headerChatID, "oc_chat")
	got, err := h.agentRequestFrom(plain.WithContext(middleware.WithActiveUser(plain.Context(), agent)))
	if err != nil || got == nil {
		t.Fatalf("agentRequestFrom(agent) = %+v, %v", got, err)
	}
	if got.Given || got.Requester != nil || got.ChatType != agentChatGroup || got.ChatID != "oc_chat" || !got.enforce() {
		t.Fatalf("agent request = %+v", got)
	}
}

// Sensitive columns come back masked with the reason, so the agent knows what to tell the asker instead of
// having unmasked data it could post. Anything but a private chat is treated as a place others can read.
func TestAgentMaskingNoticeByChatAndRequester(t *testing.T) {
	h := &QueryHandler{}
	asker := &model.User{ID: 7, Username: "ben", IsActive: true}
	cases := []struct {
		name      string
		chat      string
		requester *model.User
		masked    int
		code      string
	}{
		{"nothing was masked", agentChatPrivate, asker, 0, ""},
		{"group chat", agentChatGroup, asker, 2, "sensitive_masked_not_private"},
		{"chat type not stated", "", asker, 2, "sensitive_masked_not_private"},
		{"private chat, asker has no approval", agentChatPrivate, asker, 1, "sensitive_masked_requester_no_access"},
		{"private chat, nobody identified", agentChatPrivate, nil, 1, "sensitive_masked_no_requester"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			request := agentFixture(model.AgentRequesterModeObserve, tc.requester)
			request.ChatType = tc.chat
			notice, ok := h.maskingNotice(request, tc.masked)
			if (tc.code == "") == ok || notice.Code != tc.code {
				t.Fatalf("notice = %+v, %v; want code %q", notice, ok, tc.code)
			}
		})
	}
}

// What a refused agent hears must say who lacks what and what to do next, in each of the three situations.
func TestAgentRefusalMessageNamesTheNextStep(t *testing.T) {
	h := &QueryHandler{appBaseURL: "https://maestro.example"}
	conn := &model.DBConnection{ID: 4, Name: "shop"}
	access := agentAccess{Missing: []queryaccess.ObjectRef{{ConnectionID: 4, DatabaseName: "shop", TableName: "orders"}}}

	named := agentFixture(model.AgentRequesterModeEnforce, &model.User{ID: 7, Username: "ben", IsActive: true})
	if message := h.agentRefusalMessage(named, conn, access); !strings.Contains(message, "ben does not have query access to shop.orders") || !strings.Contains(message, "https://maestro.example/tickets/new?") || !strings.Contains(message, "table_name=orders") {
		t.Fatalf("named asker: %s", message)
	}
	unnamed := agentFixture(model.AgentRequesterModeEnforce, nil)
	if message := h.agentRefusalMessage(unnamed, conn, access); !strings.Contains(message, "does not say who is asking") || !strings.Contains(message, headerRequesterUnionID) {
		t.Fatalf("no asker: %s", message)
	}
	unknown := agentFixture(model.AgentRequesterModeEnforce, nil)
	unknown.Given, unknown.UnionID = true, "on_unknown"
	if message := h.agentRefusalMessage(unknown, conn, access); !strings.Contains(message, "on_unknown could not be matched") || !strings.Contains(message, "sign in to the platform with Lark once") {
		t.Fatalf("unknown asker: %s", message)
	}
}

// What an agent is told it can query: only connections in its own DB scope are listed, the asker's rules count
// only where the asker also has the connection in scope, and deny rules are shown so the agent does not
// promise something a query would then refuse.
func TestAgentConnectionAccessLaysOutBothAccounts(t *testing.T) {
	connections := []model.DBConnection{{ID: 1, Name: "shop", DBType: "mysql"}, {ID: 2, Name: "crm", DBType: "postgres"}}
	agentRules := []model.QueryAccessRule{
		{ConnectionID: 1, DatabasePattern: "shop", TablePattern: "stores", Effect: model.QueryAccessEffectAllow},
		{ConnectionID: 9, DatabasePattern: "other", TablePattern: "*", Effect: model.QueryAccessEffectAllow},
	}
	requesterRules := []model.QueryAccessRule{
		{ConnectionID: 1, DatabasePattern: "shop", TablePattern: "orders", Effect: model.QueryAccessEffectAllow},
		{ConnectionID: 1, DatabasePattern: "shop", TablePattern: "cards", Effect: model.QueryAccessEffectDeny},
		{ConnectionID: 2, DatabasePattern: "crm", TablePattern: "*", Effect: model.QueryAccessEffectAllow},
	}

	got := agentConnectionAccessFrom(connections, agentRules, false, map[uint64]bool{1: true}, requesterRules)
	if len(got) != 2 {
		t.Fatalf("connections = %d, want the 2 in the agent's scope (a rule on connection 9 must not add one)", len(got))
	}
	shop, crm := got[0], got[1]
	if len(shop.Public) != 1 || shop.Public[0].Table != "stores" || !shop.RequesterInScope {
		t.Fatalf("shop = %+v", shop)
	}
	if len(shop.Requester) != 2 || shop.Requester[0].Table != "cards" || shop.Requester[0].Effect != "deny" || shop.Requester[1].Table != "orders" {
		t.Fatalf("shop requester rules = %+v, want cards(deny) then orders(allow)", shop.Requester)
	}
	if crm.RequesterInScope || len(crm.Requester) != 0 || crm.Public == nil || len(crm.Public) != 0 {
		t.Fatalf("crm = %+v, want the asker's rule left out: the connection is not in their DB scope", crm)
	}
}
