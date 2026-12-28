import { apiClient } from '@/shared/api/client'

export type PartitionPolicyRun = {
  id: number
  policy_id: number
  /** Which part of the check this is: creating partitions ahead, or dropping the ones past the retention. */
  action?: 'create' | 'drop'
  trigger_kind: 'schedule' | 'manual'
  actor_name?: string | null
  outcome: 'no_action' | 'executed' | 'blocked' | 'failed' | 'awaiting_confirmation'
  reason_code?: string | null
  message?: string | null
  sql_text?: string | null
  started_at: string
  finished_at: string
}

export type PartitionPolicy = {
  id: number
  db_connection_id: number
  connection_name: string
  connection_deleted_at?: string | null
  database_name: string
  table_name: string
  enabled: boolean
  key_kind: 'time' | 'auto_increment'
  lead_value: number
  create_count: number
  run_hour: number
  retention_mode: 'none' | 'drop' | 'exchange'
  /** For exchange: where the archive tables go; empty is the table's own database. */
  archive_database: string
  retention_value: number
  retention_unit: 'days' | 'partitions'
  /** false: partitions past the retention wait for a DBA to confirm the drop. */
  retention_auto: boolean
  last_checked_on?: string | null
  updated_by_name: string
  created_at: string
  updated_at: string
  last_run?: PartitionPolicyRun | null
  last_drop_run?: PartitionPolicyRun | null
}

export type PartitionRetentionDecision = {
  action: 'off' | 'none' | 'drop' | 'blocked'
  mode?: 'drop' | 'exchange'
  archive_database?: string
  /** What a blocked reason is about, e.g. the tables that are in the way. */
  detail?: string
  reason_code?: string
  sql?: string
  /** rows is MySQL's estimate. */
  partitions: Array<{ name: string; bound: string; rows: number; archive_table?: string; resumes?: boolean }>
  closed: number
  kept: number
  /** The partition that passes the retention next; at (a time) or at_id (an AUTO_INCREMENT value) when known. */
  next?: { name: string; bound: string; at?: string | null; at_id?: string }
}

export type PartitionRetentionInput = {
  retention_mode: 'none' | 'drop' | 'exchange'
  /** For exchange: where the archive tables go; empty is the table's own database. */
  archive_database: string
  retention_value: number
  retention_unit: 'days' | 'partitions'
  retention_auto: boolean
}

export type PartitionPolicyDecision = {
  action: 'none' | 'create' | 'blocked'
  kind: string
  reason_code?: string
  statement?: 'add' | 'reorganize'
  sql?: string
  partitions: Array<{ name: string; bound: string }>
  interval?: string
  last_bound?: string
  last_bound_at?: string | null
  remaining_days?: number | null
  current_value?: number | null
  remaining_values?: number | null
  has_maxvalue: boolean
  maxvalue_partition?: string
  name_inferred: boolean
}

export type PartitionPolicyPreview = { decision: PartitionPolicyDecision; retention?: PartitionRetentionDecision; can_save: boolean; blocked_message?: string }

export type PartitionPolicyInput = PartitionRetentionInput & {
  db_connection_id: number
  database_name: string
  table_name: string
  enabled: boolean
  lead_value: number
  create_count: number
  run_hour: number
}

const BASE = '/dba-tools/partition-policies'

export function listPartitionPolicies() {
  return apiClient.get<{ items: PartitionPolicy[] }>(`${BASE}/`).then((response) => response.items ?? [])
}

export function previewPartitionPolicy(input: Omit<PartitionPolicyInput, 'enabled' | 'run_hour'>) {
  return apiClient.post<PartitionPolicyPreview>(`${BASE}/preview`, input)
}

export function createPartitionPolicy(input: PartitionPolicyInput) {
  return apiClient.post<PartitionPolicy>(`${BASE}/`, input)
}

export function updatePartitionPolicy(id: number, input: Omit<PartitionPolicyInput, 'db_connection_id' | 'database_name' | 'table_name'>) {
  return apiClient.put<PartitionPolicy>(`${BASE}/${id}`, input)
}

export function deletePartitionPolicy(id: number) {
  return apiClient.delete<void>(`${BASE}/${id}`)
}

export function runPartitionPolicy(id: number) {
  return apiClient.post<PartitionPolicyRun & { drop_run?: PartitionPolicyRun }>(`${BASE}/${id}/run`)
}

/** Confirms the drop of the partitions past the retention: exactly the names shown in the preview. */
export function dropExpiredPartitions(id: number, partitions: string[]) {
  return apiClient.post<PartitionPolicyRun>(`${BASE}/${id}/drop-expired`, { partitions })
}

export function listPartitionPolicyRuns(id: number) {
  return apiClient.get<{ items: PartitionPolicyRun[] }>(`${BASE}/${id}/runs`).then((response) => response.items ?? [])
}
