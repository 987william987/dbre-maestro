import { useCallback, useEffect, useRef, useState } from 'react'
import { ArrowLeft, Ban, ChevronRight, GitBranch, Loader2, RefreshCcw, RotateCcw } from 'lucide-react'
import { Link, useParams } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { ApiError } from '@/shared/api/client'
import { i18n } from '@/shared/i18n/i18n'
import { MAESTRO_REALTIME_EVENT, type MaestroRealtimeEvent } from '@/shared/realtime/events'
import { getChangePlan, retryChangePlan, withdrawChangePlan } from '@/modules/tickets/api'
import type { ChangePlan } from '@/modules/tickets/api'
import { useAuth } from '@/shared/auth/AuthContext'
import { ExpandableSql } from '@/shared/ui/ExpandableSql'
import { ConfirmDialog } from '@/shared/ui/ConfirmDialog'
import { changePlanStatusClass } from '@/shared/ui/StatusBadge'
import { connectionLabel } from '@/shared/lib/connectionLabel'



function statusLabel(status: string) {
  const translated = i18n.t(`tickets.changePlans.statuses.${status}`, { defaultValue: '' })
  return translated || status.replace(/_/g, ' ').replace(/\b\w/g, (letter: string) => letter.toUpperCase())
}

function ChangePlanStatusBadge({ status }: { status: string }) {
  return <span className={`inline-flex w-fit justify-self-start rounded-full border px-2.5 py-1 text-[10px] font-semibold leading-4 ${changePlanStatusClass(status)}`}>{statusLabel(status)}</span>
}

function failurePhase(plan: ChangePlan) {
  if (plan.stable_error_code === 'sql_review_failed') return i18n.t('tickets.changePlanDetail.phases.sqlReview')
  if (plan.stable_error_code === 'execution_precheck_failed') return i18n.t('tickets.changePlanDetail.phases.precheck')
  if (plan.stable_error_code === 'upstream_ticket_blocked') return i18n.t('tickets.changePlanDetail.phases.execution')
  return i18n.t('tickets.changePlanDetail.phases.processing')
}

type PlanItem = ChangePlan['stages'][number]['items'][number]
type PlanStage = ChangePlan['stages'][number]

function stageDisplayStatus(stage: PlanStage) {
  return stage.items[0]?.child_ticket_status ?? stage.status
}

function ChangePlanItemCard({ item, failedStage }: { item: PlanItem; failedStage: boolean }) {
  const [sqlExpanded, setSQLExpanded] = useState(failedStage)

  useEffect(() => {
    if (failedStage) setSQLExpanded(true)
  }, [failedStage])

  return <div className="rounded-lg border border-border bg-panel-soft p-3">
    <div className="flex min-w-0 flex-wrap items-start justify-between gap-2">
      <p className="min-w-0 text-[11px] text-muted">{connectionLabel(item.db_connection_name, item.db_connection_deleted_at)} · {item.database_name}</p>
    </div>
    <div className={`mt-3 rounded-lg border border-border bg-panel ${sqlExpanded ? 'p-3' : 'flex min-h-12 items-center px-3'}`}>
      <ExpandableSql value={item.sql_content} label={`${item.title} SQL`} expanded={sqlExpanded} onExpandedChange={setSQLExpanded} hideWhenCollapsed />
    </div>
  </div>
}

