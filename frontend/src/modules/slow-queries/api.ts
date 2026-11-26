import { apiClient } from '@/shared/api/client'

export type SlowQueryDisplayStatus = 'new' | 'untriaged' | 'optimizing' | 'known' | 'mute_expired' | 'resolved' | 'regressed'
export type SlowQueryStatus = 'new' | 'optimizing' | 'known' | 'resolved' | 'regressed'
// regressed is only set by the collector Lambda, so the UI never offers it.
export type SlowQueryEditableStatus = Exclude<SlowQueryStatus, 'regressed'>
export type SlowQuerySortKey = 'total_sec' | 'cnt' | 'avg_sec' | 'max_sec' | 'last_seen'

export const SLOW_QUERY_DISPLAY_STATUSES: SlowQueryDisplayStatus[] = ['new', 'untriaged', 'optimizing', 'known', 'mute_expired', 'resolved', 'regressed']
export const SLOW_QUERY_EDITABLE_STATUSES: SlowQueryEditableStatus[] = ['new', 'optimizing', 'known', 'resolved']

export type SlowQueryWindow = { from: string; to: string }
export type SlowQuerySummary = { counts: Record<SlowQueryDisplayStatus, number>; total_cnt: number; total_sec: number }
export type SlowQueryTrendPoint = { bucket_hour: string; display_status: SlowQueryDisplayStatus; cnt: number; total_sec: number }
export type SlowQueryDailyNewPoint = { day: string; count: number }
export type SlowQueryPatternTrendPoint = { bucket_hour: string; cnt: number; total_sec: number; max_sec: number }
export type SlowQueryPattern = {
  pattern_hash: string
  engine: string
  status: SlowQueryStatus
  display_status: SlowQueryDisplayStatus
  owner: string
  ticket_url: string
  note: string
  mute_until: string | null
  resolved_at: string | null
  first_seen: string
  last_seen: string
  clusters: string[]
  users: string[]
  cnt: number
  total_sec: number
  avg_sec: number
  max_sec: number
  active_hours: number
  persistence_pct: number
  query_preview: string
}
export type SlowQueryPatternDetail = SlowQueryPattern & {
  query_pattern: string
  sample_query: string
  status_updated_at: string | null
  status_updated_by: string
}
export type SlowQueryPatternFilters = {
  status?: SlowQueryDisplayStatus[]
  cluster?: string
  q?: string
  sort?: SlowQuerySortKey
  limit?: number
  offset?: number
}
export type SlowQueryPatternUpdate = {
  status: SlowQueryEditableStatus
  owner: string
  ticket_url: string
  note: string
  mute_until: string | null
}

const base = '/dba-tools/slow-queries'

function query(window: SlowQueryWindow, extra: Record<string, string | number | undefined> = {}) {
  const params = new URLSearchParams({ from: window.from, to: window.to })
  Object.entries(extra).forEach(([key, value]) => {
    if (value !== undefined && value !== '') params.set(key, String(value))
  })
  return params.toString()
}

export function getSlowQueryStatus(signal?: AbortSignal) {
  return apiClient.get<{ enabled: boolean }>(`${base}/status`, { signal })
}

export function getSlowQuerySummary(window: SlowQueryWindow, signal?: AbortSignal) {
  return apiClient.get<SlowQuerySummary>(`${base}/summary?${query(window)}`, { signal })
}

export async function getSlowQueryTrend(window: SlowQueryWindow, signal?: AbortSignal) {
  const response = await apiClient.get<{ items: SlowQueryTrendPoint[] | null }>(`${base}/trend?${query(window)}`, { signal })
  return response.items ?? []
}

export async function getSlowQueryDailyNew(window: SlowQueryWindow, signal?: AbortSignal) {
  const response = await apiClient.get<{ items: SlowQueryDailyNewPoint[] | null }>(`${base}/daily-new?${query(window)}`, { signal })
  return response.items ?? []
}

export async function listSlowQueryClusters(window: SlowQueryWindow, signal?: AbortSignal) {
  const response = await apiClient.get<{ items: string[] | null }>(`${base}/clusters?${query(window)}`, { signal })
  return response.items ?? []
}

