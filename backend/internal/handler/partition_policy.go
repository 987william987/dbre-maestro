package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dbre-maestro/maestro/internal/job"
	"github.com/dbre-maestro/maestro/internal/middleware"
	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/pool"
	"github.com/dbre-maestro/maestro/internal/repository"
	"github.com/go-chi/chi/v5"
)

// Partition policies: the platform keeps a partitioned table ahead of its data. Once a day it reads the
// table, and when the last bound is closer than the policy's lead it runs the ALTER TABLE itself. There is
// no ticket: the authorisation is the policy a DBA set up, and every check is kept as a run with its SQL.

const (
	partitionPolicyCheckInterval = time.Minute
	// One ALTER TABLE: ADD PARTITION and splitting an empty MAXVALUE partition change metadata only.
	partitionPolicyStatementTimeout = 5 * time.Minute
	partitionPolicyReadTimeout      = 30 * time.Second
	partitionPolicyRunsShown        = 50
	partitionPolicyMaxLead          = 3650
	partitionPolicyMaxCreateCount   = 24
)

var partitionPolicyZone = time.FixedZone("Asia/Taipei", 8*60*60)

// partitionPolicyTarget is the table a run works on; tests replace it.
type partitionPolicyTarget interface {
	// Read returns the table's partitions as they are now, nil when it is missing or not partitioned. When
	// the table has a MAXVALUE partition its Rows says exactly whether it holds data (0 or 1), not an estimate.
	Read(ctx context.Context, database, table string) (*model.DBPartitionSnapshot, error)
	Execute(ctx context.Context, statement string, lockWaitSeconds int) error
	Close()
}

type PartitionPolicyHandler struct {
	repo     *repository.PartitionPolicyRepo
	dbConns  *repository.DBConnectionRepo
	users    *repository.UserRepo
	settings *repository.SettingsRepo
	audit    *repository.AuditRepo
	open     func(ctx context.Context, connectionID uint64) (partitionPolicyTarget, error)
	now      func() time.Time
	// running keeps two checks of the same policy from overlapping in this process.
	running sync.Map
}

func NewPartitionPolicyHandler(repo *repository.PartitionPolicyRepo, dbConns *repository.DBConnectionRepo, users *repository.UserRepo, settings *repository.SettingsRepo, audit *repository.AuditRepo) *PartitionPolicyHandler {
	h := &PartitionPolicyHandler{repo: repo, dbConns: dbConns, users: users, settings: settings, audit: audit, now: time.Now}
	h.open = h.openMySQLTarget
	return h
}

// ---- target

type mysqlPartitionPolicyTarget struct {
	db     *sql.DB
	pinned *sql.Conn
	conn   *model.DBConnection
}

func (h *PartitionPolicyHandler) openMySQLTarget(ctx context.Context, connectionID uint64) (partitionPolicyTarget, error) {
	conn, err := h.dbConns.GetByID(ctx, connectionID)
	if err != nil {
		return nil, err
	}
	if conn == nil {
		return nil, errPartitionPolicyConnectionGone
	}
	if !strings.EqualFold(conn.DBType, "mysql") {
		return nil, errPartitionPolicyNotMySQL
	}
	resolved, password, err := h.dbConns.ResolveCredential(conn, model.DBCredentialRoleReadwrite)
	if err != nil {
		return nil, err
	}
	driver, dsn := pool.BuildDSN(resolved, password)
	db, err := pool.Open(driver, dsn, pool.ProfileExec)
	if err != nil {
		return nil, err
	}
	pinned, err := db.Conn(ctx)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return &mysqlPartitionPolicyTarget{db: db, pinned: pinned, conn: conn}, nil
}

