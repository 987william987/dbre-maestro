package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/queryaccess"
)

// An agent account answers questions for other people, so every query it makes says who asked. The platform
// cannot verify that claim; it is the agent's runtime that reads it from the chat event. What the platform
// does is decide access from it:
//
//	connection   the agent itself must have the connection in its DB scope (the ceiling a DBA sets)
//	table        the agent's own rules (its public scope) or the asker's rules allow it
//	unmasking    only an asker's own active sensitive-access approval, and only in a private chat
//
// Headers set by any other kind of account are ignored, so they can never widen what a user may read.
const (
	headerRequesterUnionID = "X-Maestro-Requester-Union-Id"
	headerRequesterEmail   = "X-Maestro-Requester-Email"
	headerChatType         = "X-Maestro-Chat-Type"
	headerChatID           = "X-Maestro-Chat-Id"
	headerMessageID        = "X-Maestro-Message-Id"
)

const (
	agentChatGroup   = "group"
	agentChatPrivate = "p2p"
)

// agentRequest is what an agent said about the question it is answering.
type agentRequest struct {
	Agent *model.User
	Mode  string
	// Given: the agent named an asker. Requester stays nil when it did not, or when the name matches no
	// active user; either way only the agent's own public scope applies.
	Given     bool
	Requester *model.User
	UnionID   string
	Email     string
	// ChatType is "group", "p2p" or "" when the agent did not say. Anything but "p2p" is treated as a
	// conversation other people can read.
	ChatType  string
	ChatID    string
	MessageID string
}

func agentHeader(r *http.Request, name string, max int) string {
	value := strings.TrimSpace(r.Header.Get(name))
	if len(value) > max {
		return ""
	}
	return value
}

// agentRequestFrom returns nil unless the caller is an agent account.
func (h *QueryHandler) agentRequestFrom(r *http.Request) (*agentRequest, error) {
	agent := middleware.ActiveUserFromCtx(r.Context())
	if !agent.IsAgent() {
		return nil, nil
	}
	request := &agentRequest{
		Agent:     agent,
		Mode:      agent.NormalizedAgentRequesterMode(),
		UnionID:   agentHeader(r, headerRequesterUnionID, 128),
		Email:     strings.ToLower(agentHeader(r, headerRequesterEmail, 254)),
		ChatID:    agentHeader(r, headerChatID, 128),
		MessageID: agentHeader(r, headerMessageID, 128),
	}
	switch strings.ToLower(agentHeader(r, headerChatType, 16)) {
	case agentChatGroup:
		request.ChatType = agentChatGroup
	case agentChatPrivate:
		request.ChatType = agentChatPrivate
	}
	request.Given = request.UnionID != "" || request.Email != ""
	if !request.Given || h.users == nil {
		return request, nil
	}

	var requester *model.User
	var err error
	if request.UnionID != "" {
		requester, err = h.users.GetByLarkOperator(r.Context(), "", request.UnionID)
		if err != nil {
			return nil, err
		}
	}
	if requester == nil && request.Email != "" {
		requester, err = h.users.FindByExactEmail(r.Context(), request.Email)
		if err != nil {
			return nil, err
		}
	}
	// A disabled account, another agent, or the agent itself is nobody's permission to borrow.
	if requester != nil && requester.IsActive && !requester.IsAgent() && requester.ID != agent.ID {
		request.Requester = requester
	}
	return request, nil
}

func (a *agentRequest) enforce() bool {
	return a.Mode == model.AgentRequesterModeEnforce
}

func (a *agentRequest) privateChat() bool {
	return a.ChatType == agentChatPrivate
}

func (a *agentRequest) requesterID() uint64 {
	if a.Requester == nil {
		return 0
	}
	return a.Requester.ID
}

func (a *agentRequest) requesterName() string {
	switch {
	case a.Requester != nil:
		return a.Requester.Username
	case a.Email != "":
		return a.Email
	default:
		return a.UnionID
	}
}

