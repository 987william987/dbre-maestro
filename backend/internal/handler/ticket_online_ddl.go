package handler

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/onlineddl"
	"github.com/go-chi/chi/v5"
)

type TicketOnlineDDLService interface {
	DryRun(context.Context, *model.Ticket, *model.TicketExecution, uint64, string, onlineddl.Parameters) (any, error)
	Get(context.Context, uint64, uint64) (*model.OnlineDDLRun, error)
	Pause(context.Context, *model.OnlineDDLRun, uint64, uint64) (*model.OnlineDDLRun, error)
	Resume(context.Context, *model.OnlineDDLRun, uint64, uint64) (*model.OnlineDDLRun, error)
	Cancel(context.Context, *model.OnlineDDLRun, uint64, uint64) (*model.OnlineDDLRun, error)
	Tune(context.Context, *model.OnlineDDLRun, uint64, uint64, onlineddl.RuntimeTuning) (*model.OnlineDDLRun, error)
}

type ticketOnlineDDLRunLister interface {
	ListByTicket(context.Context, uint64) ([]model.OnlineDDLRun, error)
}

type ticketOnlineDDLQueue interface {
	Queue(context.Context, *model.Ticket, *model.TicketExecution, uint64, string, onlineddl.Parameters) (*model.OnlineDDLRun, error)
}

type onlineDDLPlanRequest struct {
	ExecutionID uint64               `json:"execution_id,omitempty"`
	Mode        string               `json:"mode"`
	Parameters  onlineddl.Parameters `json:"parameters"`
}

func (h *TicketHandler) OnlineDDLDryRun(w http.ResponseWriter, r *http.Request) {
	var req onlineDDLPlanRequest
	if bindJSON(r, &req) != nil || req.ExecutionID == 0 {
		jsonErr(w, http.StatusUnprocessableEntity, onlineddl.ErrInvalidParameters.Error())
		return
	}
	ticket, execution, actor, ok := h.onlineDDLExecutionByID(w, r, req.ExecutionID, true, false, true)
	if !ok {
		return
	}
	result, err := h.onlineDDL.DryRun(r.Context(), ticket, execution, actor, req.Mode, req.Parameters)
	if err != nil {
		writeOnlineDDLError(w, err)
		return
	}
	jsonOK(w, result)
}

func (h *TicketHandler) GetOnlineDDL(w http.ResponseWriter, r *http.Request) {
	ticket, execution, _, ok := h.onlineDDLExecution(w, r, false, false, false)
	if !ok {
		return
	}
	run, err := h.onlineDDL.Get(r.Context(), ticket.ID, execution.ID)
	if err != nil {
		writeOnlineDDLError(w, err)
		return
	}
	if run == nil {
		jsonErr(w, http.StatusNotFound, "online_ddl_run_not_found")
		return
	}
	jsonOK(w, run)
}

func (h *TicketHandler) PauseOnlineDDL(w http.ResponseWriter, r *http.Request) {
	h.onlineDDLControl(w, r, "pause")
}
func (h *TicketHandler) ResumeOnlineDDL(w http.ResponseWriter, r *http.Request) {
	h.onlineDDLControl(w, r, "resume")
}
func (h *TicketHandler) CancelOnlineDDL(w http.ResponseWriter, r *http.Request) {
	h.onlineDDLControl(w, r, "cancel")
}

func (h *TicketHandler) TuneOnlineDDL(w http.ResponseWriter, r *http.Request) {
	// Tuning controls a run that is already in progress, so it follows the stop permission (the executors
	// of the ticket and the DBA / admin groups) rather than the stricter "may start an execution" check.
	_, execution, actor, ok := h.onlineDDLExecution(w, r, false, true, false)
	if !ok {
		return
	}
	run, ok := h.loadOnlineDDLRun(w, r, execution)
	if !ok {
		return
	}
	var req struct {
		Version    uint64                  `json:"version"`
		Parameters onlineddl.RuntimeTuning `json:"parameters"`
	}
	if bindJSON(r, &req) != nil || req.Version == 0 {
		jsonErr(w, http.StatusUnprocessableEntity, onlineddl.ErrInvalidParameters.Error())
		return
	}
	updated, err := h.onlineDDL.Tune(r.Context(), run, actor, req.Version, req.Parameters)
	if err != nil {
		writeOnlineDDLError(w, err)
		return
	}
	jsonOK(w, updated)
}