func (t *mysqlPartitionPolicyTarget) Read(ctx context.Context, database, table string) (*model.DBPartitionSnapshot, error) {
	snapshot, err := job.ReadMySQLTablePartitions(ctx, t.pinned, t.conn, database, table)
	if err != nil || snapshot == nil {
		return snapshot, err
	}
	for index := range snapshot.Partitions {
		partition := &snapshot.Partitions[index]
		if !strings.EqualFold(strings.TrimSpace(partition.Description), "MAXVALUE") {
			continue
		}
		// TABLE_ROWS is an estimate and can read 0 for a partition that holds rows. Whether MAXVALUE is empty
		// decides between a metadata-only split and moving data, so look at the partition itself.
		var one int
		err := t.pinned.QueryRowContext(ctx, fmt.Sprintf("SELECT 1 FROM %s.%s PARTITION (%s) LIMIT 1",
			quoteMySQLIdentifier(database), quoteMySQLIdentifier(table), quoteMySQLIdentifier(partition.Name))).Scan(&one)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			partition.Rows = 0
		case err != nil:
			return nil, fmt.Errorf("check whether partition %s is empty: %w", partition.Name, err)
		default:
			partition.Rows = 1
		}
	}
	return snapshot, nil
}

func (t *mysqlPartitionPolicyTarget) Execute(ctx context.Context, statement string, lockWaitSeconds int) error {
	// The same guard as a native DDL ticket: an ALTER that cannot get its metadata lock gives up after a few
	// seconds instead of queueing behind a long transaction and stalling every query on the table.
	if _, err := t.pinned.ExecContext(ctx, fmt.Sprintf("SET SESSION lock_wait_timeout = %d", lockWaitSeconds)); err != nil {
		return fmt.Errorf("set lock_wait_timeout: %w", err)
	}
	_, err := t.pinned.ExecContext(ctx, statement)
	return err
}

func (t *mysqlPartitionPolicyTarget) Close() {
	_ = t.pinned.Close()
	_ = t.db.Close()
}

var (
	errPartitionPolicyConnectionGone = errors.New("the database connection of this policy was deleted")
	errPartitionPolicyNotMySQL       = errors.New("partition policies only support MySQL connections")
)

// ---- deciding and running

func (h *PartitionPolicyHandler) assessOptions(ctx context.Context) partitionAssessOptions {
	options := partitionAssessOptions{SnowflakeEpochMs: model.DefaultDBMetadataSnowflakeEpochMs, SnowflakeShift: model.DefaultDBMetadataSnowflakeShift}
	if h.settings != nil {
		if settings, err := h.settings.Get(ctx); err == nil && settings != nil {
			options.SnowflakeEpochMs = int64(settings.DBMetadataSnowflakeEpochMs)
			options.SnowflakeShift = settings.DBMetadataSnowflakeShift
		}
	}
	return options
}

func (h *PartitionPolicyHandler) lockWaitSeconds(ctx context.Context) int {
	if h.settings != nil {
		if settings, err := h.settings.Get(ctx); err == nil && settings != nil && settings.DDLNativeLockWaitTimeoutSeconds > 0 {
			return settings.DDLNativeLockWaitTimeoutSeconds
		}
	}
	return model.DefaultDDLNativeLockWaitTimeoutSeconds
}

// inspect reads the table and says what the policy would do right now.
func (h *PartitionPolicyHandler) inspect(ctx context.Context, target partitionPolicyTarget, policy model.PartitionPolicy) (partitionPolicyDecision, error) {
	readCtx, cancel := context.WithTimeout(ctx, partitionPolicyReadTimeout)
	defer cancel()
	snapshot, err := target.Read(readCtx, policy.DatabaseName, policy.TableName)
	if err != nil {
		return partitionPolicyDecision{}, err
	}
	return decidePartitionPolicy(snapshot, policy, h.now().UTC(), h.assessOptions(ctx)), nil
}

