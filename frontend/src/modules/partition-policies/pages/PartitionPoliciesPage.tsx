import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent } from 'react'
import { Loader2, Play, Plus, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useSearchParams } from 'react-router-dom'
import { listDBPartitionSnapshots } from '@/modules/db-metadata/api'
import {
  createPartitionPolicy, deletePartitionPolicy, dropExpiredPartitions, listPartitionPolicies, listPartitionPolicyRuns, previewPartitionPolicy, runPartitionPolicy, updatePartitionPolicy,
  type PartitionPolicy, type PartitionPolicyPreview, type PartitionPolicyRun, type PartitionRetentionInput,
} from '@/modules/partition-policies/api'
import { ApiError } from '@/shared/api/client'
import { useAuth } from '@/shared/auth/AuthContext'
import { formatDateTime } from '@/shared/lib/format'
import { STALE_ROWS_CLASS, useCachedQuery } from '@/shared/lib/useCachedQuery'
import type { DBPartitionSnapshot } from '@/shared/types/dbMetadata'
import { ConfirmDialog } from '@/shared/ui/ConfirmDialog'
import { DataTable, DataTableBody, DataTableCell, DataTableHead, DataTableHeaderCell, DataTableRow, DataTableScroll, DataTableSurface } from '@/shared/ui/DataTable'
import { DropdownSelect } from '@/shared/ui/DropdownSelect'
import { EmptyBlock } from '@/shared/ui/EmptyBlock'
import { ExpandableSql } from '@/shared/ui/ExpandableSql'
import { InlineAlert } from '@/shared/ui/InlineAlert'
import { LoadingBlock } from '@/shared/ui/LoadingBlock'
import { SearchInput } from '@/shared/ui/SearchInput'
import { Switch } from '@/shared/ui/Switch'
import { useToast } from '@/shared/ui/ToastContext'
import { useDismissablePanel } from '@/shared/ui/useDismissablePanel'

type PanelState = { mode: 'create' } | { mode: 'edit'; policy: PartitionPolicy } | null
type PanelTab = 'settings' | 'runs'
type Draft = { table: string; lead: string; count: string; runHour: string; enabled: boolean; retention: 'none' | 'drop' | 'exchange'; keep: string; keepUnit: 'days' | 'partitions'; autoDrop: boolean; archiveDatabase: string }
type ConfirmState = { kind: 'run' | 'delete'; policy: PartitionPolicy } | { kind: 'drop'; policy: PartitionPolicy; names: string[]; exchange: boolean } | null

const EMPTY_DRAFT: Draft = { table: '', lead: '30', count: '3', runHour: '3', enabled: true, retention: 'none', keep: '90', keepUnit: 'days', autoDrop: false, archiveDatabase: '' }

function retentionOf(policy: PartitionPolicy): PartitionRetentionInput {
  return { retention_mode: policy.retention_mode, retention_value: policy.retention_value, retention_unit: policy.retention_unit, retention_auto: policy.retention_auto, archive_database: policy.archive_database }
}

const OUTCOME_TONE: Record<PartitionPolicyRun['outcome'], string> = {
  executed: 'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-800 dark:bg-emerald-950/40 dark:text-emerald-300',
  no_action: 'border-slate-200 bg-slate-100 text-slate-700 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300',
  blocked: 'border-amber-200 bg-amber-50 text-amber-700 dark:border-amber-800 dark:bg-amber-950/40 dark:text-amber-300',
  failed: 'border-rose-200 bg-rose-50 text-rose-700 dark:border-rose-800 dark:bg-rose-950/40 dark:text-rose-300',
  awaiting_confirmation: 'border-sky-200 bg-sky-50 text-sky-700 dark:border-sky-800 dark:bg-sky-950/40 dark:text-sky-300',
}

function tableKey(connectionID: number, database: string, table: string) {
  return `${connectionID}|${database}|${table}`
}

function splitTableKey(key: string) {
  const [connection, database, ...table] = key.split('|')
  return { db_connection_id: Number(connection), database_name: database ?? '', table_name: table.join('|') }
}

function errorMessage(error: unknown, fallback: string) {
  return error instanceof ApiError ? error.message : fallback
}

function Pill({ tone, children }: { tone: string; children: string }) {
  return <span className={`inline-flex whitespace-nowrap rounded-full border px-2.5 py-0.5 text-[10px] font-semibold ${tone}`}>{children}</span>
}