// agentAccess is the outcome of the table-level check for one query.
type agentAccess struct {
	// Missing: objects the query may not read. Empty means it may run.
	Missing []queryaccess.ObjectRef
	// RequesterMissing: objects the asker's own rules do not allow, whether or not the query runs. In observe
	// mode this is the record of what enforce mode would refuse once the agent's own access is reduced.
	RequesterMissing []queryaccess.ObjectRef
}

// requesterHasAccess is nil when there is no asker to speak of.
func (a agentAccess) requesterHasAccess(request *agentRequest) *bool {
	if request.Requester == nil {
		return nil
	}
	has := len(a.RequesterMissing) == 0
	return &has
}

// agentSubjects are the two accounts whose rules are read.
//
// Observe mode keeps the agent's access exactly as it is today (auth groups and all permissions included),
// so marking an account as an agent breaks nothing. Enforce mode counts only the rules granted to the agent
// account itself: that explicit, expiring list is its public scope. The asker never gets a blanket pass:
// someone with all permissions is still checked rule by rule when asking through an agent.
func (a *agentRequest) agentSubjects() (agent, requester queryaccess.Subject) {
	agent = queryaccess.Subject{UserID: a.Agent.ID}
	if a.enforce() {
		agent.IgnoreAllPermissions = true
		agent.DirectRulesOnly = true
	}
	return agent, queryaccess.Subject{UserID: a.requesterID(), IgnoreAllPermissions: true}
}

func (a *agentRequest) combine(refs []queryaccess.ObjectRef, agentDecisions, requesterDecisions []queryaccess.Decision) agentAccess {
	var access agentAccess
	for i, ref := range refs {
		agentDecision, requesterDecision := agentDecisions[i], queryaccess.DecisionNone
		if a.Requester != nil {
			requesterDecision = requesterDecisions[i]
		}
		requesterAllows := requesterDecision == queryaccess.DecisionAllow
		// With nobody identified there is no one to lack access: record nothing rather than every table.
		if a.Requester != nil && !requesterAllows {
			access.RequesterMissing = append(access.RequesterMissing, ref)
		}
		// A deny rule on the agent is the DBA saying no agent reads this, whoever asks. A deny rule on the
		// asker stops the query only in enforce mode; in observe mode it is reported.
		allowed := agentDecision != queryaccess.DecisionDeny && (agentDecision == queryaccess.DecisionAllow || requesterAllows)
		if a.enforce() && requesterDecision == queryaccess.DecisionDeny {
			allowed = false
		}
		if !allowed {
			access.Missing = append(access.Missing, ref)
		}
	}
	return access
}

func (h *QueryHandler) agentSQLAccess(ctx context.Context, request *agentRequest, conn *model.DBConnection, sqlText string, checkCtx queryaccess.CheckContext) (agentAccess, error) {
	agentSubject, requesterSubject := request.agentSubjects()
	refs, agentDecisions, err := h.queryAccess.DecideSQL(ctx, agentSubject, conn, sqlText, checkCtx)
	if err != nil || len(refs) == 0 {
		return agentAccess{}, err
	}
	requesterSubject, err = h.requesterWithinScope(ctx, requesterSubject, conn)
	if err != nil {
		return agentAccess{}, err
	}
	_, requesterDecisions, err := h.queryAccess.DecideSQL(ctx, requesterSubject, conn, sqlText, checkCtx)
	if err != nil {
		return agentAccess{}, err
	}
	return request.combine(refs, agentDecisions, requesterDecisions), nil
}

