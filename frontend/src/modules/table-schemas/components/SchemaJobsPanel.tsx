import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { Ban, ChevronRight, Loader2, RefreshCw, RotateCcw } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { ApiError } from '@/shared/api/client'
import { formatDateTime } from '@/shared/lib/format'
import { ConfirmDialog } from '@/shared/ui/ConfirmDialog'
import { Pagination } from '@/shared/ui/Pagination'
import { i18n } from '@/shared/i18n/i18n'
import { MAESTRO_REALTIME_EVENT, type MaestroRealtimeEvent } from '@/shared/realtime/events'
import { cancelTableSchemaJob, getTableSchemaJob, listTableSchemaJobs, retryTableSchemaJob, type TableSchemaJob, type TableSchemaJobItem } from '@/modules/table-schemas/api'
import { DataTable, DataTableBody, DataTableCell, DataTableHead, DataTableHeaderCell, DataTableRow } from '@/shared/ui/DataTable'

const PAGE_SIZE = 20
const active = new Set(['queued', 'running', 'cancel_requested'])
const retryable = new Set(['failed', 'cancelled', 'interrupted'])
type Pending = { action: 'cancel' | 'retry'; job: TableSchemaJob }

export function SchemaJobsPanel({ canSync, refreshKey, connections, onError, onNotice }: { canSync: boolean; refreshKey: number; connections: Array<{ id: number; name: string }>; onError: (message: string) => void; onNotice: (message: string) => void }) {
  // A connection the viewer can no longer see (deleted, or out of scope) keeps its number.
  const connectionName = (id: number) => connections.find((item) => item.id === id)?.name ?? `#${id}`
  const { t } = useTranslation()
  const [jobs, setJobs] = useState<TableSchemaJob[]>([])
  const [total, setTotal] = useState(0)
  const [offset, setOffset] = useState(0)
  const [loading, setLoading] = useState(true)
  const [detail, setDetail] = useState<{ job: TableSchemaJob; items: TableSchemaJobItem[] } | null>(null)
  const [detailLoading, setDetailLoading] = useState(false)
  const [pending, setPending] = useState<Pending | null>(null)
  const [acting, setActing] = useState(false)
  const detailRequest = useRef<AbortController | null>(null)
  const listRequest = useRef<AbortController | null>(null)

  const loadJobs = useCallback(async (silent = false) => {
	listRequest.current?.abort(); const controller = new AbortController(); listRequest.current = controller
    if (!silent) setLoading(true)
	try { const result = await listTableSchemaJobs(PAGE_SIZE, offset, controller.signal); if (!controller.signal.aborted) { setJobs(result.items); setTotal(result.total) } }
	catch (cause) { if (!silent && !controller.signal.aborted) onError(errorMessage(cause, i18n.t('tableSchemasPage.jobs.errors.load'))) }
	finally { if (!silent && !controller.signal.aborted) setLoading(false) }
  }, [offset, onError])

  useEffect(() => { void loadJobs() }, [loadJobs, refreshKey])
  // The server pushes table_schema.sync_job.updated over SSE when a job is
  // queued, finishes a table or ends; a reconnect ("ready") may have missed some.
  const detailID = detail?.job.id
  useEffect(() => {
    const handleRealtime = (event: Event) => {
      const message = (event as CustomEvent<MaestroRealtimeEvent>).detail
      if (message?.event !== 'table_schema.sync_job.updated' && message?.event !== 'ready') return
      void loadJobs(true)
      const changed = message.event === 'ready' ? detailID : (message.data as { job_id?: number } | null)?.job_id
      if (detailID && changed === detailID) void openDetail(detailID, true)
    }
    window.addEventListener(MAESTRO_REALTIME_EVENT, handleRealtime)
    return () => window.removeEventListener(MAESTRO_REALTIME_EVENT, handleRealtime)
  })
  useEffect(() => () => { detailRequest.current?.abort(); listRequest.current?.abort() }, [])

  async function openDetail(id: number, silent = false) {
    detailRequest.current?.abort(); const controller = new AbortController(); detailRequest.current = controller
    if (!silent) setDetailLoading(true)
    try { const result = await getTableSchemaJob(id, controller.signal); if (!controller.signal.aborted) setDetail(result) }
    catch (cause) { if (!controller.signal.aborted && !silent) onError(errorMessage(cause, t('tableSchemasPage.jobs.errors.detail'))) }
    finally { if (!controller.signal.aborted && !silent) setDetailLoading(false) }
  }
  async function runAction() {
    if (!pending) return
    setActing(true)
    try {
      if (pending.action === 'cancel') await cancelTableSchemaJob(pending.job.id)
      else await retryTableSchemaJob(pending.job.id)
      onNotice(pending.action === 'cancel' ? t('tableSchemasPage.jobs.notices.cancel', { id: pending.job.id }) : t('tableSchemasPage.jobs.notices.retry', { id: pending.job.id }))
      setPending(null); setDetail(null); if (pending.action === 'retry') setOffset(0); await loadJobs(true)
    } catch (cause) { onError(errorMessage(cause, t(`tableSchemasPage.jobs.errors.${pending.action}`))); setPending(null) }
    finally { setActing(false) }
  }

  return <>
    <section className="overflow-hidden rounded-lg border border-border bg-panel">
      <header className="flex items-center justify-between gap-3 border-b border-border px-4 py-3"><div><h2 className="text-[15px] font-semibold text-ink">{t('tableSchemasPage.jobs.title')}</h2><p className="text-[12px] text-muted">{t('tableSchemasPage.jobs.count', { count: total })}</p></div><button type="button" aria-label={t('tableSchemasPage.jobs.refresh')} title={t('tableSchemasPage.jobs.refresh')} onClick={() => void loadJobs()} className="grid h-9 w-9 place-items-center rounded-lg border border-border text-muted hover:text-ink"><RefreshCw className={loading ? 'h-4 w-4 animate-spin' : 'h-4 w-4'} /></button></header>
      <div className="overflow-x-auto"><DataTable className="w-full min-w-[900px]"><DataTableHead><tr>{(['job', 'source', 'target', 'progress', 'status', 'created', 'actions'] as const).map((label) => <DataTableHeaderCell key={label}>{t(`tableSchemasPage.jobs.columns.${label}`)}</DataTableHeaderCell>)}</tr></DataTableHead><DataTableBody>{jobs.map((job) => <DataTableRow key={job.id}><DataTableCell className="font-mono text-ink">#{job.id}</DataTableCell><DataTableCell>{connectionName(job.source_connection_id)} / {job.source_database}</DataTableCell><DataTableCell>{connectionName(job.target_connection_id)} / {job.target_database}</DataTableCell><DataTableCell>{job.created_count}/{job.table_count}{job.failed_count ? ` · ${t('tableSchemasPage.jobs.failed', { count: job.failed_count })}` : ''}</DataTableCell><DataTableCell><JobStatus status={job.status} />{job.error_code ? <p className="mt-1 text-danger">{job.error_code}</p> : null}</DataTableCell><DataTableCell className="whitespace-nowrap text-muted">{formatDateTime(job.created_at, true)}</DataTableCell><DataTableCell><div className="flex gap-1.5"><IconButton label={t('tableSchemasPage.jobs.view', { id: job.id })} onClick={() => void openDetail(job.id)}><ChevronRight className="h-4 w-4" /></IconButton>{canSync && active.has(job.status) ? <IconButton label={t('tableSchemasPage.jobs.cancel', { id: job.id })} onClick={() => setPending({ action: 'cancel', job })}><Ban className="h-4 w-4" /></IconButton> : null}{canSync && retryable.has(job.status) ? <IconButton label={t('tableSchemasPage.jobs.retry', { id: job.id })} onClick={() => setPending({ action: 'retry', job })}><RotateCcw className="h-4 w-4" /></IconButton> : null}</div></DataTableCell></DataTableRow>)}</DataTableBody></DataTable>{!loading && jobs.length === 0 ? <p className="px-4 py-10 text-center text-[13px] text-muted">{t('tableSchemasPage.jobs.empty')}</p> : null}</div>
      <div className="border-t border-border px-4 py-3"><Pagination offset={offset} pageSize={PAGE_SIZE} count={jobs.length} total={total} onChange={setOffset} /></div>
    </section>
    {detailLoading ? <section className="rounded-lg border border-border bg-panel p-6 text-center text-sm text-muted"><Loader2 className="mx-auto mb-2 h-4 w-4 animate-spin" />{t('tableSchemasPage.jobs.loadingDetail')}</section> : null}
    {detail ? <section className="overflow-hidden rounded-lg border border-border bg-panel"><header className="border-b border-border px-4 py-3"><h2 className="text-[15px] font-semibold text-ink">{t('tableSchemasPage.jobs.title')} #{detail.job.id}</h2><p className="text-[12px] text-muted">{detail.job.source_database} → {detail.job.target_database}</p></header><div className="overflow-x-auto"><DataTable className="w-full min-w-[620px]"><DataTableHead><tr>{(['order', 'table', 'status', 'duration', 'error'] as const).map((label) => <DataTableHeaderCell key={label}>{t(`tableSchemasPage.jobs.detailColumns.${label}`)}</DataTableHeaderCell>)}</tr></DataTableHead><DataTableBody>{detail.items.map((item) => <DataTableRow key={item.id}><DataTableCell>{item.dependency_order + 1}</DataTableCell><DataTableCell className="font-mono text-ink">{item.table_name}</DataTableCell><DataTableCell><JobStatus status={item.status} /></DataTableCell><DataTableCell>{item.duration_ms == null ? '—' : `${item.duration_ms} ms`}</DataTableCell><DataTableCell className="text-danger">{item.error_code ?? '—'}</DataTableCell></DataTableRow>)}</DataTableBody></DataTable></div></section> : null}
    <ConfirmDialog open={pending !== null} title={pending?.action === 'cancel' ? t('tableSchemasPage.jobs.dialog.cancelTitle') : t('tableSchemasPage.jobs.dialog.retryTitle')} description={pending?.action === 'cancel' ? t('tableSchemasPage.jobs.dialog.cancelDescription') : t('tableSchemasPage.jobs.dialog.retryDescription')} confirmLabel={pending?.action === 'cancel' ? t('tableSchemasPage.jobs.dialog.requestCancel') : t('tableSchemasPage.jobs.dialog.retry')} tone={pending?.action === 'cancel' ? 'danger' : 'default'} loading={acting} onCancel={() => setPending(null)} onConfirm={() => void runAction()} />
  </>
}

function JobStatus({ status }: { status: string }) { const { t } = useTranslation(); const tone = status === 'completed' || status === 'created' ? 'text-success border-success/30 bg-success/10' : status === 'failed' ? 'text-danger border-danger/30 bg-danger/10' : status === 'running' || status === 'queued' || status === 'pending' ? 'text-warning border-warning/30 bg-warning/10' : 'text-muted border-border bg-panel-soft'; return <span className={`inline-flex rounded-full border px-2 py-0.5 text-[10px] font-semibold ${tone}`}>{t(`tableSchemasPage.jobs.status.${status}`, { defaultValue: status.replace(/_/g, ' ') })}</span> }
function IconButton({ label, onClick, children }: { label: string; onClick: () => void; children: ReactNode }) { return <button type="button" aria-label={label} title={label} onClick={onClick} className="grid h-8 w-8 place-items-center rounded-md border border-border text-muted hover:text-ink">{children}</button> }
function errorMessage(cause: unknown, fallback: string) { return cause instanceof ApiError || cause instanceof Error ? cause.message : fallback }
