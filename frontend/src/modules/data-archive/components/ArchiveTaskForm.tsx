import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { Eye, Loader2, Save } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { ApiError } from '@/shared/api/client'
import { formatNumber } from '@/shared/lib/format'
import { ConfirmDialog } from '@/shared/ui/ConfirmDialog'
import { DropdownSelect } from '@/shared/ui/DropdownSelect'
import { InlineAlert } from '@/shared/ui/InlineAlert'
import { i18n } from '@/shared/i18n/i18n'
import {
  createArchiveTask, listArchiveConnections, listArchiveDatabases, listArchiveIndexes, listArchiveTables, previewArchive, updateArchiveTask,
  type ArchiveConnection, type ArchiveIndex, type ArchiveMode, type ArchivePreview, type ArchivePreviewRequest, type ArchiveTask,
} from '@/modules/data-archive/api'

type Draft = {
  name: string; mode: ArchiveMode
  sourceConnection: string; sourceDatabase: string; sourceTable: string; sourceIndex: string
  destConnection: string; destDatabase: string; destTable: string
  where: string; limit: string; sleepMode: 'coef' | 'seconds'; sleepValue: string; runTimeMinutes: string
  scheduleType: 'once' | 'cron'; cron: string; timezone: string
}
const MODES: ArchiveMode[] = ['purge', 'move_same_instance', 'move_cross_instance']
const inputClass = 'h-10 w-full rounded-lg border border-border bg-panel px-3 text-[13px] text-ink outline-none focus:border-border-strong disabled:opacity-50'

function emptyDraft(): Draft {
  return { name: '', mode: 'purge', sourceConnection: '', sourceDatabase: '', sourceTable: '', sourceIndex: '', destConnection: '', destDatabase: '', destTable: '', where: '', limit: '5000', sleepMode: 'coef', sleepValue: '0.1', runTimeMinutes: '', scheduleType: 'once', cron: '', timezone: 'Asia/Taipei' }
}

function draftFromTask(task: ArchiveTask): Draft {
  const options = task.tool_options ?? {}
  const seconds = options.sleep_seconds != null
  return {
    name: task.name, mode: task.mode,
    sourceConnection: String(task.source_connection_id), sourceDatabase: task.source_database, sourceTable: task.source_table, sourceIndex: task.source_index ?? '',
    destConnection: task.dest_connection_id ? String(task.dest_connection_id) : '', destDatabase: task.dest_database ?? '', destTable: task.dest_table ?? '',
    where: task.where_clause, limit: String(options.limit ?? 5000), sleepMode: seconds ? 'seconds' : 'coef', sleepValue: String(seconds ? options.sleep_seconds : options.sleep_coef ?? 0.1),
    runTimeMinutes: options.run_time_minutes ? String(options.run_time_minutes) : '',
    scheduleType: task.schedule_type, cron: task.cron_expression ?? '', timezone: task.timezone,
  }
}

