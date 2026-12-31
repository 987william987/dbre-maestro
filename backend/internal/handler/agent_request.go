package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/queryaccess"
	"github.com/dbre-maestro/maestro/internal/repository"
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
	return agentRequestFor(r, h.users)
}

// agentRequestFor reads who an agent account is asking for. It returns nil unless the caller is an agent.
func agentRequestFor(r *http.Request, users *repository.UserRepo) (*agentRequest, error) {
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
	if !request.Given || users == nil {
		return request, nil
	}

	var requester *model.User
	var err error
	if request.UnionID != "" {
		requester, err = users.GetByLarkOperator(r.Context(), "", request.UnionID)
		if err != nil {
			return nil, err
		}
	}
	if requester == nil && request.Email != "" {
		requester, err = users.FindByExactEmail(r.Context(), request.Email)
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
// account itself: that explicit, expiring list is its public scope.
//
// The asker is read as they would be if they ran the query themselves, "all permissions" included: who is
// asking comes from the chat platform's own sender identity, so a DBA asking through an agent is the DBA.
func (a *agentRequest) agentSubjects() (agent, requester queryaccess.Subject) {
	agent = queryaccess.Subject{UserID: a.Agent.ID}
	if a.enforce() {
		agent.IgnoreAllPermissions = true
		agent.DirectRulesOnly = true
	}
	return agent, queryaccess.Subject{UserID: a.requesterID()}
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

// agentConnectionScope says through which account a connection can be reached: the agent's own DB scope
// (its public scope) or the asker's. Either is enough, and each account only brings its own tables.
type agentConnectionScope struct {
	Agent     bool
	Requester bool
}

func (s agentConnectionScope) any() bool { return s.Agent || s.Requester }

// agentScopeFor works out the scope for one connection. The asker counts only if they could run a query on
// it themselves: the connection is in their DB scope and they hold the SQL Editor query permission.
func agentScopeFor(ctx context.Context, users *repository.UserRepo, request *agentRequest, connectionID uint64) (agentConnectionScope, error) {
	var scope agentConnectionScope
	if users == nil {
		return scope, nil
	}
	var err error
	if scope.Agent, err = userCanAccessConnection(ctx, users, request.Agent.ID, connectionID); err != nil {
		return scope, err
	}
	if request.Requester == nil {
		return scope, nil
	}
	if scope.Requester, err = userCanAccessConnection(ctx, users, request.Requester.ID, connectionID); err != nil || !scope.Requester {
		return scope, err
	}
	if scope.Requester, err = userMayQuery(ctx, users, request.Requester.ID); err != nil {
		return scope, err
	}
	return scope, nil
}

func userMayQuery(ctx context.Context, users *repository.UserRepo, userID uint64) (bool, error) {
	keys, err := users.GetEffectivePermissionKeys(ctx, userID)
	if err != nil {
		return false, err
	}
	for _, key := range keys {
		if key == "sql_editor.query" {
			return true, nil
		}
	}
	return false, nil
}

// withinScope drops the decisions of an account that cannot use the connection. A rule left behind after a
// DB scope was taken away must not start working again through an agent. A deny rule on the agent account is
// kept either way: it is the DBA saying nobody reads this through an agent.
func withinScope(decisions []queryaccess.Decision, inScope, keepDeny bool) []queryaccess.Decision {
	if inScope {
		return decisions
	}
	out := make([]queryaccess.Decision, len(decisions))
	for i, decision := range decisions {
		if keepDeny && decision == queryaccess.DecisionDeny {
			out[i] = decision
		}
	}
	return out
}

func (h *QueryHandler) agentSQLAccess(ctx context.Context, request *agentRequest, scope agentConnectionScope, conn *model.DBConnection, sqlText string, checkCtx queryaccess.CheckContext) (agentAccess, error) {
	agentSubject, requesterSubject := request.agentSubjects()
	refs, agentDecisions, err := h.queryAccess.DecideSQL(ctx, agentSubject, conn, sqlText, checkCtx)
	if err != nil || len(refs) == 0 {
		return agentAccess{}, err
	}
	requesterDecisions := make([]queryaccess.Decision, len(refs))
	if scope.Requester {
		if _, requesterDecisions, err = h.queryAccess.DecideSQL(ctx, requesterSubject, conn, sqlText, checkCtx); err != nil {
			return agentAccess{}, err
		}
	}
	return request.combine(refs, withinScope(agentDecisions, scope.Agent, true), requesterDecisions), nil
}

func (h *QueryHandler) agentRedisAccess(ctx context.Context, request *agentRequest, scope agentConnectionScope, conn *model.DBConnection, dbIndex int, command string, args []string) (agentAccess, error) {
	agentSubject, requesterSubject := request.agentSubjects()
	refs, agentDecisions, err := h.queryAccess.DecideRedis(ctx, agentSubject, conn, dbIndex, command, args)
	if err != nil || len(refs) == 0 {
		return agentAccess{}, err
	}
	requesterDecisions := make([]queryaccess.Decision, len(refs))
	if scope.Requester {
		if _, requesterDecisions, err = h.queryAccess.DecideRedis(ctx, requesterSubject, conn, dbIndex, command, args); err != nil {
			return agentAccess{}, err
		}
	}
	return request.combine(refs, withinScope(agentDecisions, scope.Agent, true), requesterDecisions), nil
}

// requesterConnectionIDs are the connections the asker of an agent request could query themselves. Empty when
// the caller is not an agent, nobody was identified, or the asker lacks the SQL Editor query permission.
func requesterConnectionIDs(r *http.Request, users *repository.UserRepo) (map[uint64]bool, error) {
	request, err := agentRequestFor(r, users)
	if err != nil || request == nil || request.Requester == nil {
		return nil, err
	}
	if mayQuery, err := userMayQuery(r.Context(), users, request.Requester.ID); err != nil || !mayQuery {
		return nil, err
	}
	ids, err := users.GetEffectiveDBConnectionIDs(r.Context(), request.Requester.ID)
	if err != nil {
		return nil, err
	}
	set := make(map[uint64]bool, len(ids))
	for _, id := range ids {
		set[id] = true
	}
	return set, nil
}

// withRequesterConnections adds, for an agent request, the asker's connections to the agent's own list.
func withRequesterConnections(r *http.Request, dbConns *repository.DBConnectionRepo, users *repository.UserRepo, own []model.DBConnection) ([]model.DBConnection, error) {
	asker, err := requesterConnectionIDs(r, users)
	if err != nil || len(asker) == 0 {
		return own, err
	}
	listed := make(map[uint64]bool, len(own))
	for _, conn := range own {
		listed[conn.ID] = true
	}
	all, err := dbConns.List(r.Context())
	if err != nil {
		return nil, err
	}
	merged := append([]model.DBConnection{}, own...)
	for _, conn := range all {
		if asker[conn.ID] && !listed[conn.ID] {
			merged = append(merged, conn)
		}
	}
	sort.SliceStable(merged, func(i, j int) bool { return merged[i].ID < merged[j].ID })
	return merged, nil
}

// connectionRefusalMessage is what an agent hears when neither its public scope nor the asker reaches the
// connection: who lacks it and what to do next.
func connectionRefusalMessage(request *agentRequest, conn *model.DBConnection) string {
	switch {
	case !request.Given:
		return fmt.Sprintf("The connection %q is not in this agent's public scope and the request does not say who is asking. Send the asker's Lark union_id in %s so their own access can be used.", conn.Name, headerRequesterUnionID)
	case request.Requester == nil:
		return fmt.Sprintf("%s could not be matched to an active platform user and the connection %q is not in this agent's public scope. They need to sign in to the platform with Lark once; a DBA can then give them access to the connection.", request.requesterName(), conn.Name)
	default:
		return fmt.Sprintf("%s cannot query the connection %q: it is not in their DB scope (or they lack the SQL Editor query permission), and it is not in this agent's public scope. A DBA can add the connection to their DB scope; after that they can request query access to the tables they need.", request.requesterName(), conn.Name)
	}
}

// unmaskAsRequester says whether sensitive columns may be shown as the asker would see them. Only when the
// answer goes to a private chat and every table in the query was reached through the asker's own access:
// what the public scope adds is for anyone who asks, so it always stays masked.
func (a *agentRequest) unmaskAsRequester(scope agentConnectionScope, access agentAccess) bool {
	return a.privateChat() && a.Requester != nil && scope.Requester && len(access.RequesterMissing) == 0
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
func (h *QueryHandler) maskingNotice(request *agentRequest, scope agentConnectionScope, access agentAccess, maskedColumns int) (agentNotice, bool) {
	if maskedColumns == 0 {
		return agentNotice{}, false
	}
	if !request.privateChat() {
		return agentNotice{"sensitive_masked_not_private", "This result has sensitive columns. They are masked because the conversation is not a private chat: sensitive data must not be posted in a group. If the asker may see them unmasked, continue in a private chat with them."}, true
	}
	if request.Requester == nil {
		return agentNotice{"sensitive_masked_no_requester", "This result has sensitive columns. They are masked because there is no identified asker whose own access to sensitive data could apply."}, true
	}
	if !scope.Requester || len(access.RequesterMissing) > 0 {
		return agentNotice{"sensitive_masked_public_scope", fmt.Sprintf("This result has sensitive columns. They are masked because it was read through this agent's public scope, which is always masked, not through %s's own access. With query access of their own to these tables, what they may see unmasked applies.", request.requesterName())}, true
	}
	return agentNotice{"sensitive_masked_requester_no_access", fmt.Sprintf("This result has sensitive columns. They are masked because %s may not see them unmasked: they have neither the sensitive-data permission nor an active sensitive-access approval for this query. They can request temporary access from the SQL Editor (Sensitive Access) on the platform.", request.requesterName())}, true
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

// writeAgentConnectionRefusal answers a query on a connection neither the agent nor the asker can use.
func (h *QueryHandler) writeAgentConnectionRefusal(w http.ResponseWriter, request *agentRequest, conn *model.DBConnection) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code":          "agent_connection_not_in_scope",
		"error":         connectionRefusalMessage(request, conn),
		"agent_request": request.payload(agentAccess{}, h.accessNotices(request, conn, agentAccess{})),
	})
}
