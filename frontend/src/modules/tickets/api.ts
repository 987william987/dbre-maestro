import type { ReviewIssue } from '@/shared/review/reviewIssues'
import { apiClient } from '@/shared/api/client'
import type { DBConnection } from '@/shared/types/dbConnection'
import type {
  DMLExecutionMode,
  ExecutionPlanItem,
  QueryAccessScopeMode,
  QueryAccessEffect,
  QueryAccessTicketItem,
  Ticket,
  TicketDetail,
  TicketReviewResult,
  TicketStatus,
  TicketType,
  TicketExecutionRollback,
  OnlineDDLMode,
  OnlineDDLParameters,
  OnlineDDLRun,
  DDLPrecheckResult,
  DDLStatsWarmupResult,
} from '@/shared/types/ticket'

export type TicketListItem = Pick<Ticket,
  | 'id' | 'ticket_no' | 'title' | 'description' | 'ticket_type'
  | 'db_connection_id' | 'db_connection_name' | 'db_connection_deleted_at' | 'database_name' | 'schema_name'
  | 'status' | 'submitter_id' | 'submitter_name'
  | 'reviewer_id' | 'reviewer_name' | 'executor_id' | 'executor_name'
  | 'revoked_by' | 'revoked_by_name'
  | 'source_change_plan_id' | 'source_change_plan_no'
  | 'created_at' | 'updated_at'
>

type TicketsResponse = {
  tickets: TicketListItem[]
  total: number
  limit: number
  offset: number
}

type DBConnectionsResponse = {
  connections: DBConnection[]
}

type TicketDatabasesResponse = {
  databases: Array<{
    name: string
  }>
}

type CreateTicketPayload = {
  title: string
  description?: string | null
  sql_content: string
  ticket_type: TicketType
  db_connection_id?: number | null
  database_name?: string | null
  approved_duration_minutes?: number | null
  scope_mode?: QueryAccessScopeMode | null
  items?: Array<{
    database_name: string
    table_name?: string | null
  }>
  rules?: Array<{
    effect: QueryAccessEffect
    connection_id: number
    database_pattern: string
    table_pattern: string
  }>
}

type ReviewTicketPayload = {
  sql_content: string
  ticket_type: TicketType
  db_connection_id: number
  database_name: string
}

type ReviewTicketResponse = {
  passed: boolean
  results: TicketReviewResult[]
}

export type ChangePlanStatement = {
  seq: number
  kind: string
  raw_sql: string
  normalized_sql: string
  status: 'pass' | 'warn' | 'error'
  message?: string
  issues?: ReviewIssue[] | null
  review_mode?: 'real' | 'prospective' | 'blocked'
  scan_rows_confidence?: 'trusted' | 'untrusted' | 'not_applicable'
  reason_code?: string
  scan_rows?: number | null
  tables?: Array<{ database_name?: string; schema_name?: string; table_name: string; row_count?: number | null; data_size_bytes?: number | null }>
}

export type ChangePlanItemDraft = {
  position: number
  ticket_type: 'ddl' | 'dml'
  db_connection_id: number
  database_name: string
  title: string
  description?: string | null
  sql_content: string
  statements?: ChangePlanStatement[]
  full_review_status?: 'passed' | 'deferred' | 'failed'
}

export type ChangePlanStageDraft = {
  position: number
  name: string
  items: ChangePlanItemDraft[]
}

export type ChangePlanPreview = {
  title: string
  description?: string | null
  stages: ChangePlanStageDraft[]
  preview_hash: string
  full_review_status: 'passed' | 'deferred' | 'failed'
}