export function ArchiveTaskForm({ task, canExecute, onSaved, onCancelEdit }: { task: ArchiveTask | null; canExecute: boolean; onSaved: (task: ArchiveTask, created: boolean) => void; onCancelEdit: () => void }) {
  const { t } = useTranslation()
  const [draft, setDraft] = useState<Draft>(() => (task ? draftFromTask(task) : emptyDraft()))
  const [connections, setConnections] = useState<ArchiveConnection[]>([])
  const [sourceDatabases, setSourceDatabases] = useState<string[]>([])
  const [sourceTables, setSourceTables] = useState<string[]>([])
  const [indexes, setIndexes] = useState<ArchiveIndex[]>([])
  const [destDatabases, setDestDatabases] = useState<string[]>([])
  const [destTables, setDestTables] = useState<string[]>([])
  const [preview, setPreview] = useState<ArchivePreview | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [confirming, setConfirming] = useState(false)
  const [typedTable, setTypedTable] = useState('')
  const [now, setNow] = useState(() => Date.now())
  const previewRequest = useRef<AbortController | null>(null)
  const previewPanel = useRef<HTMLDivElement | null>(null)
  const scrollToPreview = useRef(false)
  const isMove = draft.mode !== 'purge'
  const destConnection = draft.mode === 'move_same_instance' ? draft.sourceConnection : draft.destConnection

  useEffect(() => {
    const controller = new AbortController()
    listArchiveConnections(controller.signal).then(setConnections).catch((cause) => !controller.signal.aborted && setError(message(cause, i18n.t('dataArchivePage.errors.connections'))))
    return () => controller.abort()
  }, [])
  useEffect(() => {
    setSourceDatabases([])
    if (!draft.sourceConnection) return
    const controller = new AbortController()
    listArchiveDatabases(Number(draft.sourceConnection), controller.signal).then((items) => !controller.signal.aborted && setSourceDatabases(items)).catch((cause) => !controller.signal.aborted && setError(message(cause, i18n.t('dataArchivePage.errors.databases'))))
    return () => controller.abort()
  }, [draft.sourceConnection])
  useEffect(() => {
    setSourceTables([])
    if (!draft.sourceConnection || !draft.sourceDatabase) return
    const controller = new AbortController()
    listArchiveTables(Number(draft.sourceConnection), draft.sourceDatabase, controller.signal).then((items) => !controller.signal.aborted && setSourceTables(items)).catch((cause) => !controller.signal.aborted && setError(message(cause, i18n.t('dataArchivePage.errors.tables'))))
    return () => controller.abort()
  }, [draft.sourceConnection, draft.sourceDatabase])
  useEffect(() => {
    setIndexes([])
    if (!draft.sourceConnection || !draft.sourceDatabase || !draft.sourceTable) return
    const controller = new AbortController()
    listArchiveIndexes(Number(draft.sourceConnection), draft.sourceDatabase, draft.sourceTable, controller.signal).then((items) => !controller.signal.aborted && setIndexes(items)).catch((cause) => !controller.signal.aborted && setError(message(cause, i18n.t('dataArchivePage.errors.indexes'))))
    return () => controller.abort()
  }, [draft.sourceConnection, draft.sourceDatabase, draft.sourceTable])
  useEffect(() => {
    setDestDatabases([])
    if (!isMove || !destConnection) return
    const controller = new AbortController()
    listArchiveDatabases(Number(destConnection), controller.signal).then((items) => !controller.signal.aborted && setDestDatabases(items)).catch((cause) => !controller.signal.aborted && setError(message(cause, i18n.t('dataArchivePage.errors.databases'))))
    return () => controller.abort()
  }, [isMove, destConnection])
  useEffect(() => {
    setDestTables([])
    if (!isMove || !destConnection || !draft.destDatabase) return
    const controller = new AbortController()
    listArchiveTables(Number(destConnection), draft.destDatabase, controller.signal).then((items) => !controller.signal.aborted && setDestTables(items)).catch((cause) => !controller.signal.aborted && setError(message(cause, i18n.t('dataArchivePage.errors.tables'))))
    return () => controller.abort()
  }, [isMove, destConnection, draft.destDatabase])

  // A preview proves the user saw this exact definition; any change voids it.
  const definition = JSON.stringify(previewPayload(draft, task))
  useEffect(() => { previewRequest.current?.abort(); previewRequest.current = null; setPreview(null); setBusy(false) }, [definition])
  useEffect(() => {
    if (!preview) return
    const timer = window.setInterval(() => setNow(Date.now()), 1000)
    return () => window.clearInterval(timer)
  }, [preview])
  useEffect(() => () => previewRequest.current?.abort(), [])

  const remaining = preview ? Math.max(0, Math.floor((Date.parse(preview.expires_at) - now) / 1000)) : 0
  const expired = Boolean(preview) && remaining === 0
  const sleepSecondsInvalid = draft.sleepMode === 'seconds' && !(/^\d+$/.test(draft.sleepValue.trim()) && Number(draft.sleepValue) <= 60)
  const valid = !sleepSecondsInvalid && Boolean(draft.name.trim() && draft.sourceConnection && draft.sourceDatabase && draft.sourceTable && draft.where.trim() && (!isMove || (destConnection && draft.destDatabase && draft.destTable)) && (draft.scheduleType === 'once' || draft.cron.trim()))
  const indexChoices = useMemo(() => indexes.filter((index) => !isMove || index.unique), [indexes, isMove])
  const connectionOptions = useMemo(() => [{ value: '', label: t('dataArchivePage.select.connection') }, ...connections.map((item) => ({ value: String(item.id), label: item.name }))], [connections, t])
  const set = (patch: Partial<Draft>) => setDraft((current) => ({ ...current, ...patch }))

  async function runPreview() {
    previewRequest.current?.abort(); const controller = new AbortController(); previewRequest.current = controller
    setBusy(true); setError('')
    try { const result = await previewArchive(previewPayload(draft, task), controller.signal); if (!controller.signal.aborted) { scrollToPreview.current = true; setPreview(result); setNow(Date.now()) } }
    catch (cause) { if (!controller.signal.aborted) setError(message(cause, t('dataArchivePage.errors.preview'))) }
    finally { if (!controller.signal.aborted) setBusy(false) }
  }
  useEffect(() => {
    if (!preview || !scrollToPreview.current) return
    scrollToPreview.current = false
    // The preview button sits below a long form; bring the result into view.
    previewPanel.current?.scrollIntoView?.({ behavior: 'smooth', block: 'start' })
  }, [preview])
  async function save() {
    if (!preview) return
    setBusy(true); setError('')
    const payload = { ...previewPayload(draft, task), name: draft.name.trim(), schedule_type: draft.scheduleType, ...(draft.scheduleType === 'cron' ? { cron_expression: draft.cron.trim(), timezone: draft.timezone } : {}), preview_token: preview.preview_token, ...(task ? { version: task.version } : {}) }
    try {
      const saved = task ? await updateArchiveTask(task.id, payload) : await createArchiveTask(payload)
      setPreview(null); setConfirming(false); setTypedTable('')
      if (!task) setDraft(emptyDraft())
      onSaved(saved, !task)
    } catch (cause) { setError(message(cause, t('dataArchivePage.errors.save'))); setConfirming(false) }
    finally { setBusy(false) }
  }

  return <div className="grid gap-4 p-4 xl:grid-cols-[minmax(320px,0.9fr)_minmax(0,1.1fr)]">
    <div className="space-y-4">
      {error ? <InlineAlert tone="error">{error}</InlineAlert> : null}
      <Panel title={t('dataArchivePage.form.task')}>
        <Field label={t('dataArchivePage.fields.name')}><input aria-label={t('dataArchivePage.fields.name')} className={inputClass} value={draft.name} maxLength={128} onChange={(event) => set({ name: event.target.value })} placeholder={t('dataArchivePage.placeholders.name')} /></Field>
        <Field label={t('dataArchivePage.fields.mode')}><DropdownSelect value={draft.mode} onChange={(value) => set({ mode: value as ArchiveMode, sourceIndex: '', destConnection: '', destDatabase: '', destTable: '' })} ariaLabel={t('dataArchivePage.fields.mode')} options={MODES.map((mode) => ({ value: mode, label: t(`dataArchivePage.modes.${mode}`) }))} /></Field>
        <p className="text-[12px] leading-5 text-muted">{t(`dataArchivePage.modeHelp.${draft.mode}`)}</p>
      </Panel>
      <Panel title={t('dataArchivePage.form.source')}>
        <Field label={t('dataArchivePage.fields.connection')}><DropdownSelect value={draft.sourceConnection} onChange={(value) => set({ sourceConnection: value, sourceDatabase: '', sourceTable: '', sourceIndex: '' })} options={connectionOptions} ariaLabel={t('dataArchivePage.aria.sourceConnection')} searchable /></Field>
        <Field label={t('dataArchivePage.fields.database')}><DropdownSelect value={draft.sourceDatabase} onChange={(value) => set({ sourceDatabase: value, sourceTable: '', sourceIndex: '' })} options={selectOptions(sourceDatabases, t('dataArchivePage.select.database'))} ariaLabel={t('dataArchivePage.aria.sourceDatabase')} searchable disabled={!draft.sourceConnection} /></Field>
        <Field label={t('dataArchivePage.fields.table')}><DropdownSelect value={draft.sourceTable} onChange={(value) => set({ sourceTable: value, sourceIndex: '' })} options={selectOptions(sourceTables, t('dataArchivePage.select.table'))} ariaLabel={t('dataArchivePage.aria.sourceTable')} searchable disabled={!draft.sourceDatabase} /></Field>
        <Field label={t('dataArchivePage.fields.index')}><DropdownSelect value={draft.sourceIndex} onChange={(value) => set({ sourceIndex: value })} options={[{ value: '', label: t('dataArchivePage.select.primaryKey') }, ...indexChoices.filter((index) => index.name !== 'PRIMARY').map((index) => ({ value: index.name, label: `${index.name} (${index.columns.join(', ')})` }))]} ariaLabel={t('dataArchivePage.fields.index')} disabled={!draft.sourceTable} /></Field>
        {isMove ? <p className="text-[12px] text-muted">{t('dataArchivePage.form.uniqueIndexOnly')}</p> : null}
      </Panel>
      {isMove ? <Panel title={t('dataArchivePage.form.dest')}>
        {draft.mode === 'move_cross_instance' ? <Field label={t('dataArchivePage.fields.connection')}><DropdownSelect value={draft.destConnection} onChange={(value) => set({ destConnection: value, destDatabase: '', destTable: '' })} options={connectionOptions.filter((option) => option.value !== draft.sourceConnection)} ariaLabel={t('dataArchivePage.aria.destConnection')} searchable /></Field> : null}
        <Field label={t('dataArchivePage.fields.database')}><DropdownSelect value={draft.destDatabase} onChange={(value) => set({ destDatabase: value, destTable: '' })} options={selectOptions(destDatabases, t('dataArchivePage.select.database'))} ariaLabel={t('dataArchivePage.aria.destDatabase')} searchable disabled={!destConnection} /></Field>
        <Field label={t('dataArchivePage.fields.table')}><DropdownSelect value={draft.destTable} onChange={(value) => set({ destTable: value })} options={selectOptions(destTables, t('dataArchivePage.select.table'))} ariaLabel={t('dataArchivePage.aria.destTable')} searchable disabled={!draft.destDatabase} /></Field>
        <p className="text-[12px] leading-5 text-muted">{t('dataArchivePage.form.destRules')}</p>
      </Panel> : null}
      <Panel title={t('dataArchivePage.form.condition')}>
        <Field label={t('dataArchivePage.fields.where')}><textarea aria-label={t('dataArchivePage.fields.where')} className="min-h-[96px] w-full rounded-lg border border-border bg-panel px-3 py-2 font-mono text-[12px] text-ink outline-none focus:border-border-strong" value={draft.where} onChange={(event) => set({ where: event.target.value })} placeholder="created_time < UNIX_TIMESTAMP(NOW() - INTERVAL 90 DAY) * 1000" /></Field>
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label={t('dataArchivePage.fields.limit')}><input aria-label={t('dataArchivePage.fields.limit')} type="number" min={1} max={20000} className={inputClass} value={draft.limit} onChange={(event) => set({ limit: event.target.value })} /></Field>
          <Field label={t('dataArchivePage.fields.runTime')}><input aria-label={t('dataArchivePage.fields.runTime')} type="number" min={1} max={1440} className={inputClass} value={draft.runTimeMinutes} onChange={(event) => set({ runTimeMinutes: event.target.value })} placeholder={t('dataArchivePage.placeholders.runTime')} /></Field>
          <div className="sm:col-span-2"><Field label={t('dataArchivePage.fields.sleep')}><div className="grid grid-cols-2 gap-2"><DropdownSelect value={draft.sleepMode} onChange={(value) => set({ sleepMode: value as Draft['sleepMode'], sleepValue: value === 'coef' ? '0.1' : '1' })} ariaLabel={t('dataArchivePage.fields.sleepMode')} options={[{ value: 'coef', label: t('dataArchivePage.sleep.coef') }, { value: 'seconds', label: t('dataArchivePage.sleep.seconds') }]} /><input aria-label={t('dataArchivePage.fields.sleep')} type="number" min={0} max={draft.sleepMode === 'coef' ? 5 : 60} step={draft.sleepMode === 'coef' ? 0.1 : 1} className={inputClass} value={draft.sleepValue} onChange={(event) => set({ sleepValue: event.target.value })} /></div></Field>
            <p className={`mt-1.5 text-[12px] leading-5 ${sleepSecondsInvalid ? 'text-danger' : 'text-muted'}`}>{t(sleepSecondsInvalid ? 'dataArchivePage.sleep.secondsInvalid' : `dataArchivePage.sleep.${draft.sleepMode}Help`)}</p></div>
        </div>
      </Panel>
      <Panel title={t('dataArchivePage.form.schedule')}>
        <Field label={t('dataArchivePage.fields.scheduleType')}><DropdownSelect value={draft.scheduleType} onChange={(value) => set({ scheduleType: value as Draft['scheduleType'] })} ariaLabel={t('dataArchivePage.fields.scheduleType')} options={[{ value: 'once', label: t('dataArchivePage.schedule.once') }, { value: 'cron', label: t('dataArchivePage.schedule.cron') }]} /></Field>
        {draft.scheduleType === 'cron' ? <div className="grid gap-3 sm:grid-cols-2"><Field label={t('dataArchivePage.fields.cron')}><input aria-label={t('dataArchivePage.fields.cron')} className={`${inputClass} font-mono`} value={draft.cron} onChange={(event) => set({ cron: event.target.value })} placeholder="0 3 * * *" /></Field><Field label={t('dataArchivePage.fields.timezone')}><input aria-label={t('dataArchivePage.fields.timezone')} className={inputClass} value={draft.timezone} onChange={(event) => set({ timezone: event.target.value })} /></Field></div> : null}
      </Panel>
      <div className="flex flex-wrap gap-2">
        <button type="button" disabled={!valid || busy || !canExecute} onClick={() => void runPreview()} className="inline-flex h-10 flex-1 items-center justify-center gap-2 rounded-lg bg-brand px-4 text-[13px] font-semibold text-white disabled:opacity-50">{busy && !preview ? <Loader2 className="h-4 w-4 animate-spin" /> : <Eye className="h-4 w-4" />}{t('dataArchivePage.actions.preview')}</button>
        {task ? <button type="button" onClick={onCancelEdit} className="inline-flex h-10 items-center rounded-lg border border-border px-4 text-[13px] font-semibold text-ink">{t('dataArchivePage.actions.cancelEdit')}</button> : null}
      </div>
    </div>
    <div ref={previewPanel} className="scroll-mt-4"><PreviewPanel preview={preview} remaining={remaining} expired={expired} busy={busy} canExecute={canExecute} editing={Boolean(task)} onSave={() => { setTypedTable(''); setConfirming(true) }} /></div>
    <ConfirmDialog open={confirming} title={t(task ? 'dataArchivePage.confirm.updateTitle' : 'dataArchivePage.confirm.createTitle')} tone={draft.mode === 'purge' ? 'danger' : 'default'}
      description={<div className="space-y-3"><p>{t(`dataArchivePage.confirm.${draft.mode}`, { table: `${draft.sourceDatabase}.${draft.sourceTable}` })}</p><label className="grid gap-1.5 text-[12px] font-medium text-muted"><span>{t('dataArchivePage.confirm.typeTable', { table: draft.sourceTable })}</span><input aria-label={t('dataArchivePage.confirm.typeTableAria')} className={`${inputClass} font-mono`} value={typedTable} onChange={(event) => setTypedTable(event.target.value)} autoComplete="off" /></label></div>}
      confirmLabel={t(task ? 'dataArchivePage.actions.update' : 'dataArchivePage.actions.create')} confirmDisabled={typedTable !== draft.sourceTable || expired} loading={busy} onCancel={() => setConfirming(false)} onConfirm={() => void save()} />
  </div>
}