function StageError({ message, errorCode }: { message: string; errorCode?: string | null }) {
  if (errorCode === 'execution_precheck_failed') return <div className="grid gap-1"><p className="font-semibold">{i18n.t('tickets.changePlanDetail.precheckFailed')}</p><p className="whitespace-pre-wrap break-words">{message}</p></div>
  if (errorCode !== 'sql_review_failed') return <p className="whitespace-pre-wrap break-words">{message}</p>
  const content = message.replace(/^SQL review failed:\s*/i, '')
  const statements = content.split(/;\s*(?=statement\s+\d+\s*\()/i).filter(Boolean)
  const parsed = statements.map((statement) => statement.match(/^(statement\s+\d+(?:\s*\([^)]*\))?):\s*(.*)$/is))
  if (statements.length === 0 || parsed.every((item) => item == null)) return <p className="whitespace-pre-wrap break-words">{message}</p>
  return <div className="grid gap-2">
    <p className="font-semibold">{i18n.t('tickets.changePlanDetail.sqlReviewFailed')}</p>
    <ol className="grid gap-2">{statements.map((statement, index) => {
      const match = parsed[index]
      return <li key={`${index}-${statement.slice(0, 24)}`} className="grid gap-0.5 sm:grid-cols-[150px_minmax(0,1fr)]">
        <span className="font-semibold">{match ? statusLabel(match[1]) : i18n.t('tickets.changePlanDetail.statement', { number: index + 1 })}</span>
        <span className="whitespace-pre-wrap break-words">{match ? match[2] : statement}</span>
      </li>
    })}</ol>
  </div>
}

function PlanOverview({ plan }: { plan: ChangePlan }) {
  const relatedPlans = plan.related_plans?.length ? plan.related_plans : [{ id: plan.id, plan_no: plan.plan_no, title: plan.title, status: plan.status, source_change_plan_id: plan.source_change_plan_id, depth: 0 }]
  return <section className="overflow-hidden rounded-lg border border-border bg-panel">
    <div className="border-b border-border px-4 py-3 text-[12px] font-medium text-muted">{i18n.t('tickets.changePlanDetail.overview')}</div>
    <div className="grid grid-cols-[140px_minmax(0,1fr)] text-[12px]">
      <div className="border-b border-border bg-panel-soft px-4 py-3 font-semibold text-muted">{i18n.t('tickets.changePlanDetail.description')}</div>
      <div className="border-b border-border px-4 py-3 text-ink">{plan.description || '—'}</div>
      {plan.status === 'failed' && plan.current_stage_position ? <>
        <div className="border-b border-border bg-panel-soft px-4 py-3 font-semibold text-muted">{i18n.t('tickets.changePlanDetail.failure')}</div>
        <div className="border-b border-border px-4 py-3"><a href={`#stage-${plan.current_stage_position}`} className="inline-flex items-center gap-1.5 font-semibold text-danger hover:underline">{i18n.t('tickets.changePlanList.stage', { number: plan.current_stage_position })} · {failurePhase(plan)} {i18n.t('tickets.changePlans.statuses.failed')}<ChevronRight className="h-4 w-4" /></a></div>
      </> : null}
      <div className="bg-panel-soft px-4 py-3 font-semibold text-muted">{i18n.t('tickets.changePlanDetail.relatedPlans')}</div>
      <div className="grid gap-1 px-4 py-3">
        {relatedPlans.map((related) => <div key={related.id} className="relative flex min-h-7 items-center gap-2" style={{ paddingLeft: `${related.depth * 20}px` }}>
          <GitBranch className="h-3.5 w-3.5 shrink-0 text-faint" />
          <Link to={`/tickets/change-plans/${related.id}`} className="font-mono font-semibold text-accent hover:underline">{related.plan_no}</Link>
          <ChangePlanStatusBadge status={related.status} />
          {related.id === plan.id ? <span className="inline-flex rounded-full border border-accent/30 bg-accent/10 px-2 py-1 text-[10px] font-semibold text-accent">{i18n.t('tickets.changePlanDetail.current')}</span> : null}
        </div>)}
      </div>
    </div>
  </section>
}