export type ChangePlan = {
  id: number
  plan_no: string
  title: string
  description?: string | null
  submitter_id: number
  submitter_name?: string
  /** The agent account that submitted the plan in the submitter's name, if any. */
  submitted_via_agent_id?: number | null
  submitted_via_agent_name?: string | null
  source_change_plan_id?: number | null
  source_plan_no?: string | null
  continued_by_plan_id?: number | null
  continued_by_plan_no?: string | null
  status: 'draft' | 'active' | 'needs_admin_attention' | 'failed' | 'withdrawn' | 'completed' | 'cancelled'
  current_stage_position?: number | null
  preview_hash?: string | null
  stable_error_code?: string | null
  error_summary?: string | null
  submitted_at?: string | null
  completed_at?: string | null
  created_at: string
  updated_at: string
  related_plans?: Array<{
    id: number
    plan_no: string
    title: string
    status: 'draft' | 'active' | 'needs_admin_attention' | 'failed' | 'withdrawn' | 'completed' | 'cancelled'
    source_change_plan_id?: number | null
    depth: number
  }>
  stages: Array<{
    id: number
    change_plan_id: number
    position: number
    name: string
    status: 'waiting' | 'active' | 'needs_admin_attention' | 'failed' | 'withdrawn' | 'completed' | 'cancelled'
    items: Array<ChangePlanItemDraft & {
      id: number
      change_plan_stage_id: number
      status: 'draft' | 'waiting_dependency' | 'reviewing' | 'review_failed' | 'materializing' | 'ticket_created' | 'blocked' | 'cancelled'
      db_connection_name: string
      db_connection_deleted_at?: string | null
      review_snapshot_state?: 'legacy_deferred' | 'deferred' | 'snapshotted'
      execution_precheck_status?: 'not_required' | 'pending' | 'passed' | 'failed'
      execution_prechecked_at?: string | null
      child_ticket_error?: string | null
      child_ticket_no?: string | null
      child_ticket_status?: TicketStatus | null
      ticket_id?: number | null
      stable_error_code?: string | null
      error_summary?: string | null
      review_snapshots?: Array<{
        id: number
        change_plan_item_id: number
        statement_seq: number
        reviewed_sql_sha256: string
        review_mode: 'real' | 'prospective'
        review_status: 'pass' | 'warn' | 'error'
        scan_rows_confidence: 'trusted' | 'untrusted' | 'not_applicable'
        scan_rows?: number | null
        reason_code?: string | null
        result_message?: string | null
        requires_execution_precheck: boolean
        reviewed_at: string
      }>
    }>
  }>
}

export type ChangePlanPayload = {
  title: string
  description?: string | null
  preview_hash?: string
  source_change_plan_id?: number
  default_db_connection_id?: number
  default_database_name?: string
  sql_content?: string
  sql_blocks?: Array<{
    position: number
    db_connection_id: number
    database_name: string
    sql_content: string
  }>
  stages?: ChangePlanStageDraft[]
}

export type ChangePlanContinuation = {
  source_change_plan_id: number
  source_plan_no: string
  title: string
  description?: string | null
  sql_blocks: NonNullable<ChangePlanPayload['sql_blocks']>
}

/** One statement's rollback in the dialog: what it is and how big. Its SQL is fetched with getRollbackSQL. */
export type RollbackPreviewItem = {
  rollback: TicketExecutionRollback
  original_sql: string
}

export type RollbackSQLPreview = { rollback_sql: string; truncated: boolean; total_bytes: number }

type ListTicketsParams = {
  /** Tickets in any of these statuses; none means every status. */
  statuses?: TicketStatus[]
  type?: TicketType
  keyword?: string
  ticketNo?: string
  title?: string
  submitter?: string
  dbConnection?: string
  database?: string
  from?: string
  to?: string
  limit?: number
  offset?: number
}

export async function listTickets(params: ListTicketsParams = {}) {
  const query = new URLSearchParams()
  if (params.statuses?.length) {
    query.set('status', params.statuses.join(','))
  }
  if (params.type) {
    query.set('type', params.type)
  }
  if (params.keyword?.trim()) {
    query.set('q', params.keyword.trim())
  }
  if (params.ticketNo?.trim()) {
    query.set('ticket_no', params.ticketNo.trim())
  }
  if (params.title?.trim()) {
    query.set('title', params.title.trim())
  }
  if (params.submitter?.trim()) {
    query.set('submitter', params.submitter.trim())
  }
  if (params.dbConnection?.trim()) {
    query.set('db_connection', params.dbConnection.trim())
  }
  if (params.database?.trim()) {
    query.set('database', params.database.trim())
  }
  if (params.from) {
    query.set('from', params.from)
  }
  if (params.to) {
    query.set('to', params.to)
  }
  if (params.limit != null) {
    query.set('limit', String(params.limit))
  }
  if (params.offset != null) {
    query.set('offset', String(params.offset))
  }

  const path = query.size > 0 ? `/tickets?${query.toString()}` : '/tickets'
  const response = await apiClient.get<TicketsResponse>(path)

  return {
    ...response,
    tickets: Array.isArray(response.tickets) ? response.tickets : [],
    total: typeof response.total === 'number' ? response.total : 0,
  }
}

