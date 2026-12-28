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
	"github.com/go-sql-driver/mysql"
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
	partitionPolicyMaxRetention     = 3650
)

var partitionPolicyZone = time.FixedZone("Asia/Taipei", 8*60*60)

// partitionPolicyTarget is the table a run works on; tests replace it.
type partitionPolicyTarget interface {
	// Read returns the table's partitions as they are now, nil when it is missing or not partitioned. When
	// the table has a MAXVALUE partition its Rows says exactly whether it holds data (0 or 1), not an estimate.
	Read(ctx context.Context, database, table string) (*model.DBPartitionSnapshot, error)
	Execute(ctx context.Context, statement string, lockWaitSeconds int) error
	// ArchiveState says, for an exchange, whether archiveDatabase exists and, per partition, whether its
	// archive table is already there and whether the partition still holds rows.
	ArchiveState(ctx context.Context, database, table, archiveDatabase string, partitions []partitionRetentionItem) (partitionArchiveSurvey, error)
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

func (t *mysqlPartitionPolicyTarget) ArchiveState(ctx context.Context, database, table, archiveDatabase string, partitions []partitionRetentionItem) (partitionArchiveSurvey, error) {
	survey := partitionArchiveSurvey{}
	var one int
	switch err := t.pinned.QueryRowContext(ctx, `SELECT 1 FROM information_schema.SCHEMATA WHERE SCHEMA_NAME = ?`, archiveDatabase).Scan(&one); {
	case errors.Is(err, sql.ErrNoRows):
		return survey, nil
	case err != nil:
		return survey, err
	}
	survey.DatabaseExists, survey.States = true, make(map[string]partitionArchiveState, len(partitions))
	for _, partition := range partitions {
		state := partitionArchiveState{}
		switch err := t.pinned.QueryRowContext(ctx, `SELECT 1 FROM information_schema.TABLES WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ?`, archiveDatabase, partition.ArchiveTable).Scan(&one); {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return survey, err
		default:
			state.TableExists = true
			err := t.pinned.QueryRowContext(ctx, fmt.Sprintf("SELECT 1 FROM %s.%s PARTITION (%s) LIMIT 1", quoteMySQLIdentifier(database), quoteMySQLIdentifier(table), quoteMySQLIdentifier(partition.Name))).Scan(&one)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return survey, err
			}
			state.PartitionEmpty = errors.Is(err, sql.ErrNoRows)
		}
		survey.States[partition.Name] = state
	}
	survey.InstantColumns = t.hasInstantColumns(ctx, database, table)
	return survey, nil
}

// hasInstantColumns reports whether InnoDB records INSTANT column changes on the table's partitions. It is
// a look ahead only: the answer needs the PROCESS privilege and the column differs by version (INSTANT_COLS
// before 8.0.29, TOTAL_ROW_VERSIONS from it), so anything it cannot read counts as "no" and the exchange
// itself reports error 1731 if MySQL refuses.
func (t *mysqlPartitionPolicyTarget) hasInstantColumns(ctx context.Context, database, table string) bool {
	escape := strings.NewReplacer(`\`, `\\`, `_`, `\_`, `%`, `\%`)
	pattern := escape.Replace(database) + "/" + escape.Replace(table) + "#p#%"
	for _, condition := range []string{"INSTANT_COLS > 0 OR TOTAL_ROW_VERSIONS > 0", "INSTANT_COLS > 0"} {
		var count int
		if err := t.pinned.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.INNODB_TABLES WHERE NAME LIKE ? AND (`+condition+`)`, pattern).Scan(&count); err == nil {
			return count > 0
		}
	}
	return false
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

// read returns the table's partitions as they are now (nil: missing or not partitioned).
func (h *PartitionPolicyHandler) read(ctx context.Context, target partitionPolicyTarget, policy model.PartitionPolicy) (*model.DBPartitionSnapshot, error) {
	readCtx, cancel := context.WithTimeout(ctx, partitionPolicyReadTimeout)
	defer cancel()
	return target.Read(readCtx, policy.DatabaseName, policy.TableName)
}