// requesterWithinScope drops an asker who cannot use the connection at all. A query access rule is only
// granted to someone with the connection in their DB scope; if the scope is taken away later, the rule that
// is left behind must not start working again through an agent.
func (h *QueryHandler) requesterWithinScope(ctx context.Context, requester queryaccess.Subject, conn *model.DBConnection) (queryaccess.Subject, error) {
	if requester.UserID == 0 || h.users == nil {
		return requester, nil
	}
	inScope, err := h.userCanAccessConnection(ctx, requester.UserID, conn.ID)
	if err != nil {
		return requester, err
	}
	if !inScope {
		requester.UserID = 0
	}
	return requester, nil
}

func (h *QueryHandler) agentRedisAccess(ctx context.Context, request *agentRequest, conn *model.DBConnection, dbIndex int, command string, args []string) (agentAccess, error) {
	agentSubject, requesterSubject := request.agentSubjects()
	refs, agentDecisions, err := h.queryAccess.DecideRedis(ctx, agentSubject, conn, dbIndex, command, args)
	if err != nil || len(refs) == 0 {
		return agentAccess{}, err
	}
	requesterSubject, err = h.requesterWithinScope(ctx, requesterSubject, conn)
	if err != nil {
		return agentAccess{}, err
	}
	_, requesterDecisions, err := h.queryAccess.DecideRedis(ctx, requesterSubject, conn, dbIndex, command, args)
	if err != nil {
		return agentAccess{}, err
	}
	return request.combine(refs, agentDecisions, requesterDecisions), nil
}

// agentNotice is something the agent must act on or pass along. Codes are stable; messages are for people.
type agentNotice struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func agentObjectNames(refs []queryaccess.ObjectRef) []string {
	names := make([]string, 0, len(refs))
	for _, ref := range refs {
		if ref.TableName != "" {
			names = append(names, ref.DatabaseName+"."+ref.TableName)
		} else {
			names = append(names, ref.DatabaseName)
		}
	}
	return names
}

func agentObjectPayload(refs []queryaccess.ObjectRef) []map[string]string {
	items := make([]map[string]string, 0, len(refs))
	for _, ref := range refs {
		items = append(items, map[string]string{"database": ref.DatabaseName, "table": ref.TableName})
	}
	return items
}

// queryAccessApplyURL is the page where the asker requests access to the first object they lack.
func (h *QueryHandler) queryAccessApplyURL(conn *model.DBConnection, refs []queryaccess.ObjectRef) string {
	values := url.Values{}
	values.Set("ticket_type", "query_access")
	if conn != nil {
		values.Set("db_connection_id", strconv.FormatUint(conn.ID, 10))
	}
	if len(refs) > 0 {
		values.Set("database_name", refs[0].DatabaseName)
		if refs[0].TableName != "" {
			values.Set("table_name", refs[0].TableName)
		}
	}
	return h.absoluteURL("/tickets/new?" + values.Encode())
}

func (h *QueryHandler) absoluteURL(path string) string {
	if h.appBaseURL == "" {
		return path
	}
	return h.appBaseURL + path
}

// accessNotices explains the asker's situation. It is attached to a refusal and, in observe mode, to data that
// was returned although the asker has no access of their own.
func (h *QueryHandler) accessNotices(request *agentRequest, conn *model.DBConnection, access agentAccess) []agentNotice {
	notices := []agentNotice{}
	switch {
	case !request.Given:
		notices = append(notices, agentNotice{"requester_not_given", "The request does not say who is asking, so only this agent's own (public) query access applies. Send the asker's Lark union_id in " + headerRequesterUnionID + "."})
	case request.Requester == nil:
		notices = append(notices, agentNotice{"requester_not_found", fmt.Sprintf("%s could not be matched to an active platform user, so only this agent's own (public) query access applies. They need to sign in to the platform with Lark once.", request.requesterName())})
	}
	if request.Requester != nil && len(access.RequesterMissing) > 0 {
		notices = append(notices, agentNotice{"requester_lacks_query_access", fmt.Sprintf("%s does not have query access to %s. They can request it at %s", request.requesterName(), strings.Join(agentObjectNames(access.RequesterMissing), ", "), h.queryAccessApplyURL(conn, access.RequesterMissing))})
	}
	return notices
}