export async function getTicket(id: string): Promise<TicketDetail> {
  return apiClient.get<TicketDetail>(`/tickets/${id}`).then((response) => ({
    ...response,
    executions: Array.isArray(response.executions) ? response.executions : [],
    execution_plan: Array.isArray(response.execution_plan) ? response.execution_plan : [],
    online_ddl_runs: Array.isArray(response.online_ddl_runs) ? response.online_ddl_runs : [],
    online_ddl_modes: response.online_ddl_modes ?? {
      'gh-ost': { enabled: false },
      'pt-osc': { enabled: false },
    },
    execution_rollbacks: Array.isArray(response.execution_rollbacks) ? response.execution_rollbacks : [],
    review_results: Array.isArray(response.review_results) ? response.review_results : [],
    activity_logs: Array.isArray(response.activity_logs) ? response.activity_logs : [],
    scopes: Array.isArray(response.scopes) ? response.scopes : [],
    query_access_items: Array.isArray(response.query_access_items) ? response.query_access_items as QueryAccessTicketItem[] : [],
    export_request: response.export_request ?? null,
    workflow_participants: {
      reviewers: Array.isArray(response.workflow_participants?.reviewers) ? response.workflow_participants.reviewers : [],
      executors: Array.isArray(response.workflow_participants?.executors) ? response.workflow_participants.executors : [],
    },
    workflow_resolution: response.workflow_resolution ?? null,
    workflow_resolution_trace: response.workflow_resolution_trace ?? null,
  }))
}

export async function reviewTicketSQL(payload: ReviewTicketPayload) {
  return apiClient.post<ReviewTicketResponse>('/tickets/review', payload).then((response) => ({
    ...response,
    results: Array.isArray(response.results) ? response.results : [],
  }))
}

export async function createTicket(payload: CreateTicketPayload) {
  return apiClient.post<Ticket>('/tickets', payload)
}

export function previewChangePlan(payload: ChangePlanPayload, signal?: AbortSignal) {
  return apiClient.post<ChangePlanPreview>('/change-plans/preview', payload, { signal })
}

export function createChangePlan(payload: ChangePlanPayload) {
  return apiClient.post<ChangePlan>('/change-plans', payload)
}

export function submitChangePlan(id: number, previewHash: string) {
  return apiClient.post<ChangePlan>(`/change-plans/${id}/submit`, { preview_hash: previewHash })
}

export function getChangePlan(id: string, signal?: AbortSignal) {
  return apiClient.get<ChangePlan>(`/change-plans/${id}`, { signal })
}

export function getChangePlanContinuation(id: string, signal?: AbortSignal) {
  return apiClient.get<ChangePlanContinuation>(`/change-plans/${id}/continuation`, { signal })
}

export function withdrawChangePlan(id: string) {
  return apiClient.post<ChangePlan>(`/change-plans/${id}/withdraw`)
}

export function retryChangePlan(id: string) {
  return apiClient.post<ChangePlan>(`/change-plans/${id}/retry`)
}

export type ChangePlanListParams = {
  planNo?: string; title?: string; submitter?: string; status?: ChangePlan['status']; from?: string; to?: string; limit?: number; offset?: number
}

export async function listChangePlans(params: ChangePlanListParams = {}) {
  const query = new URLSearchParams()
  if (params.planNo?.trim()) query.set('plan_no', params.planNo.trim())
  if (params.title?.trim()) query.set('title', params.title.trim())
  if (params.submitter?.trim()) query.set('submitter', params.submitter.trim())
  if (params.status) query.set('status', params.status)
  if (params.from) query.set('from', params.from)
  if (params.to) query.set('to', params.to)
  query.set('limit', String(params.limit ?? 20))
  query.set('offset', String(params.offset ?? 0))
  const response = await apiClient.get<{ items: ChangePlan[]; total: number; limit: number; offset: number }>(`/change-plans?${query.toString()}`)
  return {
    ...response,
    items: Array.isArray(response.items) ? response.items : [],
  }
}

export async function approveTicket(ticketRef: string | number, comment?: string) {
  return apiClient.post<Ticket>(`/tickets/${ticketRef}/approve`, {
    comment: comment?.trim() ? comment : null,
  })
}