// inspect reads the table and says what the policy would do right now: the partitions it would create and
// the ones it would drop.
func (h *PartitionPolicyHandler) inspect(ctx context.Context, target partitionPolicyTarget, policy model.PartitionPolicy) (partitionPolicyDecision, partitionRetentionDecision, error) {
	snapshot, err := h.read(ctx, target, policy)
	if err != nil {
		return partitionPolicyDecision{}, partitionRetentionDecision{}, err
	}
	now, options := h.now().UTC(), h.assessOptions(ctx)
	retention := decidePartitionRetention(snapshot, policy, now, options)
	if retention.Action == partitionRetentionActionDrop && retention.Mode == model.PartitionRetentionExchange {
		readCtx, cancel := context.WithTimeout(ctx, partitionPolicyReadTimeout)
		defer cancel()
		survey, err := target.ArchiveState(readCtx, policy.DatabaseName, policy.TableName, retention.ArchiveDatabase, retention.Partitions)
		if err != nil {
			return partitionPolicyDecision{}, partitionRetentionDecision{}, err
		}
		retention = planPartitionExchange(retention, policy, survey)
	}
	return decidePartitionPolicy(snapshot, policy, now, options), retention, nil
}

// executeRetention runs the drop, or the exchange one partition after the other. done names the partitions
// that are finished, so a failure half way says how far it got. An archive table created for a partition
// whose exchange then did not happen is removed again: it is empty, and leaving it would block the next try.
func (h *PartitionPolicyHandler) executeRetention(ctx context.Context, target partitionPolicyTarget, policy model.PartitionPolicy, retention partitionRetentionDecision) (reason, message string, done []string, ok bool) {
	if retention.steps == nil {
		if reason, message, ok := h.execute(ctx, target, policy, retention.SQL); !ok {
			return reason, message, nil, false
		}
		return "", "", retention.names(), true
	}
	for _, step := range retention.steps {
		for index, statement := range step.statements {
			reason, message, ok := h.execute(ctx, target, policy, statement)
			if ok {
				continue
			}
			// Statements 1 and 2 (after CREATE, before EXCHANGE) leave an empty archive table behind.
			if step.createsArchive && (index == 1 || index == 2) {
				if _, cleanupMessage, cleaned := h.execute(ctx, target, policy, "DROP TABLE IF EXISTS "+step.archiveTable); !cleaned {
					message += " (the empty archive table " + step.archiveTable + " could not be removed: " + cleanupMessage + ")"
				}
			}
			return reason, fmt.Sprintf("%s: %s", step.partition, message), done, false
		}
		done = append(done, step.partition)
	}
	return "", "", done, true
}

// finishRun stores a run, logs it, and audits it when the platform acted or could not.
func (h *PartitionPolicyHandler) finishRun(ctx context.Context, policy model.PartitionPolicy, run model.PartitionPolicyRun, outcome, reason, message, statement string) model.PartitionPolicyRun {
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
		"action", run.Action, "trigger", run.TriggerKind, "outcome", outcome, "reason", reason, "message", message)
	// "Nothing to do" and "waiting for a DBA" repeat every day and change nothing: the run record is enough.
	if h.audit != nil && outcome != model.PartitionPolicyOutcomeNoAction && outcome != model.PartitionPolicyOutcomeAwaiting {
		_ = h.audit.Log(context.WithoutCancel(ctx), repository.AuditEntry{
			ActorID: run.ActorID, ActorName: h.actorName(ctx, run.ActorID), ActionType: "partition_policy_run", ResourceType: "partition_policy", ResourceID: &policy.ID,
			Details: map[string]any{"db_connection_id": policy.DBConnectionID, "connection_name": policy.ConnectionName, "database": policy.DatabaseName, "table": policy.TableName,
				"action": run.Action, "trigger": run.TriggerKind, "outcome": outcome, "reason_code": reason, "message": message, "sql": statement},
		})
	}
	return run
}