export function ChangePlanDetailPage() {
  const { t } = useTranslation()
  const { id = '' } = useParams()
  const { user } = useAuth()
  const [plan, setPlan] = useState<ChangePlan | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const [actionPending, setActionPending] = useState<'withdraw' | 'retry' | null>(null)
  const [withdrawConfirmOpen, setWithdrawConfirmOpen] = useState(false)
  const requestRef = useRef(0)
  const invalidatePendingRequests = useCallback(() => { requestRef.current++ }, [])

  const refresh = useCallback(async (background = false) => {
    const requestID = ++requestRef.current
    if (!background) setLoading(true)
    try {
      const next = await getChangePlan(id)
      if (requestID !== requestRef.current) return
      setPlan(next)
      setError(null)
    } catch (loadError) {
      if (requestID !== requestRef.current) return
      setError(loadError instanceof ApiError ? loadError.message : i18n.t('tickets.changePlanDetail.errors.load'))
    } finally {
      if (requestID === requestRef.current) setLoading(false)
    }
  }, [id])

  useEffect(() => {
    void refresh()
    return invalidatePendingRequests
  }, [invalidatePendingRequests, refresh])

  // The server pushes change_plan.updated over SSE when the plan or one of its
  // child tickets changes; a reconnect ("ready") may have missed some.
  const planID = plan?.id
  useEffect(() => {
    if (!planID) return
    const handleRealtime = (event: Event) => {
      const message = (event as CustomEvent<MaestroRealtimeEvent>).detail
      const changed = message?.event === 'change_plan.updated' && (message.data as { plan_id?: number } | null)?.plan_id === planID
      if (changed || message?.event === 'ready') void refresh(true)
    }
    window.addEventListener(MAESTRO_REALTIME_EVENT, handleRealtime)
    return () => window.removeEventListener(MAESTRO_REALTIME_EVENT, handleRealtime)
  }, [planID, refresh])

  const isOwner = plan != null && user?.id === plan.submitter_id
  const canRetry = user?.authGroups.some((group) => group === 'admin' || group === 'dba') === true

  async function runAction(action: 'withdraw' | 'retry') {
    setActionPending(action)
    setError(null)
    try {
      const next = action === 'withdraw' ? await withdrawChangePlan(id) : await retryChangePlan(id)
      setPlan(next)
    } catch (actionError) {
      setError(actionError instanceof ApiError ? actionError.message : t('tickets.changePlanDetail.errors.action', { action: t(`tickets.changePlanDetail.${action}`) }))
      if (actionError instanceof ApiError && actionError.status === 409) await refresh(true)
    } finally {
      setActionPending(null)
    }
  }

  if (loading && !plan) return <div className="flex min-h-[320px] items-center justify-center text-muted"><Loader2 className="h-5 w-5 animate-spin" /></div>

  return <div className="flex min-h-full flex-col gap-3 p-3 sm:p-4">
    <div className="flex flex-wrap items-center justify-between gap-3">
      <div className="min-w-0">
        <div className="flex min-w-0 flex-wrap items-center gap-2">
          <p className="min-w-0 truncate text-[14px] font-semibold text-ink">{plan?.title ?? t('tickets.changePlanDetail.title')}</p>
          <span className="rounded-full border border-warning/30 bg-warning/10 px-2 py-0.5 text-[10px] font-semibold text-warning">{t('tickets.changePlanDetail.beta')}</span>
          {plan ? <ChangePlanStatusBadge status={plan.status} /> : null}
        </div>
        {plan ? <p className="mt-1 truncate font-mono text-[12px] font-medium text-accent">{plan.plan_no}</p> : null}
        {/* An agent submitted it in the submitter's name: the person did not do this on the platform themselves. */}
        {plan?.submitted_via_agent_id ? (
          <p className="mt-1 text-[12px] text-muted">
            {plan.submitter_name ? `${plan.submitter_name} · ` : ''}{t('tickets.detail.viaAgent', { agent: plan.submitted_via_agent_name?.trim() || t('tickets.detail.viaAgentUnknown') })}
          </p>
        ) : null}
      </div>
      <div className="flex shrink-0 flex-wrap items-center gap-2">
        {plan?.status === 'active' && isOwner ? <button type="button" disabled={actionPending != null} onClick={() => setWithdrawConfirmOpen(true)} className="inline-flex h-9 items-center gap-2 rounded-lg border border-danger/30 bg-danger/10 px-3 text-[12px] font-medium text-danger transition hover:bg-danger/15 disabled:cursor-not-allowed disabled:opacity-60">{actionPending === 'withdraw' ? <Loader2 className="h-4 w-4 animate-spin" /> : <Ban className="h-4 w-4" />}{t('tickets.changePlanDetail.withdraw')}</button> : null}
        {plan?.status === 'needs_admin_attention' && canRetry ? <button type="button" disabled={actionPending != null} onClick={() => void runAction('retry')} className="inline-flex h-9 items-center gap-2 rounded-lg bg-brand px-3 text-[12px] font-medium text-brand-fg transition hover:bg-brand/90 disabled:cursor-not-allowed disabled:opacity-60">{actionPending === 'retry' ? <Loader2 className="h-4 w-4 animate-spin" /> : <RefreshCcw className="h-4 w-4" />}{t('tickets.changePlanDetail.retry')}</button> : null}
        {plan?.status === 'failed' && isOwner && !plan.continued_by_plan_id ? <Link to={`/tickets/change-plans/new?continueFrom=${plan.id}`} className="inline-flex h-9 items-center gap-2 rounded-lg bg-brand px-3 text-[12px] font-medium text-brand-fg transition hover:bg-brand/90"><RotateCcw className="h-4 w-4" />{t('tickets.changePlanDetail.continuation')}</Link> : null}
        <Link to="/tickets/change-plans" className="inline-flex h-9 items-center gap-2 rounded-lg border border-border bg-panel px-3 text-[12px] font-medium text-ink transition hover:bg-panel-soft"><ArrowLeft className="h-4 w-4" />{t('tickets.changePlanDetail.back')}</Link>
      </div>
    </div>
    {error ? <div role="alert" className="rounded-lg border border-danger/30 bg-danger/10 px-3 py-2 text-[12px] text-danger">{error}</div> : null}
    {plan ? <PlanOverview plan={plan} /> : null}
    {plan && plan.stages.length === 0 ? <div className="rounded-lg border border-border bg-panel p-8 text-center text-[13px] text-muted">{t('tickets.changePlanDetail.noStages')}</div> : null}
    <div className="grid gap-3">{plan?.stages.map((stage, stageIndex) => {
      const isFailedStage = plan.status === 'failed' && stage.position === plan.current_stage_position
      const stageError = stage.items.find((item) => item.child_ticket_error)?.child_ticket_error || (isFailedStage ? plan.error_summary : null)
      return <section id={`stage-${stage.position}`} key={stage.id} className="relative scroll-mt-4 rounded-lg border border-border bg-panel p-4 shadow-soft">{stageIndex < plan.stages.length - 1 ? <div className="absolute left-7 top-12 h-[calc(100%+12px)] w-px bg-border" /> : null}<div className="relative flex items-center gap-3"><span className="flex h-7 w-7 items-center justify-center rounded-full border border-border bg-panel text-[12px] font-medium text-ink">{stage.position}</span><div className="flex flex-wrap items-center gap-2"><h2 className="text-[13px] font-semibold text-ink">{stage.name}</h2>{stage.items.map((item) => item.ticket_id ? <Link key={item.id} to={`/tickets/${item.ticket_id}`} className="text-[11px] font-medium text-accent hover:underline">{item.child_ticket_no ?? t('tickets.changePlanDetail.openChild')}</Link> : null)}<ChangePlanStatusBadge status={stageDisplayStatus(stage)} /></div></div><div className="ml-10 mt-3 grid gap-2">{stage.items.map((item) => <ChangePlanItemCard key={item.id} item={item} failedStage={isFailedStage} />)}</div>{stageError ? <div className="ml-10 mt-3 rounded-lg border border-danger/30 bg-danger/10 px-3 py-2 text-[12px] text-danger"><StageError message={stageError} errorCode={plan.stable_error_code} /></div> : null}</section>
    })}</div>
    <ConfirmDialog open={withdrawConfirmOpen} title={t('tickets.changePlanDetail.confirm.title')} description={t('tickets.changePlanDetail.confirm.description')} confirmLabel={t('tickets.changePlanDetail.confirm.action')} tone="danger" loading={actionPending === 'withdraw'} onCancel={() => setWithdrawConfirmOpen(false)} onConfirm={() => { setWithdrawConfirmOpen(false); void runAction('withdraw') }} />
  </div>
}
