import type { AuditLog } from '@/shared/types/audit'
import type { ReviewIssue } from '@/shared/review/reviewIssues'

export type TicketStatus =
  | 'pending_review'
  | 'approved'
  | 'rejected'
  | 'withdrawn'
  | 'pending_execution'
  | 'executing'
  | 'completed'
  | 'failed'
  | 'stopped'
  | 'interrupted'
  | 'needs_admin_attention'

export type TicketType = 'ddl' | 'dml'
  | 'redis_command'
  | 'sql_export'
  | 'sensitive_query_access'
  | 'query_access'

export type TicketExecutionRunMode = 'batch' | 'workflow_auto' | 'manual_statement' | 'whole_ticket' | 'plan_batch' | string
export type DMLExecutionMode = 'per_statement' | 'whole_ticket'

export type QueryAccessScopeMode = 'database' | 'table'
export type QueryAccessEffect = 'allow' | 'deny'

export type QueryAccessTicketItem = {
  id: number
  ticket_id: number
  connection_id: number
  db_connection_name?: string | null
  scope_mode: QueryAccessScopeMode
  database_name: string
  table_name?: string | null
  effect?: QueryAccessEffect
  database_pattern?: string
  table_pattern?: string
  created_at: string
}

export type Ticket = {
  id: number
  ticket_no: string
  title: string
  description?: string | null
  sql_content: string
  ticket_type: TicketType
  db_connection_id?: number | null
  db_connection_name?: string | null
  db_connection_type?: string | null
  database_name?: string | null
  schema_name?: string | null
  status: TicketStatus
  submitter_id: number
  submitter_name?: string | null
  source_change_plan_id?: number | null
  source_change_plan_no?: string | null
  reviewer_id?: number | null
  reviewer_name?: string | null
  executor_id?: number | null
  executor_name?: string | null
  review_comment?: string | null
  rejection_reason?: string | null
  review_rejected_at?: string | null
  execution_rejected_at?: string | null
  scheduled_at?: string | null
  started_at?: string | null
  completed_at?: string | null
  execution_run_mode?: TicketExecutionRunMode | null
  dml_execution_mode?: DMLExecutionMode | null
  approved_duration_minutes?: number | null
  approved_until?: string | null
  revoked_at?: string | null
  revoked_by?: number | null
  revoked_by_name?: string | null
  created_at: string
  updated_at: string
}

export type TicketScope = {
  id: number
  ticket_id: number
  connection_id: number
  database_name?: string | null
  schema_name?: string | null
  table_name?: string | null
  column_name: string
  is_sensitive: boolean
  source_kind: string
  created_at: string
}

export type TicketExecution = {
  id: number
  ticket_id: number
  seq: number
  sql_stmt: string
  status: string
  rows_affected?: number | null
  error_msg?: string | null
  started_at?: string | null
  completed_at?: string | null
  duration_ms?: number | null
  stats_warmup?: DDLStatsWarmupResult | null
  sent_to_db_at?: string | null
  db_process_type?: string | null
  db_process_id?: number | null
  interruption_reason?: string | null
  outcome_confidence?: string | null
  lock_wait_retry_count?: number
}

export type DDLPrecheckResult = {
  status: 'clear' | 'warning' | 'unavailable'
  checked_tables: Array<{ database: string; table: string }>
  long_transaction_threshold_seconds: number
  lock_holders: Array<{
    thread_id: number
    user: string
    host: string
    command: string
    time_seconds: number
    info: string
    database: string
    table: string
    lock_type: string
    lock_status: string
  }>
  long_transactions: Array<{
    thread_id: number
    age_seconds: number
    state: string
    user: string
    host: string
    database: string
    command: string
    time_seconds: number
    info: string
  }>
  unavailable: Array<{ check: 'metadata_locks' | 'long_transactions'; reason: string; detail?: string }>
}

export type DDLStatsWarmupResult = {
  // Total warm-up time; only recorded for the warm-up that runs right before execution.
  warmup_ms?: number
  tables: Array<{
    database: string
    table: string
    rounds_ms: number[]
    estimated_block_ms: number
    stop_reason: 'max_rounds' | 'no_gain' | 'time_budget' | 'error'
    error?: string
  }>
}

export type OnlineDDLMode = 'gh-ost' | 'pt-osc'
export type OnlineDDLParameters = {
  schema_version: 'v1'
  ghost?: {
    max_load_threads_running: number
    critical_load_threads_running: number
    chunk_size: number
    dml_batch_size: number
    nice_ratio: number
    max_lag_millis: number
    cut_over_lock_timeout_seconds: number
  }
  ptosc?: {
    chunk_size?: number
    chunk_time?: number
    max_load_threads_running: number
    critical_load_threads_running: number
    max_lag_seconds: number
    check_interval_seconds: number
    alter_foreign_keys_method: 'none' | 'auto' | 'rebuild_constraints' | 'drop_swap'
  }
}

export type OnlineDDLRun = {
  id: number
  ticket_id: number
  execution_id: number
  executor_id: number
  mode: OnlineDDLMode
  status: string
  phase?: string | null
  initial_parameters: OnlineDDLParameters
  effective_parameters: OnlineDDLParameters
  tool_version?: string | null
  progress_percent?: number | null
  copied_rows?: number | null
  eta_seconds?: number | null
  eta_display?: string | null
  replication_lag_ms?: number | null
  threads_running?: number | null
  throttle_reason?: string | null
  outcome_confidence?: string | null
  artifact_summary?: Record<string, unknown> | null
  error_code?: string | null
  version: number
  heartbeat_at?: string | null
  created_at: string
  updated_at: string
}