function PreviewPanel({ preview, remaining, expired, busy, canExecute, editing, onSave }: { preview: ArchivePreview | null; remaining: number; expired: boolean; busy: boolean; canExecute: boolean; editing: boolean; onSave: () => void }) {
  const { t } = useTranslation()
  if (!preview) return <div className="grid min-h-[420px] place-items-center rounded-lg border border-dashed border-border bg-panel-soft/40 p-6 text-center text-sm text-muted">{t('dataArchivePage.preview.empty')}</div>
  const minutes = Math.floor(remaining / 60)
  const seconds = String(remaining % 60).padStart(2, '0')
  return <div className="min-w-0 space-y-0 overflow-hidden rounded-lg border border-border">
    <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border px-4 py-3">
      <div><h2 className="text-[14px] font-semibold text-ink">{t('dataArchivePage.preview.title')}</h2><p className={`text-[12px] ${expired ? 'text-danger' : 'text-muted'}`}>{expired ? t('dataArchivePage.preview.expired') : t('dataArchivePage.preview.expiresIn', { time: `${minutes}:${seconds}` })}</p></div>
      <button type="button" disabled={busy || expired || !canExecute} onClick={onSave} className="inline-flex h-9 items-center gap-2 rounded-lg bg-brand px-3 text-[12px] font-semibold text-white disabled:opacity-50"><Save className="h-4 w-4" />{t(editing ? 'dataArchivePage.actions.update' : 'dataArchivePage.actions.create')}</button>
    </div>
    {preview.warnings.map((warning) => <div key={warning} className="border-b border-border px-4 py-2 text-[12px] text-warning">{t(`dataArchivePage.warnings.${warning}`, { defaultValue: warning })}</div>)}
    <dl className="grid gap-3 border-b border-border p-4 text-[12px] sm:grid-cols-2">
      <Detail label={t('dataArchivePage.preview.normalizedWhere')} wide><code className="break-all font-mono text-ink">{preview.normalized_where}</code></Detail>
      <Detail label={t('dataArchivePage.preview.firstBatch')}><span className="font-mono text-ink">{preview.explain.key || '—'}</span> · {preview.explain.type} · {formatNumber(preview.explain.estimated_rows)}</Detail>
      <Detail label={t('dataArchivePage.preview.estimatedRows')}>{formatNumber(preview.estimate.estimated_rows)}</Detail>
      {preview.dest_check ? <Detail label={t('dataArchivePage.preview.destination')} wide>{t('dataArchivePage.preview.destCheck', { version: preview.dest_check.version })}{preview.dest_check.empty ? '' : ` · ${t('dataArchivePage.preview.destHasRows')}`}</Detail> : null}
    </dl>
    <pre className="max-h-[360px] overflow-auto bg-code p-4 text-[12px] leading-5 text-code-foreground">{preview.dry_run_statements.join('\n\n')}</pre>
  </div>
}

