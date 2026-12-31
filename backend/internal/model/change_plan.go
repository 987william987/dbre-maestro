package model

import "time"

type ChangePlanStatus string
type ChangePlanStageStatus string
type ChangePlanItemStatus string
type ChangePlanReviewSnapshotState string

const (
	ChangePlanStatusDraft               ChangePlanStatus = "draft"
	ChangePlanStatusActive              ChangePlanStatus = "active"
	ChangePlanStatusNeedsAdminAttention ChangePlanStatus = "needs_admin_attention"
	ChangePlanStatusFailed              ChangePlanStatus = "failed"
	ChangePlanStatusWithdrawn           ChangePlanStatus = "withdrawn"
	ChangePlanStatusCompleted           ChangePlanStatus = "completed"
	ChangePlanStatusCancelled           ChangePlanStatus = "cancelled"
)

const (
	ChangePlanReviewSnapshotLegacyDeferred ChangePlanReviewSnapshotState = "legacy_deferred"
	ChangePlanReviewSnapshotDeferred       ChangePlanReviewSnapshotState = "deferred"
	ChangePlanReviewSnapshotPersisted      ChangePlanReviewSnapshotState = "snapshotted"
)

const (
	ChangePlanStageStatusWaiting             ChangePlanStageStatus = "waiting"
	ChangePlanStageStatusActive              ChangePlanStageStatus = "active"
	ChangePlanStageStatusNeedsAdminAttention ChangePlanStageStatus = "needs_admin_attention"
	ChangePlanStageStatusFailed              ChangePlanStageStatus = "failed"
	ChangePlanStageStatusWithdrawn           ChangePlanStageStatus = "withdrawn"
	ChangePlanStageStatusCompleted           ChangePlanStageStatus = "completed"
	ChangePlanStageStatusCancelled           ChangePlanStageStatus = "cancelled"
)

const (
	ChangePlanItemStatusDraft             ChangePlanItemStatus = "draft"
	ChangePlanItemStatusWaitingDependency ChangePlanItemStatus = "waiting_dependency"
	ChangePlanItemStatusReviewing         ChangePlanItemStatus = "reviewing"
	ChangePlanItemStatusReviewFailed      ChangePlanItemStatus = "review_failed"
	ChangePlanItemStatusMaterializing     ChangePlanItemStatus = "materializing"
	ChangePlanItemStatusTicketCreated     ChangePlanItemStatus = "ticket_created"
	ChangePlanItemStatusBlocked           ChangePlanItemStatus = "blocked"
	ChangePlanItemStatusCancelled         ChangePlanItemStatus = "cancelled"
)

type ChangePlan struct {
	ID            uint64  `db:"id" json:"id"`
	PlanNo        string  `db:"plan_no" json:"plan_no"`
	Title         string  `db:"title" json:"title"`
	Description   *string `db:"description" json:"description,omitempty"`
	SubmitterID   uint64  `db:"submitter_id" json:"submitter_id"`
	SubmitterName string  `db:"submitter_name" json:"submitter_name"`
	// The agent account that submitted the plan in the submitter's name, if any.
	SubmittedViaAgentID   *uint64              `db:"submitted_via_agent_id" json:"submitted_via_agent_id,omitempty"`
	SubmittedViaAgentName *string              `db:"submitted_via_agent_name" json:"submitted_via_agent_name,omitempty"`
	SourceChangePlanID    *uint64              `db:"source_change_plan_id" json:"source_change_plan_id,omitempty"`
	SourcePlanNo          *string              `db:"source_plan_no" json:"source_plan_no,omitempty"`
	ContinuedByPlanID     *uint64              `db:"continued_by_plan_id" json:"continued_by_plan_id,omitempty"`
	ContinuedByPlanNo     *string              `db:"continued_by_plan_no" json:"continued_by_plan_no,omitempty"`
	Status                ChangePlanStatus     `db:"status" json:"status"`
	CurrentStagePosition  *uint                `db:"current_stage_position" json:"current_stage_position,omitempty"`
	PreviewHash           *string              `db:"preview_hash" json:"preview_hash,omitempty"`
	StableErrorCode       *string              `db:"stable_error_code" json:"stable_error_code,omitempty"`
	ErrorSummary          *string              `db:"error_summary" json:"error_summary,omitempty"`
	SubmittedAt           *time.Time           `db:"submitted_at" json:"submitted_at,omitempty"`
	CompletedAt           *time.Time           `db:"completed_at" json:"completed_at,omitempty"`
	CreatedAt             time.Time            `db:"created_at" json:"created_at"`
	UpdatedAt             time.Time            `db:"updated_at" json:"updated_at"`
	Stages                []ChangePlanStage    `db:"-" json:"stages,omitempty"`
	RelatedPlans          []ChangePlanRelation `db:"-" json:"related_plans,omitempty"`
}