// runPolicy checks one policy and, when partitions are due, creates them. It always leaves a run record.
func (h *PartitionPolicyHandler) runPolicy(ctx context.Context, policy model.PartitionPolicy, trigger string, actorID *uint64) model.PartitionPolicyRun {
	run := model.PartitionPolicyRun{PolicyID: policy.ID, TriggerKind: trigger, ActorID: actorID, StartedAt: h.now().UTC()}
	finish := func(outcome, reason, message, statement string) model.PartitionPolicyRun {
		run.Outcome, run.FinishedAt = outcome, h.now().UTC()
		if reason != "" {
			run.ReasonCode = &reason
		}
		if message != "" {
			run.Message = &message
		}
		if statement != "" {
			run.SQLText = &statement
		}
		if id, err := h.repo.RecordRun(context.WithoutCancel(ctx), run); err != nil {
			slog.Error("record partition policy run failed", "policy_id", policy.ID, "err", err)
		} else {
			run.ID = id
		}
		level := slog.LevelInfo
		if outcome == model.PartitionPolicyOutcomeFailed || outcome == model.PartitionPolicyOutcomeBlocked {
			level = slog.LevelWarn
		}
		slog.Log(ctx, level, "partition policy run", "policy_id", policy.ID, "connection_id", policy.DBConnectionID, "table", policy.DatabaseName+"."+policy.TableName,
			"trigger", trigger, "outcome", outcome, "reason", reason, "message", message)
		if h.audit != nil && outcome != model.PartitionPolicyOutcomeNoAction {
			_ = h.audit.Log(context.WithoutCancel(ctx), repository.AuditEntry{
				ActorID: actorID, ActorName: h.actorName(ctx, actorID), ActionType: "partition_policy_run", ResourceType: "partition_policy", ResourceID: &policy.ID,
				Details: map[string]any{"db_connection_id": policy.DBConnectionID, "connection_name": policy.ConnectionName, "database": policy.DatabaseName, "table": policy.TableName,
					"trigger": trigger, "outcome": outcome, "reason_code": reason, "message": message, "sql": statement},
			})
		}
		return run
	}

	if _, busy := h.running.LoadOrStore(policy.ID, struct{}{}); busy {
		return finish(model.PartitionPolicyOutcomeBlocked, "already_running", "", "")
	}
	defer h.running.Delete(policy.ID)

	if policy.ConnectionDeletedAt != nil {
		return finish(model.PartitionPolicyOutcomeBlocked, partitionPolicyBlockConnectionGone, "", "")
	}
	target, err := h.open(ctx, policy.DBConnectionID)
	if err != nil {
		return finish(model.PartitionPolicyOutcomeFailed, "connect_failed", partitionPolicyErrorText(policy, model.DBCredentialRoleReadwrite, err), "")
	}
	defer target.Close()

	decision, err := h.inspect(ctx, target, policy)
	if err != nil {
		return finish(model.PartitionPolicyOutcomeFailed, "read_failed", partitionPolicyErrorText(policy, model.DBCredentialRoleReadwrite, err), "")
	}
	switch decision.Action {
	case partitionPolicyActionNone:
		return finish(model.PartitionPolicyOutcomeNoAction, "", "", "")
	case partitionPolicyActionBlocked:
		return finish(model.PartitionPolicyOutcomeBlocked, decision.ReasonCode, "", "")
	}

	executeCtx, cancel := context.WithTimeout(ctx, partitionPolicyStatementTimeout)
	defer cancel()
	if err := target.Execute(executeCtx, decision.SQL, h.lockWaitSeconds(ctx)); err != nil {
		reason := "execute_failed"
		if isMySQLLockWaitTimeout(err) {
			// Nothing changed; the table was busy. The next check tries again.
			reason = "lock_wait_timeout"
		}
		return finish(model.PartitionPolicyOutcomeFailed, reason, partitionPolicyErrorText(policy, model.DBCredentialRoleReadwrite, err), decision.SQL)
	}
	created := make([]string, 0, len(decision.Partitions))
	for _, partition := range decision.Partitions {
		created = append(created, partition.Name)
	}
	return finish(model.PartitionPolicyOutcomeExecuted, decision.Statement, strings.Join(created, ", "), decision.SQL)
}

func partitionPolicyErrorText(policy model.PartitionPolicy, role string, err error) string {
	conn := &model.DBConnection{ID: policy.DBConnectionID, Name: policy.ConnectionName}
	if message, ok := connectFailureText(conn, role, err); ok {
		return message
	}
	if _, message, ok := targetRefusal(err); ok {
		return message
	}
	return targetErrorText(err)
}

func (h *PartitionPolicyHandler) actorName(ctx context.Context, actorID *uint64) string {
	if actorID == nil || h.users == nil {
		return "system"
	}
	if user, err := h.users.GetByID(ctx, *actorID); err == nil && user != nil {
		return user.Username
	}
	return ""
}