// execute runs one ALTER TABLE and names the failure: a lock wait timeout changed nothing and is retried.
func (h *PartitionPolicyHandler) execute(ctx context.Context, target partitionPolicyTarget, policy model.PartitionPolicy, statement string) (reason, message string, ok bool) {
	executeCtx, cancel := context.WithTimeout(ctx, partitionPolicyStatementTimeout)
	defer cancel()
	err := target.Execute(executeCtx, statement, h.lockWaitSeconds(ctx))
	if err == nil {
		return "", "", true
	}
	reason = "execute_failed"
	var mysqlErr *mysql.MySQLError
	switch {
	case isMySQLLockWaitTimeout(err):
		reason = "lock_wait_timeout"
	case errors.As(err, &mysqlErr) && mysqlErr.Number == mysqlErrorNonMatchingAttribute && strings.Contains(mysqlErr.Message, "INSTANT"):
		// The look ahead could not see it (no PROCESS privilege): MySQL refused the exchange itself.
		reason = partitionRetentionBlockInstantColumns
	}
	return reason, partitionPolicyErrorText(policy, model.DBCredentialRoleReadwrite, err), false
}

// runPolicy checks one policy: it creates the partitions that are due, then deals with the ones past the
// retention. Each part leaves its own run record; the second is nil when the policy keeps every partition
// or the table could not be read at all (that failure is on the first).
func (h *PartitionPolicyHandler) runPolicy(ctx context.Context, policy model.PartitionPolicy, trigger string, actorID *uint64) (model.PartitionPolicyRun, *model.PartitionPolicyRun) {
	run := model.PartitionPolicyRun{PolicyID: policy.ID, Action: model.PartitionPolicyActionCreate, TriggerKind: trigger, ActorID: actorID, StartedAt: h.now().UTC()}
	if _, busy := h.running.LoadOrStore(policy.ID, struct{}{}); busy {
		return h.finishRun(ctx, policy, run, model.PartitionPolicyOutcomeBlocked, "already_running", "", ""), nil
	}
	defer h.running.Delete(policy.ID)

	if policy.ConnectionDeletedAt != nil {
		return h.finishRun(ctx, policy, run, model.PartitionPolicyOutcomeBlocked, partitionPolicyBlockConnectionGone, "", ""), nil
	}
	target, err := h.open(ctx, policy.DBConnectionID)
	if err != nil {
		return h.finishRun(ctx, policy, run, model.PartitionPolicyOutcomeFailed, "connect_failed", partitionPolicyErrorText(policy, model.DBCredentialRoleReadwrite, err), ""), nil
	}
	defer target.Close()

	decision, retention, err := h.inspect(ctx, target, policy)
	if err != nil {
		return h.finishRun(ctx, policy, run, model.PartitionPolicyOutcomeFailed, "read_failed", partitionPolicyErrorText(policy, model.DBCredentialRoleReadwrite, err), ""), nil
	}
	switch decision.Action {
	case partitionPolicyActionNone:
		run = h.finishRun(ctx, policy, run, model.PartitionPolicyOutcomeNoAction, "", "", "")
	case partitionPolicyActionBlocked:
		run = h.finishRun(ctx, policy, run, model.PartitionPolicyOutcomeBlocked, decision.ReasonCode, "", "")
	default:
		if reason, message, ok := h.execute(ctx, target, policy, decision.SQL); !ok {
			run = h.finishRun(ctx, policy, run, model.PartitionPolicyOutcomeFailed, reason, message, decision.SQL)
		} else {
			created := make([]string, 0, len(decision.Partitions))
			for _, partition := range decision.Partitions {
				created = append(created, partition.Name)
			}
			run = h.finishRun(ctx, policy, run, model.PartitionPolicyOutcomeExecuted, decision.Statement, strings.Join(created, ", "), decision.SQL)
		}
	}
	if retention.Action == partitionRetentionActionOff {
		return run, nil
	}
	dropRun := h.runRetention(ctx, target, policy, retention, trigger, actorID, policy.RetentionAuto)
	return run, &dropRun
}

