package model

import "time"

const (
	PartitionPolicyTriggerSchedule = "schedule"
	PartitionPolicyTriggerManual   = "manual"

	// PartitionPolicyOutcomeNoAction: enough partitions exist already.
	PartitionPolicyOutcomeNoAction = "no_action"
	// PartitionPolicyOutcomeExecuted: the ALTER TABLE ran.
	PartitionPolicyOutcomeExecuted = "executed"
	// PartitionPolicyOutcomeBlocked: the platform declined to act; reason_code says why.
	PartitionPolicyOutcomeBlocked = "blocked"
	// PartitionPolicyOutcomeFailed: reading the table or running the ALTER TABLE failed.
	PartitionPolicyOutcomeFailed = "failed"
	// PartitionPolicyOutcomeAwaiting: partitions are past the retention and wait for a DBA to confirm the drop.
	PartitionPolicyOutcomeAwaiting = "awaiting_confirmation"

	// The two parts of a check, each recorded as its own run.
	PartitionPolicyActionCreate = "create"
	PartitionPolicyActionDrop   = "drop"

	PartitionRetentionNone = "none"
	PartitionRetentionDrop = "drop"
	// PartitionRetentionExchange moves a partition past the retention into a table of its own, then removes it.
	PartitionRetentionExchange = "exchange"

	PartitionRetentionUnitDays       = "days"
	PartitionRetentionUnitPartitions = "partitions"
)

// PartitionPolicy says, for one partitioned table, how far ahead new partitions are created.
type PartitionPolicy struct {
	ID             uint64 `db:"id" json:"id"`
	DBConnectionID uint64 `db:"db_connection_id" json:"db_connection_id"`
	ConnectionName string `db:"connection_name" json:"connection_name"`
	DatabaseName   string `db:"database_name" json:"database_name"`
	TableName      string `db:"table_name" json:"table_name"`
	Enabled        bool   `db:"enabled" json:"enabled"`
	// KeyKind is "time" or "auto_increment": it decides whether LeadValue counts days or partitions.
	KeyKind     string `db:"key_kind" json:"key_kind"`
	LeadValue   int    `db:"lead_value" json:"lead_value"`
	CreateCount int    `db:"create_count" json:"create_count"`
	RunHour     int    `db:"run_hour" json:"run_hour"`
	// RetentionMode "drop" drops partitions older than RetentionValue RetentionUnit; "none" keeps them all.
	RetentionMode  string `db:"retention_mode" json:"retention_mode"`
	RetentionValue int    `db:"retention_value" json:"retention_value"`
	RetentionUnit  string `db:"retention_unit" json:"retention_unit"`
	// RetentionAuto false: the drop waits for a DBA to confirm it on the page.
	RetentionAuto bool `db:"retention_auto" json:"retention_auto"`
	// ArchiveDatabase is where exchanged partitions go; empty means the table's own database.
	ArchiveDatabase string  `db:"archive_database" json:"archive_database"`
	LastCheckedOn   *string `db:"last_checked_on" json:"last_checked_on,omitempty"`
	CreatedBy       uint64  `db:"created_by" json:"created_by"`
	UpdatedBy       uint64  `db:"updated_by" json:"updated_by"`
	UpdatedByName   string  `db:"updated_by_name" json:"updated_by_name"`
	// ConnectionDeletedAt is set when the connection was deleted: the policy no longer runs.
	ConnectionDeletedAt *time.Time          `db:"connection_deleted_at" json:"connection_deleted_at,omitempty"`
	CreatedAt           time.Time           `db:"created_at" json:"created_at"`
	UpdatedAt           time.Time           `db:"updated_at" json:"updated_at"`
	LastRun             *PartitionPolicyRun `db:"-" json:"last_run,omitempty"`
	// LastDropRun is the latest run of the retention part.
	LastDropRun *PartitionPolicyRun `db:"-" json:"last_drop_run,omitempty"`
}

// PartitionPolicyRun is one check of a policy and what came of it.
type PartitionPolicyRun struct {
	ID       uint64 `db:"id" json:"id"`
	PolicyID uint64 `db:"policy_id" json:"policy_id"`
	// Action is "create" or "drop": which part of the check this run is.
	Action      string    `db:"action" json:"action"`
	TriggerKind string    `db:"trigger_kind" json:"trigger_kind"`
	ActorID     *uint64   `db:"actor_id" json:"actor_id,omitempty"`
	ActorName   *string   `db:"actor_name" json:"actor_name,omitempty"`
	Outcome     string    `db:"outcome" json:"outcome"`
	ReasonCode  *string   `db:"reason_code" json:"reason_code,omitempty"`
	Message     *string   `db:"message" json:"message,omitempty"`
	SQLText     *string   `db:"sql_text" json:"sql_text,omitempty"`
	StartedAt   time.Time `db:"started_at" json:"started_at"`
	FinishedAt  time.Time `db:"finished_at" json:"finished_at"`
}
