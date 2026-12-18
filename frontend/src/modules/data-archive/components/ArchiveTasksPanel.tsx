import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { ChevronRight, CircleStop, Loader2, Pencil, Play, RefreshCw, Trash2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { formatDateTime, formatNumber } from '@/shared/lib/format'
import { ConfirmDialog } from '@/shared/ui/ConfirmDialog'
import { DataTable, DataTableBody, DataTableCell, DataTableHead, DataTableHeaderCell, DataTableRow } from '@/shared/ui/DataTable'
import { Pagination } from '@/shared/ui/Pagination'
import { Switch } from '@/shared/ui/Switch'
import { i18n } from '@/shared/i18n/i18n'
import { MAESTRO_REALTIME_EVENT, type MaestroRealtimeEvent } from '@/shared/realtime/events'
import { message } from '@/modules/data-archive/components/ArchiveTaskForm'
import {
  ACTIVE_RUN_STATUSES, deleteArchiveTask, getArchiveRun, getArchiveTask, listArchiveRunEvents, listArchiveTasks, setArchiveTaskActive, startArchiveRun, stopArchiveRun,
  type ArchiveRun, type ArchiveRunEvent, type ArchiveTask,
} from '@/modules/data-archive/api'

const PAGE_SIZE = 20
type Pending = { action: 'run'; task: ArchiveTask } | { action: 'delete'; task: ArchiveTask } | { action: 'stop'; run: ArchiveRun }
const isActive = (run: ArchiveRun) => ACTIVE_RUN_STATUSES.includes(run.status)

export function ArchiveTasksPanel({ canExecute, refreshKey, onEdit, onError, onNotice }: { canExecute: boolean; refreshKey: number; onEdit: (task: ArchiveTask) => void; onError: (message: string) => void; onNotice: (message: string) => void }) {
  const { t } = useTranslation()
  const [tasks, setTasks] = useState<ArchiveTask[]>([])
  const [total, setTotal] = useState(0)
  const [offset, setOffset] = useState(0)
  const [loading, setLoading] = useState(true)
  const [detail, setDetail] = useState<{ task: ArchiveTask; runs: ArchiveRun[] } | null>(null)
  const [run, setRun] = useState<{ run: ArchiveRun; events: ArchiveRunEvent[] } | null>(null)
  const [pending, setPending] = useState<Pending | null>(null)
  const [acting, setActing] = useState(false)
  const listRequest = useRef<AbortController | null>(null)
  const detailRequest = useRef<AbortController | null>(null)
  const runRequest = useRef<AbortController | null>(null)
  const runsSection = useRef<HTMLDivElement | null>(null)
  const runSection = useRef<HTMLDivElement | null>(null)
  const scrollTarget = useRef<'runs' | 'run' | null>(null)

  const loadTasks = useCallback(async (silent = false) => {
    listRequest.current?.abort(); const controller = new AbortController(); listRequest.current = controller
    if (!silent) setLoading(true)
    try { const result = await listArchiveTasks(PAGE_SIZE, offset, controller.signal); if (!controller.signal.aborted) { setTasks(result.items); setTotal(result.total) } }
    catch (cause) { if (!controller.signal.aborted) onError(message(cause, i18n.t('dataArchivePage.errors.loadTasks'))) }
    finally { if (!controller.signal.aborted) setLoading(false) }
  }, [offset, onError])
  const loadDetail = useCallback(async (id: number, silent = false) => {
    detailRequest.current?.abort(); const controller = new AbortController(); detailRequest.current = controller
    try { const result = await getArchiveTask(id, controller.signal); if (!controller.signal.aborted) setDetail(result) }
    catch (cause) { if (!controller.signal.aborted && !silent) onError(message(cause, i18n.t('dataArchivePage.errors.loadTask'))) }
  }, [onError])
  const loadRun = useCallback(async (id: number, silent = false) => {
    runRequest.current?.abort(); const controller = new AbortController(); runRequest.current = controller
    try { const [next, events] = await Promise.all([getArchiveRun(id, controller.signal), listArchiveRunEvents(id, controller.signal)]); if (!controller.signal.aborted) setRun({ run: next, events }) }
    catch (cause) { if (!controller.signal.aborted && !silent) onError(message(cause, i18n.t('dataArchivePage.errors.loadRun'))) }
  }, [onError])

  useEffect(() => { void loadTasks() }, [loadTasks, refreshKey])
  const detailID = detail?.task.id
  const runID = run?.run.id
  // The server pushes data_archive.run.updated over SSE when a run is queued,
  // progresses, stops or finishes; re-read whatever is open. A reconnect
  // ("ready") may have missed events, so it refreshes too.
  useEffect(() => {
    if (!detailID && !runID) return
    const handleRealtime = (event: Event) => {
      const message = (event as CustomEvent<MaestroRealtimeEvent>).detail
      if (message?.event === 'ready') {
        if (detailID) void loadDetail(detailID, true)
        if (runID) void loadRun(runID, true)
        return
      }
      if (message?.event !== 'data_archive.run.updated') return
      const changed = message.data as { task_id?: number; run_id?: number } | null
      if (detailID && changed?.task_id === detailID) void loadDetail(detailID, true)
      if (runID && changed?.run_id === runID) void loadRun(runID, true)
    }
    window.addEventListener(MAESTRO_REALTIME_EVENT, handleRealtime)
    return () => window.removeEventListener(MAESTRO_REALTIME_EVENT, handleRealtime)
  }, [detailID, runID, loadDetail, loadRun])
  // Runs and run details render below the task table; bring what the user
  // just opened into view, but not on background polling.
  useEffect(() => {
    const target = scrollTarget.current === 'runs' && detail ? runsSection.current : scrollTarget.current === 'run' && run ? runSection.current : null
    if (!target) return
    scrollTarget.current = null
    target.scrollIntoView?.({ behavior: 'smooth', block: 'start' })
  }, [detail, run])
  useEffect(() => () => { listRequest.current?.abort(); detailRequest.current?.abort(); runRequest.current?.abort() }, [])

  function openTask(task: ArchiveTask) { scrollTarget.current = 'runs'; setRun(null); runRequest.current?.abort(); void loadDetail(task.id) }
  async function toggle(task: ArchiveTask, active: boolean) {
    try { await setArchiveTaskActive(task, active); onNotice(t(active ? 'dataArchivePage.notices.activated' : 'dataArchivePage.notices.deactivated', { name: task.name })) }
    catch (cause) { onError(message(cause, t('dataArchivePage.errors.toggle'))) }
    await loadTasks(true)
  }
  async function confirmPending() {
    if (!pending) return
    setActing(true)
    try {
      if (pending.action === 'run') {
        const started = await startArchiveRun(pending.task.id)
        onNotice(t('dataArchivePage.notices.runQueued', { id: started.run_no, name: pending.task.name }))
        await loadDetail(pending.task.id, true)
      } else if (pending.action === 'delete') {
        await deleteArchiveTask(pending.task)
        onNotice(t('dataArchivePage.notices.deleted', { name: pending.task.name }))
        if (detail?.task.id === pending.task.id) { setDetail(null); setRun(null) }
        await loadTasks(true)
      } else {
        await stopArchiveRun(pending.run.id)
        onNotice(t('dataArchivePage.notices.stopRequested', { id: pending.run.run_no }))
        await loadRun(pending.run.id, true)
        if (detail) await loadDetail(detail.task.id, true)
      }
    } catch (cause) { onError(message(cause, t(`dataArchivePage.errors.${pending.action}`))) }
    finally { setActing(false); setPending(null) }
  }

  return <>
    <section className="overflow-hidden rounded-lg border border-border bg-panel">
      <header className="flex items-center justify-between gap-3 border-b border-border px-4 py-3"><div><h2 className="text-[15px] font-semibold text-ink">{t('dataArchivePage.tasks.title')}</h2><p className="text-[12px] text-muted">{t('dataArchivePage.tasks.count', { count: total })}</p></div><IconButton label={t('dataArchivePage.tasks.refresh')} onClick={() => void loadTasks()}><RefreshCw className={loading ? 'h-4 w-4 animate-spin' : 'h-4 w-4'} /></IconButton></header>
      <div className="overflow-x-auto"><DataTable className="w-full min-w-[960px]"><DataTableHead><tr>{(['name', 'mode', 'source', 'schedule', 'nextRun', 'active', 'actions'] as const).map((label) => <DataTableHeaderCell key={label}>{t(`dataArchivePage.tasks.columns.${label}`)}</DataTableHeaderCell>)}</tr></DataTableHead>
        <DataTableBody>{tasks.map((task) => <DataTableRow key={task.id} className="[&>td]:align-top">
          <DataTableCell className="font-semibold text-ink">{task.name}</DataTableCell>
          <DataTableCell>{t(`dataArchivePage.modes.${task.mode}`)}</DataTableCell>
          <DataTableCell className="font-mono"><span className="text-ink">{task.source_database}.{task.source_table}</span>{task.dest_table ? <span className="text-muted"> → {task.dest_database}.{task.dest_table}</span> : null}</DataTableCell>
          <DataTableCell>{task.schedule_type === 'cron' ? <><span className="font-mono text-ink">{task.cron_expression}</span><span className="text-muted"> · {task.timezone}</span></> : t('dataArchivePage.schedule.once')}</DataTableCell>
          <DataTableCell className="whitespace-nowrap text-muted">{task.schedule_type === 'cron' && task.is_active && task.next_run_at ? formatDateTime(task.next_run_at) : '—'}</DataTableCell>
          <DataTableCell>{task.schedule_type === 'cron' ? <Switch checked={task.is_active} disabled={!canExecute} onChange={(next) => void toggle(task, next)} ariaLabel={t('dataArchivePage.tasks.toggle', { name: task.name })} /> : '—'}</DataTableCell>
          <DataTableCell><div className="flex gap-1.5">
            <IconButton label={t('dataArchivePage.tasks.view', { name: task.name })} onClick={() => openTask(task)}><ChevronRight className="h-4 w-4" /></IconButton>
            {canExecute ? <>
              <IconButton label={t('dataArchivePage.tasks.run', { name: task.name })} onClick={() => setPending({ action: 'run', task })}><Play className="h-4 w-4" /></IconButton>
              <IconButton label={t('dataArchivePage.tasks.edit', { name: task.name })} onClick={() => onEdit(task)}><Pencil className="h-4 w-4" /></IconButton>
              <IconButton label={t('dataArchivePage.tasks.delete', { name: task.name })} onClick={() => setPending({ action: 'delete', task })}><Trash2 className="h-4 w-4" /></IconButton>
            </> : null}
          </div></DataTableCell>
        </DataTableRow>)}</DataTableBody></DataTable>{!loading && tasks.length === 0 ? <p className="px-4 py-10 text-center text-[13px] text-muted">{t('dataArchivePage.tasks.empty')}</p> : null}</div>
      <div className="border-t border-border px-4 py-3"><Pagination offset={offset} pageSize={PAGE_SIZE} count={tasks.length} total={total} onChange={setOffset} /></div>
    </section>
    {detail ? <div ref={runsSection} className="scroll-mt-4"><TaskRuns detail={detail} canExecute={canExecute} onView={(id) => { scrollTarget.current = 'run'; void loadRun(id) }} onStop={(target) => setPending({ action: 'stop', run: target })} /></div> : null}
    {run ? <div ref={runSection} className="scroll-mt-4"><RunDetail run={run.run} events={run.events} canExecute={canExecute} onStop={() => setPending({ action: 'stop', run: run.run })} /></div> : null}
    <ConfirmDialog open={pending !== null} tone={pending?.action === 'run' ? 'default' : 'danger'} loading={acting}
      title={pending ? t(`dataArchivePage.dialog.${pending.action}Title`) : ''}
      description={pending ? (pending.action === 'stop' ? t('dataArchivePage.dialog.stopDescription', { id: pending.run.run_no }) : t(`dataArchivePage.dialog.${pending.action}Description`, { name: pending.task.name })) : ''}
      confirmLabel={pending ? t(`dataArchivePage.dialog.${pending.action}Confirm`) : ''} onCancel={() => setPending(null)} onConfirm={() => void confirmPending()} />
  </>
}

function TaskRuns({ detail, canExecute, onView, onStop }: { detail: { task: ArchiveTask; runs: ArchiveRun[] }; canExecute: boolean; onView: (id: number) => void; onStop: (run: ArchiveRun) => void }) {
  const { t } = useTranslation()
  return <section className="overflow-hidden rounded-lg border border-border bg-panel">
    <header className="border-b border-border px-4 py-3"><h2 className="text-[15px] font-semibold text-ink">{detail.task.name}</h2><p className="break-all font-mono text-[12px] text-muted">{detail.task.where_clause}</p></header>
    <div className="overflow-x-auto"><DataTable className="w-full min-w-[860px]"><DataTableHead><tr>{(['run', 'trigger', 'status', 'rows', 'started', 'completed', 'actions'] as const).map((label) => <DataTableHeaderCell key={label}>{t(`dataArchivePage.runs.columns.${label}`)}</DataTableHeaderCell>)}</tr></DataTableHead>
      <DataTableBody>{detail.runs.map((run) => <DataTableRow key={run.id} className="[&>td]:align-top">
        <DataTableCell className="font-mono text-ink">#{run.run_no}</DataTableCell>
        <DataTableCell>{t(`dataArchivePage.runs.trigger.${run.trigger_type}`)}</DataTableCell>
        <DataTableCell><RunStatus status={run.status} />{run.skip_reason ? <p className="mt-1 text-muted">{skipReason(run.skip_reason)}</p> : null}{run.error_code ? <p className="mt-1 font-mono text-danger">{run.error_code}</p> : null}</DataTableCell>
        <DataTableCell>{rowsSummary(run)}</DataTableCell>
        <DataTableCell className="whitespace-nowrap text-muted">{run.started_at ? formatDateTime(run.started_at, true) : '—'}</DataTableCell>
        <DataTableCell className="whitespace-nowrap text-muted">{run.completed_at ? formatDateTime(run.completed_at, true) : '—'}</DataTableCell>
        <DataTableCell><div className="flex gap-1.5"><IconButton label={t('dataArchivePage.runs.view', { id: run.run_no })} onClick={() => onView(run.id)}><ChevronRight className="h-4 w-4" /></IconButton>{canExecute && (run.status === 'queued' || run.status === 'running') ? <IconButton label={t('dataArchivePage.runs.stop', { id: run.run_no })} onClick={() => onStop(run)}><CircleStop className="h-4 w-4" /></IconButton> : null}</div></DataTableCell>
      </DataTableRow>)}</DataTableBody></DataTable>{detail.runs.length === 0 ? <p className="px-4 py-8 text-center text-[13px] text-muted">{t('dataArchivePage.runs.empty')}</p> : null}</div>
  </section>
}

function RunDetail({ run, events, canExecute, onStop }: { run: ArchiveRun; events: ArchiveRunEvent[]; canExecute: boolean; onStop: () => void }) {
  const { t } = useTranslation()
  const progress = events.filter((event) => event.event_type === 'progress')
  const latest = progress.length ? progress[progress.length - 1].rows_processed : undefined
  return <section className="overflow-hidden rounded-lg border border-border bg-panel">
    <header className="flex flex-wrap items-center justify-between gap-3 border-b border-border px-4 py-3">
      <div className="flex items-center gap-2"><h2 className="text-[15px] font-semibold text-ink">{t('dataArchivePage.runDetail.title', { id: run.run_no })}</h2><RunStatus status={run.status} />{isActive(run) ? <Loader2 className="h-4 w-4 animate-spin text-muted" /> : null}</div>
      {canExecute && (run.status === 'queued' || run.status === 'running') ? <button type="button" onClick={onStop} className="inline-flex h-9 items-center gap-2 rounded-lg border border-danger/40 px-3 text-[12px] font-semibold text-danger"><CircleStop className="h-4 w-4" />{t('dataArchivePage.runDetail.stop')}</button> : null}
    </header>
    <dl className="grid gap-3 p-4 text-[12px] sm:grid-cols-3">
      <Item label={t('dataArchivePage.runDetail.progress')}>{latest != null ? formatNumber(latest) : '—'}</Item>
      <Item label={t('dataArchivePage.runDetail.rows')}>{rowsSummary(run)}</Item>
      <Item label={t('dataArchivePage.runDetail.tool')}>{run.tool_version ?? '—'}</Item>
      {run.why_quit ? <Item label={t('dataArchivePage.runDetail.whyQuit')} wide><span className="font-mono">{run.why_quit}</span></Item> : null}
      {run.forced_kill ? <Item label={t('dataArchivePage.runDetail.forcedKill')} wide>{t('dataArchivePage.runDetail.forcedKillHelp')}</Item> : null}
      {run.skip_reason ? <Item label={t('dataArchivePage.runDetail.skipReason')} wide><span className="text-ink">{skipReason(run.skip_reason)}</span>{run.error_message ? <p className="mt-1 break-all font-mono text-muted">{run.error_message}</p> : null}</Item> : null}
      {run.error_code ? <Item label={t('dataArchivePage.runDetail.error')} wide><span className="font-mono text-danger">{run.error_code}</span>{run.error_message ? <p className="mt-1 break-all font-mono text-muted">{run.error_message}</p> : null}</Item> : null}
    </dl>
    {events.filter((event) => event.event_type !== 'progress').length ? <ul className="border-t border-border px-4 py-3 text-[12px] text-muted">{events.filter((event) => event.event_type !== 'progress').map((event) => <li key={event.id}><span className="whitespace-nowrap">{formatDateTime(event.created_at, true)}</span> · <span className="text-ink">{event.message}</span></li>)}</ul> : null}
    {run.output_head || run.output_tail ? <div className="border-t border-border"><p className="px-4 pt-3 text-[12px] font-medium text-muted">{t('dataArchivePage.runDetail.output')}</p><pre className="m-4 max-h-[360px] overflow-auto rounded-lg bg-code p-4 text-[12px] leading-5 text-code-foreground">{run.output_head}{run.output_tail ? `\n…\n${run.output_tail}` : ''}</pre></div> : null}
  </section>
}

function skipReason(code: string) { return i18n.t(`dataArchivePage.skipReasons.${code}`, { defaultValue: code }) }
function rowsSummary(run: ArchiveRun) {
  const parts: string[] = []
  if (run.rows_inserted) parts.push(`${i18n.t('dataArchivePage.runs.inserted')} ${formatNumber(run.rows_inserted)}`)
  if (run.rows_deleted != null) parts.push(`${i18n.t('dataArchivePage.runs.deleted')} ${formatNumber(run.rows_deleted)}`)
  return parts.length ? parts.join(' · ') : '—'
}
function RunStatus({ status }: { status: string }) {
  const { t } = useTranslation()
  const tone = status === 'succeeded' ? 'text-success border-success/30 bg-success/10' : status === 'failed' || status === 'interrupted' ? 'text-danger border-danger/30 bg-danger/10' : status === 'running' || status === 'queued' || status === 'stop_requested' ? 'text-warning border-warning/30 bg-warning/10' : 'text-muted border-border bg-panel-soft'
  return <span className={`inline-flex rounded-full border px-2 py-0.5 text-[10px] font-semibold ${tone}`}>{t(`dataArchivePage.runs.status.${status}`, { defaultValue: status.replace(/_/g, ' ') })}</span>
}
function Item({ label, wide, children }: { label: string; wide?: boolean; children: ReactNode }) { return <div className={wide ? 'sm:col-span-3' : ''}><dt className="text-muted">{label}</dt><dd className="mt-1 text-ink">{children}</dd></div> }
function IconButton({ label, onClick, children }: { label: string; onClick: () => void; children: ReactNode }) { return <button type="button" aria-label={label} title={label} onClick={onClick} className="grid h-8 w-8 place-items-center rounded-md border border-border text-muted hover:text-ink">{children}</button> }