function previewPayload(draft: Draft, task: ArchiveTask | null): ArchivePreviewRequest {
  const number = (value: string) => (value.trim() === '' ? undefined : Number(value))
  const options = {
    limit: number(draft.limit),
    ...(draft.sleepMode === 'coef' ? { sleep_coef: number(draft.sleepValue) } : { sleep_seconds: number(draft.sleepValue) }),
    ...(number(draft.runTimeMinutes) ? { run_time_minutes: number(draft.runTimeMinutes) } : {}),
  }
  const source = { connection_id: Number(draft.sourceConnection), database: draft.sourceDatabase, table: draft.sourceTable, ...(draft.sourceIndex ? { index: draft.sourceIndex } : {}) }
  const destConnection = draft.mode === 'move_same_instance' ? draft.sourceConnection : draft.destConnection
  return {
    ...(task ? { task_id: task.id } : {}),
    mode: draft.mode, source,
    ...(draft.mode !== 'purge' ? { dest: { connection_id: Number(destConnection), database: draft.destDatabase, table: draft.destTable } } : {}),
    where: draft.where.trim(), options,
  }
}

function Panel({ title, children }: { title: string; children: ReactNode }) { return <section className="space-y-3 rounded-lg border border-border p-4"><h2 className="text-[14px] font-semibold text-ink">{title}</h2>{children}</section> }
function Field({ label, children }: { label: string; children: ReactNode }) { return <label className="grid gap-1.5 text-[12px] font-medium text-muted"><span>{label}</span>{children}</label> }
function Detail({ label, wide, children }: { label: string; wide?: boolean; children: ReactNode }) { return <div className={wide ? 'sm:col-span-2' : ''}><dt className="text-muted">{label}</dt><dd className="mt-1 text-ink">{children}</dd></div> }
function selectOptions(items: string[], placeholder: string) { return [{ value: '', label: placeholder }, ...items.map((name) => ({ value: name, label: name }))] }
export function message(cause: unknown, fallback: string) { return cause instanceof ApiError || cause instanceof Error ? cause.message : fallback }
