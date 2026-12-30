import { useCallback, useEffect, useMemo, useState, type FormEvent, type ReactNode } from 'react'
import { Ban, Database, Download, Eye, FileClock, Loader2, RefreshCw, RotateCcw, Send, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { MAESTRO_REALTIME_EVENT, type MaestroRealtimeEvent } from '@/shared/realtime/events'
import {
  cancelBinlogExport,
  createBinlogExport,
  downloadBinlogArtifact,
  listBinlogDatabases,
  listBinlogExportConnections,
  listBinlogExportJobs,
  listBinlogs,
	previewBinlogArtifact,
	probeBinlogTimestamps,
  listBinlogTables,
  retryBinlogExport,
  type BinlogExportJob,
  type BinlogExportStatus,
  type BinlogFile,
  type CreateBinlogExportPayload,
} from '@/modules/binlog-export/api'
import { ApiError } from '@/shared/api/client'
import { useAuth } from '@/shared/auth/AuthContext'
import { formatDateTime } from '@/shared/lib/format'
import { DropdownSelect } from '@/shared/ui/DropdownSelect'
import { SearchableMultiSelect } from '@/modules/binlog-export/components/SearchableMultiSelect'
import { InlineAlert } from '@/shared/ui/InlineAlert'
import { LoadingBlock } from '@/shared/ui/LoadingBlock'
import { Pagination } from '@/shared/ui/Pagination'
import { i18n } from '@/shared/i18n/i18n'
import { DataTable, DataTableBody, DataTableCell, DataTableHead, DataTableHeaderCell, DataTableRow } from '@/shared/ui/DataTable'

type Draft = {
  connectionID: string
  rangeMode: 'time' | 'position'
  timezone: string
  startTime: string
  endTime: string
  startFile: string
  startPos: string
  endFile: string
  endPos: string
  database: string
  tables: string[]
  dmlTypes: string[]
  acknowledgeUnfiltered: boolean
}

const now = new Date()
const EMPTY_DRAFT: Draft = {
  connectionID: '', rangeMode: 'time', timezone: 'UTC',
  startTime: toUTCInput(new Date(now.getTime() - 5 * 60_000)), endTime: toUTCInput(now),
  startFile: '', startPos: '4', endFile: '', endPos: '', database: '', tables: [],
  dmlTypes: ['insert', 'update', 'delete'], acknowledgeUnfiltered: false,
}

const inputClass = 'h-10 w-full rounded-lg border border-border bg-panel px-3 text-[13px] text-ink outline-none transition focus:border-border-strong disabled:cursor-not-allowed disabled:opacity-60'
const activeStatuses: BinlogExportStatus[] = ['queued', 'running', 'cancel_requested']
const JOB_PAGE_SIZE = 20

export function BinlogExportPage() {
  const { t } = useTranslation()
  const { user } = useAuth()
  const canExecute = user?.permissions.includes('binlog_exports.execute') ?? false
  const [draft, setDraft] = useState<Draft>(EMPTY_DRAFT)
  const [connections, setConnections] = useState<Array<{ id: number; name: string }>>([])
  const [binlogs, setBinlogs] = useState<BinlogFile[]>([])
  const [databases, setDatabases] = useState<string[]>([])
  const [tables, setTables] = useState<string[]>([])
  const [jobs, setJobs] = useState<BinlogExportJob[]>([])
  const [jobOffset, setJobOffset] = useState(0)
  const [jobTotal, setJobTotal] = useState(0)
  const [loading, setLoading] = useState(true)
	const [loadingContext, setLoadingContext] = useState(false)
	const [probingTimes, setProbingTimes] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const [actionID, setActionID] = useState<number | null>(null)
  const [error, setError] = useState('')
	const [notice, setNotice] = useState('')
	const [preview, setPreview] = useState<{ title: string; sql: string; truncated: boolean } | null>(null)

  const connectionOptions = useMemo(() => [{ value: '', label: t('binlogExportPage.select.connection') }, ...connections.map((item) => ({ value: String(item.id), label: item.name }))], [connections, t])
  const databaseOptions = useMemo(() => [{ value: '', label: t('binlogExportPage.select.allDatabases') }, ...databases.map((name) => ({ value: name, label: name }))], [databases, t])
  const binlogOptions = useMemo(() => [{ value: '', label: loadingContext ? t('binlogExportPage.loading.binlogs') : t('binlogExportPage.select.binlog') }, ...binlogs.map((item) => ({ value: item.name, label: item.active ? `${item.name} (${t('binlogExportPage.active')})` : item.name }))], [binlogs, loadingContext, t])
  const timezoneOptions = useMemo(() => getTimezoneNames().map((timezone) => ({ value: timezone, label: timezoneLabel(timezone) })), [])
  const unfiltered = draft.database === '' && draft.tables.length === 0

  const refreshJobs = useCallback(async (silent = false, offset = 0) => {
    try {
      const response = await listBinlogExportJobs(JOB_PAGE_SIZE, offset)
      setJobs(response.items)
      setJobTotal(response.total)
    } catch (loadError) {
      if (!silent) setError(apiMessage(loadError, i18n.t('binlogExportPage.errors.jobs')))
    }
  }, [])

  useEffect(() => {
    let active = true
    async function load() {
      setLoading(true)
      try {
        const [nextConnections, nextJobs] = await Promise.all([listBinlogExportConnections(), listBinlogExportJobs(JOB_PAGE_SIZE, 0)])
        if (!active) return
        setConnections(nextConnections)
        setJobs(nextJobs.items)
        setJobTotal(nextJobs.total)
      } catch (loadError) {
        if (active) setError(apiMessage(loadError, i18n.t('binlogExportPage.errors.load')))
      } finally {
        if (active) setLoading(false)
      }
    }
    void load()
    return () => { active = false }
  }, [])

  // The server pushes binlog_export.job.updated over SSE when a job is queued,
  // changes phase or finishes; a reconnect ("ready") may have missed some.
  useEffect(() => {
    const handleRealtime = (event: Event) => {
      const message = (event as CustomEvent<MaestroRealtimeEvent>).detail
      if (message?.event === 'binlog_export.job.updated' || message?.event === 'ready') void refreshJobs(true, jobOffset)
    }
    window.addEventListener(MAESTRO_REALTIME_EVENT, handleRealtime)
    return () => window.removeEventListener(MAESTRO_REALTIME_EVENT, handleRealtime)
  }, [jobOffset, refreshJobs])

  useEffect(() => {
    if (draft.connectionID === '') {
      setBinlogs([]); setDatabases([]); setTables([])
      return
    }
    let active = true
    setLoadingContext(true)
    Promise.all([listBinlogs(Number(draft.connectionID)), listBinlogDatabases(Number(draft.connectionID))])
      .then(([binlogResponse, nextDatabases]) => {
        if (!active) return
        setBinlogs(binlogResponse.items)
        setDatabases(nextDatabases)
        const latest = binlogResponse.items[binlogResponse.items.length - 1]
        setDraft((current) => ({ ...current, startFile: latest?.name ?? '', endFile: latest?.name ?? '', endPos: latest ? String(latest.size_bytes) : '' }))
      })
      .catch((loadError) => { if (active) setError(apiMessage(loadError, i18n.t('binlogExportPage.errors.metadata'))) })
      .finally(() => { if (active) setLoadingContext(false) })
    return () => { active = false }
  }, [draft.connectionID])

  useEffect(() => {
    if (draft.connectionID === '' || draft.database === '') {
      setTables([])
      setDraft((current) => current.tables.length ? { ...current, tables: [] } : current)
      return
    }
    let active = true
    listBinlogTables(Number(draft.connectionID), draft.database)
      .then((items) => { if (active) setTables(items) })
      .catch((loadError) => { if (active) setError(apiMessage(loadError, i18n.t('binlogExportPage.errors.tables'))) })
    return () => { active = false }
  }, [draft.connectionID, draft.database])

  async function handleSubmit(event: FormEvent) {
    event.preventDefault()
    setError(''); setNotice('')
    let payload: CreateBinlogExportPayload
    try {
      payload = buildPayload(draft)
    } catch (validationError) {
      setError(validationError instanceof Error ? validationError.message : t('binlogExportPage.errors.invalidRange'))
      return
    }
    setSubmitting(true)
    try {
      const created = await createBinlogExport(payload)
      setNotice(t('binlogExportPage.messages.queued', { id: created.id }))
      setDraft((current) => ({ ...current, acknowledgeUnfiltered: false }))
      setJobOffset(0)
      await refreshJobs(true, 0)
    } catch (submitError) {
      setError(apiMessage(submitError, t('binlogExportPage.errors.create')))
    } finally {
      setSubmitting(false)
    }
  }

  async function runAction(job: BinlogExportJob, action: 'cancel' | 'retry') {
    setActionID(job.id); setError(''); setNotice('')
    try {
      if (action === 'cancel') await cancelBinlogExport(job.id)
      else await retryBinlogExport(job.id)
      setNotice(t(action === 'cancel' ? 'binlogExportPage.messages.cancelled' : 'binlogExportPage.messages.retried', { id: job.id }))
      const nextOffset = action === 'retry' ? 0 : jobOffset
      if (action === 'retry') setJobOffset(0)
      await refreshJobs(true, nextOffset)
    } catch (actionError) {
      setError(apiMessage(actionError, t(action === 'cancel' ? 'binlogExportPage.errors.cancel' : 'binlogExportPage.errors.retry')))
    } finally {
      setActionID(null)
    }
  }

	async function download(job: BinlogExportJob, kind: 'forward_sql' | 'rollback_sql') {
    setActionID(job.id); setError('')
    try { await downloadBinlogArtifact(job.id, kind) }
    catch (downloadError) { setError(apiMessage(downloadError, t('binlogExportPage.errors.download'))) }
    finally { setActionID(null) }
	}

	async function showPreview(job: BinlogExportJob, kind: 'forward_sql' | 'rollback_sql') {
		setActionID(job.id); setError('')
		try {
			const result = await previewBinlogArtifact(job.id, kind)
			setPreview({ title: t('binlogExportPage.preview.title', { id: job.id, kind: t(kind === 'forward_sql' ? 'binlogExportPage.forward' : 'binlogExportPage.rollback') }), sql: result.sql, truncated: result.truncated })
		} catch (previewError) { setError(apiMessage(previewError, t('binlogExportPage.errors.preview'))) }
		finally { setActionID(null) }
	}

	async function probeTimes() {
		if (!draft.connectionID || binlogs.length === 0) return
		setProbingTimes(true); setError('')
		let failures = 0
		for (const file of binlogs) {
			try {
				const [result] = await probeBinlogTimestamps(Number(draft.connectionID), file.name)
				if (result) setBinlogs((current) => mergeBinlogStart(current, result.file, result.start_time))
			} catch { failures += 1 }
		}
		if (failures > 0) setError(t('binlogExportPage.errors.probe', { count: failures }))
		setProbingTimes(false)
	}

  if (loading) return <div className="p-3 sm:p-4"><LoadingBlock message={t('binlogExportPage.loading.exports')} className="min-h-[360px] rounded-xl border-border bg-panel" /></div>

  return (
    <div className="flex min-h-full flex-col gap-3 p-3 sm:p-4">
      {error ? <InlineAlert tone="error">{error}</InlineAlert> : null}
      {notice ? <InlineAlert tone="success">{notice}</InlineAlert> : null}

      <div className="grid gap-4 xl:grid-cols-[minmax(0,1.35fr)_minmax(300px,0.65fr)]">
        <form onSubmit={(event) => void handleSubmit(event)} className="rounded-lg border border-border bg-panel p-4 shadow-soft sm:p-5">
          <div className="mb-4 flex items-center gap-2"><Database className="h-4 w-4 text-brand" /><h3 className="text-[15px] font-semibold text-ink">{t('binlogExportPage.newExport')}</h3></div>
          <fieldset disabled={!canExecute || submitting} className="space-y-4">
            <Field label={t('binlogExportPage.fields.connection')}><DropdownSelect value={draft.connectionID} onChange={(value) => setDraft((current) => ({ ...current, connectionID: value, database: '', tables: [] }))} options={connectionOptions} ariaLabel={t('binlogExportPage.fields.connection')} searchable /></Field>
            <div className="grid grid-cols-2 gap-2 rounded-lg bg-panel-soft p-1" aria-label={t('binlogExportPage.fields.rangeMode')}>
              {(['time', 'position'] as const).map((mode) => <button key={mode} type="button" onClick={() => setDraft((current) => ({ ...current, rangeMode: mode }))} className={`h-9 rounded-lg text-[12px] font-medium ${draft.rangeMode === mode ? 'bg-panel text-ink shadow-soft' : 'text-muted hover:text-ink'}`}>{t(`binlogExportPage.rangeModes.${mode}`)}</button>)}
            </div>
            {draft.rangeMode === 'time' ? (
              <div className="grid gap-3 md:grid-cols-2"><Field label={t('binlogExportPage.fields.startTime')}><input aria-label={t('binlogExportPage.fields.startTime')} type="datetime-local" value={draft.startTime} onChange={(e) => setDraft((c) => ({ ...c, startTime: e.target.value }))} className={inputClass} /></Field><Field label={t('binlogExportPage.fields.endTime')}><input aria-label={t('binlogExportPage.fields.endTime')} type="datetime-local" value={draft.endTime} onChange={(e) => setDraft((c) => ({ ...c, endTime: e.target.value }))} className={inputClass} /></Field><Field label={t('binlogExportPage.fields.timezone')} className="md:col-span-2"><DropdownSelect value={draft.timezone} onChange={(value) => setDraft((c) => ({ ...c, timezone: value }))} options={timezoneOptions} ariaLabel={t('binlogExportPage.fields.timezone')} searchable /></Field></div>
            ) : (
              <div className="grid gap-3 md:grid-cols-2"><Field label={t('binlogExportPage.fields.startFile')}><DropdownSelect value={draft.startFile} onChange={(value) => setDraft((c) => ({ ...c, startFile: value }))} options={binlogOptions} ariaLabel={t('binlogExportPage.fields.startFile')} searchable /></Field><Field label={t('binlogExportPage.fields.startPosition')}><input aria-label={t('binlogExportPage.fields.startPosition')} type="number" min="0" value={draft.startPos} onChange={(e) => setDraft((c) => ({ ...c, startPos: e.target.value }))} className={inputClass} /></Field><Field label={t('binlogExportPage.fields.endFile')}><DropdownSelect value={draft.endFile} onChange={(value) => { const file = binlogs.find((item) => item.name === value); setDraft((c) => ({ ...c, endFile: value, endPos: file ? String(file.size_bytes) : c.endPos })) }} options={binlogOptions} ariaLabel={t('binlogExportPage.fields.endFile')} searchable /></Field><Field label={t('binlogExportPage.fields.endPosition')}><input aria-label={t('binlogExportPage.fields.endPosition')} type="number" min="0" value={draft.endPos} onChange={(e) => setDraft((c) => ({ ...c, endPos: e.target.value }))} className={inputClass} /></Field></div>
            )}
            <div className="grid gap-3 md:grid-cols-2"><Field label={t('binlogExportPage.fields.database')}><DropdownSelect value={draft.database} onChange={(value) => setDraft((c) => ({ ...c, database: value, tables: [] }))} options={databaseOptions} ariaLabel={t('binlogExportPage.fields.database')} searchable disabled={draft.connectionID === '' || loadingContext} /></Field><Field label={t('binlogExportPage.fields.tables')}><SearchableMultiSelect values={draft.tables} options={tables} onChange={(values) => setDraft((c) => ({ ...c, tables: values }))} ariaLabel={t('binlogExportPage.fields.tables')} disabled={draft.database === ''} /></Field></div>
            <Field label={t('binlogExportPage.fields.dmlTypes')}><div className="flex flex-wrap gap-2">{(['insert', 'update', 'delete'] as const).map((type) => <label key={type} className="inline-flex items-center gap-2 rounded-lg border border-border bg-panel-soft px-3 py-2 text-[12px] font-medium text-ink"><input type="checkbox" checked={draft.dmlTypes.includes(type)} onChange={() => setDraft((c) => ({ ...c, dmlTypes: toggle(c.dmlTypes, type) }))} />{type.toUpperCase()}</label>)}</div></Field>
            {unfiltered ? <InlineAlert tone="warning"><label className="flex items-start gap-2"><input aria-label={t('binlogExportPage.unfilteredAria')} type="checkbox" checked={draft.acknowledgeUnfiltered} onChange={(e) => setDraft((c) => ({ ...c, acknowledgeUnfiltered: e.target.checked }))} className="mt-0.5" /><span>{t('binlogExportPage.unfiltered')}</span></label></InlineAlert> : null}
            <div className="flex justify-end"><button type="submit" disabled={!canExecute || submitting || draft.connectionID === '' || draft.dmlTypes.length === 0 || (unfiltered && !draft.acknowledgeUnfiltered)} className="inline-flex h-10 items-center gap-2 rounded-lg bg-brand px-4 text-[13px] font-medium text-brand-fg disabled:cursor-not-allowed disabled:opacity-50">{submitting ? <Loader2 className="h-4 w-4 animate-spin" /> : <Send className="h-4 w-4" />}{t(submitting ? 'binlogExportPage.actions.queueing' : 'binlogExportPage.actions.queue')}</button></div>
          </fieldset>
        </form>

        {/* The card is the table's frame: the list runs edge to edge under the title, and its head stays put while the files scroll. */}
        <aside className="overflow-hidden rounded-lg border border-border bg-panel shadow-soft">
		  <div className="flex items-center justify-between gap-2 border-b border-border px-4 py-3"><div className="flex items-center gap-2"><FileClock className="h-4 w-4 text-brand" /><h3 className="text-[15px] font-semibold text-ink">{t('binlogExportPage.files.title')}</h3></div><button type="button" disabled={!draft.connectionID || binlogs.length === 0 || probingTimes} onClick={() => void probeTimes()} className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-border px-2.5 text-[11px] font-medium text-ink disabled:opacity-50">{probingTimes ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <FileClock className="h-3.5 w-3.5" />}{t('binlogExportPage.actions.probe')}</button></div>
		  <div className="max-h-[520px] overflow-auto [&_td:first-child]:pl-4 [&_td:last-child]:pr-4 [&_th:first-child]:pl-4 [&_th:last-child]:pr-4"><DataTable><DataTableHead className="sticky top-0 z-10 shadow-[inset_0_-1px_0_rgb(var(--border))]"><tr>{['file', 'timeRange', 'size'].map((key) => <DataTableHeaderCell key={key} className={`${key === 'size' ? 'text-right' : ''}`}>{t(`binlogExportPage.files.${key}`)}</DataTableHeaderCell>)}</tr></DataTableHead><DataTableBody>{binlogs.map((item) => <DataTableRow key={item.name}><DataTableCell className="font-mono text-ink">{item.name}{item.active ? <span className="ml-2 text-[10px] font-sans font-semibold text-emerald-600">{t('binlogExportPage.active').toUpperCase()}</span> : null}</DataTableCell><DataTableCell className="text-muted">{item.start_time ? <><span className="block">{formatDateTime(item.start_time, true)}</span><span className="block">{item.end_time ? formatDateTime(item.end_time, true) : item.active ? t('binlogExportPage.active') : t('binlogExportPage.files.endPending')}</span></> : t('binlogExportPage.files.notProbed')}</DataTableCell><DataTableCell className="text-right text-muted">{formatBytes(item.size_bytes)}</DataTableCell></DataTableRow>)}</DataTableBody></DataTable>{draft.connectionID !== '' && !loadingContext && binlogs.length === 0 ? <p className="py-8 text-center text-[12px] text-muted">{t('binlogExportPage.empty.files')}</p> : null}{draft.connectionID === '' ? <p className="py-8 text-center text-[12px] text-muted">{t('binlogExportPage.empty.connection')}</p> : null}</div>
        </aside>
      </div>

      <section className="overflow-hidden rounded-lg border border-border bg-panel shadow-soft">
        <div className="flex items-center justify-between border-b border-border px-4 py-3"><h3 className="text-[15px] font-semibold text-ink">{t('binlogExportPage.jobs.title')}</h3><div className="flex items-center gap-2"><span className="text-[12px] text-muted">{t('binlogExportPage.jobs.count', { count: jobTotal })}</span><button type="button" title={t('binlogExportPage.actions.refresh')} aria-label={t('binlogExportPage.actions.refresh')} onClick={() => void refreshJobs(false, jobOffset)} className="grid h-8 w-8 place-items-center rounded-lg border border-border bg-panel text-muted hover:border-border-strong hover:text-ink"><RefreshCw className="h-4 w-4" /></button></div></div>
		<div className="overflow-x-auto"><DataTable className="w-full min-w-[980px]"><DataTableHead><tr>{['job', 'connection', 'range', 'filters', 'status', 'created', 'actions'].map((key) => <DataTableHeaderCell key={key}>{t(`binlogExportPage.jobs.columns.${key}`)}</DataTableHeaderCell>)}</tr></DataTableHead><DataTableBody>{jobs.map((job) => { const expired = job.artifact_expires_at ? new Date(job.artifact_expires_at).getTime() <= Date.now() : false; return <DataTableRow key={job.id} className="[&>td]:align-top"><DataTableCell className="font-mono text-ink">#{job.id}</DataTableCell><DataTableCell className="text-ink">{connections.find((item) => item.id === job.source_connection_id)?.name ?? `#${job.source_connection_id}`}</DataTableCell><DataTableCell className="text-muted">{rangeLabel(job, t('binlogExportPage.to'))}</DataTableCell><DataTableCell className="text-muted">{filterLabel(job, t('binlogExportPage.select.allDatabases'))}</DataTableCell><DataTableCell><JobStatus status={job.status} phase={job.phase} />{expired ? <p className="mt-1 text-muted">{t('binlogExportPage.jobs.expired')}</p> : null}{job.error_message ? <p className="mt-1 max-w-[260px] text-danger">{job.error_message}</p> : null}</DataTableCell><DataTableCell className="whitespace-nowrap text-muted">{formatDateTime(job.created_at, true)}</DataTableCell><DataTableCell><div className="flex flex-wrap gap-1.5">{canExecute && (job.status === 'queued' || job.status === 'running') ? <IconButton label={t('binlogExportPage.actions.cancelJob', { id: job.id })} onClick={() => void runAction(job, 'cancel')} disabled={actionID === job.id}><Ban className="h-4 w-4" /></IconButton> : null}{canExecute && ['failed', 'cancelled', 'interrupted'].includes(job.status) ? <IconButton label={t('binlogExportPage.actions.retryJob', { id: job.id })} onClick={() => void runAction(job, 'retry')} disabled={actionID === job.id}><RotateCcw className="h-4 w-4" /></IconButton> : null}{job.status === 'succeeded' && !expired ? <><IconButton label={t('binlogExportPage.actions.previewForward', { id: job.id })} onClick={() => void showPreview(job, 'forward_sql')} disabled={actionID === job.id}><Eye className="h-4 w-4" /></IconButton><IconButton label={t('binlogExportPage.actions.downloadForward', { id: job.id })} onClick={() => void download(job, 'forward_sql')} disabled={actionID === job.id}><Download className="h-4 w-4" /><span>{t('binlogExportPage.forward')}</span></IconButton><IconButton label={t('binlogExportPage.actions.previewRollback', { id: job.id })} onClick={() => void showPreview(job, 'rollback_sql')} disabled={actionID === job.id}><Eye className="h-4 w-4" /></IconButton><IconButton label={t('binlogExportPage.actions.downloadRollback', { id: job.id })} onClick={() => void download(job, 'rollback_sql')} disabled={actionID === job.id}><Download className="h-4 w-4" /><span>{t('binlogExportPage.rollback')}</span></IconButton></> : null}</div></DataTableCell></DataTableRow> })}</DataTableBody></DataTable>{jobs.length === 0 ? <p className="py-10 text-center text-[13px] text-muted">{t('binlogExportPage.empty.jobs')}</p> : null}</div>
		{jobOffset > 0 || jobTotal > JOB_PAGE_SIZE ? <div className="border-t border-border px-4 py-3"><Pagination offset={jobOffset} pageSize={JOB_PAGE_SIZE} count={jobs.length} total={jobTotal} onChange={(nextOffset) => { setJobOffset(nextOffset); void refreshJobs(false, nextOffset) }} /></div> : null}
		</section>
		{preview ? <div className="motion-overlay fixed inset-0 z-[120] flex items-center justify-center bg-slate-950/30 p-4" role="dialog" aria-modal="true" aria-label={preview.title}><div className="flex max-h-[85vh] w-full max-w-5xl flex-col overflow-hidden rounded-lg border border-border bg-panel shadow-xl"><div className="flex items-center justify-between border-b border-border px-4 py-3"><h3 className="text-[14px] font-semibold text-ink">{preview.title}</h3><button type="button" title={t('binlogExportPage.preview.close')} aria-label={t('binlogExportPage.preview.close')} onClick={() => setPreview(null)} className="grid h-8 w-8 place-items-center rounded-lg text-muted hover:bg-panel-soft hover:text-ink"><X className="h-4 w-4" /></button></div>{preview.truncated ? <InlineAlert tone="warning">{t('binlogExportPage.preview.truncated')}</InlineAlert> : null}<pre className="overflow-auto p-4 font-mono text-[12px] leading-5 text-ink"><code>{preview.sql}</code></pre></div></div> : null}
    </div>
  )
}

function Field({ label, children, className = '' }: { label: string; children: ReactNode; className?: string }) { return <div className={`block min-w-0 ${className}`}><span className="mb-1.5 block text-[12px] font-medium text-ink">{label}</span>{children}</div> }
function IconButton({ label, onClick, disabled, children }: { label: string; onClick: () => void; disabled: boolean; children: ReactNode }) { return <button type="button" title={label} aria-label={label} onClick={onClick} disabled={disabled} className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-border bg-panel px-2.5 text-[11px] font-medium text-ink hover:border-border-strong disabled:opacity-50">{children}</button> }

function JobStatus({ status, phase }: { status: BinlogExportStatus; phase: string }) {
  const { t } = useTranslation()
  const style = status === 'succeeded' ? 'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-800 dark:bg-emerald-950/40 dark:text-emerald-300' : status === 'failed' || status === 'interrupted' ? 'border-red-200 bg-red-50 text-danger dark:border-red-800 dark:bg-red-950/40' : status === 'cancelled' ? 'border-border bg-panel-soft text-muted' : 'border-amber-200 bg-amber-50 text-amber-700 dark:border-amber-800 dark:bg-amber-950/40 dark:text-amber-300'
  const code = status === 'running' ? phase : status
  return <span className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1 text-[10px] font-semibold uppercase ${style}`}>{activeStatuses.includes(status) ? <Loader2 className="h-3 w-3 animate-spin" /> : null}{t(`binlogExportPage.status.${code}`, { defaultValue: code.replace(/_/g, ' ') })}</span>
}

function buildPayload(draft: Draft): CreateBinlogExportPayload {
  if (!draft.connectionID) throw new Error(i18n.t('binlogExportPage.validation.connection'))
  if (draft.dmlTypes.length === 0) throw new Error(i18n.t('binlogExportPage.validation.dmlType'))
  const payload: CreateBinlogExportPayload = { source_connection_id: Number(draft.connectionID), range_mode: draft.rangeMode, timezone: draft.timezone.trim() || 'UTC', database: draft.database || undefined, tables: draft.tables, dml_types: draft.dmlTypes, acknowledge_unfiltered: draft.acknowledgeUnfiltered }
  if (draft.rangeMode === 'time') {
    if (!draft.startTime || !draft.endTime) throw new Error(i18n.t('binlogExportPage.validation.times'))
    payload.start_time = wallTimeToISO(draft.startTime, payload.timezone)
    payload.end_time = wallTimeToISO(draft.endTime, payload.timezone)
    if (payload.start_time >= payload.end_time) throw new Error(i18n.t('binlogExportPage.validation.timeOrder'))
  } else {
    if (!draft.startFile || !draft.endFile || draft.startPos === '' || draft.endPos === '') throw new Error(i18n.t('binlogExportPage.validation.positions'))
    Object.assign(payload, { start_file: draft.startFile, start_pos: Number(draft.startPos), end_file: draft.endFile, end_pos: Number(draft.endPos) })
  }
  return payload
}

function wallTimeToISO(value: string, timezone: string) {
  const match = value.match(/^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})$/)
  if (!match) throw new Error(i18n.t('binlogExportPage.validation.timeInvalid'))
  const parts = match.slice(1).map(Number)
  const desired = Date.UTC(parts[0], parts[1] - 1, parts[2], parts[3], parts[4])
  let instant = desired
  for (let attempt = 0; attempt < 2; attempt += 1) {
    const formatted = new Intl.DateTimeFormat('en-CA', { timeZone: timezone, year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }).formatToParts(new Date(instant))
    const get = (type: Intl.DateTimeFormatPartTypes) => Number(formatted.find((part) => part.type === type)?.value)
    const rendered = Date.UTC(get('year'), get('month') - 1, get('day'), get('hour'), get('minute'))
    instant += desired - rendered
  }
  return new Date(instant).toISOString()
}

function toUTCInput(value: Date) { return value.toISOString().slice(0, 16) }
function toggle(values: string[], value: string) { return values.includes(value) ? values.filter((item) => item !== value) : [...values, value] }
function formatBytes(value: number) { if (value < 1024) return `${value} B`; if (value < 1024 ** 2) return `${(value / 1024).toFixed(1)} KiB`; return `${(value / 1024 ** 2).toFixed(1)} MiB` }
function mergeBinlogStart(items: BinlogFile[], file: string, startTime: string) {
  const index = items.findIndex((item) => item.name === file)
  if (index < 0) return items
  return items.map((item, itemIndex) => itemIndex === index
    ? { ...item, start_time: startTime }
    : itemIndex === index - 1 ? { ...item, end_time: startTime } : item)
}
function rangeLabel(job: BinlogExportJob, separator: string) { return job.range_mode === 'time' ? `${formatDateTime(job.requested_start_time)} ${separator} ${formatDateTime(job.requested_end_time)}` : `${job.requested_start_file}:${job.requested_start_pos} ${separator} ${job.requested_end_file}:${job.requested_end_pos}` }
function filterLabel(job: BinlogExportJob, allDatabases: string) { const scope = job.source_database_name ? `${job.source_database_name}${job.source_tables.length ? ` / ${job.source_tables.join(', ')}` : ''}` : allDatabases; return `${scope} · ${job.dml_types.join(', ').toUpperCase()}` }
function apiMessage(error: unknown, fallback: string) { return error instanceof ApiError ? error.message : fallback }

function getTimezoneNames() {
  const intl = Intl as typeof Intl & { supportedValuesOf?: (key: 'timeZone') => string[] }
  const names = intl.supportedValuesOf?.('timeZone') ?? []
  return ['UTC', ...names.filter((name) => name !== 'UTC')]
}

function timezoneLabel(timezone: string) {
  try {
    const offset = new Intl.DateTimeFormat('en', { timeZone: timezone, timeZoneName: 'longOffset' })
      .formatToParts(now)
      .find((part) => part.type === 'timeZoneName')?.value
      .replace('GMT', 'UTC')
    return `${timezone} (${offset === 'UTC' ? 'UTC+00:00' : offset})`
  } catch {
    return timezone
  }
}