type ChangePlanRelation struct {
	ID                 uint64           `db:"id" json:"id"`
	PlanNo             string           `db:"plan_no" json:"plan_no"`
	Title              string           `db:"title" json:"title"`
	Status             ChangePlanStatus `db:"status" json:"status"`
	SourceChangePlanID *uint64          `db:"source_change_plan_id" json:"source_change_plan_id,omitempty"`
	Depth              uint             `db:"depth" json:"depth"`
}

type ChangePlanStage struct {
	ID           uint64                `db:"id" json:"id"`
	ChangePlanID uint64                `db:"change_plan_id" json:"change_plan_id"`
	Position     uint                  `db:"position" json:"position"`
	Name         string                `db:"name" json:"name"`
	Status       ChangePlanStageStatus `db:"status" json:"status"`
	CreatedAt    time.Time             `db:"created_at" json:"created_at"`
	UpdatedAt    time.Time             `db:"updated_at" json:"updated_at"`
	Items        []ChangePlanItem      `db:"-" json:"items"`
}

type ChangePlanItem struct {
	ID                      uint64                        `db:"id" json:"id"`
	ChangePlanStageID       uint64                        `db:"change_plan_stage_id" json:"change_plan_stage_id"`
	Position                uint                          `db:"position" json:"position"`
	TicketType              TicketType                    `db:"ticket_type" json:"ticket_type"`
	DBConnectionID          uint64                        `db:"db_connection_id" json:"db_connection_id"`
	DBConnectionName        string                        `db:"db_connection_name" json:"db_connection_name"`
	DBConnectionDeletedAt   *time.Time                    `db:"db_connection_deleted_at" json:"db_connection_deleted_at,omitempty"`
	DatabaseName            string                        `db:"database_name" json:"database_name"`
	Title                   string                        `db:"title" json:"title"`
	Description             *string                       `db:"description" json:"description,omitempty"`
	SQLContent              string                        `db:"sql_content" json:"sql_content"`
	SQLSHA256               string                        `db:"sql_sha256" json:"sql_sha256"`
	ReviewSnapshotState     ChangePlanReviewSnapshotState `db:"review_snapshot_state" json:"review_snapshot_state"`
	ExecutionPrecheckStatus string                        `db:"execution_precheck_status" json:"execution_precheck_status"`
	ExecutionPrecheckedAt   *time.Time                    `db:"execution_prechecked_at" json:"execution_prechecked_at,omitempty"`
	Status                  ChangePlanItemStatus          `db:"status" json:"status"`
	TicketID                *uint64                       `db:"ticket_id" json:"ticket_id,omitempty"`
	ChildTicketNo           *string                       `db:"child_ticket_no" json:"child_ticket_no,omitempty"`
	ChildTicketStatus       *TicketStatus                 `db:"child_ticket_status" json:"child_ticket_status,omitempty"`
	ChildTicketError        *string                       `db:"child_ticket_error" json:"child_ticket_error,omitempty"`
	MaterializationKey      string                        `db:"materialization_key" json:"materialization_key"`
	StableErrorCode         *string                       `db:"stable_error_code" json:"stable_error_code,omitempty"`
	ErrorSummary            *string                       `db:"error_summary" json:"error_summary,omitempty"`
	CreatedAt               time.Time                     `db:"created_at" json:"created_at"`
	UpdatedAt               time.Time                     `db:"updated_at" json:"updated_at"`
	ReviewSnapshots         []ChangePlanReviewSnapshot    `db:"-" json:"review_snapshots,omitempty"`
}

type ChangePlanReviewSnapshot struct {
	ID                        uint64    `db:"id" json:"id"`
	ChangePlanItemID          uint64    `db:"change_plan_item_id" json:"change_plan_item_id"`
	StatementSeq              int       `db:"statement_seq" json:"statement_seq"`
	SourceBlockPosition       *uint     `db:"source_block_position" json:"source_block_position,omitempty"`
	SourceStatementSeq        *int      `db:"source_statement_seq" json:"source_statement_seq,omitempty"`
	SourceStartLine           *int      `db:"source_start_line" json:"source_start_line,omitempty"`
	ReviewedSQLSHA256         string    `db:"reviewed_sql_sha256" json:"reviewed_sql_sha256"`
	ReviewMode                string    `db:"review_mode" json:"review_mode"`
	ReviewStatus              string    `db:"review_status" json:"review_status"`
	ScanRowsConfidence        string    `db:"scan_rows_confidence" json:"scan_rows_confidence"`
	ScanRows                  *int64    `db:"scan_rows" json:"scan_rows"`
	ReasonCode                *string   `db:"reason_code" json:"reason_code,omitempty"`
	ResultMessage             *string   `db:"result_message" json:"result_message,omitempty"`
	RequiresExecutionPrecheck bool      `db:"requires_execution_precheck" json:"requires_execution_precheck"`
	ReviewedAt                time.Time `db:"reviewed_at" json:"reviewed_at"`
}