export type TicketExecutionRollback = {
  id: number
  ticket_id: number
  execution_id: number
  seq: number
  status: 'unsupported' | 'generating' | 'generated' | 'failed' | 'submitted' | string
  unsupported_reason?: string | null
  failure_message?: string | null
  generator?: string | null
  generator_version?: string | null
  source_connection_id: number
  source_database_name?: string | null
  source_schema_name?: string | null
  binlog_start_file?: string | null
  binlog_start_pos?: number | null
  binlog_end_file?: string | null
  binlog_end_pos?: number | null
  rollback_sql_sha256?: string | null
  rollback_sql_bytes?: number | null
  statement_count?: number | null
  confidence?: string | null
  warning_message?: string | null
  rollback_ticket_id?: number | null
  generated_at?: string | null
  created_at: string
  updated_at: string
}

export type TicketReviewResult = {
  id: number
  ticket_id: number
  seq: number
  sql_stmt: string
  phase: string
  validation_stage?: string | null
  statement_kind?: string | null
  object_type?: string | null
  tables?: Array<{
    database_name?: string | null
    schema_name?: string | null
    table_name: string
    row_count?: number | null
    data_size_bytes?: number | null
  }>
  validation_method?: string | null
  scan_rows: number
  status: 'pass' | 'error' | string
  message?: string | null
  issues?: ReviewIssue[] | null
}

export type TicketCapabilities = {
  can_review: boolean
  can_reject: boolean
  can_withdraw: boolean
  can_revoke: boolean
  can_execute: boolean
  can_stop?: boolean
  can_retry_lock_wait?: boolean
  /** May retry a statement whose dry-run failed and change its plan (ticket executors and DBA / admin). */
  can_retry_statement?: boolean
  lock_wait_max_retries?: number
  lock_wait_timeout_seconds?: number
  can_retry_workflow_resolution?: boolean
  can_download_export: boolean
}

export type TicketWorkflowParticipants = {
  reviewers: string[]
  executors: string[]
}

export type TicketWorkflowResolution = {
  approval_enabled: boolean
  execution_mode: 'manual' | 'auto_after_approval' | string
}

export type TicketWorkflowTrace = {
  workflow_rule_id?: number | null
  workflow_rule_name: string
  approval_enabled: boolean
  execution_mode?: 'manual' | 'auto_after_approval'
  approval_user_ids: number[]
  executor_user_ids: number[]
  admin_user_ids: number[]
  approval_users?: Array<{ id: number; username: string }>
  executor_users?: Array<{ id: number; username: string }>
  admin_users?: Array<{ id: number; username: string }>
  missing_approval_groups?: Array<{ group_key: string; name: string }>
  missing_executor_groups?: Array<{ group_key: string; name: string }>
  error_code?: string
  error_message?: string
  resolved_at: string
  resolution_trace?: unknown
}

export type ExecutionPlanStatus = 'needs_manual' | 'needs_confirm' | 'confirming' | 'confirmed'

/** How one DDL statement of a ticket is going to run; whole-ticket execution follows these items. */
export type ExecutionPlanItem = {
  id: number
  ticket_id: number
  execution_id: number
  /** Empty while the platform could not choose and nobody has picked a mode yet. */
  mode: 'native' | OnlineDDLMode | ''
  parameters?: OnlineDDLParameters | null
  preset: string
  category: number
  reasons?: { reason: string; detail?: string; rows?: number; threshold?: number; fallbacks?: string[] } | null
  status: ExecutionPlanStatus
  source: 'suggested' | 'manual'
  dry_run_at?: string | null
  dry_run_result?: { message?: string; busy?: boolean; attempts?: Array<{ mode: string; success: boolean; error_code?: string; output?: string }> } | null
  confirmed_by?: number | null
  confirmed_at?: string | null
  version: number
}

export type TicketDetail = {
  ticket: Ticket
  executions: TicketExecution[]
  execution_plan?: ExecutionPlanItem[]
  online_ddl_runs?: OnlineDDLRun[]
  online_ddl_modes?: Record<OnlineDDLMode, { enabled: boolean }>
  online_ddl_eligible_execution_ids?: number[]
  execution_rollbacks: TicketExecutionRollback[]
  review_results: TicketReviewResult[]
  activity_logs: AuditLog[]
  scopes: TicketScope[]
  query_access_items: QueryAccessTicketItem[]
  export_request: {
    id: number
    status: string
    expires_at: string
    downloaded_at?: string | null
    download_url?: string | null
  } | null
  workflow_participants: TicketWorkflowParticipants
  workflow_resolution?: TicketWorkflowResolution | null
  workflow_resolution_trace?: TicketWorkflowTrace | null
  capabilities: TicketCapabilities
}

export type WorkflowDashboardSummary = {
  normal_exports: number
  sensitive_exports: number
  auto_approved_exports: number
  needs_admin_attention: number
  by_type: Array<{ key: string; count: number }>
  by_submitter: Array<{ user_id?: number | null; username?: string | null; count: number }>
  by_reviewer: Array<{ user_id?: number | null; username?: string | null; count: number }>
  by_executor: Array<{ user_id?: number | null; username?: string | null; count: number }>
  by_workflow_error: Array<{ error_code: string; count: number }>
}
