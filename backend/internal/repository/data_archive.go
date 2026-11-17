package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dbre-maestro/maestro/internal/model"
	"github.com/dbre-maestro/maestro/internal/timeutil"
	mysqlDriver "github.com/go-sql-driver/mysql"
	"github.com/jmoiron/sqlx"
)

var (
	// ErrDataArchiveDestOwned: another (not deleted) task already archives into this destination.
	ErrDataArchiveDestOwned = errors.New("data archive destination is owned by another task")
	// ErrDataArchiveSourceBusy: the source table already has a non-terminal run.
	ErrDataArchiveSourceBusy = errors.New("data archive source table has an active run")
	// ErrDataArchiveVersionConflict: the task changed since the caller read it.
	ErrDataArchiveVersionConflict = errors.New("data archive task version conflict")
	// ErrDataArchiveTaskBusy: the task has a non-terminal run.
	ErrDataArchiveTaskBusy = errors.New("data archive task has an active run")
)

const maxDataArchiveProgressEvents = 1000

// DataArchiveTableKey identifies a table across tasks and runs. It backs the
// unique keys that keep one active run per source table and one owner task per
// destination table.
func DataArchiveTableKey(connectionID uint64, database, table string) string {
	return fmt.Sprintf("%d:%s.%s", connectionID, strings.ToLower(database), strings.ToLower(table))
}

type DataArchiveRepo struct{ db *sqlx.DB }

func NewDataArchiveRepo(db *sqlx.DB) *DataArchiveRepo { return &DataArchiveRepo{db: db} }

// DataArchiveTaskInput carries everything a preview validated.
type DataArchiveTaskInput struct {
	Name               string
	Mode               string
	SourceConnectionID uint64
	SourceDatabase     string
	SourceTable        string
	SourceIndex        *string
	DestConnectionID   *uint64
	DestDatabase       *string
	DestTable          *string
	WhereClause        string
	ToolOptions        json.RawMessage
	ScheduleType       string
	CronExpression     *string
	Timezone           string
	NextRunAt          *time.Time
	SourceSchemaSHA256 string
	DestSchemaSHA256   *string
	ActorID            uint64
}

func (in DataArchiveTaskInput) destOwnerKey() *string {
	if in.DestConnectionID == nil || in.DestDatabase == nil || in.DestTable == nil {
		return nil
	}
	key := DataArchiveTableKey(*in.DestConnectionID, *in.DestDatabase, *in.DestTable)
	return &key
}

func isDuplicateKey(err error) bool {
	var mysqlErr *mysqlDriver.MySQLError
	return errors.As(err, &mysqlErr) && mysqlErr.Number == 1062
}

func (r *DataArchiveRepo) CreateTask(ctx context.Context, in DataArchiveTaskInput) (*model.DataArchiveTask, error) {
	now := timeutil.NowUTC()
	result, err := r.db.ExecContext(ctx, `INSERT INTO data_archive_tasks
(name, mode, source_connection_id, source_database, source_table, source_index, dest_connection_id, dest_database, dest_table, dest_owner_key,
 where_clause, tool_options, schedule_type, cron_expression, timezone, is_active, next_run_at, source_schema_sha256, dest_schema_sha256,
 created_by, updated_by, version, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?, ?, ?, 1, ?, ?)`,
		in.Name, in.Mode, in.SourceConnectionID, in.SourceDatabase, in.SourceTable, in.SourceIndex, in.DestConnectionID, in.DestDatabase, in.DestTable, in.destOwnerKey(),
		in.WhereClause, in.ToolOptions, in.ScheduleType, in.CronExpression, in.Timezone, in.NextRunAt, in.SourceSchemaSHA256, in.DestSchemaSHA256,
		in.ActorID, in.ActorID, now, now)
	if isDuplicateKey(err) {
		return nil, ErrDataArchiveDestOwned
	}
	if err != nil {
		return nil, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return nil, err
	}
	return r.GetTask(ctx, uint64(id))
}