func (h *TicketHandler) onlineDDLControl(w http.ResponseWriter, r *http.Request, action string) {
	// Pause, resume and cancel all control a run that is already in progress and share the stop
	// permission: whoever may pause a tool (ticket executors, DBA / admin groups) may also resume it,
	// otherwise a run paused by a DBA on a ticket without executors could never continue.
	_, execution, actor, ok := h.onlineDDLExecution(w, r, false, true, false)
	if !ok {
		return
	}
	run, ok := h.loadOnlineDDLRun(w, r, execution)
	if !ok {
		return
	}
	var req struct {
		Version uint64 `json:"version"`
	}
	if bindJSON(r, &req) != nil || req.Version == 0 {
		jsonErr(w, http.StatusUnprocessableEntity, onlineddl.ErrInvalidParameters.Error())
		return
	}
	var updated *model.OnlineDDLRun
	var err error
	switch action {
	case "pause":
		updated, err = h.onlineDDL.Pause(r.Context(), run, actor, req.Version)
	case "resume":
		updated, err = h.onlineDDL.Resume(r.Context(), run, actor, req.Version)
	case "cancel":
		updated, err = h.onlineDDL.Cancel(r.Context(), run, actor, req.Version)
	}
	if err != nil {
		writeOnlineDDLError(w, err)
		return
	}
	jsonOK(w, updated)
}

func (h *TicketHandler) loadOnlineDDLRun(w http.ResponseWriter, r *http.Request, execution *model.TicketExecution) (*model.OnlineDDLRun, bool) {
	run, err := h.onlineDDL.Get(r.Context(), execution.TicketID, execution.ID)
	if err != nil {
		writeOnlineDDLError(w, err)
		return nil, false
	}
	if run == nil {
		jsonErr(w, http.StatusNotFound, "online_ddl_run_not_found")
		return nil, false
	}
	return run, true
}

func (h *TicketHandler) onlineDDLExecution(w http.ResponseWriter, r *http.Request, requireExecute, requireStop, requirePending bool) (*model.Ticket, *model.TicketExecution, uint64, bool) {
	executionID, err := strconv.ParseUint(chi.URLParam(r, "executionID"), 10, 64)
	if err != nil || executionID == 0 {
		jsonErr(w, http.StatusBadRequest, "invalid execution id")
		return nil, nil, 0, false
	}
	return h.onlineDDLExecutionByID(w, r, executionID, requireExecute, requireStop, requirePending)
}

func (h *TicketHandler) onlineDDLExecutionByID(w http.ResponseWriter, r *http.Request, executionID uint64, requireExecute, requireStop, requirePending bool) (*model.Ticket, *model.TicketExecution, uint64, bool) {
	if h.onlineDDL == nil {
		jsonErr(w, http.StatusServiceUnavailable, onlineddl.ErrToolUnavailable.Error())
		return nil, nil, 0, false
	}
	ticket, resolved := h.resolveTicketRef(w, r)
	if !resolved || ticket == nil {
		if resolved {
			jsonErr(w, http.StatusNotFound, "ticket not found")
		}
		return nil, nil, 0, false
	}
	if ticket.TicketType != model.TicketTypeDDL || ticket.DBConnectionID == nil {
		jsonErr(w, http.StatusUnprocessableEntity, onlineddl.ErrUnsupportedStatement.Error())
		return nil, nil, 0, false
	}
	execution, err := h.tickets.GetExecution(r.Context(), ticket.ID, executionID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "load statement execution failed")
		return nil, nil, 0, false
	}
	if execution == nil {
		jsonErr(w, http.StatusNotFound, "statement execution not found")
		return nil, nil, 0, false
	}
	actor := middleware.UserIDFromCtx(r.Context())
	allowed := false
	if requireExecute {
		allowed, err = h.canExecuteTicket(r.Context(), ticket, actor)
	} else if requireStop {
		allowed, err = h.canStopTicket(r.Context(), ticket, actor)
	} else {
		allowed, err = h.canViewTicket(r.Context(), ticket, actor)
	}
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "ticket authorization failed")
		return nil, nil, 0, false
	}
	if !allowed {
		h.forbidTicketAccess(w, r, ticket, "online_ddl", "not_authorized")
		return nil, nil, 0, false
	}
	if requireExecute || requireStop {
		hasScope, scopeErr := userCanAccessConnection(r.Context(), h.users, actor, *ticket.DBConnectionID)
		if scopeErr != nil {
			jsonErr(w, http.StatusInternalServerError, "ticket db scope check failed")
			return nil, nil, 0, false
		}
		if !hasScope {
			h.forbidTicketAccess(w, r, ticket, "online_ddl", "db_connection_scope_denied")
			return nil, nil, 0, false
		}
	}
	if requirePending && execution.Status != "pending" {
		jsonErr(w, http.StatusConflict, onlineddl.ErrInvalidTransition.Error())
		return nil, nil, 0, false
	}
	return ticket, execution, actor, true
}