// Start checks the policies that are due, once a minute. A policy is due once a day from its run hour
// (Asia/Taipei); claiming the day in the database keeps several app instances from running it twice.
func (h *PartitionPolicyHandler) Start(ctx context.Context) {
	ticker := time.NewTicker(partitionPolicyCheckInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			h.runDue(ctx)
		}
	}
}

func (h *PartitionPolicyHandler) runDue(ctx context.Context) {
	local := h.now().In(partitionPolicyZone)
	date := local.Format("2006-01-02")
	due, err := h.repo.ListDue(ctx, date, local.Hour())
	if err != nil {
		slog.Warn("list due partition policies failed", "err", err)
		return
	}
	for _, policy := range due {
		claimed, err := h.repo.ClaimDailyCheck(ctx, policy.ID, date)
		if err != nil || !claimed {
			continue
		}
		h.runPolicy(ctx, policy, model.PartitionPolicyTriggerSchedule, nil)
	}
}

// partitionPolicySkipDay returns today (Asia/Taipei) when today's run hour has already come, nil otherwise.
// A policy saved after its run hour would otherwise be due at once and run its ALTER TABLE within a minute,
// possibly in the middle of the day; the run hour exists so the DBA picks a quiet time. Saving never starts a
// check: the first one is the next time the run hour comes round, and "check now" is there for anything sooner.
func partitionPolicySkipDay(now time.Time, runHour int) *string {
	local := now.In(partitionPolicyZone)
	if local.Hour() < runHour {
		return nil
	}
	day := local.Format("2006-01-02")
	return &day
}

// ---- HTTP

type partitionPolicyRequest struct {
	DBConnectionID uint64 `json:"db_connection_id"`
	DatabaseName   string `json:"database_name"`
	TableName      string `json:"table_name"`
	Enabled        *bool  `json:"enabled"`
	LeadValue      int    `json:"lead_value"`
	CreateCount    int    `json:"create_count"`
	RunHour        *int   `json:"run_hour"`
}

func partitionPolicyError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"code": code, "error": message})
}

// partitionPolicyBlockMessage says, for a reason the platform will not maintain a table, what that means and
// what the DBA can do. The UI shows its own translation of the code; this is the API's answer.
func partitionPolicyBlockMessage(reason string) string {
	switch reason {
	case partitionPolicyBlockTableMissing:
		return "The table does not exist on this connection, or it is not partitioned. Pick a partitioned table."
	case partitionPolicyBlockNotRange:
		return "Only RANGE and RANGE COLUMNS partitioning can be maintained automatically; LIST, HASH and KEY tables have no next partition to create."
	case partitionPolicyBlockUnsupportedKey:
		return "The platform cannot tell what the next bound of this table should be: its partition key is neither a time value it recognises nor the AUTO_INCREMENT column. Maintain this table with a DDL ticket."
	case partitionPolicyBlockSubpartitioned:
		return "Subpartitioned tables are not supported yet. Maintain this table with a DDL ticket."
	case partitionPolicyBlockIntervalUnknown:
		return "The table has only one bounded partition, so the width of the next one would be a guess. Add a second partition with a DDL ticket first."
	case partitionPolicyBlockMaxValueHasRows:
		return "The MAXVALUE partition already holds rows, so splitting it would move data. Split it with a DDL ticket (gh-ost / pt-osc for a large table); the policy resumes once MAXVALUE is empty."
	}
	return "The platform cannot maintain this table automatically."
}

// structural reports a reason that will not go away by itself, so a policy for such a table is refused.
func partitionPolicyBlockIsStructural(reason string) bool {
	switch reason {
	case partitionPolicyBlockTableMissing, partitionPolicyBlockNotRange, partitionPolicyBlockUnsupportedKey, partitionPolicyBlockSubpartitioned, partitionPolicyBlockIntervalUnknown:
		return true
	}
	return false
}

