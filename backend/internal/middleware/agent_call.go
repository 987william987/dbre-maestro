package middleware

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/repository"
)

// The headers an agent account sends to say for whom it is acting. Only an agent's are read; an ordinary
// user cannot use them to borrow someone else's access.
const (
	HeaderRequesterUnionID = "X-Maestro-Requester-Union-Id"
	HeaderRequesterEmail   = "X-Maestro-Requester-Email"
	HeaderChatType         = "X-Maestro-Chat-Type"
	HeaderChatID           = "X-Maestro-Chat-Id"
	HeaderMessageID        = "X-Maestro-Message-Id"
)

const (
	AgentChatGroup   = "group"
	AgentChatPrivate = "p2p"
)

// AgentCall is one request made by an agent account: the agent, and the person it says it is acting for.
type AgentCall struct {
	Agent *model.User
	// Given: the request named someone. Requester stays nil when they could not be matched to an active user.
	Given     bool
	Requester *model.User
	UnionID   string
	Email     string
	// ChatType is "group" or "p2p". Anything else is treated as a place where others can read the answer.
	ChatType  string
	ChatID    string
	MessageID string
}

// RequesterName is what to call the asker in a message: their username, or the identifier that was sent.
func (c *AgentCall) RequesterName() string {
	switch {
	case c.Requester != nil:
		return c.Requester.Username
	case c.UnionID != "":
		return c.UnionID
	case c.Email != "":
		return c.Email
	}
	return "the asker"
}

func (c *AgentCall) PrivateChat() bool { return c.ChatType == AgentChatPrivate }

const ctxAgentCall contextKey = "agent_call"

// AgentCallFromCtx returns the agent call a request belongs to, or nil for a request made by a person. It
// stays set when the request is being handled in the asker's name, where the active user is the asker.
func AgentCallFromCtx(ctx context.Context) *AgentCall {
	call, _ := ctx.Value(ctxAgentCall).(*AgentCall)
	return call
}

// WithAgentCall returns a context that carries call the way RequireActiveUser does. For tests.
func WithAgentCall(ctx context.Context, call *AgentCall) context.Context {
	return context.WithValue(ctx, ctxAgentCall, call)
}

func agentHeader(r *http.Request, name string, max int) string {
	value := strings.TrimSpace(r.Header.Get(name))
	if len(value) > max {
		return ""
	}
	return value
}

// ResolveAgentCall reads the requester headers of an agent's request and matches the asker to a user.
func ResolveAgentCall(r *http.Request, users *repository.UserRepo, agent *model.User) (*AgentCall, error) {
	call := &AgentCall{
		Agent:     agent,
		UnionID:   agentHeader(r, HeaderRequesterUnionID, 128),
		Email:     strings.ToLower(agentHeader(r, HeaderRequesterEmail, 254)),
		ChatID:    agentHeader(r, HeaderChatID, 128),
		MessageID: agentHeader(r, HeaderMessageID, 128),
	}
	switch strings.ToLower(agentHeader(r, HeaderChatType, 16)) {
	case AgentChatGroup:
		call.ChatType = AgentChatGroup
	case AgentChatPrivate:
		call.ChatType = AgentChatPrivate
	}
	call.Given = call.UnionID != "" || call.Email != ""
	if !call.Given || users == nil {
		return call, nil
	}
	var requester *model.User
	var err error
	if call.UnionID != "" {
		if requester, err = users.GetByLarkOperator(r.Context(), "", call.UnionID); err != nil {
			return nil, err
		}
	}
	if requester == nil && call.Email != "" {
		if requester, err = users.FindByExactEmail(r.Context(), call.Email); err != nil {
			return nil, err
		}
	}
	// A disabled account, another agent, or the agent itself is nobody to act for.
	if requester != nil && requester.IsActive && !requester.IsAgent() && requester.ID != agent.ID {
		call.Requester = requester
	}
	return call, nil
}

// Routes an agent handles in the asker's name: the request is processed as if the asker had made it, with the
// asker's permissions, and what it creates or lists belongs to the asker. Queries and the listing of tables
// stay with the agent, where the handler adds the asker's access to the agent's public scope.
var agentAsRequesterRoutes = regexp.MustCompile(`^/(?:(?:tickets|change-plans|exports|query/sensitive-access|query/history|query/saved-queries)(?:/|$)|db-connections$)`)

// Of those, the ones that make no sense without a person: there is nobody for the agent itself to request
// sensitive data or an export for.
var agentRequesterOnlyRoutes = regexp.MustCompile(`^/(?:exports|query/sensitive-access)(?:/|$)`)

func agentAPIPath(path string) string {
	if i := strings.Index(path, "/api/"); i >= 0 {
		path = path[i+len("/api"):]
	}
	if len(path) > 1 {
		path = strings.TrimSuffix(path, "/")
	}
	return path
}

// actAsRequester decides in whose name an agent's request is handled. It returns the context to continue
// with, or a refusal. In observe mode an agent with nobody identified still acts as itself on tickets and
// change plans, as it did before it was marked as an agent; in enforce mode there has to be a person.
func actAsRequester(ctx context.Context, call *AgentCall, path string) (context.Context, string) {
	path = agentAPIPath(path)
	if !agentAsRequesterRoutes.MatchString(path) {
		return ctx, ""
	}
	if call.Requester == nil {
		if call.Agent.NormalizedAgentRequesterMode() != model.AgentRequesterModeEnforce && !agentRequesterOnlyRoutes.MatchString(path) {
			return ctx, ""
		}
		if !call.Given {
			return nil, fmt.Sprintf("This is done in the name of the person asking, and the request does not say who that is. Send the asker's Lark union_id in %s.", HeaderRequesterUnionID)
		}
		return nil, fmt.Sprintf("%s could not be matched to an active platform user, so there is no account to do this as. They need to sign in to the platform with Lark once, then ask again.", call.RequesterName())
	}
	ctx = context.WithValue(ctx, CtxUserID, call.Requester.ID)
	ctx = context.WithValue(ctx, CtxUsername, call.Requester.Username)
	ctx = context.WithValue(ctx, ctxActiveUser, call.Requester)
	ctx = repository.WithAgentVia(ctx, repository.AgentVia{
		AgentID: call.Agent.ID, AgentName: call.Agent.Username, ChatType: call.ChatType, ChatID: call.ChatID, MessageID: call.MessageID,
	})
	return ctx, ""
}

func writeAgentRefusal(w http.ResponseWriter, code, reason string) {
	body, _ := json.Marshal(map[string]string{"code": code, "error": reason})
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	_, _ = w.Write(body)
}