// writeOnlineDDLError answers with the error code and a message saying what happened and what to do next.
func writeOnlineDDLError(w http.ResponseWriter, err error) {
	status, code, message := http.StatusInternalServerError, "online_ddl_failed",
		"The request failed because of a server error."+planRetryHint
	for _, known := range []struct {
		err     error
		status  int
		message string
	}{
		{onlineddl.ErrStaleVersion, http.StatusConflict, "This tool run changed after you loaded it (someone paused, resumed, cancelled or tuned it, or it finished). Nothing was changed. Reload the ticket to see the current state, then try again."},
		{onlineddl.ErrConflict, http.StatusConflict, "Another gh-ost / pt-osc run is using this database instance, and only one may run per instance. Wait for it to finish, then try again."},
		{onlineddl.ErrInvalidTransition, http.StatusConflict, "This action is not possible in the run's current state (for example pausing a run that has already finished). Reload the ticket to see the current state."},
		{onlineddl.ErrInvalidParameters, http.StatusUnprocessableEntity, "The request or the tool parameters are not valid. Check each value against its allowed range, or use the standard preset."},
		{onlineddl.ErrUnsupportedStatement, http.StatusUnprocessableEntity, "gh-ost / pt-osc can only run a single-table ALTER TABLE on MySQL, and this is something else. Run this statement natively."},
		{onlineddl.ErrPartitionNativeOnly, http.StatusUnprocessableEntity, "This statement works on existing partitions (for example DROP, TRUNCATE or ADD PARTITION). gh-ost / pt-osc would report success without removing or changing the data, so it can only run natively. Choose native for it."},
		{onlineddl.ErrPreflightChanged, http.StatusUnprocessableEntity, "The table or the tool environment changed since it was last checked. Run the dry-run again, then execute."},
		{onlineddl.ErrModeDisabled, http.StatusUnprocessableEntity, "This tool is not enabled on this platform. Ask an administrator to enable it in Settings, or choose another mode."},
		{onlineddl.ErrControlNotSupported, http.StatusUnprocessableEntity, "This run does not support that action: pt-osc parameters cannot be changed while it runs, and native statements cannot be paused. Wait for it to finish, or cancel it."},
		{onlineddl.ErrToolUnavailable, http.StatusServiceUnavailable, "The tool is not available right now (its binary is missing on this server, or the target database could not be reached). Try again; if it keeps failing, choose another mode or contact the platform administrator."},
	} {
		if errors.Is(err, known.err) {
			status, code, message = known.status, known.err.Error(), known.message
			break
		}
	}
	if status == http.StatusInternalServerError && !errors.Is(err, context.Canceled) {
		// The answer stays generic; without this line a server error here left no trace of its cause.
		slog.Error("online ddl request failed", "err", err)
	}
	planError(w, status, code, message)
}

type onlineDDLReadinessResponse struct {
	// Checked is false when the binlog state could not be read; the UI then keeps
	// gh-ost selectable and lets gh-ost's own preflight report the problem.
	Checked          bool `json:"checked"`
	GhostBinlogReady bool `json:"ghost_binlog_ready"`
	// PTOSCTriggerReady: the target lets pt-osc create its triggers.
	PTOSCTriggerReady bool `json:"ptosc_trigger_ready"`
}

// OnlineDDLReadiness reports whether the target cluster can run gh-ost, which tails
// the binlog: log_bin must be on, binlog_format must be ROW and binlog_row_image must be FULL. It is a read-only
// probe for the execution UI, so it writes no audit entry.
func (h *TicketHandler) OnlineDDLReadiness(w http.ResponseWriter, r *http.Request) {
	ticket, resolved := h.resolveTicketRef(w, r)
	if !resolved || ticket == nil {
		if resolved {
			jsonErr(w, http.StatusNotFound, "ticket not found")
		}
		return
	}
	if ticket.TicketType != model.TicketTypeDDL || ticket.DBConnectionID == nil || h.dbConns == nil {
		jsonErr(w, http.StatusUnprocessableEntity, onlineddl.ErrUnsupportedStatement.Error())
		return
	}
	allowed, err := h.canExecuteTicket(r.Context(), ticket, middleware.UserIDFromCtx(r.Context()))
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "ticket authorization failed")
		return
	}
	if !allowed {
		h.forbidTicketAccess(w, r, ticket, "online_ddl_readiness", "not_executor")
		return
	}
	conn, err := h.dbConns.GetByID(r.Context(), *ticket.DBConnectionID)
	if err != nil || !onlineDDLSupportsConnection(conn) {
		jsonOK(w, onlineDDLReadinessResponse{})
		return
	}
	readiness := h.readOnlineDDLTargetReadiness(r.Context(), conn)
	jsonOK(w, onlineDDLReadinessResponse{Checked: readiness.Checked, GhostBinlogReady: readiness.GhostReady, PTOSCTriggerReady: readiness.PTOSCReady})
}