export function PartitionPoliciesPage() {
  const { t } = useTranslation()
  const { user } = useAuth()
  const { pushToast } = useToast()
  const [searchParams, setSearchParams] = useSearchParams()
  const canManage = user?.permissions.includes('partition_policies.manage') ?? false
  const canReadMetadata = user?.permissions.includes('db_metadata.read') ?? false

  const policiesQuery = useCachedQuery('partition-policies:list', listPartitionPolicies)
  const policies = useMemo(() => policiesQuery.data ?? [], [policiesQuery.data])
  // The partitioned tables the daily metadata scan knows about: what a new policy can be created for.
  const [tables, setTables] = useState<DBPartitionSnapshot[]>([])
  useEffect(() => {
    if (!canReadMetadata) return
    let cancelled = false
    listDBPartitionSnapshots().then((response) => !cancelled && setTables(response.items)).catch(() => undefined)
    return () => { cancelled = true }
  }, [canReadMetadata])
  const tableByKey = useMemo(() => new Map(tables.map((item) => [tableKey(item.db_connection_id, item.database_name, item.table_name), item])), [tables])

  const [keyword, setKeyword] = useState('')
  const [stateFilter, setStateFilter] = useState('')
  const shown = useMemo(() => {
    const needle = keyword.trim().toLowerCase()
    return policies.filter((policy) => {
      if (needle && !`${policy.connection_name} ${policy.database_name}.${policy.table_name}`.toLowerCase().includes(needle)) return false
      if (stateFilter === 'enabled' || stateFilter === 'disabled') return policy.enabled === (stateFilter === 'enabled')
      if (stateFilter === 'attention') return [policy.last_run?.outcome, policy.last_drop_run?.outcome].some((outcome) => outcome === 'blocked' || outcome === 'failed')
      if (stateFilter === 'awaiting') return policy.last_drop_run?.outcome === 'awaiting_confirmation'
      return true
    })
  }, [keyword, policies, stateFilter])

  const [panel, setPanel] = useState<PanelState>(null)
  const [panelTab, setPanelTab] = useState<PanelTab>('settings')
  const [draft, setDraft] = useState<Draft>(EMPTY_DRAFT)
  const [saving, setSaving] = useState(false)
  const [panelError, setPanelError] = useState('')
  const [preview, setPreview] = useState<{ loading: boolean; data: PartitionPolicyPreview | null; error: string }>({ loading: false, data: null, error: '' })
  const [runs, setRuns] = useState<{ loading: boolean; items: PartitionPolicyRun[] }>({ loading: false, items: [] })
  const [confirm, setConfirm] = useState<ConfirmState>(null)
  const [acting, setActing] = useState(false)

  const closePanel = useCallback(() => {
    setPanel(null)
    setPanelError('')
    setPreview({ loading: false, data: null, error: '' })
  }, [])

  function openCreate(table = '') {
    setDraft({ ...EMPTY_DRAFT, table })
    setPanelTab('settings')
    setPanelError('')
    setPanel({ mode: 'create' })
  }

  function openEdit(policy: PartitionPolicy) {
    setDraft({ table: tableKey(policy.db_connection_id, policy.database_name, policy.table_name), lead: String(policy.lead_value), count: String(policy.create_count), runHour: String(policy.run_hour), enabled: policy.enabled,
      retention: policy.retention_mode, keep: policy.retention_mode !== 'none' ? String(policy.retention_value) : EMPTY_DRAFT.keep, keepUnit: policy.retention_mode !== 'none' ? policy.retention_unit : policy.key_kind === 'time' ? 'days' : 'partitions', autoDrop: policy.retention_auto, archiveDatabase: policy.archive_database ?? '' })
    setPanelTab('settings')
    setPanelError('')
    setPanel({ mode: 'edit', policy })
    setRuns({ loading: true, items: [] })
    listPartitionPolicyRuns(policy.id).then((items) => setRuns({ loading: false, items })).catch(() => setRuns({ loading: false, items: [] }))
  }

  // The partition check page links here with ?table=<connection>|<database>|<table> to start a policy for it.
  const linkedTable = searchParams.get('table')
  useEffect(() => {
    if (!linkedTable || !canManage || !policiesQuery.loaded) return
    const existing = policies.find((policy) => tableKey(policy.db_connection_id, policy.database_name, policy.table_name) === linkedTable)
    if (existing) {
      openEdit(existing)
    } else {
      openCreate(linkedTable)
    }
    setSearchParams(new URLSearchParams(), { replace: true })
    // Opening once per link is the point; the handlers only set state.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [linkedTable, canManage, policiesQuery.loaded])

  const lead = Number(draft.lead)
  const count = Number(draft.count)
  const keep = Number(draft.keep)
  const numbersValid = Number.isInteger(lead) && lead >= 1 && lead <= 3650 && Number.isInteger(count) && count >= 1 && count <= 24 && (draft.retention === 'none' || (Number.isInteger(keep) && keep >= 1 && keep <= 3650))
  const editing = panel?.mode === 'edit' ? panel.policy : null
  // With retention off the other retention fields mean nothing and are sent as their resting values.
  const retentionInput = useMemo<PartitionRetentionInput>(
    () => (draft.retention !== 'none'
      ? { retention_mode: draft.retention, retention_value: keep, retention_unit: draft.keepUnit, retention_auto: draft.autoDrop, archive_database: draft.retention === 'exchange' ? draft.archiveDatabase.trim() : '' }
      : { retention_mode: 'none', retention_value: 0, retention_unit: 'days', retention_auto: false, archive_database: '' }),
    [draft.archiveDatabase, draft.autoDrop, draft.keepUnit, draft.retention, keep],
  )
  const dirty = editing
    ? editing.lead_value !== lead || editing.create_count !== count || String(editing.run_hour) !== draft.runHour || editing.enabled !== draft.enabled ||
      editing.retention_mode !== retentionInput.retention_mode || (retentionInput.retention_mode !== 'none' && (editing.retention_value !== retentionInput.retention_value || (editing.archive_database ?? '') !== retentionInput.archive_database || editing.retention_unit !== retentionInput.retention_unit || editing.retention_auto !== retentionInput.retention_auto))
    : undefined
  // Bumped after a confirmed drop so the preview reads the table again.
  const [previewTick, setPreviewTick] = useState(0)

  // Preview what the policy would do, read from the table itself, a moment after the inputs settle.
  const previewSeq = useRef(0)
  useEffect(() => {
    if (!panel || !canManage || !draft.table || !numbersValid) {
      setPreview({ loading: false, data: null, error: '' })
      return
    }
    const seq = ++previewSeq.current
    setPreview((current) => ({ ...current, loading: true, error: '' }))
    const timer = window.setTimeout(() => {
      previewPartitionPolicy({ ...splitTableKey(draft.table), lead_value: lead, create_count: count, ...retentionInput })
        .then((data) => seq === previewSeq.current && setPreview({ loading: false, data, error: '' }))
        .catch((error) => seq === previewSeq.current && setPreview({ loading: false, data: null, error: errorMessage(error, t('partitionPoliciesPage.errors.preview')) }))
    }, 400)
    return () => window.clearTimeout(timer)
  }, [canManage, count, draft.table, lead, numbersValid, panel, previewTick, retentionInput, t])

  const dismiss = useDismissablePanel({ open: panel !== null, onClose: closePanel, busy: saving, dirty })

  async function handleSave(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!panel || !canManage || !numbersValid) return
    setSaving(true)
    setPanelError('')
    try {
      const settings = { enabled: draft.enabled, lead_value: lead, create_count: count, run_hour: Number(draft.runHour), ...retentionInput }
      if (panel.mode === 'create') {
        await createPartitionPolicy({ ...splitTableKey(draft.table), ...settings })
        pushToast(t('partitionPoliciesPage.messages.created'), 'success')
      } else {
        await updatePartitionPolicy(panel.policy.id, settings)
        pushToast(t('partitionPoliciesPage.messages.updated'), 'success')
      }
      closePanel()
      await policiesQuery.reload()
    } catch (error) {
      setPanelError(errorMessage(error, t('partitionPoliciesPage.errors.save')))
    } finally {
      setSaving(false)
    }
  }

  async function handleConfirm() {
    if (!confirm) return
    setActing(true)
    try {
      if (confirm.kind === 'delete') {
        await deletePartitionPolicy(confirm.policy.id)
        pushToast(t('partitionPoliciesPage.messages.deleted'), 'success')
        closePanel()
      } else if (confirm.kind === 'drop') {
        const run = await dropExpiredPartitions(confirm.policy.id, confirm.names)
        // Part of an exchange may be done when it fails: the list and the preview must show what is left.
        pushToast(runSummary(run), run.outcome === 'failed' ? 'error' : 'success', run.outcome === 'failed' ? { placement: 'center', durationMs: 4200 } : undefined)
        setRuns((current) => ({ loading: false, items: [run, ...current.items] }))
        setPreviewTick((tick) => tick + 1)
      } else {
        const { drop_run: dropRun, ...run } = await runPartitionPolicy(confirm.policy.id)
        const results = [run, ...(dropRun && dropRun.outcome !== 'no_action' ? [dropRun] : [])]
        const worst = results.some((item) => item.outcome === 'failed') ? 'error' : results.some((item) => item.outcome === 'blocked') ? 'info' : 'success'
        pushToast(results.map((item) => `${t(`partitionPoliciesPage.outcomes.${item.outcome}`)}${item.outcome === 'no_action' ? '' : `: ${runSummary(item)}`}`).join(' · '), worst)
        if (editing?.id === confirm.policy.id) {
          setRuns((current) => ({ loading: false, items: [...(dropRun ? [dropRun] : []), run, ...current.items] }))
          setPreviewTick((tick) => tick + 1)
        }
      }
      setConfirm(null)
      await policiesQuery.reload()
    } catch (error) {
      setConfirm(null)
      pushToast(errorMessage(error, t('partitionPoliciesPage.errors.action')), 'error', { placement: 'center', durationMs: 4200 })
    } finally {
      setActing(false)
    }
  }

  async function toggleEnabled(policy: PartitionPolicy, enabled: boolean) {
    try {
      await updatePartitionPolicy(policy.id, { enabled, lead_value: policy.lead_value, create_count: policy.create_count, run_hour: policy.run_hour, ...retentionOf(policy) })
      await policiesQuery.reload()
    } catch (error) {
      pushToast(errorMessage(error, t('partitionPoliciesPage.errors.save')), 'error')
    }
  }

  const taken = useMemo(() => new Set(policies.map((policy) => tableKey(policy.db_connection_id, policy.database_name, policy.table_name))), [policies])
  const tableOptions = useMemo(() => {
    const options = tables
      .filter((item) => !taken.has(tableKey(item.db_connection_id, item.database_name, item.table_name)))
      .map((item) => ({ value: tableKey(item.db_connection_id, item.database_name, item.table_name), label: `${item.connection_name} / ${item.database_name}.${item.table_name}` }))
    if (draft.table && !options.some((option) => option.value === draft.table)) {
      const target = splitTableKey(draft.table)
      options.unshift({ value: draft.table, label: `${tableByKey.get(draft.table)?.connection_name ?? `#${target.db_connection_id}`} / ${target.database_name}.${target.table_name}` })
    }
    return options
  }, [draft.table, tableByKey, tables, taken])

  // "Days" for a time-partitioned table, "partitions' worth of ids" for one partitioned by its AUTO_INCREMENT id.
  const kindOf = (key: string, fallback?: string) => fallback ?? tableByKey.get(key)?.assessment.kind
  const ruleText = (policy: PartitionPolicy) =>
    t(policy.key_kind === 'auto_increment' ? 'partitionPoliciesPage.rule.autoIncrement' : 'partitionPoliciesPage.rule.time', { lead: policy.lead_value, count: policy.create_count })
  // "1mo" / "1y" / "7d" for time keys, a number of ids otherwise.
  const intervalText = (interval?: string) => {
    const match = /^(\d+)(mo|y|d)$/.exec(interval ?? '')
    return match ? t(`partitionPoliciesPage.interval.${match[2]}`, { count: Number(match[1]) }) : interval ?? '—'
  }
  // Bounds are the table's own values with no time zone: show them as written, not shifted to the viewer's zone.
  const boundText = (iso: string) => (iso.slice(11, 16) === '00:00' ? iso.slice(0, 10) : `${iso.slice(0, 10)} ${iso.slice(11, 16)}`)
  const reasonText = (code?: string | null) => (code ? t(`partitionPoliciesPage.reasons.${code}`, { defaultValue: code }) : '')
  const runSummary = (run: PartitionPolicyRun) => {
    const drop = run.action === 'drop'
    if (run.outcome === 'executed') return t(!drop ? 'partitionPoliciesPage.runs.created' : run.reason_code === 'exchange' ? 'partitionPoliciesPage.runs.exchanged' : 'partitionPoliciesPage.runs.dropped', { names: run.message ?? '' })
    if (run.outcome === 'awaiting_confirmation') return t('partitionPoliciesPage.runs.awaiting', { names: run.message ?? '' })
    if (run.outcome === 'no_action') return t(drop ? 'partitionPoliciesPage.runs.noDrop' : 'partitionPoliciesPage.runs.noAction')
    return [reasonText(run.reason_code), run.message].filter(Boolean).join(' — ')
  }
  const retentionText = (policy: PartitionPolicy) =>
    policy.retention_mode !== 'none'
      ? `${t(`partitionPoliciesPage.retention.keep_${policy.retention_unit}`, { count: policy.retention_value })} · ${t(`partitionPoliciesPage.retention.${policy.retention_mode}${policy.retention_auto ? 'Auto' : 'Confirm'}Short`)}`
      : t('partitionPoliciesPage.retention.keepAll')
  const decision = preview.data?.decision
  const retention = draft.retention !== 'none' ? preview.data?.retention : undefined
  const exchanging = draft.retention === 'exchange'
  const draftKind = editing?.key_kind ?? kindOf(draft.table, decision?.kind === 'time' || decision?.kind === 'auto_increment' ? decision.kind : undefined)
  const error = policiesQuery.error ? errorMessage(policiesQuery.error, t('partitionPoliciesPage.errors.load')) : ''
  // Saving never starts a check: once today's hour has come (Asia/Taipei), the next check is tomorrow's.
  const taipeiNow = new Date(Date.now() + 8 * 3600 * 1000)
  const nextCheckIsToday = taipeiNow.getUTCHours() < Number(draft.runHour) && editing?.last_checked_on !== taipeiNow.toISOString().slice(0, 10)
  const nextCheckText = t(nextCheckIsToday ? 'partitionPoliciesPage.preview.nextToday' : 'partitionPoliciesPage.preview.nextTomorrow', { hour: draft.runHour.padStart(2, '0') })
  const hours = Array.from({ length: 24 }, (_, hour) => ({ value: String(hour), label: `${String(hour).padStart(2, '0')}:00` }))

  return (
    <div className="flex min-h-full flex-col gap-3 p-3 sm:p-4">
      <section className="flex flex-wrap items-center gap-2">
        <SearchInput aria-label={t('partitionPoliciesPage.search')} wrapperClassName="min-w-[220px] flex-1" value={keyword} onChange={(event) => setKeyword(event.target.value)} placeholder={t('partitionPoliciesPage.searchPlaceholder')} />
        <DropdownSelect
          ariaLabel={t('partitionPoliciesPage.stateFilter')}
          className="w-[190px] shrink-0"
          value={stateFilter}
          onChange={setStateFilter}
          options={['', 'enabled', 'disabled', 'attention', 'awaiting'].map((value) => ({ value, label: t(`partitionPoliciesPage.states.${value || 'all'}`) }))}
        />
        <p className="shrink-0 whitespace-nowrap px-1 text-[12px] text-muted">{t('partitionPoliciesPage.count', { shown: shown.length, total: policies.length })}</p>
        {canManage ? (
          <button type="button" onClick={() => openCreate()} className="inline-flex h-9 shrink-0 items-center gap-2 whitespace-nowrap rounded-lg bg-brand px-3 text-[12px] font-bold text-white shadow-soft transition hover:bg-brand/90">
            <Plus className="h-4 w-4" />
            {t('partitionPoliciesPage.actions.create')}
          </button>
        ) : null}
      </section>

      {error ? <InlineAlert>{error}</InlineAlert> : null}

      {!policiesQuery.loaded ? (
        <LoadingBlock message={t('partitionPoliciesPage.loading')} className="min-h-[320px] rounded-xl border-border bg-panel" />
      ) : policies.length === 0 ? (
        <EmptyBlock className="m-0">{t('partitionPoliciesPage.empty')}</EmptyBlock>
      ) : shown.length === 0 ? (
        <EmptyBlock className="m-0">{t('partitionPoliciesPage.noMatch')}</EmptyBlock>
      ) : (
        <DataTableSurface>
          <DataTableScroll aria-busy={policiesQuery.stale} className={policiesQuery.stale ? STALE_ROWS_CLASS : undefined}>
            <DataTable>
              <DataTableHead>
                <tr>
                  {(['enabled', 'connection', 'table', 'rule', 'schedule', 'lastRun', 'action'] as const).map((column) => (
                    <DataTableHeaderCell key={column}>{t(`partitionPoliciesPage.columns.${column}`)}</DataTableHeaderCell>
                  ))}
                </tr>
              </DataTableHead>
              <DataTableBody>
                {shown.map((policy) => (
                  <DataTableRow key={policy.id}>
                    <DataTableCell>
                      <Switch checked={policy.enabled} disabled={!canManage || Boolean(policy.connection_deleted_at)} onChange={(enabled) => void toggleEnabled(policy, enabled)} ariaLabel={t('partitionPoliciesPage.enabledFor', { table: `${policy.database_name}.${policy.table_name}` })} />
                    </DataTableCell>
                    <DataTableCell className="whitespace-nowrap">
                      {policy.connection_name}
                      {policy.connection_deleted_at ? <span className="ml-2 text-[11px] text-danger">{t('partitionPoliciesPage.connectionDeleted')}</span> : null}
                    </DataTableCell>
                    <DataTableCell className="whitespace-nowrap font-mono text-ink">{policy.database_name}.{policy.table_name}</DataTableCell>
                    <DataTableCell>
                      <p>{ruleText(policy)}</p>
                      <p className="mt-0.5 text-[11px] text-muted">{retentionText(policy)}</p>
                    </DataTableCell>
                    <DataTableCell className="whitespace-nowrap">{t('partitionPoliciesPage.dailyAt', { hour: String(policy.run_hour).padStart(2, '0') })}</DataTableCell>
                    <DataTableCell className="max-w-[420px]">
                      {policy.last_run ? (
                        <div className="flex items-start gap-2">
                          <Pill tone={OUTCOME_TONE[policy.last_run.outcome]}>{t(`partitionPoliciesPage.outcomes.${policy.last_run.outcome}`)}</Pill>
                          <div className="min-w-0">
                            <p className="truncate text-[12px] text-ink" title={runSummary(policy.last_run)}>{runSummary(policy.last_run)}</p>
                            <p className="text-[11px] text-muted">{formatDateTime(policy.last_run.finished_at)}</p>
                          </div>
                        </div>
                      ) : <span className="text-muted">{t('partitionPoliciesPage.neverRun')}</span>}
                      {policy.last_drop_run && policy.last_drop_run.outcome !== 'no_action' ? (
                        <div className="mt-1.5 flex items-start gap-2">
                          <Pill tone={OUTCOME_TONE[policy.last_drop_run.outcome]}>{t(`partitionPoliciesPage.outcomes.${policy.last_drop_run.outcome}`)}</Pill>
                          <p className="min-w-0 truncate text-[12px] text-ink" title={runSummary(policy.last_drop_run)}>{runSummary(policy.last_drop_run)}</p>
                        </div>
                      ) : null}
                    </DataTableCell>
                    <DataTableCell>
                      <div className="flex items-center gap-1.5 whitespace-nowrap">
                        <button type="button" onClick={() => openEdit(policy)} className="inline-flex h-8 items-center rounded-md border border-border bg-panel-soft px-3 text-[12px] font-semibold text-ink transition hover:bg-page">
                          {canManage ? t('partitionPoliciesPage.actions.manage') : t('partitionPoliciesPage.actions.view')}
                        </button>
                        {canManage && !policy.connection_deleted_at ? (
                          <button type="button" onClick={() => setConfirm({ kind: 'run', policy })} className="inline-flex h-8 items-center gap-1.5 rounded-md border border-border px-2.5 text-[12px] font-semibold text-ink transition hover:bg-panel-soft">
                            <Play className="h-3.5 w-3.5" />
                            {t('partitionPoliciesPage.actions.runNow')}
                          </button>
                        ) : null}
                      </div>
                    </DataTableCell>
                  </DataTableRow>
                ))}
              </DataTableBody>
            </DataTable>
          </DataTableScroll>
        </DataTableSurface>
      )}

      {panel ? (
        <div className="fixed inset-0 z-[110] flex justify-end bg-slate-950/28 px-3 py-3 sm:px-4 sm:py-4" {...dismiss.backdropProps}>
          <div role="dialog" aria-modal="true" aria-labelledby="partition-policy-panel-title" className="flex h-full w-full max-w-[760px] flex-col overflow-hidden rounded-xl border border-border bg-panel shadow-[0_22px_60px_rgba(15,23,42,0.18)]" {...dismiss.panelProps}>
            <div className="flex items-start justify-between border-b border-border/80 px-5 py-4">
              <div className="min-w-0">
                <p className="text-[10px] font-bold uppercase tracking-[0.16em] text-faint">{t('partitionPoliciesPage.panel.eyebrow')}</p>
                <h3 id="partition-policy-panel-title" className="mt-1 truncate text-[20px] font-bold tracking-[-0.03em] text-ink">
                  {editing ? `${editing.database_name}.${editing.table_name}` : t('partitionPoliciesPage.actions.create')}
                </h3>
              </div>
              <button type="button" onClick={dismiss.requestClose} aria-label={t('partitionPoliciesPage.actions.close')} className="inline-flex h-9 w-9 shrink-0 items-center justify-center rounded-lg border border-border bg-panel-soft text-muted transition hover:bg-page hover:text-ink">
                <X className="h-4 w-4" />
              </button>
            </div>

            {editing ? (
              <div role="tablist" className="flex gap-1 border-b border-border/80 px-5">
                {(['settings', 'runs'] as const).map((tab) => (
                  <button key={tab} type="button" role="tab" aria-selected={panelTab === tab} onClick={() => setPanelTab(tab)} className={`-mb-px border-b-2 px-3 py-2.5 text-[13px] font-semibold transition ${panelTab === tab ? 'border-accent text-ink' : 'border-transparent text-muted hover:text-ink'}`}>
                    {t(`partitionPoliciesPage.panel.${tab}`)}
                  </button>
                ))}
              </div>
            ) : null}

            <div className="min-h-0 flex-1 overflow-y-auto px-5 py-4">
              <form id="partition-policy-form" onSubmit={(event) => void handleSave(event)} className={panelTab === 'settings' ? 'grid gap-4' : 'hidden'}>
                <label className="grid gap-1.5 text-[12px] font-medium text-muted">
                  {t('partitionPoliciesPage.fields.table')}
                  {editing ? (
                    <p className="rounded-lg border border-border bg-panel-soft px-3 py-2 font-mono text-[13px] text-ink">{editing.connection_name} / {editing.database_name}.{editing.table_name}</p>
                  ) : (
                    <DropdownSelect ariaLabel={t('partitionPoliciesPage.fields.table')} value={draft.table} onChange={(table) => setDraft((current) => ({ ...current, table }))} searchable disabled={saving} options={[{ value: '', label: t('partitionPoliciesPage.fields.pickTable') }, ...tableOptions]} />
                  )}
                  {!editing ? <span className="text-[11px] font-normal text-muted">{t('partitionPoliciesPage.fields.tableHelp')}</span> : null}
                </label>

                <div className="grid gap-3 sm:grid-cols-3">
                  <label className="grid gap-1.5 text-[12px] font-medium text-muted">
                    {t(draftKind === 'auto_increment' ? 'partitionPoliciesPage.fields.leadPartitions' : 'partitionPoliciesPage.fields.leadDays')}
                    <input aria-label={t('partitionPoliciesPage.fields.lead')} type="number" min={1} max={3650} value={draft.lead} disabled={!canManage || saving} onChange={(event) => setDraft((current) => ({ ...current, lead: event.target.value }))} className="h-10 rounded-lg border border-border bg-panel-soft px-3 text-[13px] text-ink outline-none focus:border-accent focus:ring-2 focus:ring-accent/20 disabled:opacity-60" />
                  </label>
                  <label className="grid gap-1.5 text-[12px] font-medium text-muted">
                    {t('partitionPoliciesPage.fields.count')}
                    <input aria-label={t('partitionPoliciesPage.fields.count')} type="number" min={1} max={24} value={draft.count} disabled={!canManage || saving} onChange={(event) => setDraft((current) => ({ ...current, count: event.target.value }))} className="h-10 rounded-lg border border-border bg-panel-soft px-3 text-[13px] text-ink outline-none focus:border-accent focus:ring-2 focus:ring-accent/20 disabled:opacity-60" />
                  </label>
                  <label className="grid gap-1.5 text-[12px] font-medium text-muted">
                    {t('partitionPoliciesPage.fields.runHour')}
                    <DropdownSelect ariaLabel={t('partitionPoliciesPage.fields.runHour')} value={draft.runHour} onChange={(runHour) => setDraft((current) => ({ ...current, runHour }))} disabled={!canManage || saving} options={hours} />
                  </label>
                </div>
                <p className="text-[11px] text-muted">{t(draftKind === 'auto_increment' ? 'partitionPoliciesPage.fields.helpAutoIncrement' : 'partitionPoliciesPage.fields.helpTime')}</p>
                {!numbersValid ? <InlineAlert tone="warning">{t('partitionPoliciesPage.errors.numbers')}</InlineAlert> : null}

                <section className="grid gap-3 rounded-lg border border-border px-3 py-3" aria-label={t('partitionPoliciesPage.retention.title')}>
                  <div className="grid gap-3 sm:grid-cols-3">
                    <label className="grid gap-1.5 text-[12px] font-medium text-muted">
                      {t('partitionPoliciesPage.retention.title')}
                      <DropdownSelect ariaLabel={t('partitionPoliciesPage.retention.title')} value={draft.retention} onChange={(value) => setDraft((current) => ({ ...current, retention: value as Draft['retention'], keepUnit: draftKind === 'auto_increment' ? 'partitions' : current.keepUnit }))} disabled={!canManage || saving}
                        options={[{ value: 'none', label: t('partitionPoliciesPage.retention.keepAll') }, { value: 'drop', label: t('partitionPoliciesPage.retention.drop') }, { value: 'exchange', label: t('partitionPoliciesPage.retention.exchange') }]} />
                    </label>
                    {draft.retention !== 'none' ? (
                      <>
                        <label className="grid gap-1.5 text-[12px] font-medium text-muted">
                          {t('partitionPoliciesPage.retention.keep')}
                          <input aria-label={t('partitionPoliciesPage.retention.keep')} type="number" min={1} max={3650} value={draft.keep} disabled={!canManage || saving} onChange={(event) => setDraft((current) => ({ ...current, keep: event.target.value }))} className="h-10 rounded-lg border border-border bg-panel-soft px-3 text-[13px] text-ink outline-none focus:border-accent focus:ring-2 focus:ring-accent/20 disabled:opacity-60" />
                        </label>
                        <label className="grid gap-1.5 text-[12px] font-medium text-muted">
                          {t('partitionPoliciesPage.retention.unit')}
                          <DropdownSelect ariaLabel={t('partitionPoliciesPage.retention.unit')} value={draft.keepUnit} onChange={(value) => setDraft((current) => ({ ...current, keepUnit: value as Draft['keepUnit'] }))} disabled={!canManage || saving}
                            options={[...(draftKind === 'auto_increment' ? [] : [{ value: 'days', label: t('partitionPoliciesPage.retention.unitDays') }]), { value: 'partitions', label: t('partitionPoliciesPage.retention.unitPartitions') }]} />
                        </label>
                      </>
                    ) : null}
                  </div>
                  <p className="text-[11px] text-muted">{t(draft.retention !== 'none' ? (draft.keepUnit === 'days' ? 'partitionPoliciesPage.retention.helpDays' : 'partitionPoliciesPage.retention.helpPartitions') : 'partitionPoliciesPage.retention.helpOff')}</p>
                  {exchanging ? (
                    <label className="grid gap-1.5 text-[12px] font-medium text-muted">
                      {t('partitionPoliciesPage.retention.archiveDatabase')}
                      <input aria-label={t('partitionPoliciesPage.retention.archiveDatabase')} type="text" maxLength={64} value={draft.archiveDatabase} disabled={!canManage || saving} placeholder={t('partitionPoliciesPage.retention.archiveDatabasePlaceholder', { database: splitTableKey(draft.table).database_name || '—' })} onChange={(event) => setDraft((current) => ({ ...current, archiveDatabase: event.target.value }))} className="h-10 rounded-lg border border-border bg-panel-soft px-3 font-mono text-[13px] text-ink outline-none focus:border-accent focus:ring-2 focus:ring-accent/20 disabled:opacity-60" />
                      <span className="text-[11px] font-normal text-muted">{t('partitionPoliciesPage.retention.archiveHelp', { table: splitTableKey(draft.table).table_name || 't_order' })}</span>
                    </label>
                  ) : null}
                  {draft.retention !== 'none' ? (
                    <label className="flex items-center justify-between gap-3 rounded-lg border border-border bg-panel-soft px-3 py-2.5">
                      <span>
                        <span className="block text-[12px] font-semibold text-ink">{t(exchanging ? 'partitionPoliciesPage.retention.autoExchange' : 'partitionPoliciesPage.retention.auto')}</span>
                        <span className="block text-[11px] text-muted">{t(`partitionPoliciesPage.retention.${exchanging ? 'exchangeAuto' : 'auto'}${draft.autoDrop ? 'On' : 'Off'}Help`)}</span>
                      </span>
                      <Switch checked={draft.autoDrop} disabled={!canManage || saving} onChange={(autoDrop) => setDraft((current) => ({ ...current, autoDrop }))} ariaLabel={t(exchanging ? 'partitionPoliciesPage.retention.autoExchange' : 'partitionPoliciesPage.retention.auto')} />
                    </label>
                  ) : null}
                </section>

                <label className="flex items-center justify-between gap-3 rounded-lg border border-border bg-panel-soft px-3 py-2.5">
                  <span>
                    <span className="block text-[12px] font-semibold text-ink">{t('partitionPoliciesPage.fields.enabled')}</span>
                    <span className="block text-[11px] text-muted">{t('partitionPoliciesPage.fields.enabledHelp')}</span>
                  </span>
                  <Switch checked={draft.enabled} disabled={!canManage || saving} onChange={(enabled) => setDraft((current) => ({ ...current, enabled }))} ariaLabel={t('partitionPoliciesPage.fields.enabled')} />
                </label>

                <section className="rounded-lg border border-border" aria-label={t('partitionPoliciesPage.preview.title')}>
                  <div className="flex items-center justify-between border-b border-border/80 px-3 py-2">
                    <p className="text-[12px] font-semibold text-ink">{t('partitionPoliciesPage.preview.title')}</p>
                    {preview.loading ? <Loader2 className="h-3.5 w-3.5 animate-spin text-muted" /> : null}
                  </div>
                  <div className="grid gap-2 px-3 py-3 text-[12px]">
                    {!draft.table ? (
                      <p className="text-muted">{t('partitionPoliciesPage.preview.pickTable')}</p>
                    ) : preview.error ? (
                      <InlineAlert>{preview.error}</InlineAlert>
                    ) : !decision ? (
                      <p className="text-muted">{t('partitionPoliciesPage.preview.reading')}</p>
                    ) : (
                      <>
                        <p className="text-muted">
                          {decision.kind === 'auto_increment'
                            ? t('partitionPoliciesPage.preview.stateAutoIncrement', { interval: decision.interval ?? '—', bound: decision.last_bound ?? '—', remaining: decision.remaining_values ?? '—' })
                            : decision.kind === 'time'
                              ? t('partitionPoliciesPage.preview.stateTime', { interval: intervalText(decision.interval), bound: decision.last_bound_at ? boundText(decision.last_bound_at) : decision.last_bound ?? '—', remaining: decision.remaining_days ?? '—' })
                              : null}
                          {decision.has_maxvalue ? ` ${t('partitionPoliciesPage.preview.hasMaxValue', { name: decision.maxvalue_partition ?? '' })}` : ''}
                        </p>
                        {decision.action === 'blocked' ? (
                          <InlineAlert tone={preview.data?.can_save ? 'warning' : 'error'}>{reasonText(decision.reason_code)}</InlineAlert>
                        ) : decision.action === 'none' ? (
                          <InlineAlert tone="info">{t('partitionPoliciesPage.preview.none')}</InlineAlert>
                        ) : (
                          <>
                            <InlineAlert tone="warning">{t(decision.statement === 'reorganize' ? 'partitionPoliciesPage.preview.willReorganize' : 'partitionPoliciesPage.preview.willAdd', { count: decision.partitions.length })}</InlineAlert>
                            {!decision.name_inferred ? <InlineAlert tone="warning">{t('partitionPoliciesPage.preview.nameGuess')}</InlineAlert> : null}
                            <ExpandableSql value={decision.sql ?? ''} showToggle={false} />
                          </>
                        )}
                        {retention && retention.action !== 'off' ? (
                          <div className="mt-1 grid gap-2 border-t border-border/80 pt-3" aria-label={t('partitionPoliciesPage.retention.previewTitle')}>
                            <p className="font-semibold text-ink">{t('partitionPoliciesPage.retention.previewTitle')}</p>
                            {retention.action === 'blocked' ? (
                              <InlineAlert tone="error">{[reasonText(retention.reason_code), retention.detail].filter(Boolean).join(' — ')}</InlineAlert>
                            ) : retention.action === 'none' ? (
                              <InlineAlert tone="info">{t('partitionPoliciesPage.retention.nothingExpired', { closed: retention.closed })}</InlineAlert>
                            ) : (
                              <>
                                <InlineAlert tone="warning">{t(`partitionPoliciesPage.retention.will${exchanging ? 'Exchange' : 'Drop'}${draft.autoDrop ? 'Auto' : 'Confirm'}`, { count: retention.partitions.length, kept: retention.kept })}</InlineAlert>
                                <ul className="max-h-[168px] overflow-y-auto rounded-lg border border-border text-[12px]">
                                  {retention.partitions.map((partition) => (
                                    <li key={partition.name} className="flex items-center justify-between gap-3 border-b border-border/60 px-3 py-1.5 last:border-b-0">
                                      <span className="font-mono text-ink">
                                        {partition.name}
                                        {partition.archive_table ? <span className="text-muted"> → {retention.archive_database}.{partition.archive_table}</span> : null}
                                        {partition.resumes ? <span className="ml-2 font-sans text-[11px] text-muted">{t('partitionPoliciesPage.retention.resumes')}</span> : null}
                                      </span>
                                      <span className="text-muted">{t('partitionPoliciesPage.retention.partitionLine', { bound: partition.bound, rows: partition.rows.toLocaleString() })}</span>
                                    </li>
                                  ))}
                                </ul>
                                {/* An exchange is four statements per partition: let the DBA open the whole list. */}
                                <ExpandableSql value={retention.sql ?? ''} showToggle={exchanging} />
                                {editing && canManage ? (
                                  dirty ? (
                                    <p className="text-muted">{t('partitionPoliciesPage.retention.saveFirst')}</p>
                                  ) : (
                                    <button type="button" disabled={preview.loading || saving} onClick={() => setConfirm({ kind: 'drop', policy: editing, names: retention.partitions.map((partition) => partition.name), exchange: exchanging })} className="inline-flex h-9 w-fit items-center rounded-lg border border-danger/20 bg-red-100 px-4 text-[12px] font-semibold text-danger transition hover:bg-red-200 disabled:opacity-50 dark:bg-red-950/60">
                                      {t(exchanging ? 'partitionPoliciesPage.retention.confirmExchange' : 'partitionPoliciesPage.retention.confirmDrop', { count: retention.partitions.length })}
                                    </button>
                                  )
                                ) : null}
                              </>
                            )}
                            {retention.next ? (
                              <p className="text-muted">
                                {t(retention.next.at ? 'partitionPoliciesPage.retention.nextAt' : retention.next.at_id ? 'partitionPoliciesPage.retention.nextAtId' : 'partitionPoliciesPage.retention.nextUnknown',
                                  { name: retention.next.name, bound: retention.next.bound, date: retention.next.at ? boundText(retention.next.at) : '', id: retention.next.at_id ?? '' })}
                              </p>
                            ) : null}
                          </div>
                        ) : null}
                        {draft.enabled && decision.action !== 'blocked' ? <p className="text-muted">{nextCheckText}</p> : null}
                      </>
                    )}
                  </div>
                </section>

                {editing && canManage ? (
                  <div className="flex items-center justify-between gap-3 rounded-lg border border-danger/20 bg-red-50 px-3 py-3 dark:bg-red-950/40">
                    <div>
                      <p className="text-[12px] font-semibold text-danger">{t('partitionPoliciesPage.actions.delete')}</p>
                      <p className="mt-1 text-[11px] text-danger/80">{t('partitionPoliciesPage.deleteHelp')}</p>
                    </div>
                    <button type="button" onClick={() => setConfirm({ kind: 'delete', policy: editing })} disabled={saving} className="inline-flex h-9 shrink-0 items-center rounded-lg border border-danger/20 bg-red-100 px-4 text-[12px] font-semibold text-danger transition hover:bg-red-200 disabled:opacity-50 dark:bg-red-950/60">
                      {t('partitionPoliciesPage.actions.delete')}
                    </button>
                  </div>
                ) : null}
              </form>

              {editing && panelTab === 'runs' ? (
                runs.loading ? (
                  <LoadingBlock className="min-h-[200px] rounded-xl border-border bg-panel" />
                ) : runs.items.length === 0 ? (
                  <EmptyBlock size="compact">{t('partitionPoliciesPage.neverRun')}</EmptyBlock>
                ) : (
                  <ul className="grid gap-2">
                    {runs.items.map((run) => (
                      <li key={run.id} className="rounded-lg border border-border px-3 py-2.5">
                        <div className="flex flex-wrap items-center gap-2">
                          <Pill tone={OUTCOME_TONE[run.outcome]}>{t(`partitionPoliciesPage.outcomes.${run.outcome}`)}</Pill>
                          <span className="text-[11px] font-semibold text-muted">{t(run.action === 'drop' ? 'partitionPoliciesPage.runs.partDrop' : 'partitionPoliciesPage.runs.partCreate')}</span>
                          <span className="text-[12px] text-ink">{formatDateTime(run.finished_at, true)}</span>
                          <span className="text-[11px] text-muted">{run.trigger_kind === 'manual' ? t('partitionPoliciesPage.runs.manual', { name: run.actor_name ?? '' }) : t('partitionPoliciesPage.runs.schedule')}</span>
                        </div>
                        <p className="mt-1.5 text-[12px] text-ink">{runSummary(run)}</p>
                        {run.sql_text ? <div className="mt-2"><ExpandableSql value={run.sql_text} /></div> : null}
                      </li>
                    ))}
                  </ul>
                )
              ) : null}
            </div>

            <div className="border-t border-border/80 bg-panel px-5 py-3">
              {panelError ? <InlineAlert className="mb-3">{panelError}</InlineAlert> : null}
              <div className="flex items-center justify-between gap-3">
                <p className="text-[12px] text-muted">{t('partitionPoliciesPage.panel.footer')}</p>
                {canManage ? (
                  <button type="submit" form="partition-policy-form" disabled={saving || !numbersValid || !draft.table || preview.loading || preview.data?.can_save === false || Boolean(preview.error) || (editing !== null && !dirty)} className="inline-flex h-10 min-w-[160px] shrink-0 items-center justify-center gap-2 rounded-lg bg-brand px-4 text-[13px] font-bold text-white shadow-soft transition hover:bg-brand/90 disabled:opacity-50">
                    {saving ? <Loader2 className="h-4 w-4 animate-spin" /> : null}
                    {editing ? t('partitionPoliciesPage.actions.save') : t('partitionPoliciesPage.actions.create')}
                  </button>
                ) : null}
              </div>
            </div>
          </div>
        </div>
      ) : null}

      {dismiss.discardDialog}

      <ConfirmDialog
        open={confirm !== null}
        title={confirm?.kind === 'delete' ? t('partitionPoliciesPage.confirm.deleteTitle') : confirm?.kind === 'drop' ? t(confirm.exchange ? 'partitionPoliciesPage.confirm.exchangeTitle' : 'partitionPoliciesPage.confirm.dropTitle', { count: confirm.names.length }) : t('partitionPoliciesPage.confirm.runTitle')}
        description={confirm ? (
          confirm.kind === 'drop'
            ? t(confirm.exchange ? 'partitionPoliciesPage.confirm.exchangeBody' : 'partitionPoliciesPage.confirm.dropBody', { table: `${confirm.policy.database_name}.${confirm.policy.table_name}`, connection: confirm.policy.connection_name, names: confirm.names.join(', ') })
            : t(confirm.kind === 'delete' ? 'partitionPoliciesPage.confirm.deleteBody' : confirm.policy.retention_mode !== 'none' && confirm.policy.retention_auto ? (confirm.policy.retention_mode === 'exchange' ? 'partitionPoliciesPage.confirm.runBodyAutoExchange' : 'partitionPoliciesPage.confirm.runBodyAutoDrop') : 'partitionPoliciesPage.confirm.runBody', { table: `${confirm.policy.database_name}.${confirm.policy.table_name}`, connection: confirm.policy.connection_name })
        ) : null}
        confirmLabel={confirm?.kind === 'delete' ? t('partitionPoliciesPage.actions.delete') : confirm?.kind === 'drop' ? t(confirm.exchange ? 'partitionPoliciesPage.retention.confirmExchange' : 'partitionPoliciesPage.retention.confirmDrop', { count: confirm.names.length }) : t('partitionPoliciesPage.actions.runNow')}
        tone={confirm?.kind === 'run' || (confirm?.kind === 'drop' && confirm.exchange) ? 'default' : 'danger'}
        loading={acting}
        onCancel={() => !acting && setConfirm(null)}
        onConfirm={() => void handleConfirm()}
      />
    </div>
  )
}
