import { useCallback, useEffect, useRef, useState } from 'react'
import { ArrowLeft, ChevronRight, GitBranch, Loader2, RotateCcw } from 'lucide-react'
import { Link, useParams } from 'react-router-dom'
import { ApiError } from '@/shared/api/client'
import { getChangePlan } from '@/modules/tickets/api'
import type { ChangePlan } from '@/modules/tickets/api'
import { ExpandableSql } from '@/shared/ui/ExpandableSql'

const terminalStatuses = new Set(['completed', 'cancelled'])
const terminalTicketStatuses = new Set(['rejected', 'withdrawn', 'completed', 'failed', 'stopped', 'interrupted', 'needs_admin_attention'])

function statusClass(status: string) {
  if (status === 'completed') return 'border-success/30 bg-success/10 text-success'
  if (status === 'blocked') return 'border-danger/30 bg-danger/10 text-danger'
  if (status === 'active') return 'border-accent/30 bg-accent/10 text-accent'
  return 'border-border bg-panel-soft text-muted'
}

function statusLabel(status: string) {
  return status.replace(/_/g, ' ').replace(/\b\w/g, (letter: string) => letter.toUpperCase())
}

function ChangePlanStatusBadge({ status }: { status: string }) {
  return <span className={`inline-flex w-fit justify-self-start rounded-full border px-2.5 py-1 text-[10px] font-semibold leading-4 ${statusClass(status)}`}>{statusLabel(status)}</span>
}

function failurePhase(plan: ChangePlan) {
  if (plan.stable_error_code === 'sql_review_failed') return 'SQL Review'
  if (plan.stable_error_code === 'execution_precheck_failed') return 'Execution precheck'
  if (plan.stable_error_code === 'upstream_ticket_blocked') return 'Execution'
  return 'Plan processing'
}

type PlanItem = ChangePlan['stages'][number]['items'][number]
type PlanStage = ChangePlan['stages'][number]

function itemStateLabels(item: PlanItem, stage: PlanStage) {
  if (item.execution_precheck_status === 'failed' || item.stable_error_code === 'execution_precheck_failed') return ['Precheck failed']
  if (item.child_ticket_status === 'failed') return ['Execution failed']
  if (item.child_ticket_status && terminalTicketStatuses.has(item.child_ticket_status)) return [statusLabel(item.child_ticket_status)]

  const labels: string[] = []
  if (stage.status === 'waiting') labels.push('Waiting upstream')
  if (item.child_ticket_status === 'pending_review') labels.push('Waiting approval')
  if (item.child_ticket_status === 'pending_execution') {
    if (stage.status === 'active' && item.execution_precheck_status === 'pending') labels.push('Awaiting precheck')
    else if (stage.status === 'active') labels.push('Ready to execute')
  }
  if (item.child_ticket_status === 'executing') labels.push('Running')
  return labels.length > 0 ? labels : [statusLabel(item.child_ticket_status ?? item.status)]
}

function ChangePlanItemCard({ item, stage, failedStage }: { item: PlanItem; stage: PlanStage; failedStage: boolean }) {
  const [sqlExpanded, setSQLExpanded] = useState(failedStage)

  useEffect(() => {
    if (failedStage) setSQLExpanded(true)
  }, [failedStage])

  return <div className="rounded-lg border border-border bg-panel-soft p-3">
    <div className="flex min-w-0 flex-wrap items-start justify-between gap-2">
      <div className="min-w-0"><p className="truncate text-[12px] font-semibold text-ink">{item.title}</p>
      <p className="mt-1 text-[11px] text-muted">{item.db_connection_name} · {item.database_name}</p>
      </div>
      <div className="flex flex-wrap justify-end gap-1">{itemStateLabels(item, stage).map((label) => <span key={label} className={`rounded-full border px-2 py-0.5 text-[10px] font-semibold ${label.includes('failed') ? 'border-danger/30 bg-danger/10 text-danger' : label === 'Running' || label === 'Ready to execute' ? 'border-accent/30 bg-accent/10 text-accent' : 'border-border bg-panel text-muted'}`}>{label}</span>)}</div>
    </div>
    <div className={`mt-3 rounded-md border border-border bg-panel ${sqlExpanded ? 'p-3' : 'flex min-h-12 items-center px-3'}`}>
      <ExpandableSql value={item.sql_content} label={`${item.title} SQL`} expanded={sqlExpanded} onExpandedChange={setSQLExpanded} hideWhenCollapsed />
    </div>
  </div>
}