// agentRefusalMessage is the one sentence an agent can pass on when the query was not run.
func (h *QueryHandler) agentRefusalMessage(request *agentRequest, conn *model.DBConnection, access agentAccess) string {
	objects := strings.Join(agentObjectNames(access.Missing), ", ")
	switch {
	case !request.Given:
		return fmt.Sprintf("This agent has no public query access to %s and the request does not say who is asking. Send the asker's Lark union_id in %s, or ask a DBA to grant the agent account query access to it.", objects, headerRequesterUnionID)
	case request.Requester == nil:
		return fmt.Sprintf("%s could not be matched to an active platform user and this agent has no public query access to %s. They need to sign in to the platform with Lark once, then request query access.", request.requesterName(), objects)
	default:
		return fmt.Sprintf("%s does not have query access to %s, and it is not in this agent's public scope. They can request it at %s", request.requesterName(), objects, h.queryAccessApplyURL(conn, access.Missing))
	}
}

// maskingNotice says why sensitive columns came back masked, and what to do instead of posting them.
func (h *QueryHandler) maskingNotice(request *agentRequest, maskedColumns int) (agentNotice, bool) {
	if maskedColumns == 0 {
		return agentNotice{}, false
	}
	if !request.privateChat() {
		return agentNotice{"sensitive_masked_not_private", "This result has sensitive columns. They are masked because the conversation is not a private chat: sensitive data must not be posted in a group. If the asker has an active sensitive-access approval, continue in a private chat with them."}, true
	}
	if request.Requester == nil {
		return agentNotice{"sensitive_masked_no_requester", "This result has sensitive columns. They are masked because there is no identified asker whose sensitive-access approval could apply."}, true
	}
	return agentNotice{"sensitive_masked_requester_no_access", fmt.Sprintf("This result has sensitive columns. They are masked because %s has no active sensitive-access approval for this query. They can request temporary access from the SQL Editor (Sensitive Access) on the platform.", request.requesterName())}, true
}

// payload is the "agent_request" object of a response.
func (a *agentRequest) payload(access agentAccess, notices []agentNotice) map[string]any {
	requester := map[string]any{"given": a.Given, "resolved": a.Requester != nil}
	if a.Requester != nil {
		requester["username"] = a.Requester.Username
	}
	if notices == nil {
		notices = []agentNotice{}
	}
	return map[string]any{
		"mode":                 a.Mode,
		"chat_type":            a.ChatType,
		"requester":            requester,
		"requester_has_access": access.requesterHasAccess(a),
		"requester_missing":    agentObjectPayload(access.RequesterMissing),
		"notices":              notices,
	}
}

// auditDetails records, with the query, for whom it was run and whether that person could have run it.
func (a *agentRequest) auditDetails(access agentAccess) map[string]any {
	details := map[string]any{
		"mode":             a.Mode,
		"requester_given":  a.Given,
		"requester_id":     a.requesterID(),
		"requester_name":   a.requesterName(),
		"chat_type":        a.ChatType,
		"chat_id":          a.ChatID,
		"message_id":       a.MessageID,
		"requester_access": access.requesterHasAccess(a),
	}
	if len(access.RequesterMissing) > 0 {
		details["requester_missing"] = agentObjectNames(access.RequesterMissing)
	}
	return details
}

// writeAgentRefusal answers a query that was not run: a stable code, one sentence the agent can pass on, and
// the same "agent_request" object a successful response carries.
func (h *QueryHandler) writeAgentRefusal(w http.ResponseWriter, request *agentRequest, conn *model.DBConnection, access agentAccess) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code":          "agent_query_access_missing",
		"error":         h.agentRefusalMessage(request, conn, access),
		"missing":       agentObjectPayload(access.Missing),
		"agent_request": request.payload(access, h.accessNotices(request, conn, access)),
	})
}
