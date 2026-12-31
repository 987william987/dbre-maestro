package middleware

import (
	"net/http"
	"regexp"
	"strings"
)

// agentRoute is one thing an agent account may do. Paths are matched below the /api prefix.
type agentRoute struct {
	method string // "" matches any method
	path   *regexp.Regexp
}

const agentTicketRef = `(?:[0-9]+|TK-[A-Za-z0-9-]+)`

// agentRoutes is the whole list. An agent account queries data, lists connections and tables, and submits,
// follows and withdraws tickets and change plans. Reviewing, executing, admin mode and every other management
// page stay with people.
var agentRoutes = []agentRoute{
	// Its own session.
	{"", regexp.MustCompile(`^/auth/(?:me|logout|sessions(?:/[^/]+)?)$`)},
	// Query data.
	{http.MethodPost, regexp.MustCompile(`^/query$`)},
	{http.MethodPost, regexp.MustCompile(`^/query/cancel$`)},
	{http.MethodGet, regexp.MustCompile(`^/query/(?:constraints|connections|agent/access|history)$`)},
	// What it still has to recall, and reporting that it recalled a message with sensitive data.
	{http.MethodGet, regexp.MustCompile(`^/query/agent/disclosures$`)},
	{http.MethodPost, regexp.MustCompile(`^/query/agent/disclosures/[0-9]+/recalled$`)},
	// Saved queries.
	{http.MethodGet, regexp.MustCompile(`^/query/saved-queries$`)},
	{http.MethodPost, regexp.MustCompile(`^/query/saved-queries$`)},
	{http.MethodDelete, regexp.MustCompile(`^/query/saved-queries/[0-9]+$`)},
	// List connections, databases, tables and columns.
	{http.MethodGet, regexp.MustCompile(`^/db-connections$`)},
	{http.MethodGet, regexp.MustCompile(`^/db-connections/[0-9]+/metadata(?:/.*)?$`)},
	{http.MethodGet, regexp.MustCompile(`^/db-metadata/(?:inventory|objects|partitions)$`)},
	// Request sensitive data access, request an export and download it, in the asker's name.
	{http.MethodPost, regexp.MustCompile(`^/query/sensitive-access$`)},
	{http.MethodPost, regexp.MustCompile(`^/exports$`)},
	{http.MethodGet, regexp.MustCompile(`^/exports/(?:[0-9]+/download|download/[^/]+)$`)},
	// Submit tickets (query access, DDL, DML), follow them and withdraw them.
	{http.MethodGet, regexp.MustCompile(`^/tickets$`)},
	{http.MethodPost, regexp.MustCompile(`^/tickets$`)},
	{http.MethodPost, regexp.MustCompile(`^/tickets/review$`)},
	{http.MethodGet, regexp.MustCompile(`^/tickets/connections(?:/[0-9]+/databases)?$`)},
	{http.MethodGet, regexp.MustCompile(`^/tickets/` + agentTicketRef + `(?:/progress)?$`)},
	{http.MethodPost, regexp.MustCompile(`^/tickets/` + agentTicketRef + `/withdraw$`)},
	// Change plans: preview, create, edit the draft, submit, follow and withdraw. Retrying or cancelling a
	// running plan is not on the list.
	{http.MethodGet, regexp.MustCompile(`^/change-plans$`)},
	{http.MethodPost, regexp.MustCompile(`^/change-plans(?:/preview)?$`)},
	{http.MethodGet, regexp.MustCompile(`^/change-plans/[0-9]+(?:/continuation)?$`)},
	{http.MethodPatch, regexp.MustCompile(`^/change-plans/[0-9]+$`)},
	{http.MethodPost, regexp.MustCompile(`^/change-plans/[0-9]+/(?:submit|withdraw)$`)},
}

// agentRefusals explain the refusals an agent is most likely to hit, with what to do instead. Anything not
// listed gets the general sentence.
var agentRefusals = []struct {
	path   *regexp.Regexp
	reason string
}{
	{regexp.MustCompile(`^/tickets/[^/]+/(?:approve|reject|revoke)$`), "Agent accounts cannot review tickets: a decision on a ticket has to be made by a person. A reviewer can do this on the platform or from the Lark approval card."},
	{regexp.MustCompile(`^/tickets/[^/]+/(?:execute|stop|executions|online-ddl|execution-plan|ddl-precheck|ddl-stats-warmup|rollbacks)`), "Agent accounts cannot execute, stop or change how a ticket runs: that has to be done by a person on the platform."},
	{regexp.MustCompile(`^/query/admin/`), "Agent accounts cannot use admin mode: it runs statements with the read-write account. A DBA has to do this on the platform."},
	{regexp.MustCompile(`^/change-plans/[^/]+/(?:retry|cancel)$`), "Agent accounts cannot retry or cancel a running change plan: that has to be done by a person on the platform."},
	{regexp.MustCompile(`^/scheduled-sql-reports`), "Agent accounts cannot use scheduled reports: a report keeps running and sending data with nobody asking. A person with the permission has to set it up on the platform."},
}

const agentGeneralRefusal = "Agent accounts can only query data, list connections and tables, request sensitive data access and exports, and submit, follow and withdraw tickets and change plans. This action is not available to an agent account; a person has to do it on the platform."

// AgentRouteAllowed says whether an agent account may call method on path, and if not, why and what to do.
func AgentRouteAllowed(method, path string) (bool, string) {
	if i := strings.Index(path, "/api/"); i >= 0 {
		path = path[i+len("/api"):]
	}
	if len(path) > 1 {
		path = strings.TrimSuffix(path, "/")
	}
	for _, route := range agentRoutes {
		if (route.method == "" || route.method == method) && route.path.MatchString(path) {
			return true, ""
		}
	}
	for _, refusal := range agentRefusals {
		if refusal.path.MatchString(path) {
			return false, refusal.reason
		}
	}
	return false, agentGeneralRefusal
}