function StageError({ message, errorCode }: { message: string; errorCode?: string | null }) {
  if (errorCode === 'execution_precheck_failed') return <div className="grid gap-1"><p className="font-semibold">Execution precheck failed</p><p className="whitespace-pre-wrap break-words">{message}</p></div>
  if (errorCode !== 'sql_review_failed') return <p className="whitespace-pre-wrap break-words">{message}</p>
  const content = message.replace(/^SQL review failed:\s*/i, '')
  const statements = content.split(/;\s*(?=statement\s+\d+\s*\()/i).filter(Boolean)
  const parsed = statements.map((statement) => statement.match(/^(statement\s+\d+(?:\s*\([^)]*\))?):\s*(.*)$/is))
  if (statements.length === 0 || parsed.every((item) => item == null)) return <p className="whitespace-pre-wrap break-words">{message}</p>
  return <div className="grid gap-2">
    <p className="font-semibold">SQL review failed</p>
    <ol className="grid gap-2">{statements.map((statement, index) => {
      const match = parsed[index]
      return <li key={`${index}-${statement.slice(0, 24)}`} className="grid gap-0.5 sm:grid-cols-[150px_minmax(0,1fr)]">
        <span className="font-semibold">{match ? statusLabel(match[1]) : `Statement ${index + 1}`}</span>
        <span className="whitespace-pre-wrap break-words">{match ? match[2] : statement}</span>
      </li>
    })}</ol>
  </div>
}

function PlanOverview({ plan }: { plan: ChangePlan }) {
  const relatedPlans = plan.related_plans?.length ? plan.related_plans : [{ id: plan.id, plan_no: plan.plan_no, title: plan.title, status: plan.status, source_change_plan_id: plan.source_change_plan_id, depth: 0 }]
  return <section className="overflow-hidden rounded-lg border border-border bg-panel">
    <div className="border-b border-border px-4 py-3 text-[12px] font-semibold text-faint">Plan Overview</div>
    <div className="grid grid-cols-[140px_minmax(0,1fr)] text-[12px]">
      <div className="border-b border-border bg-panel-soft px-4 py-3 font-semibold text-muted">Description</div>
      <div className="border-b border-border px-4 py-3 text-ink">{plan.description || '—'}</div>
      {plan.status === 'blocked' && plan.current_stage_position ? <>
        <div className="border-b border-border bg-panel-soft px-4 py-3 font-semibold text-muted">Failure</div>
        <div className="border-b border-border px-4 py-3"><a href={`#stage-${plan.current_stage_position}`} className="inline-flex items-center gap-1.5 font-semibold text-danger hover:underline">Stage {plan.current_stage_position} · {failurePhase(plan)} failed<ChevronRight className="h-4 w-4" /></a></div>
      </> : null}
      <div className="bg-panel-soft px-4 py-3 font-semibold text-muted">Related plans</div>
      <div className="grid gap-1 px-4 py-3">
        {relatedPlans.map((related) => <div key={related.id} className="relative flex min-h-7 items-center gap-2" style={{ paddingLeft: `${related.depth * 20}px` }}>
          <GitBranch className="h-3.5 w-3.5 shrink-0 text-faint" />
          <Link to={`/tickets/change-plans/${related.id}`} className="font-mono font-semibold text-accent hover:underline">{related.plan_no}</Link>
          <ChangePlanStatusBadge status={related.status} />
          {related.id === plan.id ? <span className="inline-flex rounded-full border border-accent/30 bg-accent/10 px-2 py-1 text-[10px] font-semibold text-accent">Current</span> : null}
        </div>)}
      </div>
    </div>
  </section>
}