export async function rejectTicket(ticketRef: string | number, reason: string) {
  return apiClient.post<Ticket>(`/tickets/${ticketRef}/reject`, {
    reason,
  })
}

export async function withdrawTicket(ticketRef: string | number, reason?: string) {
  return apiClient.post<Ticket>(`/tickets/${ticketRef}/withdraw`, {
    reason: reason?.trim() ? reason.trim() : null,
  })
}

export async function executeTicket(ticketRef: string | number, comment?: string, dmlExecutionMode?: DMLExecutionMode) {
  return apiClient.post<Ticket>(`/tickets/${ticketRef}/execute`, {
    comment: comment?.trim() ? comment.trim() : null,
    ...(dmlExecutionMode ? { dml_execution_mode: dmlExecutionMode } : {}),
  })
}

export async function executeTicketStatement(ticketRef: string | number, executionID: number, mode: 'native' | OnlineDDLMode = 'native', parameters?: OnlineDDLParameters) {
  return apiClient.post<Ticket>(`/tickets/${ticketRef}/executions/${executionID}/execute`, mode === 'native' ? undefined : { mode, parameters })
}

// Stores the mode (and, for gh-ost / pt-osc, the parameters) an executor picked for one statement. The item
// then waits for confirmation again. version guards against overwriting someone else's change.
export async function updateExecutionPlanItem(ticketRef: string | number, executionID: number, input: { mode: 'native' | OnlineDDLMode; parameters?: OnlineDDLParameters; preset?: string; version: number }) {
  return apiClient.put<{ items: ExecutionPlanItem[] }>(`/tickets/${ticketRef}/execution-plan/items/${executionID}`, input)
}

// Confirms every plan item that waits for confirmation. External tool items are dry-run later, when their
// turn comes during execution.
export async function confirmExecutionPlan(ticketRef: string | number) {
  return apiClient.post<{ items: ExecutionPlanItem[]; skipped_execution_ids?: number[]; message?: string }>(`/tickets/${ticketRef}/execution-plan/confirm`, {})
}

// Retries a statement whose dry-run failed (it was never sent to the database). The dry-run runs again first;
// a ticket run by plan then continues with the remaining statements.
export async function retryTicketStatement(ticketRef: string | number, executionID: number) {
  return apiClient.post<Ticket>(`/tickets/${ticketRef}/executions/${executionID}/retry`)
}

// Re-runs a native DDL statement that failed only on lock_wait_timeout (MDL not acquired, no change made).
export async function retryTicketStatementLockWait(ticketRef: string | number, executionID: number) {
  return apiClient.post<Ticket>(`/tickets/${ticketRef}/executions/${executionID}/retry-lock-wait`)
}

// Advisory pre-flight check before native DDL: MDL holders on the target tables and long transactions.
// Without executionID it covers every pending statement (full-ticket execution).
export async function precheckTicketDDL(ticketRef: string | number, executionID?: number) {
  return apiClient.post<DDLPrecheckResult>(`/tickets/${ticketRef}/ddl-precheck`, executionID ? { execution_id: executionID } : {})
}

export async function warmUpTicketDDLStats(ticketRef: string | number, executionID?: number) {
  return apiClient.post<DDLStatsWarmupResult>(`/tickets/${ticketRef}/ddl-stats-warmup`, executionID ? { execution_id: executionID } : {})
}

export async function stopTicketStatement(ticketRef: string | number, executionID: number) {
  return apiClient.post<void>(`/tickets/${ticketRef}/executions/${executionID}/stop`)
}

// Read-only probe: gh-ost needs binlog on in ROW format on the target cluster.
export function getOnlineDDLReadiness(ticketRef: string | number) {
  return apiClient.get<{ checked: boolean; ghost_binlog_ready: boolean; ptosc_trigger_ready?: boolean }>(`/tickets/${ticketRef}/online-ddl/readiness`)
}

export function dryRunOnlineDDL(ticketRef: string | number, executionID: number, mode: OnlineDDLMode, parameters: OnlineDDLParameters) {
  return apiClient.post<{ success: boolean; stdout?: string; stderr?: string; output_truncated: boolean; error_code?: string }>(`/tickets/${ticketRef}/online-ddl/dry-run`, {
    execution_id: executionID,
    mode,
    parameters,
  })
}

export function getOnlineDDLRun(ticketRef: string | number, executionID: number, signal?: AbortSignal) {
  return apiClient.get<OnlineDDLRun>(`/tickets/${ticketRef}/executions/${executionID}/online-ddl`, { signal })
}

