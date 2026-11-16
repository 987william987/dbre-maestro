package model

import (
	"encoding/json"
	"time"
)

// Data archive run statuses. See docs/specs/active/20261020-data-archive-spec.md.
const (
	DataArchiveRunQueued           = "queued"
	DataArchiveRunRunning          = "running"
	DataArchiveRunStopRequested    = "stop_requested"
	DataArchiveRunSucceeded        = "succeeded"
	DataArchiveRunTimeLimitReached = "time_limit_reached"
	DataArchiveRunStopped          = "stopped"
	DataArchiveRunFailed           = "failed"
	DataArchiveRunInterrupted      = "interrupted"
	DataArchiveRunSkipped          = "skipped"
)

type DataArchiveTask struct {
	ID                 uint64          `db:"id" json:"id"`
	Name               string          `db:"name" json:"name"`
	Mode               string          `db:"mode" json:"mode"`
	SourceConnectionID uint64          `db:"source_connection_id" json:"source_connection_id"`
	SourceDatabase     string          `db:"source_database" json:"source_database"`
	SourceTable        string          `db:"source_table" json:"source_table"`
	SourceIndex        *string         `db:"source_index" json:"source_index,omitempty"`
	DestConnectionID   *uint64         `db:"dest_connection_id" json:"dest_connection_id,omitempty"`
	DestDatabase       *string         `db:"dest_database" json:"dest_database,omitempty"`
	DestTable          *string         `db:"dest_table" json:"dest_table,omitempty"`
	DestOwnerKey       *string         `db:"dest_owner_key" json:"-"`
	WhereClause        string          `db:"where_clause" json:"where_clause"`
	ToolOptions        json.RawMessage `db:"tool_options" json:"tool_options"`
	ScheduleType       string          `db:"schedule_type" json:"schedule_type"`
	CronExpression     *string         `db:"cron_expression" json:"cron_expression,omitempty"`
	Timezone           string          `db:"timezone" json:"timezone"`
	IsActive           bool            `db:"is_active" json:"is_active"`
	NextRunAt          *time.Time      `db:"next_run_at" json:"next_run_at,omitempty"`
	SourceSchemaSHA256 string          `db:"source_schema_sha256" json:"-"`
	DestSchemaSHA256   *string         `db:"dest_schema_sha256" json:"-"`
	CreatedBy          uint64          `db:"created_by" json:"created_by"`
	UpdatedBy          uint64          `db:"updated_by" json:"updated_by"`
	Version            uint            `db:"version" json:"version"`
	CreatedAt          time.Time       `db:"created_at" json:"created_at"`
	UpdatedAt          time.Time       `db:"updated_at" json:"updated_at"`
	DeletedAt          *time.Time      `db:"deleted_at" json:"-"`
}

type DataArchiveRun struct {
	ID     uint64 `db:"id" json:"id"`
	TaskID uint64 `db:"task_id" json:"task_id"`
	// RunNo numbers the runs of one task from 1; the table-wide id must not be shown (it reveals the
	// total number of runs across all tasks). Filled by the reads that select it.
	RunNo              uint64          `db:"run_no" json:"run_no"`
	TriggerType        string          `db:"trigger_type" json:"trigger_type"`
	TriggeredBy        *uint64         `db:"triggered_by" json:"triggered_by,omitempty"`
	Status             string          `db:"status" json:"status"`
	SkipReason         *string         `db:"skip_reason" json:"skip_reason,omitempty"`
	TaskSnapshot       json.RawMessage `db:"task_snapshot" json:"task_snapshot"`
	ActiveSourceKey    *string         `db:"active_source_key" json:"-"`
	SourceInstanceUUID *string         `db:"source_instance_uuid" json:"-"`
	DestInstanceUUID   *string         `db:"dest_instance_uuid" json:"-"`
	ToolVersion        *string         `db:"tool_version" json:"tool_version,omitempty"`
	RowsSelected       *uint64         `db:"rows_selected" json:"rows_selected,omitempty"`
	RowsInserted       *uint64         `db:"rows_inserted" json:"rows_inserted,omitempty"`
	RowsDeleted        *uint64         `db:"rows_deleted" json:"rows_deleted,omitempty"`
	WhyQuit            *string         `db:"why_quit" json:"why_quit,omitempty"`
	ExitCode           *int            `db:"exit_code" json:"exit_code,omitempty"`
	ForcedKill         bool            `db:"forced_kill" json:"forced_kill"`
	ErrorCode          *string         `db:"error_code" json:"error_code,omitempty"`
	ErrorMessage       *string         `db:"error_message" json:"error_message,omitempty"`
	OutputHead         *string         `db:"output_head" json:"output_head,omitempty"`
	OutputTail         *string         `db:"output_tail" json:"output_tail,omitempty"`
	StopRequestedBy    *uint64         `db:"stop_requested_by" json:"stop_requested_by,omitempty"`
	QueuedAt           time.Time       `db:"queued_at" json:"queued_at"`
	StartedAt          *time.Time      `db:"started_at" json:"started_at,omitempty"`
	CompletedAt        *time.Time      `db:"completed_at" json:"completed_at,omitempty"`
	Version            uint            `db:"version" json:"version"`
}

type DataArchiveRunEvent struct {
	ID            uint64    `db:"id" json:"id"`
	RunID         uint64    `db:"run_id" json:"run_id"`
	EventType     string    `db:"event_type" json:"event_type"`
	RowsProcessed *uint64   `db:"rows_processed" json:"rows_processed,omitempty"`
	Message       *string   `db:"message" json:"message,omitempty"`
	CreatedAt     time.Time `db:"created_at" json:"created_at"`
}