export function ChangePlanDetailPage() {
  const { id = '' } = useParams()
  const [plan, setPlan] = useState<ChangePlan | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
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
      setError(loadError instanceof ApiError ? loadError.message : 'Failed to load change plan.')
    } finally {
      if (requestID === requestRef.current) setLoading(false)
    }
  }, [id])

  useEffect(() => {
    void refresh()
    return invalidatePendingRequests
  }, [invalidatePendingRequests, refresh])

  useEffect(() => {
    if (!plan || terminalStatuses.has(plan.status)) return
    const timer = window.setInterval(() => void refresh(true), 3000)
    return () => window.clearInterval(timer)
  }, [plan, refresh])

  if (loading && !plan) return <div className="flex min-h-[320px] items-center justify-center text-muted"><Loader2 className="h-5 w-5 animate-spin" /></div>

  return <div className="flex min-h-full flex-col gap-3 p-3 sm:p-4">
    <div className="flex flex-wrap items-center justify-between gap-3">
      <div className="min-w-0">
        <div className="flex min-w-0 flex-wrap items-center gap-2">
          <p className="min-w-0 truncate text-[14px] font-semibold text-ink">{plan?.title ?? 'Change Plan Detail'}</p>
          <span className="rounded-full border border-warning/30 bg-warning/10 px-2 py-0.5 text-[10px] font-semibold text-warning">Beta</span>
          {plan ? <ChangePlanStatusBadge status={plan.status} /> : null}
        </div>
        {plan ? <p className="mt-1 truncate font-mono text-[12px] font-semibold text-accent">{plan.plan_no}</p> : null}
      </div>
      <div className="flex shrink-0 flex-wrap items-center gap-2">
        {plan?.status === 'blocked' && !plan.continued_by_plan_id ? <Link to={`/tickets/change-plans/new?continueFrom=${plan.id}`} className="inline-flex h-9 items-center gap-2 rounded-lg bg-brand px-3 text-[12px] font-semibold text-white transition hover:bg-brand/90"><RotateCcw className="h-4 w-4" />Create continuation</Link> : null}
        <Link to="/tickets/change-plans" className="inline-flex h-9 items-center gap-2 rounded-lg border border-border bg-panel px-3 text-[12px] font-semibold text-ink transition hover:bg-panel-soft"><ArrowLeft className="h-4 w-4" />Back to list</Link>
      </div>
    </div>
    {error ? <div role="alert" className="rounded-lg border border-danger/30 bg-danger/10 px-3 py-2 text-[12px] text-danger">{error}</div> : null}
    {plan ? <PlanOverview plan={plan} /> : null}
    {plan && plan.stages.length === 0 ? <div className="rounded-lg border border-border bg-panel p-8 text-center text-[13px] text-muted">No stages in this plan.</div> : null}
    <div className="grid gap-3">{plan?.stages.map((stage, stageIndex) => {
      const isFailedStage = plan.status === 'blocked' && stage.position === plan.current_stage_position
      const stageError = stage.items.find((item) => item.child_ticket_error)?.child_ticket_error || (isFailedStage ? plan.error_summary : null)
      return <section id={`stage-${stage.position}`} key={stage.id} className="relative scroll-mt-4 rounded-lg border border-border bg-panel p-4 shadow-soft">{stageIndex < plan.stages.length - 1 ? <div className="absolute left-7 top-12 h-[calc(100%+12px)] w-px bg-border" /> : null}<div className="relative flex items-center gap-3"><span className="flex h-7 w-7 items-center justify-center rounded-full border border-border bg-panel text-[12px] font-semibold text-ink">{stage.position}</span><div className="flex flex-wrap items-center gap-2"><h2 className="text-[13px] font-semibold text-ink">{stage.name}</h2>{stage.items.map((item) => item.ticket_id ? <Link key={item.id} to={`/tickets/${item.ticket_id}`} className="text-[11px] font-semibold text-accent hover:underline">{item.child_ticket_no ?? 'Open child ticket'}</Link> : null)}<ChangePlanStatusBadge status={stage.status} /></div></div><div className="ml-10 mt-3 grid gap-2">{stage.items.map((item) => <ChangePlanItemCard key={item.id} item={item} stage={stage} failedStage={isFailedStage} />)}</div>{stageError ? <div className="ml-10 mt-3 rounded-lg border border-danger/30 bg-danger/10 px-3 py-2 text-[12px] text-danger"><StageError message={stageError} errorCode={plan.stable_error_code} /></div> : null}</section>
    })}</div>
  </div>
}
