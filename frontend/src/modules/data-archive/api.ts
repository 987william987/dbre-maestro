import { apiClient } from '@/shared/api/client'

export type ArchiveMode = 'purge' | 'move_same_instance' | 'move_cross_instance'
export type ArchiveRunStatus = 'queued' | 'running' | 'stop_requested' | 'succeeded' | 'time_limit_reached' | 'stopped' | 'failed' | 'interrupted' | 'skipped'
export type ArchiveConnection = { id: number; name: string }
export type ArchiveIndex = { name: string; unique: boolean; columns: string[] }
export type ArchiveTarget = { connection_id: number; database: string; table: string; index?: string }
export type ArchiveOptions = { limit?: number; sleep_coef?: number; sleep_seconds?: number; progress_every?: number; run_time_minutes?: number }
export type ArchivePreviewRequest = { task_id?: number; mode: ArchiveMode; source: ArchiveTarget; dest?: ArchiveTarget; where: string; options: ArchiveOptions }
export type ArchiveExplain = { key: string; type: string; estimated_rows: number }
export type ArchivePreview = {
  preview_token: string
  expires_at: string
  normalized_where: string
  options: ArchiveOptions
  explain: ArchiveExplain
  estimate: ArchiveExplain
  dry_run_statements: string[]
  warnings: string[]
  source_version: string
  dest_check?: { compatible: boolean; empty: boolean; local_infile: boolean; unique_key: boolean; version: string }
}
export type ArchiveSchedule = { schedule_type: 'once' | 'cron'; cron_expression?: string; timezone?: string }
export type ArchiveTaskRequest = ArchivePreviewRequest & ArchiveSchedule & { name: string; preview_token: string; version?: number }
export type ArchiveTask = {
  id: number
  name: string
  mode: ArchiveMode
  source_connection_id: number
  source_database: string
  source_table: string
  source_index?: string
  dest_connection_id?: number
  dest_database?: string
  dest_table?: string
  where_clause: string
  tool_options: ArchiveOptions
  schedule_type: 'once' | 'cron'
  cron_expression?: string
  timezone: string
  is_active: boolean
  next_run_at?: string
  created_by: number
  updated_by: number
  version: number
  created_at: string
  updated_at: string
}
export type ArchiveRun = {
  // run_no numbers runs within their task (1, 2, ...); id is the table-wide key used in API paths.
  run_no: number
  id: number
  task_id: number
  trigger_type: 'manual' | 'schedule'
  triggered_by?: number
  status: ArchiveRunStatus
  skip_reason?: string
  tool_version?: string
  rows_selected?: number
  rows_inserted?: number
  rows_deleted?: number
  why_quit?: string
  exit_code?: number
  forced_kill: boolean
  error_code?: string
  error_message?: string
  output_head?: string
  output_tail?: string
  queued_at: string
  started_at?: string
  completed_at?: string
}
export type ArchiveRunEvent = { id: number; run_id: number; event_type: 'progress' | 'phase' | 'stop'; rows_processed?: number; message?: string; created_at: string }
export type ArchiveReadiness = { enabled: boolean; tool: { available: boolean; version?: string } }

export const ACTIVE_RUN_STATUSES: ArchiveRunStatus[] = ['queued', 'running', 'stop_requested']

const base = '/dba-tools/data-archive'
const q = encodeURIComponent

export function getArchiveReadiness(signal?: AbortSignal) { return apiClient.get<ArchiveReadiness>(`${base}/readiness`, { signal }) }
export async function listArchiveConnections(signal?: AbortSignal) {
  const response = await apiClient.get<{ items: ArchiveConnection[] }>(`${base}/connections`, { signal })
  return response.items ?? []
}
export async function listArchiveDatabases(connectionID: number, signal?: AbortSignal) {
  const response = await apiClient.get<{ items: string[] }>(`${base}/connections/${connectionID}/databases`, { signal })
  return response.items ?? []
}
export async function listArchiveTables(connectionID: number, database: string, signal?: AbortSignal) {
  const response = await apiClient.get<{ items: string[] }>(`${base}/connections/${connectionID}/tables?database=${q(database)}`, { signal })
  return response.items ?? []
}
export async function listArchiveIndexes(connectionID: number, database: string, table: string, signal?: AbortSignal) {
  const response = await apiClient.get<{ items: ArchiveIndex[] }>(`${base}/connections/${connectionID}/indexes?database=${q(database)}&table=${q(table)}`, { signal })
  return response.items ?? []
}
export function previewArchive(payload: ArchivePreviewRequest, signal?: AbortSignal) { return apiClient.post<ArchivePreview>(`${base}/preview`, payload, { signal }) }
export async function listArchiveTasks(limit: number, offset: number, signal?: AbortSignal) {
  const response = await apiClient.get<{ tasks: ArchiveTask[]; total: number }>(`${base}/tasks?limit=${limit}&offset=${offset}`, { signal })
  return { items: response.tasks ?? [], total: response.total ?? 0 }
}
export function getArchiveTask(id: number, signal?: AbortSignal) { return apiClient.get<{ task: ArchiveTask; runs: ArchiveRun[] }>(`${base}/tasks/${id}`, { signal }) }
export function createArchiveTask(payload: ArchiveTaskRequest) { return apiClient.post<ArchiveTask>(`${base}/tasks`, payload) }
export function updateArchiveTask(id: number, payload: ArchiveTaskRequest) { return apiClient.put<ArchiveTask>(`${base}/tasks/${id}`, payload) }
export function setArchiveTaskActive(task: ArchiveTask, active: boolean) {
  return apiClient.post<ArchiveTask>(`${base}/tasks/${task.id}/${active ? 'activate' : 'deactivate'}`, { version: task.version })
}
export function deleteArchiveTask(task: ArchiveTask) { return apiClient.delete<{ deleted: boolean }>(`${base}/tasks/${task.id}?version=${task.version}`) }
export function startArchiveRun(taskID: number) { return apiClient.post<ArchiveRun>(`${base}/tasks/${taskID}/runs`) }
export function getArchiveRun(id: number, signal?: AbortSignal) { return apiClient.get<ArchiveRun>(`${base}/runs/${id}`, { signal }) }
export async function listArchiveRunEvents(id: number, signal?: AbortSignal) {
  const response = await apiClient.get<{ events: ArchiveRunEvent[] }>(`${base}/runs/${id}/events?limit=1000`, { signal })
  return response.events ?? []
}
export function stopArchiveRun(id: number) { return apiClient.post<ArchiveRun>(`${base}/runs/${id}/stop`) }