func (h *PartitionPolicyHandler) validate(w http.ResponseWriter, req *partitionPolicyRequest) bool {
	req.DatabaseName, req.TableName = strings.TrimSpace(req.DatabaseName), strings.TrimSpace(req.TableName)
	switch {
	case req.LeadValue < 1 || req.LeadValue > partitionPolicyMaxLead:
		partitionPolicyError(w, http.StatusUnprocessableEntity, "invalid_lead", fmt.Sprintf("lead_value must be between 1 and %d.", partitionPolicyMaxLead))
	case req.CreateCount < 1 || req.CreateCount > partitionPolicyMaxCreateCount:
		partitionPolicyError(w, http.StatusUnprocessableEntity, "invalid_create_count", fmt.Sprintf("create_count must be between 1 and %d.", partitionPolicyMaxCreateCount))
	case req.RunHour != nil && (*req.RunHour < 0 || *req.RunHour > 23):
		partitionPolicyError(w, http.StatusUnprocessableEntity, "invalid_run_hour", "run_hour must be between 0 and 23.")
	default:
		return true
	}
	return false
}

func (h *PartitionPolicyHandler) allowConnection(w http.ResponseWriter, r *http.Request, connectionID uint64) bool {
	allowed, err := userCanAccessConnection(r.Context(), h.users, middleware.UserIDFromCtx(r.Context()), connectionID)
	if err != nil {
		partitionPolicyError(w, http.StatusInternalServerError, "scope_check_failed", "db scope check failed")
		return false
	}
	if !allowed {
		partitionPolicyError(w, http.StatusForbidden, "connection_scope_denied", "access to this connection is not allowed")
		return false
	}
	return true
}

// previewDecision reads the table live. A failure to reach or read it is answered here.
func (h *PartitionPolicyHandler) previewDecision(w http.ResponseWriter, r *http.Request, policy model.PartitionPolicy) (partitionPolicyDecision, bool) {
	target, err := h.open(r.Context(), policy.DBConnectionID)
	if err != nil {
		h.writeTargetError(w, policy, err)
		return partitionPolicyDecision{}, false
	}
	defer target.Close()
	decision, err := h.inspect(r.Context(), target, policy)
	if err != nil {
		h.writeTargetError(w, policy, err)
		return partitionPolicyDecision{}, false
	}
	return decision, true
}

func (h *PartitionPolicyHandler) writeTargetError(w http.ResponseWriter, policy model.PartitionPolicy, err error) {
	conn := &model.DBConnection{ID: policy.DBConnectionID, Name: policy.ConnectionName}
	switch {
	case errors.Is(err, errPartitionPolicyConnectionGone):
		partitionPolicyError(w, http.StatusNotFound, partitionPolicyBlockConnectionGone, "The database connection was deleted. Pick a current connection.")
	case errors.Is(err, errPartitionPolicyNotMySQL):
		partitionPolicyError(w, http.StatusUnprocessableEntity, "unsupported_engine", "Partition policies only support MySQL connections.")
	default:
		if status, code, message, ok := connectFailure(conn, model.DBCredentialRoleReadwrite, err); ok {
			partitionPolicyError(w, status, code, message)
			return
		}
		if status, message, ok := targetRefusal(err); ok {
			partitionPolicyError(w, status, "target_refused", message)
			return
		}
		slog.Warn("partition policy target read failed", "connection_id", policy.DBConnectionID, "table", policy.DatabaseName+"."+policy.TableName, "err", err)
		partitionPolicyError(w, http.StatusInternalServerError, "read_failed", "Reading the table's partitions failed. Try again; if it keeps failing, check the platform log.")
	}
}

func (h *PartitionPolicyHandler) List(w http.ResponseWriter, r *http.Request) {
	items, err := h.repo.List(r.Context())
	if err != nil {
		partitionPolicyError(w, http.StatusInternalServerError, "list_failed", "list partition policies failed")
		return
	}
	userID := middleware.UserIDFromCtx(r.Context())
	visible := make([]model.PartitionPolicy, 0, len(items))
	for _, item := range items {
		if allowed, err := userCanAccessConnection(r.Context(), h.users, userID, item.DBConnectionID); err == nil && allowed {
			visible = append(visible, item)
		}
	}
	jsonOK(w, map[string]any{"items": visible, "timezone": "Asia/Taipei"})
}