// onlineDDLTargetReadiness says whether the target database can run each external tool. Checked is false when
// the target could not be read (connection or permission problem); callers then do not rule a tool out and
// leave the decision to its dry-run.
type onlineDDLTargetReadiness struct {
	Checked bool
	// GhostReady: binary logging is on, in ROW format with a FULL row image.
	GhostReady bool
	// PTOSCReady: the account may create triggers. pt-osc keeps the copy in sync with triggers, and with
	// binary logging on MySQL only lets an account without SUPER create them when
	// log_bin_trust_function_creators is ON. The pt-osc dry-run creates no trigger, so it cannot catch this:
	// without the check the tool fails seconds into the real run and leaves its new table behind.
	PTOSCReady bool
}

func (h *TicketHandler) readOnlineDDLTargetReadiness(ctx context.Context, conn *model.DBConnection) onlineDDLTargetReadiness {
	resolvedConn, password, err := h.dbConns.ResolveCredential(conn, model.DBCredentialRoleReadwrite)
	if err != nil {
		return onlineDDLTargetReadiness{}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	db, cleanup, err := openResolvedSQLDB(ctx, resolvedConn, password)
	if err != nil {
		return onlineDDLTargetReadiness{}
	}
	defer cleanup()
	return queryOnlineDDLTargetReadiness(ctx, db)
}

func queryOnlineDDLTargetReadiness(ctx context.Context, db tableQuerier) onlineDDLTargetReadiness {
	values := map[string]string{}
	rows, err := db.QueryContext(ctx, `SHOW VARIABLES WHERE Variable_name IN ('log_bin', 'binlog_format', 'binlog_row_image', 'log_bin_trust_function_creators')`)
	if err != nil {
		return onlineDDLTargetReadiness{}
	}
	defer rows.Close()
	for rows.Next() {
		var name, value string
		if err := rows.Scan(&name, &value); err != nil {
			return onlineDDLTargetReadiness{}
		}
		values[strings.ToLower(name)] = value
	}
	if rows.Err() != nil {
		return onlineDDLTargetReadiness{}
	}
	readiness := onlineDDLTargetReadiness{Checked: true, GhostReady: ghostBinlogReady(values)}
	readiness.PTOSCReady = ptoscTriggersAllowed(values, func() bool { return currentUserHasSuper(ctx, db) })
	return readiness
}

// ptoscTriggersAllowed: triggers can be created when binary logging is off, when
// log_bin_trust_function_creators is ON, or when the account has SUPER (asked only when needed).
func ptoscTriggersAllowed(values map[string]string, hasSuper func() bool) bool {
	on := func(name string) bool {
		value := strings.ToUpper(strings.TrimSpace(values[name]))
		return value == "ON" || value == "1"
	}
	return !on("log_bin") || on("log_bin_trust_function_creators") || hasSuper()
}

// currentUserHasSuper reads SHOW GRANTS; an unreadable grant list counts as no SUPER.
func currentUserHasSuper(ctx context.Context, db tableQuerier) bool {
	rows, err := db.QueryContext(ctx, `SHOW GRANTS`)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var grant string
		if rows.Scan(&grant) != nil {
			return false
		}
		upper := strings.ToUpper(grant)
		if strings.Contains(upper, " ON *.*") && (strings.Contains(upper, "SUPER") || strings.Contains(upper, "ALL PRIVILEGES")) {
			return true
		}
	}
	return false
}

// ptoscTriggersNotAllowedMessage explains why pt-osc cannot be used on a target and what to do.
const ptoscTriggersNotAllowedMessage = "pt-osc cannot run on this database: it needs to create triggers, and with binary logging on that requires " +
	"log_bin_trust_function_creators = ON (or the SUPER privilege), which this database does not have. " +
	"Use gh-ost or native for this statement, or ask a DBA to turn log_bin_trust_function_creators on in the parameter group."

func ghostBinlogReady(values map[string]string) bool {
	logBin := strings.ToUpper(strings.TrimSpace(values["log_bin"]))
	return (logBin == "ON" || logBin == "1") &&
		strings.EqualFold(strings.TrimSpace(values["binlog_format"]), "ROW") &&
		strings.EqualFold(strings.TrimSpace(values["binlog_row_image"]), "FULL")
}
