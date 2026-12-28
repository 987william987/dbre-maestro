import { apiClient } from '@/shared/api/client'

export type PartitionPolicyRun = {
  id: number
  policy_id: number
  trigger_kind: 'schedule' | 'manual'
  actor_name?: string | null
  outcome: 'no_action' | 'executed' | 'blocked' | 'failed'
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
  last_checked_on?: string | null
  updated_by_name: string
  created_at: string
  updated_at: string
  last_run?: PartitionPolicyRun | null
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

export type PartitionPolicyPreview = { decision: PartitionPolicyDecision; can_save: boolean; blocked_message?: string }

export type PartitionPolicyInput = {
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

export function updatePartitionPolicy(id: number, input: Pick<PartitionPolicyInput, 'enabled' | 'lead_value' | 'create_count' | 'run_hour'>) {
  return apiClient.put<PartitionPolicy>(`${BASE}/${id}`, input)
}

export function deletePartitionPolicy(id: number) {
  return apiClient.delete<void>(`${BASE}/${id}`)
}

export function runPartitionPolicy(id: number) {
  return apiClient.post<PartitionPolicyRun>(`${BASE}/${id}/run`)
}

export function listPartitionPolicyRuns(id: number) {
  return apiClient.get<{ items: PartitionPolicyRun[] }>(`${BASE}/${id}/runs`).then((response) => response.items ?? [])
}