// GetTask returns nil for missing or deleted tasks.
func (r *DataArchiveRepo) GetTask(ctx context.Context, id uint64) (*model.DataArchiveTask, error) {
	var task model.DataArchiveTask
	err := r.db.GetContext(ctx, &task, `SELECT * FROM data_archive_tasks WHERE id = ? AND deleted_at IS NULL`, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &task, nil
}

// ListTasksScoped lists tasks whose source and destination connections are
// both within the caller's DB scope.
func (r *DataArchiveRepo) ListTasksScoped(ctx context.Context, connectionIDs []uint64, limit, offset uint) ([]model.DataArchiveTask, uint64, error) {
	tasks := []model.DataArchiveTask{}
	if len(connectionIDs) == 0 {
		return tasks, 0, nil
	}
	marks := strings.TrimSuffix(strings.Repeat("?,", len(connectionIDs)), ",")
	where := " WHERE deleted_at IS NULL AND source_connection_id IN (" + marks + ") AND (dest_connection_id IS NULL OR dest_connection_id IN (" + marks + "))"
	args := make([]any, 0, len(connectionIDs)*2+2)
	for _, id := range connectionIDs {
		args = append(args, id)
	}
	for _, id := range connectionIDs {
		args = append(args, id)
	}
	var total uint64
	if err := r.db.GetContext(ctx, &total, "SELECT COUNT(*) FROM data_archive_tasks"+where, args...); err != nil {
		return nil, 0, err
	}
	err := r.db.SelectContext(ctx, &tasks, "SELECT * FROM data_archive_tasks"+where+" ORDER BY updated_at DESC, id DESC LIMIT ? OFFSET ?", append(args, limit, offset)...)
	return tasks, total, err
}

// DestOwnedByOtherTask reports whether a different, not deleted task already
// archives into the destination.
func (r *DataArchiveRepo) DestOwnedByOtherTask(ctx context.Context, connectionID uint64, database, table string, excludeTaskID uint64) (bool, error) {
	var count int
	err := r.db.GetContext(ctx, &count, `SELECT COUNT(*) FROM data_archive_tasks WHERE dest_owner_key = ? AND id <> ?`,
		DataArchiveTableKey(connectionID, database, table), excludeTaskID)
	return count > 0, err
}

// UpdateTask replaces a task's definition if version still matches.
func (r *DataArchiveRepo) UpdateTask(ctx context.Context, id uint64, version uint, in DataArchiveTaskInput) (*model.DataArchiveTask, error) {
	now := timeutil.NowUTC()
	changed, err := execChanged(r.db.ExecContext(ctx, `UPDATE data_archive_tasks SET
name = ?, mode = ?, source_connection_id = ?, source_database = ?, source_table = ?, source_index = ?, dest_connection_id = ?, dest_database = ?, dest_table = ?, dest_owner_key = ?,
where_clause = ?, tool_options = ?, schedule_type = ?, cron_expression = ?, timezone = ?, next_run_at = ?, source_schema_sha256 = ?, dest_schema_sha256 = ?,
updated_by = ?, version = version + 1, updated_at = ?
WHERE id = ? AND version = ? AND deleted_at IS NULL`,
		in.Name, in.Mode, in.SourceConnectionID, in.SourceDatabase, in.SourceTable, in.SourceIndex, in.DestConnectionID, in.DestDatabase, in.DestTable, in.destOwnerKey(),
		in.WhereClause, in.ToolOptions, in.ScheduleType, in.CronExpression, in.Timezone, in.NextRunAt, in.SourceSchemaSHA256, in.DestSchemaSHA256,
		in.ActorID, now, id, version))
	if isDuplicateKey(err) {
		return nil, ErrDataArchiveDestOwned
	}
	if err != nil {
		return nil, err
	}
	if !changed {
		return nil, ErrDataArchiveVersionConflict
	}
	return r.GetTask(ctx, id)
}

func (r *DataArchiveRepo) SetTaskActive(ctx context.Context, id uint64, version uint, active bool, nextRunAt *time.Time, actorID uint64) (*model.DataArchiveTask, error) {
	now := timeutil.NowUTC()
	changed, err := execChanged(r.db.ExecContext(ctx, `UPDATE data_archive_tasks SET is_active = ?, next_run_at = ?, updated_by = ?, version = version + 1, updated_at = ?
WHERE id = ? AND version = ? AND deleted_at IS NULL`, active, nextRunAt, actorID, now, id, version))
	if err != nil {
		return nil, err
	}
	if !changed {
		return nil, ErrDataArchiveVersionConflict
	}
	return r.GetTask(ctx, id)
}

// DeleteTask soft-deletes a task without active runs and releases its destination.
func (r *DataArchiveRepo) DeleteTask(ctx context.Context, id uint64, version uint) error {
	now := timeutil.NowUTC()
	changed, err := execChanged(r.db.ExecContext(ctx, `UPDATE data_archive_tasks t SET t.deleted_at = ?, t.dest_owner_key = NULL, t.is_active = 0, t.next_run_at = NULL, t.version = t.version + 1, t.updated_at = ?
WHERE t.id = ? AND t.version = ? AND t.deleted_at IS NULL
AND NOT EXISTS (SELECT 1 FROM data_archive_runs r WHERE r.task_id = t.id AND r.active_source_key IS NOT NULL)`, now, now, id, version))
	if err != nil || changed {
		return err
	}
	task, err := r.GetTask(ctx, id)
	if err != nil {
		return err
	}
	if task != nil && task.Version == version {
		return ErrDataArchiveTaskBusy
	}
	return ErrDataArchiveVersionConflict
}

// UpdateSchemaHashes records table schemas that passed a re-check after DDL,
// so later runs do not repeat the check. It does not bump the task version:
// the archive definition itself is unchanged.
func (r *DataArchiveRepo) UpdateSchemaHashes(ctx context.Context, id uint64, sourceSHA string, destSHA *string) error {
	_, err := r.db.ExecContext(ctx, `UPDATE data_archive_tasks SET source_schema_sha256 = ?, dest_schema_sha256 = ? WHERE id = ? AND deleted_at IS NULL`, sourceSHA, destSHA, id)
	return err
}

// ListDueTasks returns active cron tasks whose next run time has passed.
func (r *DataArchiveRepo) ListDueTasks(ctx context.Context, now time.Time, limit uint) ([]model.DataArchiveTask, error) {
	tasks := []model.DataArchiveTask{}
	err := r.db.SelectContext(ctx, &tasks, `SELECT * FROM data_archive_tasks
WHERE deleted_at IS NULL AND is_active = 1 AND schedule_type = 'cron' AND next_run_at IS NOT NULL AND next_run_at <= ?
ORDER BY next_run_at, id LIMIT ?`, now.UTC(), limit)
	return tasks, err
}

// ClaimDueTask moves a due task's next run time forward if it still equals
// the value the scheduler read, so each due time triggers at most once. It
// does not bump the task version: a schedule tick must not invalidate an edit
// the user has open.
func (r *DataArchiveRepo) ClaimDueTask(ctx context.Context, id uint64, current time.Time, next *time.Time) (bool, error) {
	var nextUTC *time.Time
	if next != nil {
		value := next.UTC()
		nextUTC = &value
	}
	return execChanged(r.db.ExecContext(ctx, `UPDATE data_archive_tasks SET next_run_at = ?
WHERE id = ? AND deleted_at IS NULL AND is_active = 1 AND next_run_at = ?`, nextUTC, id, current.UTC()))
}

// DataArchiveRunInput describes a run to enqueue or record as skipped.
type DataArchiveRunInput struct {
	TaskID      uint64
	TriggerType string
	TriggeredBy *uint64
	Snapshot    json.RawMessage
	SourceKey   string
}

// CreateRun enqueues a run. The source key is set immediately, so a second
// run for the same source table is rejected instead of queued.
// dataArchiveRunNoColumn numbers a run within its task (1, 2, ...) by insertion order. Runs are never
// deleted on their own, so the number is stable.
const dataArchiveRunNoColumn = `(SELECT COUNT(*) FROM data_archive_runs x WHERE x.task_id = r.task_id AND x.id <= r.id) AS run_no`

func (r *DataArchiveRepo) CreateRun(ctx context.Context, in DataArchiveRunInput) (*model.DataArchiveRun, error) {
	now := timeutil.NowUTC()
	result, err := r.db.ExecContext(ctx, `INSERT INTO data_archive_runs (task_id, trigger_type, triggered_by, status, task_snapshot, active_source_key, queued_at, version)
VALUES (?, ?, ?, 'queued', ?, ?, ?, 1)`, in.TaskID, in.TriggerType, in.TriggeredBy, in.Snapshot, in.SourceKey, now)
	if isDuplicateKey(err) {
		return nil, ErrDataArchiveSourceBusy
	}
	if err != nil {
		return nil, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return nil, err
	}
	return r.GetRun(ctx, uint64(id))
}

// CreateSkippedRun records a trigger that did not run, so schedules leave a trace.
// detail, when set, explains the reason (e.g. which index disappeared).
func (r *DataArchiveRepo) CreateSkippedRun(ctx context.Context, in DataArchiveRunInput, reason, detail string) (*model.DataArchiveRun, error) {
	now := timeutil.NowUTC()
	result, err := r.db.ExecContext(ctx, `INSERT INTO data_archive_runs (task_id, trigger_type, triggered_by, status, skip_reason, error_message, task_snapshot, queued_at, completed_at, version)
VALUES (?, ?, ?, 'skipped', ?, NULLIF(?, ''), ?, ?, ?, 1)`, in.TaskID, in.TriggerType, in.TriggeredBy, reason, detail, in.Snapshot, now, now)
	if err != nil {
		return nil, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return nil, err
	}
	return r.GetRun(ctx, uint64(id))
}

func (r *DataArchiveRepo) GetRun(ctx context.Context, id uint64) (*model.DataArchiveRun, error) {
	var run model.DataArchiveRun
	err := r.db.GetContext(ctx, &run, `SELECT r.*, `+dataArchiveRunNoColumn+` FROM data_archive_runs r WHERE r.id = ?`, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &run, nil
}

func (r *DataArchiveRepo) ListRunsForTask(ctx context.Context, taskID uint64, limit uint) ([]model.DataArchiveRun, error) {
	runs := []model.DataArchiveRun{}
	err := r.db.SelectContext(ctx, &runs, `SELECT r.*, `+dataArchiveRunNoColumn+` FROM data_archive_runs r WHERE r.task_id = ? ORDER BY r.queued_at DESC, r.id DESC LIMIT ?`, taskID, limit)
	return runs, err
}

func (r *DataArchiveRepo) ListQueuedRuns(ctx context.Context, limit uint) ([]model.DataArchiveRun, error) {
	runs := []model.DataArchiveRun{}
	err := r.db.SelectContext(ctx, &runs, `SELECT * FROM data_archive_runs WHERE status = 'queued' ORDER BY queued_at, id LIMIT ?`, limit)
	return runs, err
}

// ClaimRun moves a queued run to running.
func (r *DataArchiveRepo) ClaimRun(ctx context.Context, id uint64, sourceUUID string, destUUID *string, toolVersion string) (bool, error) {
	now := timeutil.NowUTC()
	return execChanged(r.db.ExecContext(ctx, `UPDATE data_archive_runs SET status = 'running', source_instance_uuid = ?, dest_instance_uuid = ?, tool_version = ?, started_at = ?, version = version + 1
WHERE id = ? AND status = 'queued'`, sourceUUID, destUUID, toolVersion, now, id))
}

// RequestStop stops a queued run immediately and asks a running run to stop.
func (r *DataArchiveRepo) RequestStop(ctx context.Context, id, actorID uint64) (bool, error) {
	now := timeutil.NowUTC()
	// MySQL applies single-table UPDATE assignments left to right, so status
	// must be assigned last: the CASEs before it read the pre-update status.
	return execChanged(r.db.ExecContext(ctx, `UPDATE data_archive_runs SET
active_source_key = CASE WHEN status = 'queued' THEN NULL ELSE active_source_key END,
completed_at = CASE WHEN status = 'queued' THEN ? ELSE completed_at END,
stop_requested_by = ?, version = version + 1,
status = CASE WHEN status = 'queued' THEN 'stopped' ELSE 'stop_requested' END
WHERE id = ? AND status IN ('queued','running')`, now, actorID, id))
}

// DataArchiveRunResult is the terminal outcome written by the runner.
type DataArchiveRunResult struct {
	Status       string
	WhyQuit      *string
	ExitCode     *int
	ForcedKill   bool
	ErrorCode    *string
	ErrorMessage *string
	RowsSelected *uint64
	RowsInserted *uint64
	RowsDeleted  *uint64
	OutputHead   *string
	OutputTail   *string
}

var dataArchiveTerminalStatuses = map[string]struct{}{
	model.DataArchiveRunSucceeded: {}, model.DataArchiveRunTimeLimitReached: {}, model.DataArchiveRunStopped: {}, model.DataArchiveRunFailed: {},
}

// FinishRun records the outcome of a running (or stop-requested) run and
// releases its source table.
func (r *DataArchiveRepo) FinishRun(ctx context.Context, id uint64, result DataArchiveRunResult) (bool, error) {
	if _, ok := dataArchiveTerminalStatuses[result.Status]; !ok {
		return false, fmt.Errorf("invalid terminal status %q", result.Status)
	}
	now := timeutil.NowUTC()
	return execChanged(r.db.ExecContext(ctx, `UPDATE data_archive_runs SET status = ?, active_source_key = NULL, why_quit = ?, exit_code = ?, forced_kill = ?,
error_code = ?, error_message = ?, rows_selected = ?, rows_inserted = ?, rows_deleted = ?, output_head = ?, output_tail = ?, completed_at = ?, version = version + 1
WHERE id = ? AND status IN ('running','stop_requested')`,
		result.Status, result.WhyQuit, result.ExitCode, result.ForcedKill, result.ErrorCode, result.ErrorMessage,
		result.RowsSelected, result.RowsInserted, result.RowsDeleted, result.OutputHead, result.OutputTail, now, id))
}

// InterruptActiveRuns runs at startup: no pt-archiver process survives a
// restart, so every non-terminal run is closed and its source released.
func (r *DataArchiveRepo) InterruptActiveRuns(ctx context.Context) (int64, error) {
	now := timeutil.NowUTC()
	result, err := r.db.ExecContext(ctx, `UPDATE data_archive_runs SET status = 'interrupted', active_source_key = NULL, error_code = 'server_restarted', completed_at = ?, version = version + 1
WHERE status IN ('queued','running','stop_requested')`, now)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// AddEvent appends a run event and keeps at most 1000 progress events per run;
// phase and stop events are never pruned.
func (r *DataArchiveRepo) AddEvent(ctx context.Context, runID uint64, eventType string, rowsProcessed *uint64, message *string) error {
	if _, err := r.db.ExecContext(ctx, `INSERT INTO data_archive_run_events (run_id, event_type, rows_processed, message, created_at) VALUES (?, ?, ?, ?, ?)`,
		runID, eventType, rowsProcessed, message, timeutil.NowUTC()); err != nil {
		return err
	}
	if eventType != "progress" {
		return nil
	}
	_, err := r.db.ExecContext(ctx, `DELETE FROM data_archive_run_events WHERE run_id = ? AND event_type = 'progress' AND id < (
SELECT min_id FROM (SELECT id AS min_id FROM data_archive_run_events WHERE run_id = ? AND event_type = 'progress' ORDER BY id DESC LIMIT 1 OFFSET ?) keep)`,
		runID, runID, maxDataArchiveProgressEvents-1)
	return err
}

func (r *DataArchiveRepo) ListEvents(ctx context.Context, runID, afterID uint64, limit uint) ([]model.DataArchiveRunEvent, error) {
	events := []model.DataArchiveRunEvent{}
	err := r.db.SelectContext(ctx, &events, `SELECT * FROM data_archive_run_events WHERE run_id = ? AND id > ? ORDER BY id LIMIT ?`, runID, afterID, limit)
	return events, err
}