export function controlOnlineDDL(ticketRef: string | number, executionID: number, action: 'pause' | 'resume' | 'cancel', version: number) {
  return apiClient.post<OnlineDDLRun>(`/tickets/${ticketRef}/executions/${executionID}/online-ddl/${action}`, { version })
}

export function tuneOnlineDDL(ticketRef: string | number, executionID: number, version: number, parameters: Record<string, number>) {
  return apiClient.patch<OnlineDDLRun>(`/tickets/${ticketRef}/executions/${executionID}/online-ddl/runtime-parameters`, { version, parameters })
}

export type TicketProgress = {
  status: TicketDetail['ticket']['status']
  updated_at: string
  /** Execution rows without their SQL text (sql_stmt is empty). */
  executions: TicketDetail['executions']
  execution_rollbacks: TicketDetail['execution_rollbacks']
}

/** What changes while a ticket executes. Far smaller than the full detail, which repeats every statement's SQL. */
export async function getTicketProgress(ticketRef: string | number): Promise<TicketProgress> {
  const response = await apiClient.get<TicketProgress>(`/tickets/${ticketRef}/progress`)
  return {
    ...response,
    executions: Array.isArray(response.executions) ? response.executions : [],
    execution_rollbacks: Array.isArray(response.execution_rollbacks) ? response.execution_rollbacks : [],
  }
}

export async function previewRollbackTicket(ticketRef: string | number) {
  return apiClient.get<{ items: RollbackPreviewItem[]; max_ticket_sql_bytes?: number }>(`/tickets/${ticketRef}/rollbacks/preview`).then((response) => ({
    items: Array.isArray(response.items) ? response.items : [],
    // How much rollback SQL one ticket can hold; 0 when the server does not say.
    max_ticket_sql_bytes: typeof response.max_ticket_sql_bytes === 'number' ? response.max_ticket_sql_bytes : 0,
  }))
}

/** The rollback SQL of one statement; long SQL comes back cut (truncated) with its full size. */
export function getRollbackSQL(ticketRef: string | number, rollbackID: number) {
  return apiClient.get<RollbackSQLPreview>(`/tickets/${ticketRef}/rollbacks/${rollbackID}/sql`)
}

export async function createRollbackTicket(ticketRef: string | number, rollbackIDs: number[]) {
  return apiClient.post<{ ticket: Ticket }>(`/tickets/${ticketRef}/rollbacks/create-ticket`, {
    rollback_ids: rollbackIDs,
  })
}

export async function revokeTicket(ticketRef: string | number) {
  return apiClient.post<Ticket>(`/tickets/${ticketRef}/revoke`)
}

export async function retryWorkflowResolution(ticketRef: string | number) {
  return apiClient.post<{ ticket: Ticket }>(`/tickets/${ticketRef}/retry-workflow-resolution`)
}

export async function listConnections() {
  const response = await apiClient.get<DBConnectionsResponse>('/tickets/connections')

  return {
    ...response,
    connections: Array.isArray(response.connections) ? response.connections : [],
  }
}

export async function listTicketDatabases(connectionID: number) {
  const response = await apiClient.get<TicketDatabasesResponse>(`/tickets/connections/${connectionID}/databases`)

  return {
    ...response,
    databases: Array.isArray(response.databases) ? response.databases : [],
  }
}

export async function downloadTicketExport(path: string) {
  const response = await apiClient.download(path)
  const blob = await response.blob()
  const objectURL = URL.createObjectURL(blob)
  const anchor = document.createElement('a')
  const contentDisposition = response.headers.get('content-disposition')
  const filename = getDownloadFilename(contentDisposition) ?? 'export.csv'

  anchor.href = objectURL
  anchor.download = filename
  document.body.appendChild(anchor)
  anchor.click()
  document.body.removeChild(anchor)
  URL.revokeObjectURL(objectURL)
}

function getDownloadFilename(contentDisposition: string | null) {
  if (!contentDisposition) {
    return null
  }

  const utf8Match = contentDisposition.match(/filename\*=UTF-8''([^;]+)/i)
  if (utf8Match?.[1]) {
    return decodeURIComponent(utf8Match[1])
  }

  const basicMatch = contentDisposition.match(/filename="?([^"]+)"?/i)
  return basicMatch?.[1] ?? null
}