// runRetention records what became of the partitions past the retention. It drops them only when allowed:
// the policy says so itself (retention_auto), or a DBA confirmed exactly this list.
func (h *PartitionPolicyHandler) runRetention(ctx context.Context, target partitionPolicyTarget, policy model.PartitionPolicy, retention partitionRetentionDecision, trigger string, actorID *uint64, allowed bool) model.PartitionPolicyRun {
	run := model.PartitionPolicyRun{PolicyID: policy.ID, Action: model.PartitionPolicyActionDrop, TriggerKind: trigger, ActorID: actorID, StartedAt: h.now().UTC()}
	names := strings.Join(retention.names(), ", ")
	switch {
	case retention.Action == partitionRetentionActionNone:
		return h.finishRun(ctx, policy, run, model.PartitionPolicyOutcomeNoAction, "", "", "")
	case retention.Action == partitionRetentionActionBlocked:
		return h.finishRun(ctx, policy, run, model.PartitionPolicyOutcomeBlocked, retention.ReasonCode, "", "")
	case !allowed:
		return h.finishRun(ctx, policy, run, model.PartitionPolicyOutcomeAwaiting, "", names, retention.SQL)
	}
	reason, message, done, ok := h.executeRetention(ctx, target, policy, retention)
	if !ok {
		if len(done) > 0 {
			message = fmt.Sprintf("%s (finished before the failure: %s)", message, strings.Join(done, ", "))
		}
		return h.finishRun(ctx, policy, run, model.PartitionPolicyOutcomeFailed, reason, message, retention.SQL)
	}
	// reason_code says what was done: "drop" or "exchange".
	return h.finishRun(ctx, policy, run, model.PartitionPolicyOutcomeExecuted, retention.Mode, names, retention.SQL)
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
	// Retention: omitted means "keep every partition".
	RetentionMode  string `json:"retention_mode"`
	RetentionValue int    `json:"retention_value"`
	RetentionUnit  string `json:"retention_unit"`
	RetentionAuto  bool   `json:"retention_auto"`
	// ArchiveDatabase: for retention_mode "exchange", where the archive tables go; empty is the table's database.
	ArchiveDatabase string `json:"archive_database"`
}

func (req partitionPolicyRequest) retains() bool {
	return req.RetentionMode == model.PartitionRetentionDrop || req.RetentionMode == model.PartitionRetentionExchange
}

