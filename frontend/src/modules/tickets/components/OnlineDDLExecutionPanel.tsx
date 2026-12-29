import { useEffect, useMemo, useState } from 'react'
import { createPortal } from 'react-dom'
import type { ReactNode } from 'react'
import { Loader2, Pause, Play, Settings2, Square, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { formatDateTime, formatNumber } from '@/shared/lib/format'
import type { ExecutionPlanItem, OnlineDDLMode, OnlineDDLParameters, OnlineDDLRun, TicketExecution } from '@/shared/types/ticket'
import { controlOnlineDDL, dryRunOnlineDDL, getOnlineDDLRun, tuneOnlineDDL } from '@/modules/tickets/api'
import { i18n } from '@/shared/i18n/i18n'
import { DropdownSelect } from '@/shared/ui/DropdownSelect'
import { apiErrorText } from '@/modules/tickets/executionPlanErrors'

type Props = {
  ticketRef: string
  execution: TicketExecution
  run?: OnlineDDLRun
  /** unavailable: enabled in Settings but the target cannot run it (e.g. gh-ost without ROW binlog). */
  modes: Partial<Record<OnlineDDLMode, { enabled: boolean; unavailable?: boolean }>>
  /** False when the statement is not a single ALTER TABLE, which gh-ost/pt-osc cannot run. */
  onlineDDLEligible?: boolean
  canExecute: boolean
  canStop: boolean
  busy: boolean
  onExecute: (mode: 'native' | OnlineDDLMode, parameters?: OnlineDDLParameters) => Promise<void>
  onRunChange: (run: OnlineDDLRun) => void
  /** The platform's plan for this statement; its mode and parameters are the defaults of the panel. */
  plan?: ExecutionPlanItem
  /** Saves the mode / parameters picked here into the plan, which whole-ticket execution follows. */
  onPlanSave?: (mode: 'native' | OnlineDDLMode, parameters?: OnlineDDLParameters, preset?: string) => Promise<void>
  /** True while the ticket runs by its plan: the statement cannot be started or changed from here. */
  planLocked?: boolean
}

type PanelMode = 'native' | OnlineDDLMode | ''

// Statements where either choice can cost something: the platform leaves them to the executor and the
// panel shows what each mode risks before the choice is saved.
const riskyReasons = new Set(['unique_key_change', 'narrowing_change'])

function planMode(plan?: ExecutionPlanItem): PanelMode {
  return plan ? plan.mode : 'native'
}

const ghostDefaults: OnlineDDLParameters = {
  schema_version: 'v1',
  ghost: { max_load_threads_running: 10, critical_load_threads_running: 20, chunk_size: 1000, dml_batch_size: 50, nice_ratio: 0.2, max_lag_millis: 1500, cut_over_lock_timeout_seconds: 3 },
}
const ptoscDefaults: OnlineDDLParameters = {
  schema_version: 'v1',
  ptosc: { chunk_size: 1000, max_load_threads_running: 25, critical_load_threads_running: 50, max_lag_seconds: 1, check_interval_seconds: 1, alter_foreign_keys_method: 'none' },
}
const activeStatuses = new Set(['queued', 'running', 'paused', 'cancel_requested'])

export function OnlineDDLExecutionPanel(props: Props) {
  const { t } = useTranslation()
  const [mode, setMode] = useState<PanelMode>(props.run?.mode ?? planMode(props.plan))
  const [parameters, setParameters] = useState<OnlineDDLParameters>(() => props.run?.effective_parameters ?? props.plan?.parameters ?? ghostDefaults)
  const [riskMode, setRiskMode] = useState<'native' | OnlineDDLMode | null>(null)
  const [modalOpen, setModalOpen] = useState(false)
  const [error, setError] = useState('')
  // Status refresh failures (e.g. network dropped while the laptop slept) are kept
  // apart from action errors and cleared by the next successful refresh.
  const [pollError, setPollError] = useState('')
  const [acting, setActing] = useState('')
  const [dryRun, setDryRun] = useState<{ success: boolean; stdout?: string; stderr?: string; output_truncated: boolean; error_code?: string }>()
  const run = props.run
  const { ticketRef, onRunChange } = props
  const executionId = props.execution.id

  useEffect(() => {
    if (run) {
      setMode(run.mode)
      setParameters(run.effective_parameters)
    }
  }, [run])

  // Follow the saved plan (someone else may have changed it, or a dry-run switched the tool).
  const plan = props.plan
  const planVersion = plan?.version
  useEffect(() => {
    if (run || !plan) return
    setMode(plan.mode)
    if (plan.parameters) setParameters(plan.parameters)
    // eslint-disable-next-line react-hooks/exhaustive-deps -- keyed on the plan version, not its identity
  }, [planVersion, run])

  useEffect(() => {
    if (!run || !activeStatuses.has(run.status)) return
    const controller = new AbortController()
    const refresh = () => {
      getOnlineDDLRun(ticketRef, executionId, controller.signal)
        .then((next) => {
          setPollError('')
          onRunChange(next)
        })
        .catch((refreshError: unknown) => {
          if (!(refreshError instanceof DOMException && refreshError.name === 'AbortError')) setPollError(errorMessage(refreshError, i18n.t('onlineDDLPanel.errors.refresh')))
        })
    }
    // Refresh right away when the tab comes back or the network returns instead of
    // waiting for the next tick (timers are throttled while the machine sleeps).
    const refreshWhenVisible = () => {
      if (document.visibilityState === 'visible') refresh()
    }
    const timer = window.setInterval(refresh, 2000)
    document.addEventListener('visibilitychange', refreshWhenVisible)
    window.addEventListener('online', refresh)
    return () => {
      controller.abort()
      window.clearInterval(timer)
      document.removeEventListener('visibilitychange', refreshWhenVisible)
      window.removeEventListener('online', refresh)
    }
  }, [executionId, onRunChange, ticketRef, run])

  // A statement whose dry-run failed was never sent to the database, so its mode can still change before a retry.
  const dryRunFailed = props.execution.status === 'failed' && props.execution.interruption_reason === 'dry_run_failed'
  const editable = (props.execution.status === 'pending' || dryRunFailed) && !run && !props.planLocked && plan?.status !== 'confirming'
  const savesToPlan = Boolean(plan && props.onPlanSave && props.canExecute)
  // A statement whose plan still waits for a person cannot be run from its row either; items the platform
  // confirmed on its own run without an extra step.
  const planBlocksExecute = Boolean(plan && plan.status !== 'confirmed')
  const risky = Boolean(plan && plan.status === 'needs_manual' && riskyReasons.has(plan.reasons?.reason ?? ''))
  const parameterRows = useMemo(() => mode === 'gh-ost'
    ? [
        ['max_load_threads_running', t('onlineDDLPanel.parameters.maxLoad'), 1, 10000],
        ['critical_load_threads_running', t('onlineDDLPanel.parameters.criticalLoad'), 2, 100000],
        ['chunk_size', t('onlineDDLPanel.parameters.chunkSize'), 100, 100000],
        ['dml_batch_size', t('onlineDDLPanel.parameters.dmlBatchSize'), 1, 100],
        ['nice_ratio', t('onlineDDLPanel.parameters.niceRatio'), 0, 100],
        ['max_lag_millis', t('onlineDDLPanel.parameters.maxLagMs'), 100, 60000],
        ['cut_over_lock_timeout_seconds', t('onlineDDLPanel.parameters.cutoverTimeout'), 1, 60],
      ] as const
    : [
        ['chunk_size', t('onlineDDLPanel.parameters.chunkSize'), 100, 100000],
        ['max_load_threads_running', t('onlineDDLPanel.parameters.maxLoad'), 1, 10000],
        ['critical_load_threads_running', t('onlineDDLPanel.parameters.criticalLoad'), 2, 100000],
        ['max_lag_seconds', t('onlineDDLPanel.parameters.maxLagSeconds'), 1, 60],
        ['check_interval_seconds', t('onlineDDLPanel.parameters.checkInterval'), 1, 60],
      ] as const, [mode, t])

  function selectMode(next: 'native' | OnlineDDLMode) {
    if (risky && savesToPlan) {
      // The executor reads what each mode risks before the choice is saved.
      setRiskMode(next)
      return
    }
    applyMode(next)
  }

  function applyMode(next: 'native' | OnlineDDLMode) {
    const nextParameters = next === 'gh-ost' ? ghostDefaults : next === 'pt-osc' ? ptoscDefaults : undefined
    setMode(next)
    setError('')
    setDryRun(undefined)
    if (nextParameters) setParameters(nextParameters)
    setModalOpen(next !== 'native')
    // Native has nothing to configure, so it is saved at once. An external tool is only a draft until
    // the executor presses "Save to plan" in the settings dialog; closing the dialog discards it.
    if (savesToPlan && next === 'native') void act('plan', () => props.onPlanSave!(next))
  }

  // With a plan, the dialog edits a draft: leaving it without saving goes back to what the plan holds.
  function closeModal() {
    setModalOpen(false)
    if (!savesToPlan || !plan || run) return
    setMode(plan.mode)
    setParameters(plan.parameters ?? ghostDefaults)
    setDryRun(undefined)
    setError('')
  }

  async function savePlanChoice() {
    const tool = mode as OnlineDDLMode
    const defaults = tool === 'gh-ost' ? ghostDefaults : ptoscDefaults
    await props.onPlanSave!(tool, parameters, JSON.stringify(parameters) === JSON.stringify(defaults) ? 'standard' : 'custom')
    setModalOpen(false)
  }

  function updateNumber(key: string, value: number) {
    setParameters((current) => mode === 'gh-ost'
      ? { ...current, ghost: { ...current.ghost!, [key]: value } }
      : { ...current, ptosc: { ...current.ptosc!, [key]: value } })
  }

  async function act(name: string, action: () => Promise<OnlineDDLRun | void>) {
    setActing(name)
    setError('')
    try {
      const next = await action()
      if (next) props.onRunChange(next)
    } catch (actionError) {
      setError(errorMessage(actionError, t('onlineDDLPanel.errors.action')))
    } finally {
      setActing('')
    }
  }

  const eligible = props.onlineDDLEligible !== false
  const modeDisabled = mode !== 'native' && mode !== '' && (!eligible || props.modes[mode]?.enabled !== true || props.modes[mode]?.unavailable === true)
  return (
    <div className="flex items-center gap-2" title={plan && !run && props.execution.status === 'pending' ? planReasonText(plan, t) || undefined : undefined}>
      <DropdownSelect
        ariaLabel={t('onlineDDLPanel.executionMode', { seq: props.execution.seq })}
        value={mode}
        disabled={!editable}
        onChange={(value) => { if (value !== '') selectMode(value as 'native' | OnlineDDLMode) }}
        options={[
          ...(mode === '' ? [{ value: '', label: t('executionPlan.chooseMode'), disabled: true }] : []),
          { value: 'native', label: t('onlineDDLPanel.native') },
          ...(['gh-ost', 'pt-osc'] as const).flatMap((tool) => props.modes[tool] ? [{
            value: tool,
            label: `${tool}${!eligible || props.modes[tool].enabled ? (eligible && props.modes[tool].unavailable ? t(`onlineDDLPanel.unavailableSuffix.${tool}`) : '') : t('onlineDDLPanel.disabledSuffix')}`,
            disabled: !eligible || !props.modes[tool].enabled || props.modes[tool].unavailable === true,
          }] : []),
        ]}
        menuPortal
        className="w-[100px] shrink-0"
        triggerClassName="h-8"
      />
      {mode !== 'native' && mode !== '' ? (
        <button type="button" aria-label={t(run ? 'onlineDDLPanel.manage' : 'onlineDDLPanel.configure', { seq: props.execution.seq, mode })} onClick={() => setModalOpen(true)} className="inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border border-border bg-panel text-muted transition hover:bg-panel-soft hover:text-ink">
          <Settings2 className="h-3.5 w-3.5" />
        </button>
      ) : null}
      {props.execution.status === 'pending' && props.canExecute && !run && !props.planLocked ? (
        <button type="button" disabled={props.busy || Boolean(acting) || mode === '' || planBlocksExecute} title={planBlocksExecute && plan ? planBlockedText(plan, t) : undefined} onClick={() => void act('execute', () => props.onExecute(mode as 'native' | OnlineDDLMode, mode === 'native' ? undefined : parameters))} className="inline-flex h-8 shrink-0 items-center gap-1.5 rounded-lg bg-brand px-2.5 text-[12px] font-semibold text-brand-fg disabled:cursor-not-allowed disabled:opacity-50">
          {acting === 'execute' || props.busy || plan?.status === 'confirming' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Play className="h-3.5 w-3.5" />} {t('onlineDDLPanel.actions.execute')}
        </button>
      ) : null}
      {riskMode ? createPortal(
        <PlanRiskDialog
          seq={props.execution.seq}
          plan={plan!}
          chosen={riskMode}
          onCancel={() => setRiskMode(null)}
          onConfirm={() => { const next = riskMode; setRiskMode(null); applyMode(next) }}
        />, document.body) : null}
      {error && !modalOpen ? <span role="alert" className="max-w-[260px] text-[11px] leading-4 text-rose-700 dark:text-rose-300">{error}</span> : null}
      {modalOpen && mode !== 'native' && mode !== '' ? createPortal(
        <div className="motion-overlay fixed inset-0 z-50 flex items-center justify-center bg-slate-950/35 p-4" role="presentation">
          <div role="dialog" aria-modal="true" aria-labelledby={`online-ddl-title-${props.execution.id}`} className="max-h-[calc(100vh-2rem)] w-full max-w-4xl overflow-y-auto rounded-card border border-border bg-panel shadow-card">
            <div className="sticky top-0 z-10 flex items-start justify-between gap-4 border-b border-border bg-panel px-5 py-4">
              <div>
                <h3 id={`online-ddl-title-${props.execution.id}`} className="text-[16px] font-semibold text-ink">{t('onlineDDLPanel.statement', { seq: props.execution.seq })} · {mode}</h3>
                <p className="mt-1 text-[12px] text-muted">{t(`onlineDDLPanel.descriptions.${mode}`)}</p>
              </div>
              <button type="button" aria-label={t('onlineDDLPanel.closeSettings')} onClick={closeModal} disabled={Boolean(acting)} className="inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-lg text-muted transition hover:bg-panel-soft hover:text-ink disabled:opacity-50"><X className="h-4 w-4" /></button>
            </div>
            <div className="p-5">
              {run ? <div className="mb-4 flex items-center gap-2"><span className="rounded-full border border-border bg-panel-soft px-2 py-1 text-[11px] font-semibold text-muted">{run.mode} · {run.status}</span></div> : null}
              <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
                {parameterRows.map(([key, label, min, max]) => {
                  const source = mode === 'gh-ost' ? parameters.ghost : parameters.ptosc
                  return <NumberField key={key} label={label} value={Number(source?.[key as keyof typeof source] ?? 0)} min={min} max={max} disabled={!editable} onChange={(value) => updateNumber(key, value)} />
                })}
                {mode === 'pt-osc' ? (
                  <label className="grid gap-1 text-[11px] font-semibold text-muted">{t('onlineDDLPanel.foreignKeyMethod')}
                    <DropdownSelect
                      ariaLabel={t('onlineDDLPanel.foreignKeyMethod')}
                      disabled={!editable}
                      value={parameters.ptosc?.alter_foreign_keys_method ?? 'none'}
                      onChange={(value) => setParameters((current) => ({ ...current, ptosc: { ...current.ptosc!, alter_foreign_keys_method: value as NonNullable<OnlineDDLParameters['ptosc']>['alter_foreign_keys_method'] } }))}
                      options={[
                        { value: 'none', label: t('onlineDDLPanel.foreignKeyMethods.none') },
                        { value: 'auto', label: t('onlineDDLPanel.foreignKeyMethods.auto') },
                        { value: 'rebuild_constraints', label: t('onlineDDLPanel.foreignKeyMethods.rebuild') },
                        { value: 'drop_swap', label: t('onlineDDLPanel.foreignKeyMethods.dropSwap') },
                      ]}
                      menuPortal
                    />
                  </label>
                ) : null}
              </div>
              {run && run.status !== 'planned' ? <RunStatus run={run} /> : null}
              {editable && savesToPlan ? <p className="mt-3 text-[12px] leading-5 text-muted">{t('executionPlan.draftHint')}</p> : null}
              {plan && !run && plan.mode === mode ? <PlanDryRunResult plan={plan} /> : null}
              {run?.mode === 'gh-ost' && (run.status === 'running' || run.status === 'paused') && props.canStop ? <RuntimeTuning run={run} busy={Boolean(acting)} onTune={(key, value) => act('tune', () => tuneOnlineDDL(props.ticketRef, props.execution.id, run.version, { [key]: value }))} /> : null}
              {run?.mode === 'pt-osc' && activeStatuses.has(run.status) ? <p className="mt-3 text-[11px] text-muted">{t('onlineDDLPanel.ptoscReadOnly')}</p> : null}
              {pollError && run && activeStatuses.has(run.status) ? <p role="status" className="mt-4 text-[12px] text-amber-700 dark:text-amber-300">{pollError}</p> : null}
              {error ? <p role="alert" className="mt-4 text-[12px] text-rose-700 dark:text-rose-300">{error}</p> : null}
              {dryRun ? <div className={`mt-4 rounded-md border p-3 text-[12px] ${dryRun.success ? 'border-emerald-300 bg-emerald-50 dark:bg-emerald-950/30' : 'border-rose-300 bg-rose-50 dark:bg-rose-950/30'}`}><p className="font-semibold text-ink">{t(dryRun.success ? 'onlineDDLPanel.dryRun.succeeded' : 'onlineDDLPanel.dryRun.failed')}{dryRun.output_truncated ? t('onlineDDLPanel.dryRun.truncated') : ''}</p>{dryRun.error_code ? <p className="mt-1 text-muted">{dryRun.error_code}</p> : null}{dryRun.stdout ? <pre className="mt-2 max-h-48 overflow-auto whitespace-pre-wrap text-[11px] text-ink">{dryRun.stdout}</pre> : null}{dryRun.stderr ? <pre className="mt-2 max-h-48 overflow-auto whitespace-pre-wrap text-[11px] text-ink">{dryRun.stderr}</pre> : null}</div> : null}
            </div>
            <div className="sticky bottom-0 flex flex-wrap justify-end gap-2 border-t border-border bg-panel px-5 py-4">
              {run?.status === 'running' && props.canStop ? <ControlButton label={t('onlineDDLPanel.actions.pause')} icon={<Pause className="h-3.5 w-3.5" />} disabled={Boolean(acting)} onClick={() => void act('pause', () => controlOnlineDDL(props.ticketRef, props.execution.id, 'pause', run.version))} /> : null}
              {run?.status === 'paused' && props.canStop ? <ControlButton label={t('onlineDDLPanel.actions.resume')} icon={<Play className="h-3.5 w-3.5" />} disabled={Boolean(acting)} onClick={() => void act('resume', () => controlOnlineDDL(props.ticketRef, props.execution.id, 'resume', run.version))} /> : null}
              {run && (run.status === 'running' || run.status === 'paused') && props.canStop ? <ControlButton label={t('onlineDDLPanel.actions.cancel')} icon={<Square className="h-3.5 w-3.5" />} disabled={Boolean(acting)} danger onClick={() => void act('cancel', () => controlOnlineDDL(props.ticketRef, props.execution.id, 'cancel', run.version))} /> : null}
              <button type="button" disabled={Boolean(acting)} onClick={closeModal} className="h-9 rounded-lg border border-border bg-panel px-3 text-[12px] font-semibold text-ink disabled:opacity-50">{t('onlineDDLPanel.actions.close')}</button>
              {editable && savesToPlan ? (
                <button type="button" disabled={modeDisabled || Boolean(acting)} onClick={() => void act('plan', savePlanChoice)} className="inline-flex h-9 items-center gap-1.5 rounded-lg border border-border bg-panel px-3 text-[12px] font-semibold text-ink disabled:opacity-50">
                  {acting === 'plan' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : null} {t('executionPlan.saveParameters')}
                </button>
              ) : null}
              {editable ? (
                <button type="button" disabled={!props.canExecute || modeDisabled || Boolean(acting)} onClick={() => void act('dry-run', async () => {
                  setDryRun(await dryRunOnlineDDL(props.ticketRef, props.execution.id, mode as OnlineDDLMode, parameters))
                })} className="inline-flex h-9 items-center gap-1.5 rounded-lg border border-border bg-panel px-3 text-[12px] font-semibold text-ink disabled:opacity-50">
                  {acting === 'dry-run' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : null} {t('onlineDDLPanel.actions.dryRun')}
                </button>
              ) : null}
            </div>
          </div>
        </div>, document.body) : null}
    </div>
  )
}

/** Why the platform suggested this mode, in one sentence. */
export function planReasonText(plan: ExecutionPlanItem, t: (key: string, options?: Record<string, unknown>) => string) {
  const reasons = plan.reasons
  if (!reasons?.reason) return ''
  const values = { rows: reasons.rows == null ? '?' : formatNumber(reasons.rows), threshold: formatNumber(reasons.threshold ?? 0) }
  const base = t(`executionPlan.reasons.${reasons.reason}`, values)
  return reasons.detail ? `${base} ${t(`executionPlan.details.${reasons.detail}`, values)}` : base
}

/** Why the row's Execute button is disabled, and what to do about it. */
function planBlockedText(plan: ExecutionPlanItem, t: (key: string, options?: Record<string, unknown>) => string) {
  if (plan.status === 'needs_manual' && plan.dry_run_result?.attempts?.length) return t('executionPlan.executeBlocked.dry_run_failed')
  if (plan.status === 'needs_manual') {
    // Say why the platform could not choose (for example the probe rule is off), not only that it could not.
    const reason = planReasonText(plan, t)
    return reason ? `${t('executionPlan.executeBlocked.needs_manual')} ${reason}` : t('executionPlan.executeBlocked.needs_manual')
  }
  return t(`executionPlan.executeBlocked.${plan.status}`)
}

function PlanDryRunResult({ plan }: { plan: ExecutionPlanItem }) {
  const { t } = useTranslation()
  const result = plan.dry_run_result
  if (!result?.attempts?.length) return null
  return (
    <div className="mt-4 rounded-md border border-border bg-panel-soft p-3 text-[12px]">
      <p className="font-semibold text-ink">{t('executionPlan.dryRun.title')}{plan.dry_run_at ? ` · ${formatDateTime(plan.dry_run_at, true)}` : ''}</p>
      {result.attempts.map((attempt, index) => (
        <div key={`${attempt.mode}-${index}`} className="mt-2">
          <p className={attempt.success ? 'text-emerald-700 dark:text-emerald-300' : 'text-rose-700 dark:text-rose-300'}>
            {attempt.mode} · {t(attempt.success ? 'executionPlan.dryRun.passed' : 'executionPlan.dryRun.failed')}{attempt.error_code ? ` (${attempt.error_code})` : ''}
          </p>
          {attempt.output ? <pre className="mt-1 max-h-40 overflow-auto whitespace-pre-wrap text-[11px] text-ink">{attempt.output}</pre> : null}
        </div>
      ))}
    </div>
  )
}

/** Shown before an executor's choice is saved for a statement where every mode has a real downside. */
function PlanRiskDialog({ seq, plan, chosen, onCancel, onConfirm }: { seq: number; plan: ExecutionPlanItem; chosen: 'native' | OnlineDDLMode; onCancel: () => void; onConfirm: () => void }) {
  const { t } = useTranslation()
  const kind = plan.reasons?.reason === 'unique_key_change' ? 'unique' : 'narrowing'
  return (
    <div className="motion-overlay fixed inset-0 z-50 flex items-center justify-center bg-slate-950/35 p-4" role="presentation">
      <div role="dialog" aria-modal="true" aria-labelledby={`plan-risk-title-${plan.execution_id}`} className="max-h-[calc(100vh-2rem)] w-full max-w-2xl overflow-y-auto rounded-card border border-border bg-panel shadow-card">
        <div className="border-b border-border px-5 py-4">
          <h3 id={`plan-risk-title-${plan.execution_id}`} className="text-[16px] font-semibold text-ink">{t('executionPlan.risk.title', { seq })}</h3>
          <p className="mt-1 text-[12px] leading-5 text-muted">{planReasonText(plan, t)}</p>
          <p className="mt-1 text-[12px] leading-5 text-muted">{t('executionPlan.risk.intro')}</p>
        </div>
        <div className="grid gap-3 p-5">
          {(['native', 'gh-ost', 'pt-osc'] as const).map((item) => (
            <div key={item} className={`rounded-md border p-3 text-[12px] leading-5 ${item === chosen ? 'border-accent bg-panel-soft' : 'border-border'}`}>
              <p className="font-semibold text-ink">{item === 'native' ? t('onlineDDLPanel.native') : item}{item === chosen ? ` · ${t('executionPlan.risk.yourChoice')}` : ''}</p>
              <p className="mt-1 text-ink">{t(`executionPlan.risk.${kind}.${item === 'gh-ost' ? 'ghost' : item === 'pt-osc' ? 'ptosc' : 'native'}`)}</p>
            </div>
          ))}
        </div>
        <div className="flex justify-end gap-2 border-t border-border px-5 py-4">
          <button type="button" onClick={onCancel} className="h-9 rounded-lg border border-border bg-panel px-3 text-[12px] font-semibold text-ink">{t('executionPlan.risk.cancel')}</button>
          <button type="button" onClick={onConfirm} className="h-9 rounded-lg bg-brand px-3 text-[12px] font-semibold text-brand-fg">{t('executionPlan.risk.confirm', { mode: chosen === 'native' ? t('onlineDDLPanel.native') : chosen })}</button>
        </div>
      </div>
    </div>
  )
}

function RunStatus({ run }: { run: OnlineDDLRun }) {
  const { t } = useTranslation()
  return <div className="mt-3 grid gap-2 rounded-md border border-border bg-panel p-3 text-[12px] sm:grid-cols-2 lg:grid-cols-4">
    <Metric label={t('onlineDDLPanel.metrics.phase')} value={run.phase ?? t('onlineDDLPanel.values.waiting')} /><Metric label={t('onlineDDLPanel.metrics.progress')} value={run.progress_percent == null ? t('onlineDDLPanel.values.none') : `${run.progress_percent.toFixed(1)}%`} />
    <Metric label="ETA" value={run.eta_display ?? (run.eta_seconds == null ? t('onlineDDLPanel.values.none') : `${run.eta_seconds}s`)} /><Metric label={t('onlineDDLPanel.metrics.copiedRows')} value={run.copied_rows == null ? t('onlineDDLPanel.values.none') : formatNumber(run.copied_rows)} />
    <Metric label={t('onlineDDLPanel.metrics.replicationLag')} value={run.replication_lag_ms == null ? t('onlineDDLPanel.values.none') : `${run.replication_lag_ms} ms`} /><Metric label={t('onlineDDLPanel.metrics.threadsRunning')} value={run.threads_running?.toString() ?? t('onlineDDLPanel.values.none')} />
    <Metric label={t('onlineDDLPanel.metrics.throttle')} value={run.throttle_reason ?? t('onlineDDLPanel.values.none')} /><Metric label={t('onlineDDLPanel.metrics.heartbeat')} value={run.heartbeat_at ? formatDateTime(run.heartbeat_at, true) : t('onlineDDLPanel.values.notReceived')} />
    {run.outcome_confidence ? <Metric label={t('onlineDDLPanel.metrics.outcome')} value={run.outcome_confidence} /> : null}{run.error_code ? <Metric label={t('onlineDDLPanel.metrics.error')} value={run.error_code} /> : null}
    {run.artifact_summary && Object.keys(run.artifact_summary).length > 0 ? <div className="sm:col-span-2 lg:col-span-4"><span className="font-semibold text-muted">{t('onlineDDLPanel.metrics.artifacts')}</span><pre className="mt-1 overflow-auto whitespace-pre-wrap text-[11px] text-ink">{JSON.stringify(run.artifact_summary, null, 2)}</pre></div> : null}
    <details className="sm:col-span-2 lg:col-span-4"><summary className="cursor-pointer font-semibold text-muted">{t('onlineDDLPanel.parameters.initialEffective')}</summary><div className="mt-2 grid gap-2 lg:grid-cols-2"><pre className="overflow-auto whitespace-pre-wrap rounded border border-border p-2 text-[11px] text-ink">{t('onlineDDLPanel.parameters.initial')}{`\n`}{JSON.stringify(run.initial_parameters, null, 2)}</pre><pre className="overflow-auto whitespace-pre-wrap rounded border border-border p-2 text-[11px] text-ink">{t('onlineDDLPanel.parameters.effective')}{`\n`}{JSON.stringify(run.effective_parameters, null, 2)}</pre></div></details>
  </div>
}

function RuntimeTuning({ run, busy, onTune }: { run: OnlineDDLRun; busy: boolean; onTune: (key: string, value: number) => Promise<void> }) {
  const { t } = useTranslation()
  const [key, setKey] = useState('max_load_threads_running')
  const current = run.effective_parameters.ghost?.[key as keyof NonNullable<OnlineDDLParameters['ghost']>] ?? 0
  const [value, setValue] = useState(Number(current))
  useEffect(() => setValue(Number(current)), [current, key])
  return <div className="mt-3 flex flex-wrap items-end gap-2 border-t border-border pt-3">
    <div className="grid gap-1 text-[11px] font-semibold text-muted">{t('onlineDDLPanel.runtime.parameter')}<DropdownSelect ariaLabel={t('onlineDDLPanel.runtime.parameter')} value={key} onChange={setKey} options={['max_load_threads_running', 'critical_load_threads_running', 'chunk_size', 'dml_batch_size', 'nice_ratio', 'max_lag_millis'].map((item) => ({ value: item, label: item }))} menuPortal className="min-w-[220px]" triggerClassName="h-8" /></div>
    <NumberField label={t('onlineDDLPanel.runtime.newValue')} value={value} min={0} max={100000} disabled={busy} onChange={setValue} />
    <button type="button" disabled={busy} onClick={() => void onTune(key, value)} className="h-8 rounded-lg border border-border bg-panel px-3 text-[12px] font-semibold text-ink disabled:opacity-50">{t('onlineDDLPanel.runtime.apply')}</button>
  </div>
}

function NumberField({ label, value, min, max, disabled, onChange }: { label: string; value: number; min: number; max: number; disabled: boolean; onChange: (value: number) => void }) {
  return <label className="grid gap-1 text-[11px] font-semibold text-muted">{label}<input type="number" value={value} min={min} max={max} step={label.includes('ratio') ? 0.1 : 1} disabled={disabled} onChange={(event) => onChange(Number(event.target.value))} className="h-8 rounded-lg border border-border bg-panel px-2 text-[12px] text-ink disabled:opacity-70" /></label>
}
function Metric({ label, value }: { label: string; value: string }) { return <div><span className="font-semibold text-muted">{label}</span><p className="mt-0.5 break-words text-ink">{value}</p></div> }
function ControlButton({ label, icon, disabled, danger, onClick }: { label: string; icon: ReactNode; disabled: boolean; danger?: boolean; onClick: () => void }) { return <button type="button" disabled={disabled} onClick={onClick} className={`inline-flex h-8 items-center gap-1.5 rounded-lg border px-3 text-[12px] font-semibold disabled:opacity-50 ${danger ? 'border-rose-300 bg-rose-50 text-rose-700 dark:bg-rose-950/40 dark:text-rose-300' : 'border-border bg-panel text-ink'}`}>{icon}{label}</button> }
function errorMessage(error: unknown, fallback: string) { return apiErrorText(error, fallback) }