// POST /dba-tools/partition-policies/preview: what a policy with these settings would do to the table now.
func (h *PartitionPolicyHandler) Preview(w http.ResponseWriter, r *http.Request) {
	var req partitionPolicyRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		partitionPolicyError(w, http.StatusBadRequest, "invalid_request", "invalid request body")
		return
	}
	if !h.validate(w, &req) || !h.allowConnection(w, r, req.DBConnectionID) {
		return
	}
	policy := model.PartitionPolicy{DBConnectionID: req.DBConnectionID, DatabaseName: req.DatabaseName, TableName: req.TableName, LeadValue: req.LeadValue, CreateCount: req.CreateCount}
	if conn, err := h.dbConns.GetByID(r.Context(), req.DBConnectionID); err == nil && conn != nil {
		policy.ConnectionName = conn.Name
	}
	decision, ok := h.previewDecision(w, r, policy)
	if !ok {
		return
	}
	response := map[string]any{"decision": decision}
	if decision.Action == partitionPolicyActionBlocked {
		response["blocked_message"] = partitionPolicyBlockMessage(decision.ReasonCode)
		response["can_save"] = !partitionPolicyBlockIsStructural(decision.ReasonCode)
	} else {
		response["can_save"] = true
	}
	jsonOK(w, response)
}

func (h *PartitionPolicyHandler) Create(w http.ResponseWriter, r *http.Request) {
	var req partitionPolicyRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		partitionPolicyError(w, http.StatusBadRequest, "invalid_request", "invalid request body")
		return
	}
	if req.DBConnectionID == 0 || strings.TrimSpace(req.DatabaseName) == "" || strings.TrimSpace(req.TableName) == "" {
		partitionPolicyError(w, http.StatusUnprocessableEntity, "invalid_request", "db_connection_id, database_name and table_name are required.")
		return
	}
	if !h.validate(w, &req) || !h.allowConnection(w, r, req.DBConnectionID) {
		return
	}
	userID := middleware.UserIDFromCtx(r.Context())
	policy := model.PartitionPolicy{DBConnectionID: req.DBConnectionID, DatabaseName: req.DatabaseName, TableName: req.TableName, Enabled: req.Enabled == nil || *req.Enabled,
		LeadValue: req.LeadValue, CreateCount: req.CreateCount, RunHour: 3, CreatedBy: userID, UpdatedBy: userID}
	if req.RunHour != nil {
		policy.RunHour = *req.RunHour
	}
	// A policy for a table the platform cannot maintain would only ever report "blocked".
	decision, ok := h.previewDecision(w, r, policy)
	if !ok {
		return
	}
	if decision.Action == partitionPolicyActionBlocked && partitionPolicyBlockIsStructural(decision.ReasonCode) {
		partitionPolicyError(w, http.StatusUnprocessableEntity, decision.ReasonCode, partitionPolicyBlockMessage(decision.ReasonCode))
		return
	}
	policy.KeyKind = decision.Kind
	id, err := h.repo.Create(r.Context(), policy, partitionPolicySkipDay(h.now(), policy.RunHour))
	if err != nil {
		if errors.Is(err, repository.ErrAlreadyExists) {
			partitionPolicyError(w, http.StatusConflict, "policy_exists", "This table already has a partition policy. Edit that one instead.")
			return
		}
		partitionPolicyError(w, http.StatusInternalServerError, "create_failed", "create partition policy failed")
		return
	}
	h.auditChange(r, "partition_policy_create", id, policy)
	h.writePolicy(w, r, id, http.StatusCreated)
}

func (h *PartitionPolicyHandler) loadPolicy(w http.ResponseWriter, r *http.Request) (*model.PartitionPolicy, bool) {
	id, err := strconv.ParseUint(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		partitionPolicyError(w, http.StatusBadRequest, "invalid_request", "invalid policy id")
		return nil, false
	}
	policy, err := h.repo.Get(r.Context(), id)
	if err != nil {
		partitionPolicyError(w, http.StatusInternalServerError, "load_failed", "load partition policy failed")
		return nil, false
	}
	if policy == nil {
		partitionPolicyError(w, http.StatusNotFound, "policy_not_found", "This partition policy no longer exists. Reload the list.")
		return nil, false
	}
	if !h.allowConnection(w, r, policy.DBConnectionID) {
		return nil, false
	}
	return policy, true
}

