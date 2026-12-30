package handler

import (
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/model"
)

// agentAccessRule is one query access rule as an agent needs it: what it covers and until when. On a Redis
// connection the database is the DB index and the table is a key pattern.
type agentAccessRule struct {
	Database  string     `json:"database"`
	Table     string     `json:"table"`
	Effect    string     `json:"effect"`
	ExpiresAt *time.Time `json:"expires_at"`
}

// agentConnectionAccess is what can be queried on one connection for the person the agent is asking for.
type agentConnectionAccess struct {
	ID     uint64 `json:"id"`
	Name   string `json:"name"`
	DBType string `json:"db_type"`
	// PublicAll: the agent account itself may read everything here (observe mode, all permissions).
	PublicAll bool `json:"public_all"`
	// Public: the agent's own rules, open to anyone who asks.
	Public []agentAccessRule `json:"public"`
	// RequesterInScope: the asker has this connection in their DB scope. Without it their rules do not count.
	RequesterInScope bool              `json:"requester_in_scope"`
	Requester        []agentAccessRule `json:"requester"`
}

// agentConnectionAccessFrom lays the two accounts' rules out per connection. Only connections in the agent's
// own DB scope are listed: that scope is the ceiling on what can be reached through the agent.
func agentConnectionAccessFrom(connections []model.DBConnection, agentRules []model.QueryAccessRule, publicAll bool, requesterScope map[uint64]bool, requesterRules []model.QueryAccessRule) []agentConnectionAccess {
	byConnection := func(rules []model.QueryAccessRule) map[uint64][]agentAccessRule {
		grouped := map[uint64][]agentAccessRule{}
		for _, rule := range rules {
			grouped[rule.ConnectionID] = append(grouped[rule.ConnectionID], agentAccessRule{
				Database: rule.DatabasePattern, Table: rule.TablePattern, Effect: string(rule.Effect), ExpiresAt: rule.ExpiresAt,
			})
		}
		for _, list := range grouped {
			sort.SliceStable(list, func(i, j int) bool {
				if list[i].Database != list[j].Database {
					return list[i].Database < list[j].Database
				}
				return list[i].Table < list[j].Table
			})
		}
		return grouped
	}
	public, requester := byConnection(agentRules), byConnection(requesterRules)
	result := make([]agentConnectionAccess, 0, len(connections))
	for _, conn := range connections {
		entry := agentConnectionAccess{
			ID: conn.ID, Name: conn.Name, DBType: conn.DBType,
			PublicAll: publicAll, Public: public[conn.ID], RequesterInScope: requesterScope[conn.ID],
		}
		if entry.RequesterInScope {
			entry.Requester = requester[conn.ID]
		}
		if entry.Public == nil {
			entry.Public = []agentAccessRule{}
		}
		if entry.Requester == nil {
			entry.Requester = []agentAccessRule{}
		}
		result = append(result, entry)
	}
	return result
}

// GET /query/agent/access[?db_connection_id=N]
// For agent accounts: what can be queried for the person named in the requester headers, so the agent can
// tell them up front what it can answer and what they would have to request. A query is still checked when
// it runs; this only describes the rules.
func (h *QueryHandler) AgentAccess(w http.ResponseWriter, r *http.Request) {
	request, err := h.agentRequestFrom(r)
	if err != nil {
		slog.Error("resolve agent requester failed", "user_id", middleware.UserIDFromCtx(r.Context()), "err", err)
		jsonErr(w, http.StatusInternalServerError, "could not identify who the agent is asking for; try again shortly")
		return
	}
	if request == nil {
		jsonErrCode(w, http.StatusForbidden, "agent_only", "This endpoint describes what an agent account can query for the person it is asking for. For your own access, use GET /api/account/access-scopes.")
		return
	}
	ctx := r.Context()
	connections, err := listAccessibleConnections(ctx, h.dbConns, h.users, request.Agent.ID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "list the agent's connections failed")
		return
	}
	if raw := strings.TrimSpace(r.URL.Query().Get("db_connection_id")); raw != "" {
		wanted, parseErr := strconv.ParseUint(raw, 10, 64)
		if parseErr != nil {
			jsonErr(w, http.StatusUnprocessableEntity, "db_connection_id must be a connection id")
			return
		}
		filtered := connections[:0]
		for _, conn := range connections {
			if conn.ID == wanted {
				filtered = append(filtered, conn)
			}
		}
		if len(filtered) == 0 {
			jsonErrCode(w, http.StatusNotFound, "connection_not_in_agent_scope", "That connection does not exist or is not in this agent's DB scope, so nothing on it can be queried through the agent. A DBA can add it to the agent account's DB scope.")
			return
		}
		connections = filtered
	}

	agentSubject, requesterSubject := request.agentSubjects()
	agentRules, publicAll, err := h.queryAccess.AllRules(ctx, agentSubject)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "load the agent's query access failed")
		return
	}
	requesterScope := map[uint64]bool{}
	var requesterRules []model.QueryAccessRule
	if request.Requester != nil {
		scopeIDs, scopeErr := h.users.GetEffectiveDBConnectionIDs(ctx, request.Requester.ID)
		if scopeErr != nil {
			jsonErr(w, http.StatusInternalServerError, "load the asker's DB scope failed")
			return
		}
		for _, id := range scopeIDs {
			requesterScope[id] = true
		}
		if requesterRules, _, err = h.queryAccess.AllRules(ctx, requesterSubject); err != nil {
			jsonErr(w, http.StatusInternalServerError, "load the asker's query access failed")
			return
		}
	}

	about := request.payload(agentAccess{}, h.accessNotices(request, nil, agentAccess{}))
	// These two describe one query's outcome; no query was run here.
	delete(about, "requester_has_access")
	delete(about, "requester_missing")
	jsonOK(w, map[string]any{
		"agent_request": about,
		"connections":   agentConnectionAccessFrom(connections, agentRules, publicAll, requesterScope, requesterRules),
	})
}