export async function listSlowQueryPatterns(window: SlowQueryWindow, filters: SlowQueryPatternFilters, signal?: AbortSignal) {
  const response = await apiClient.get<{ total: number; items: SlowQueryPattern[] | null }>(`${base}/patterns?${query(window, {
    status: filters.status?.length ? filters.status.join(',') : undefined,
    cluster: filters.cluster,
    q: filters.q?.trim(),
    sort: filters.sort,
    limit: filters.limit,
    offset: filters.offset,
  })}`, { signal })
  return { total: response.total, items: response.items ?? [] }
}

export function getSlowQueryPattern(hash: string, window: SlowQueryWindow, signal?: AbortSignal) {
  return apiClient.get<SlowQueryPatternDetail>(`${base}/patterns/${encodeURIComponent(hash)}?${query(window)}`, { signal })
}

export async function getSlowQueryPatternTrend(hash: string, window: SlowQueryWindow, signal?: AbortSignal) {
  const response = await apiClient.get<{ items: SlowQueryPatternTrendPoint[] | null }>(`${base}/patterns/${encodeURIComponent(hash)}/trend?${query(window)}`, { signal })
  return response.items ?? []
}

export function updateSlowQueryPattern(hash: string, body: SlowQueryPatternUpdate) {
  return apiClient.patch<SlowQueryPatternDetail>(`${base}/patterns/${encodeURIComponent(hash)}`, body)
}

// Slow query governance jobs (docs/specs/active/20261126-slow-query-governance-migration-spec.md).
export type SlowQueryJobSettings = {
  enabled: boolean
  rollup_enabled: boolean
  daily_digest_enabled: boolean
  weekly_digest_enabled: boolean
  daily_chat_id: string
  weekly_chat_id: string
  excluded_users: string[]
  excluded_clusters: string[]
  grafana_datasource_uid: string
}
export type SlowQueryJobSettingsInput = Omit<SlowQueryJobSettings, 'enabled'>
export type SlowQueryRollupResult = { from: string; to: string; patterns_affected: number; hourly_affected: number; regressed: string[] | null }
export type SlowQueryDigestResult = {
  from: string
  to: string
  chat_id?: string
  message_id?: string
  total_count: number
  regressed: number
  new: number
  untriaged: number
  mute_expired: number
  optimizing: number
  known: number
}
export type SlowQueryDigestKind = 'daily' | 'weekly'
export type SlowQueryJobRun = {
  id: number
  job: string
  period_key: string
  status: 'running' | 'success' | 'failed'
  triggered_by: string
  started_at: string
  finished_at: string | null
  // rollup runs store SlowQueryRollupResult, digest runs SlowQueryDigestResult
  result: SlowQueryRollupResult | SlowQueryDigestResult | null
  error_message: string | null
}

export function getSlowQueryJobSettings(signal?: AbortSignal) {
  return apiClient.get<SlowQueryJobSettings>('/settings/slow-query', { signal })
}

export function updateSlowQueryJobSettings(settings: SlowQueryJobSettingsInput) {
  return apiClient.put<SlowQueryJobSettings>('/settings/slow-query', settings)
}

export async function listSlowQueryJobRuns(jobs: string[], limit: number, signal?: AbortSignal) {
  const params = new URLSearchParams({ job: jobs.join(','), limit: String(limit) })
  const response = await apiClient.get<{ items: SlowQueryJobRun[] | null }>(`${base}/jobs/runs?${params}`, { signal })
  return response.items ?? []
}

export function triggerSlowQueryRollup() {
  return apiClient.post<{ run_id: number }>(`${base}/jobs/rollup`)
}

export function previewSlowQueryDigest(kind: SlowQueryDigestKind) {
  return apiClient.get<{ card: { body?: { elements?: unknown[] } }; result: SlowQueryDigestResult }>(`${base}/jobs/digest/${kind}/preview`)
}

export function sendSlowQueryDigest(kind: SlowQueryDigestKind, force = false) {
  return apiClient.post<{ run_id: number }>(`${base}/jobs/digest/${kind}/send`, { force })
}