func (h *PartitionPolicyHandler) writePolicy(w http.ResponseWriter, r *http.Request, id uint64, status int) {
	policy, err := h.repo.Get(r.Context(), id)
	if err != nil || policy == nil {
		partitionPolicyError(w, http.StatusInternalServerError, "load_failed", "load partition policy failed")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(policy)
}

func (h *PartitionPolicyHandler) Update(w http.ResponseWriter, r *http.Request) {
	policy, ok := h.loadPolicy(w, r)
	if !ok {
		return
	}
	var req partitionPolicyRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		partitionPolicyError(w, http.StatusBadRequest, "invalid_request", "invalid request body")
		return
	}
	if !h.validate(w, &req) {
		return
	}
	policy.LeadValue, policy.CreateCount, policy.UpdatedBy = req.LeadValue, req.CreateCount, middleware.UserIDFromCtx(r.Context())
	if req.Enabled != nil {
		policy.Enabled = *req.Enabled
	}
	if req.RunHour != nil {
		policy.RunHour = *req.RunHour
	}
	if _, err := h.repo.Update(r.Context(), *policy, partitionPolicySkipDay(h.now(), policy.RunHour)); err != nil {
		partitionPolicyError(w, http.StatusInternalServerError, "update_failed", "update partition policy failed")
		return
	}
	h.auditChange(r, "partition_policy_update", policy.ID, *policy)
	h.writePolicy(w, r, policy.ID, http.StatusOK)
}

func (h *PartitionPolicyHandler) Delete(w http.ResponseWriter, r *http.Request) {
	policy, ok := h.loadPolicy(w, r)
	if !ok {
		return
	}
	if _, err := h.repo.Delete(r.Context(), policy.ID); err != nil {
		partitionPolicyError(w, http.StatusInternalServerError, "delete_failed", "delete partition policy failed")
		return
	}
	h.auditChange(r, "partition_policy_delete", policy.ID, *policy)
	w.WriteHeader(http.StatusNoContent)
}

// POST /dba-tools/partition-policies/{id}/run: check now and act if partitions are due, like the daily check.
func (h *PartitionPolicyHandler) Run(w http.ResponseWriter, r *http.Request) {
	policy, ok := h.loadPolicy(w, r)
	if !ok {
		return
	}
	actorID := middleware.UserIDFromCtx(r.Context())
	run := h.runPolicy(r.Context(), *policy, model.PartitionPolicyTriggerManual, &actorID)
	name := h.actorName(r.Context(), &actorID)
	run.ActorName = &name
	jsonOK(w, run)
}

func (h *PartitionPolicyHandler) Runs(w http.ResponseWriter, r *http.Request) {
	policy, ok := h.loadPolicy(w, r)
	if !ok {
		return
	}
	runs, err := h.repo.ListRuns(r.Context(), policy.ID, partitionPolicyRunsShown)
	if err != nil {
		partitionPolicyError(w, http.StatusInternalServerError, "list_failed", "list partition policy runs failed")
		return
	}
	jsonOK(w, map[string]any{"items": runs})
}

func (h *PartitionPolicyHandler) auditChange(r *http.Request, action string, id uint64, policy model.PartitionPolicy) {
	if h.audit == nil {
		return
	}
	actorID := middleware.UserIDFromCtx(r.Context())
	_ = h.audit.Log(r.Context(), repository.AuditEntry{
		ActorID: &actorID, ActorName: h.actorName(r.Context(), &actorID), ActionType: action, ResourceType: "partition_policy", ResourceID: &id, IPAddress: clientIP(r),
		Details: map[string]any{"db_connection_id": policy.DBConnectionID, "database": policy.DatabaseName, "table": policy.TableName, "enabled": policy.Enabled,
			"lead_value": policy.LeadValue, "create_count": policy.CreateCount, "run_hour": policy.RunHour},
	})
}