// applyRetention copies the retention settings onto the policy; with retention off the rest is reset so a
// stale "drop automatically" cannot come back when retention is switched on again.
func (req partitionPolicyRequest) applyRetention(policy *model.PartitionPolicy) {
	policy.RetentionMode, policy.RetentionValue, policy.RetentionUnit, policy.RetentionAuto, policy.ArchiveDatabase = model.PartitionRetentionNone, 0, model.PartitionRetentionUnitDays, false, ""
	if req.retains() {
		policy.RetentionMode, policy.RetentionValue, policy.RetentionUnit, policy.RetentionAuto = req.RetentionMode, req.RetentionValue, req.RetentionUnit, req.RetentionAuto
	}
	if req.RetentionMode == model.PartitionRetentionExchange {
		policy.ArchiveDatabase = strings.TrimSpace(req.ArchiveDatabase)
	}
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
	case partitionRetentionBlockDaysNeedTime:
		return "This table is partitioned by its AUTO_INCREMENT id, which says nothing about age. Keep a number of partitions instead of a number of days."
	case partitionRetentionBlockInstantColumns:
		return "This table has had an INSTANT column change (ADD or DROP COLUMN), and MySQL 8.0 refuses EXCHANGE PARTITION on such a table (error 1731) until the whole table is rebuilt. Rebuild it with a DDL ticket (ALTER TABLE ... ENGINE=InnoDB; use gh-ost / pt-osc for a large table) or OPTIMIZE TABLE; rebuilding single partitions does not help. The policy resumes by itself afterwards."
	case partitionRetentionBlockArchiveDatabaseMissing:
		return "The archive database does not exist on this connection. Create it, or pick another one; the platform does not create databases."
	case partitionRetentionBlockArchiveTableExists:
		return "A table with the name an archive table would get already exists, and the partition still holds rows. Rename or drop that table; the platform will not overwrite or reuse a table it did not just create."
	case partitionRetentionBlockArchiveNameTooLong:
		return "The archive table's name (table name + '_' + partition name) is longer than the 64 characters MySQL allows. Exchange this partition with a DDL ticket, or use drop."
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
	case req.RetentionMode != "" && req.RetentionMode != model.PartitionRetentionNone && !req.retains():
		partitionPolicyError(w, http.StatusUnprocessableEntity, "invalid_retention", `retention_mode must be "none", "drop" or "exchange".`)
	case req.retains() && req.RetentionUnit != model.PartitionRetentionUnitDays && req.RetentionUnit != model.PartitionRetentionUnitPartitions:
		partitionPolicyError(w, http.StatusUnprocessableEntity, "invalid_retention", `retention_unit must be "days" or "partitions".`)
	case req.retains() && (req.RetentionValue < 1 || req.RetentionValue > partitionPolicyMaxRetention):
		partitionPolicyError(w, http.StatusUnprocessableEntity, "invalid_retention", fmt.Sprintf("retention_value must be between 1 and %d.", partitionPolicyMaxRetention))
	case req.RetentionMode == model.PartitionRetentionExchange && (len(strings.TrimSpace(req.ArchiveDatabase)) > mysqlIdentifierMaxLength || strings.ContainsAny(req.ArchiveDatabase, "`/\\.\x00")):
		partitionPolicyError(w, http.StatusUnprocessableEntity, "invalid_archive_database", "archive_database must be the name of a database on the same connection (at most 64 characters), or empty for the table's own database.")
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
func (h *PartitionPolicyHandler) previewDecision(w http.ResponseWriter, r *http.Request, policy model.PartitionPolicy) (partitionPolicyDecision, partitionRetentionDecision, bool) {
	target, err := h.open(r.Context(), policy.DBConnectionID)
	if err != nil {
		h.writeTargetError(w, policy, err)
		return partitionPolicyDecision{}, partitionRetentionDecision{}, false
	}
	defer target.Close()
	decision, retention, err := h.inspect(r.Context(), target, policy)
	if err != nil {
		h.writeTargetError(w, policy, err)
		return partitionPolicyDecision{}, partitionRetentionDecision{}, false
	}
	return decision, retention, true
}

// retentionRefusal answers a retention setting the table cannot honour (days on an id-partitioned table).
func retentionRefusal(w http.ResponseWriter, retention partitionRetentionDecision) bool {
	if retention.Action == partitionRetentionActionBlocked && retention.ReasonCode == partitionRetentionBlockDaysNeedTime {
		partitionPolicyError(w, http.StatusUnprocessableEntity, retention.ReasonCode, partitionPolicyBlockMessage(retention.ReasonCode))
		return true
	}
	return false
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
	req.applyRetention(&policy)
	if conn, err := h.dbConns.GetByID(r.Context(), req.DBConnectionID); err == nil && conn != nil {
		policy.ConnectionName = conn.Name
	}
	decision, retention, ok := h.previewDecision(w, r, policy)
	if !ok {
		return
	}
	response := map[string]any{"decision": decision, "retention": retention}
	if retention.Action == partitionRetentionActionBlocked {
		response["retention_message"] = partitionPolicyBlockMessage(retention.ReasonCode)
	}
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
	req.applyRetention(&policy)
	// A policy for a table the platform cannot maintain would only ever report "blocked".
	decision, retention, ok := h.previewDecision(w, r, policy)
	if !ok {
		return
	}
	if decision.Action == partitionPolicyActionBlocked && partitionPolicyBlockIsStructural(decision.ReasonCode) {
		partitionPolicyError(w, http.StatusUnprocessableEntity, decision.ReasonCode, partitionPolicyBlockMessage(decision.ReasonCode))
		return
	}
	if retentionRefusal(w, retention) {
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
	req.applyRetention(policy)
	if policy.RetentionMode != model.PartitionRetentionNone && policy.RetentionUnit == model.PartitionRetentionUnitDays && policy.KeyKind != partitionKindTime {
		partitionPolicyError(w, http.StatusUnprocessableEntity, partitionRetentionBlockDaysNeedTime, partitionPolicyBlockMessage(partitionRetentionBlockDaysNeedTime))
		return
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
	run, dropRun := h.runPolicy(r.Context(), *policy, model.PartitionPolicyTriggerManual, &actorID)
	name := h.actorName(r.Context(), &actorID)
	run.ActorName = &name
	if dropRun != nil {
		dropRun.ActorName = &name
	}
	jsonOK(w, struct {
		model.PartitionPolicyRun
		DropRun *model.PartitionPolicyRun `json:"drop_run,omitempty"`
	}{run, dropRun})
}

// POST /dba-tools/partition-policies/{id}/drop-expired: a DBA confirms the drop of the partitions past the
// retention. The body names the partitions they were shown; the table is read again and the drop only runs
// when that is still exactly the list, so nothing is dropped that the DBA did not see.
func (h *PartitionPolicyHandler) DropExpired(w http.ResponseWriter, r *http.Request) {
	policy, ok := h.loadPolicy(w, r)
	if !ok {
		return
	}
	var req struct {
		Partitions []string `json:"partitions"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil || len(req.Partitions) == 0 {
		partitionPolicyError(w, http.StatusBadRequest, "invalid_request", "partitions is required: the names of the partitions to drop, as shown in the preview.")
		return
	}
	if policy.RetentionMode == model.PartitionRetentionNone {
		partitionPolicyError(w, http.StatusConflict, "retention_off", "This policy keeps every partition. Set a retention first.")
		return
	}
	actorID := middleware.UserIDFromCtx(r.Context())
	run, err := h.confirmDrop(r.Context(), *policy, req.Partitions, actorID)
	switch {
	case errors.Is(err, errPartitionPolicyBusy):
		partitionPolicyError(w, http.StatusConflict, "already_running", "A check of this policy is running. Try again in a moment.")
	case errors.Is(err, errPartitionPolicyExpiredSetChanged):
		partitionPolicyError(w, http.StatusConflict, partitionRetentionExpiredSetChanged, "The partitions past the retention are no longer the ones you confirmed. Nothing was dropped; review the current list and confirm again.")
	case err != nil:
		h.writeTargetError(w, *policy, err)
	default:
		name := h.actorName(r.Context(), &actorID)
		run.ActorName = &name
		jsonOK(w, run)
	}
}

var (
	errPartitionPolicyBusy              = errors.New("a check of this policy is running")
	errPartitionPolicyExpiredSetChanged = errors.New("the partitions past the retention changed")
)

// confirmDrop reads the table again and drops the partitions past the retention only when they are exactly
// the confirmed ones. Any other error is a failure to reach or read the table.
func (h *PartitionPolicyHandler) confirmDrop(ctx context.Context, policy model.PartitionPolicy, confirmed []string, actorID uint64) (model.PartitionPolicyRun, error) {
	if _, busy := h.running.LoadOrStore(policy.ID, struct{}{}); busy {
		return model.PartitionPolicyRun{}, errPartitionPolicyBusy
	}
	defer h.running.Delete(policy.ID)
	target, err := h.open(ctx, policy.DBConnectionID)
	if err != nil {
		return model.PartitionPolicyRun{}, err
	}
	defer target.Close()
	_, retention, err := h.inspect(ctx, target, policy)
	if err != nil {
		return model.PartitionPolicyRun{}, err
	}
	if retention.Action != partitionRetentionActionDrop || strings.Join(retention.names(), ",") != strings.Join(confirmed, ",") {
		return model.PartitionPolicyRun{}, errPartitionPolicyExpiredSetChanged
	}
	return h.runRetention(ctx, target, policy, retention, model.PartitionPolicyTriggerManual, &actorID, true), nil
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
			"lead_value": policy.LeadValue, "create_count": policy.CreateCount, "run_hour": policy.RunHour,
			"retention_mode": policy.RetentionMode, "retention_value": policy.RetentionValue, "retention_unit": policy.RetentionUnit, "retention_auto": policy.RetentionAuto, "archive_database": policy.ArchiveDatabase},
	})
}
