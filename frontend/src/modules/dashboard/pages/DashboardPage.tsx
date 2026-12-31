import { useEffect, useMemo, useState } from 'react'
import type { ReactNode } from 'react'
import { AlertTriangle, ArrowRight, CheckCircle2, Clock3, Database, ShieldCheck, TicketIcon, XCircle } from 'lucide-react'
import { Link } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { i18n } from '@/shared/i18n/i18n'
import { ApiError } from '@/shared/api/client'
import { formatDateTime, formatNumber } from '@/shared/lib/format'
import type { Ticket, TicketType } from '@/shared/types/ticket'
import { EmptyBlock } from '@/shared/ui/EmptyBlock'
import { CARD_TABLE_CLASS, DataTable, DataTableBody, DataTableCell, DataTableHead, DataTableHeaderCell, DataTableRow } from '@/shared/ui/DataTable'
import { InlineAlert } from '@/shared/ui/InlineAlert'
import { LoadingBlock } from '@/shared/ui/LoadingBlock'
import { StatusBadge } from '@/shared/ui/StatusBadge'
import { connectionLabel, connectionLabelTitle } from '@/shared/lib/connectionLabel'
import { getDashboard, type DashboardCount, type DashboardQueryAccessScope, type DashboardResponse, type DashboardTicketSummary, type DashboardUserCount } from '@/modules/dashboard/api'
import { OperationsTrendChart } from '@/modules/dashboard/components/OperationsTrendChart'

const ACTIVE_TICKET_STATUSES = new Set(['pending_review', 'pending_execution', 'executing', 'needs_admin_attention'])

function formatTicketType(type: string, t: (key: string) => string) {
  const key: Partial<Record<TicketType, string>> = {
    ddl: 'dashboard.ticketTypes.ddl', dml: 'dashboard.ticketTypes.dml', redis_command: 'dashboard.ticketTypes.redis',
    query_access: 'dashboard.ticketTypes.queryAccess', sql_export: 'dashboard.ticketTypes.sqlExport', sensitive_query_access: 'dashboard.ticketTypes.sensitiveAccess',
  }
  return key[type as TicketType] ? t(key[type as TicketType] as string) : type
}

function formatRemaining(scope: DashboardQueryAccessScope, t: (key: string, options?: Record<string, unknown>) => string) {
  if (!scope.expires_at) {
    return t('dashboard.access.never')
  }
  if (scope.remaining_days == null) {
    return '—'
  }
  return scope.remaining_days === 0 ? t('dashboard.access.today') : t('dashboard.access.days', { count: scope.remaining_days })
}

function formatMinutes(value?: number | null) {
  if (value == null) {
    return '—'
  }
  if (value < 60) {
    return `${Math.round(value)}m`
  }
  if (value < 24 * 60) {
    return `${(value / 60).toFixed(1)}h`
  }
  return `${(value / 1440).toFixed(1)}d`
}

function formatDurationMs(value?: number | null) {
  if (value == null) {
    return '—'
  }
  if (value < 1000) {
    return `${Math.round(value)}ms`
  }
  if (value < 60_000) {
    return `${(value / 1000).toFixed(1)}s`
  }
  return `${(value / 60_000).toFixed(1)}m`
}

function KpiCard({
  title,
  value,
  helper,
  icon: Icon,
  tone = 'neutral',
}: {
  title: string
  value: number
  helper: string
  icon: typeof TicketIcon
  tone?: 'neutral' | 'success' | 'warning' | 'danger'
}) {
  const toneClass = {
    neutral: 'bg-panel-soft text-muted',
    success: 'bg-emerald-50 text-emerald-700 dark:bg-emerald-950/40 dark:text-emerald-300',
    warning: 'bg-amber-50 text-amber-700 dark:bg-amber-950/40 dark:text-amber-300',
    danger: 'bg-rose-50 text-rose-700 dark:bg-rose-950/40 dark:text-rose-300',
  }[tone]
  return (
    <section className="min-w-0 rounded-xl border border-border bg-panel p-4 shadow-soft">
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0">
          <p className="text-[12px] font-medium text-muted">{title}</p>
          <p className="mt-2 text-[28px] font-semibold tracking-normal text-ink">{formatNumber(value)}</p>
          <p className="mt-1 text-[12px] text-muted">{helper}</p>
        </div>
        <span className={`inline-flex h-10 w-10 shrink-0 items-center justify-center rounded-lg ${toneClass}`}>
          <Icon className="h-5 w-5" />
        </span>
      </div>
    </section>
  )
}

function MetricGrid({ items }: { items: Array<{ label: string; value: string | number; tone?: 'neutral' | 'warning' | 'danger' | 'success' }> }) {
  const toneClass = {
    neutral: 'bg-panel-soft text-ink',
    warning: 'bg-amber-50 text-amber-800 dark:bg-amber-950/40 dark:text-amber-300',
    danger: 'bg-rose-50 text-rose-800 dark:bg-rose-950/40 dark:text-rose-300',
    success: 'bg-emerald-50 text-emerald-800 dark:bg-emerald-950/40 dark:text-emerald-300',
  }
  return (
    <div className="grid gap-2 sm:grid-cols-2 xl:grid-cols-3">
      {items.map((item) => (
        <div key={item.label} className={`rounded-lg border border-border px-3 py-2 ${toneClass[item.tone ?? 'neutral']}`}>
          <p className="text-[11px] font-medium text-muted">{item.label}</p>
          <p className="mt-1 text-[20px] font-semibold tracking-normal">{typeof item.value === 'number' ? formatNumber(item.value) : item.value}</p>
        </div>
      ))}
    </div>
  )
}

function DashboardPanel({
  title,
  action,
  flush = false,
  children,
}: {
  title: string
  action?: ReactNode
  /** The body is a table that uses the card's own frame: no padding around it and no second border. */
  flush?: boolean
  children: ReactNode
}) {
  return (
    <section className="rounded-xl border border-border bg-panel shadow-soft">
      <div className="flex min-h-12 items-center justify-between gap-3 border-b border-border px-4 py-3">
        <h2 className="text-[13px] font-semibold text-ink">{title}</h2>
        {action}
      </div>
      <div className={flush ? 'overflow-hidden rounded-b-xl' : 'p-4'}>{children}</div>
    </section>
  )
}

// Every ticket list on the dashboard shows the same number of rows; the full list is one click away.
const DASHBOARD_TICKET_ROWS = 5


function DistributionBar({ item, total }: { item: DashboardCount; total: number }) {
  const { t } = useTranslation()
  const pct = total > 0 ? Math.max(4, Math.round((item.count / total) * 100)) : 0
  return (
    <div className="grid min-w-0 gap-1">
      <div className="flex min-w-0 items-center justify-between gap-3 text-[12px]">
        <span className="min-w-0 truncate font-medium text-ink" title={connectionLabelTitle(formatTicketType(item.key, t), item.deleted_at)}>{connectionLabel(formatTicketType(item.key, t), item.deleted_at)}</span>
        <span className="shrink-0 text-muted">{formatNumber(item.count)}</span>
      </div>
      <div className="h-2 overflow-hidden rounded-full bg-panel-soft">
        <div className="h-full rounded-full bg-brand" style={{ width: `${pct}%` }} />
      </div>
    </div>
  )
}

function CountList({ items, empty }: { items: DashboardCount[]; empty?: string }) {
  const { t } = useTranslation()
  const total = items.reduce((sum, item) => sum + item.count, 0)
  if (items.length === 0) {
    return <EmptyBlock size="compact">{empty ?? t('common.noData')}</EmptyBlock>
  }
  return (
    <div className="grid min-w-0 grid-cols-[minmax(0,1fr)] gap-3">
      {items.map((item) => <DistributionBar key={`${item.key}|${item.deleted_at ?? ''}`} item={item} total={total} />)}
    </div>
  )
}

function UserCountList({ items, empty }: { items: DashboardUserCount[]; empty?: string }) {
  const { t } = useTranslation()
  if (items.length === 0) {
    return <EmptyBlock size="compact">{empty ?? t('common.noData')}</EmptyBlock>
  }
  return (
    <div className="grid gap-2">
      {items.map((item, index) => (
        <div key={`${item.user_id ?? item.username ?? index}`} className="flex items-center justify-between gap-3 rounded-lg border border-border bg-panel-soft px-3 py-2 text-[12px]">
          <span className="truncate font-medium text-ink">{item.username || (item.user_id ? t('dashboard.userNumber', { id: item.user_id }) : t('dashboard.unknown'))}</span>
          <span className="text-muted">{formatNumber(item.count)}</span>
        </div>
      ))}
    </div>
  )
}

function TicketTable({ tickets, empty }: { tickets: Ticket[]; empty: string }) {
  const { t } = useTranslation()
  if (tickets.length === 0) {
    return <div className="p-4"><EmptyBlock size="compact">{empty}</EmptyBlock></div>
  }
  return (
    <div className={CARD_TABLE_CLASS}>
      <DataTable>
        <DataTableHead>
          <tr>
            <DataTableHeaderCell>{t('dashboard.table.ticket')}</DataTableHeaderCell>
            <DataTableHeaderCell>{t('dashboard.table.type')}</DataTableHeaderCell>
            <DataTableHeaderCell>{t('dashboard.table.status')}</DataTableHeaderCell>
            <DataTableHeaderCell>{t('dashboard.table.updated')}</DataTableHeaderCell>
          </tr>
        </DataTableHead>
        <DataTableBody>
          {tickets.map((ticket) => (
            <DataTableRow key={ticket.id}>
              <DataTableCell>
                <Link to={`/tickets/${ticket.ticket_no}`} className="grid gap-0.5 hover:text-accent">
                  <span className="font-semibold">{ticket.ticket_no}</span>
                  <span className="max-w-[260px] truncate text-muted">{ticket.title}</span>
                </Link>
              </DataTableCell>
              <DataTableCell>{formatTicketType(ticket.ticket_type, t)}</DataTableCell>
              <DataTableCell><StatusBadge status={ticket.status} /></DataTableCell>
              <DataTableCell className="whitespace-nowrap text-muted">{formatDateTime(ticket.updated_at)}</DataTableCell>
            </DataTableRow>
          ))}
        </DataTableBody>
      </DataTable>
    </div>
  )
}

function MetadataJobRow({ label, status, updatedAt }: { label: string; status?: string; updatedAt?: string | null }) {
  const { t } = useTranslation()
  const normalizedStatus = status || 'idle'
  const statusClass = normalizedStatus === 'failed' ? 'border-rose-200 bg-rose-50 text-rose-700 dark:border-rose-800 dark:bg-rose-950/40 dark:text-rose-300' : normalizedStatus === 'success' ? 'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-800 dark:bg-emerald-950/40 dark:text-emerald-300' : 'border-border bg-panel text-muted'
  return (
    <div className="flex items-center justify-between gap-3 rounded-lg border border-border bg-panel-soft px-3 py-2 text-[12px]">
      <div className="min-w-0">
        <p className="font-medium text-ink">{label}</p>
        <p className="truncate text-[11px] text-muted">{updatedAt ? formatDateTime(updatedAt) : t('dashboard.platform.noRun')}</p>
      </div>
      <span className={`inline-flex h-6 items-center rounded-full border px-2 text-[11px] font-medium ${statusClass}`}>{t(`dashboard.platform.jobStatus.${normalizedStatus}`, { defaultValue: normalizedStatus })}</span>
    </div>
  )
}

function isRenewableQueryScope(scope: DashboardQueryAccessScope, renewableConnectionIDs: Set<number>) {
  return scope.effect === 'allow' && renewableConnectionIDs.has(scope.connection_id)
}

function AccessTable({ scopes, renewableConnectionIDs }: { scopes: DashboardQueryAccessScope[]; renewableConnectionIDs: Set<number> }) {
  const { t } = useTranslation()
  if (scopes.length === 0) {
    return <div className="p-4"><EmptyBlock size="compact">{t('dashboard.access.empty')}</EmptyBlock></div>
  }
  return (
    <div className={CARD_TABLE_CLASS}>
      <DataTable>
        <DataTableHead>
          <tr>
            <DataTableHeaderCell>{t('dashboard.access.connection')}</DataTableHeaderCell>
            <DataTableHeaderCell>{t('dashboard.access.scope')}</DataTableHeaderCell>
            <DataTableHeaderCell>{t('dashboard.access.effect')}</DataTableHeaderCell>
            <DataTableHeaderCell>{t('dashboard.access.expires')}</DataTableHeaderCell>
            <DataTableHeaderCell>{t('dashboard.access.action')}</DataTableHeaderCell>
          </tr>
        </DataTableHead>
        <DataTableBody>
          {scopes.map((scope) => (
            <DataTableRow key={scope.id} className={scope.expiring_soon ? 'bg-amber-50/40 dark:bg-amber-950/20' : undefined}>
              <DataTableCell className="font-medium">{scope.connection_name || `#${scope.connection_id}`}</DataTableCell>
              <DataTableCell>
                <span className="font-mono text-[12px]">{scope.database_pattern}.{scope.table_pattern}</span>
                {scope.source_ticket_no ? <span className="ml-2 text-muted">{scope.source_ticket_no}</span> : null}
              </DataTableCell>
              <DataTableCell>
                <span className={scope.effect === 'deny' ? 'text-danger' : 'text-success'}>{scope.effect}</span>
              </DataTableCell>
              <DataTableCell className="whitespace-nowrap">
                <span className={scope.expiring_soon ? 'font-semibold text-warning' : 'text-muted'}>{formatRemaining(scope, t)}</span>
              </DataTableCell>
              <DataTableCell>
                {isRenewableQueryScope(scope, renewableConnectionIDs) ? (
                  <Link to={scope.renew_ticket_path} className="inline-flex items-center gap-1 text-[12px] font-medium text-ink hover:text-accent">
                    {t('dashboard.access.renew')}
                    <ArrowRight className="h-3.5 w-3.5" />
                  </Link>
                ) : (
                  <span className="text-[12px] text-muted">{scope.effect === 'deny' ? t('dashboard.access.denyRule') : t('dashboard.access.adminManaged')}</span>
                )}
              </DataTableCell>
            </DataTableRow>
          ))}
        </DataTableBody>
      </DataTable>
    </div>
  )
}

function TicketTypeDistribution({ summary }: { summary: DashboardTicketSummary }) {
  const { t } = useTranslation()
  if (summary.by_type.length === 0) {
    return <EmptyBlock size="compact">{t('dashboard.noTicketData')}</EmptyBlock>
  }
  return (
    <div className="grid gap-3">
      {summary.by_type.map((item) => <DistributionBar key={item.key} item={item} total={summary.total} />)}
    </div>
  )
}

export function DashboardPage() {
  const { t } = useTranslation()
  const [data, setData] = useState<DashboardResponse | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')

  useEffect(() => {
    let alive = true
    async function load() {
      setLoading(true)
      setError('')
      try {
        const next = await getDashboard()
        if (alive) {
          setData(next)
        }
      } catch (loadError) {
        if (alive) {
          setError(loadError instanceof ApiError ? loadError.message : i18n.t('dashboard.loadFailed'))
        }
      } finally {
        if (alive) {
          setLoading(false)
        }
      }
    }
    void load()
    return () => {
      alive = false
    }
  }, [])

  const expiringAccess = useMemo(
    () => (data?.personal.query_access_scopes ?? []).filter((scope) => scope.expiring_soon),
    [data],
  )
  const pendingTickets = useMemo(
    () => (data?.personal.active_tickets ?? []).filter((ticket) => ACTIVE_TICKET_STATUSES.has(ticket.status)),
    [data],
  )
  const renewableConnectionIDs = useMemo(
    () => new Set((data?.personal.db_scopes ?? []).map((scope) => scope.id)),
    [data],
  )

  if (loading) {
    return <div className="p-3 sm:p-4"><LoadingBlock message={t('dashboard.loading')} className="min-h-[420px] rounded-xl border-border bg-panel" /></div>
  }

  if (!data) {
    return (
      <div className="p-3 sm:p-4">
        <InlineAlert>{error || t('dashboard.unavailable')}</InlineAlert>
      </div>
    )
  }

  const personal = data.personal.ticket_summary
  const platform = data.platform

  return (
    <div className="grid min-w-0 grid-cols-[minmax(0,1fr)] gap-3 p-3 sm:p-4">
      {error ? <InlineAlert>{error}</InlineAlert> : null}

      <div className="grid grid-cols-[minmax(0,1fr)] gap-3 md:grid-cols-2 xl:grid-cols-4">
        <KpiCard title={t('dashboard.kpi.myTickets')} value={personal.total} helper={t('dashboard.kpi.myTicketsHelp')} icon={TicketIcon} />
        <KpiCard title={t('dashboard.kpi.active')} value={personal.active} helper={t('dashboard.kpi.activeHelp')} icon={Clock3} tone="warning" />
        <KpiCard title={t('dashboard.kpi.completed')} value={personal.completed} helper={t('dashboard.kpi.completedHelp')} icon={CheckCircle2} tone="success" />
        <KpiCard title={t('dashboard.kpi.failed')} value={personal.failed} helper={t('dashboard.kpi.failedHelp')} icon={XCircle} tone="danger" />
      </div>

      <div className="grid gap-4 xl:grid-cols-2">
        <DashboardPanel title={pendingTickets.length > 0 ? t('dashboard.myPendingTickets') : t('dashboard.myRecentTickets')} flush action={<Link to="/tickets" className="text-[12px] font-medium text-muted hover:text-ink">{t('dashboard.viewAll')}</Link>}>
          <TicketTable tickets={pendingTickets.length > 0 ? pendingTickets : data.personal.recent_tickets} empty={t('dashboard.noTicketHistory')} />
        </DashboardPanel>

        <DashboardPanel title={t('dashboard.myTicketTypes')}>
          <TicketTypeDistribution summary={personal} />
        </DashboardPanel>
      </div>

      <div className="grid gap-2">
        <div className="grid gap-4 xl:grid-cols-2">
          <DashboardPanel title={t('dashboard.access.submissionScope')} action={<Link to="/account/access-scopes" className="text-[12px] font-medium text-muted hover:text-ink">{t('dashboard.viewAll')}</Link>}>
            {data.personal.db_scopes.length === 0 ? (
              <EmptyBlock size="compact">{t('dashboard.access.noDBScope')}</EmptyBlock>
            ) : (
              <div className="grid gap-2 sm:grid-cols-2">
                {data.personal.db_scopes.slice(0, 8).map((scope) => (
                  <div key={scope.id} className="flex items-center gap-3 rounded-lg border border-border bg-panel-soft px-3 py-2">
                    <Database className="h-4 w-4 text-muted" />
                    <div className="min-w-0">
                      <p className="truncate text-[12px] font-medium text-ink">{scope.name}</p>
                      <p className="text-[11px] uppercase text-muted">{scope.db_type}</p>
                    </div>
                  </div>
                ))}
              </div>
            )}
          </DashboardPanel>

          <DashboardPanel title={t('dashboard.access.expiring')} flush action={<Link to="/account/access-scopes" className="text-[12px] font-medium text-muted hover:text-ink">{t('dashboard.access.viewAll')}</Link>}>
            <AccessTable scopes={expiringAccess.length > 0 ? expiringAccess : data.personal.query_access_scopes.slice(0, 5)} renewableConnectionIDs={renewableConnectionIDs} />
          </DashboardPanel>
        </div>
      </div>

      {platform ? (
        <div className="grid gap-4">
          <div className="flex items-center gap-2 pt-2">
            <ShieldCheck className="h-4 w-4 text-muted" />
            <h2 className="text-[15px] font-semibold text-ink">{t('dashboard.platform.title')}</h2>
          </div>
          <OperationsTrendChart trend={platform.operations_trend} />
          <div className="grid grid-cols-[minmax(0,1fr)] gap-3 md:grid-cols-2 xl:grid-cols-4">
            <KpiCard title={t('dashboard.platform.tickets')} value={platform.ticket_summary.total} helper={t('dashboard.platform.ticketsHelp')} icon={TicketIcon} />
            <KpiCard title={t('dashboard.platform.active')} value={platform.ticket_summary.active} helper={t('dashboard.platform.activeHelp')} icon={Clock3} tone="warning" />
            <KpiCard title={t('dashboard.platform.failed')} value={platform.ticket_summary.failed} helper={t('dashboard.platform.failedHelp')} icon={AlertTriangle} tone="danger" />
            <KpiCard title={t('dashboard.platform.dbHealthIssues')} value={platform.db_connection_failures.length} helper={t('dashboard.platform.dbHealthIssuesHelp')} icon={Database} tone={platform.db_connection_failures.length > 0 ? 'danger' : 'success'} />
          </div>

          <div className="grid gap-4 xl:grid-cols-2">
            <DashboardPanel title={t('dashboard.platform.queue.title')}>
              <MetricGrid
                items={[
                  { label: t('dashboard.platform.queue.pendingReview'), value: platform.queue.pending_review, tone: platform.queue.pending_review > 0 ? 'warning' : 'neutral' },
                  { label: t('dashboard.platform.queue.pendingExecution'), value: platform.queue.pending_execution, tone: platform.queue.pending_execution > 0 ? 'warning' : 'neutral' },
                  { label: t('dashboard.platform.queue.executing'), value: platform.queue.executing, tone: platform.queue.executing > 0 ? 'warning' : 'neutral' },
                  { label: t('dashboard.platform.queue.needsAdmin'), value: platform.queue.needs_admin_attention, tone: platform.queue.needs_admin_attention > 0 ? 'danger' : 'neutral' },
                  { label: t('dashboard.platform.queue.failedToday'), value: platform.queue.failed_today, tone: platform.queue.failed_today > 0 ? 'danger' : 'neutral' },
                  { label: t('dashboard.platform.queue.failed7d'), value: platform.queue.failed_7d, tone: platform.queue.failed_7d > 0 ? 'danger' : 'neutral' },
                  { label: t('dashboard.platform.queue.longPending'), value: platform.queue.long_pending, tone: platform.queue.long_pending > 0 ? 'warning' : 'neutral' },
                ]}
              />
            </DashboardPanel>
            <DashboardPanel title={t('dashboard.platform.aging.title')}>
              <MetricGrid
                items={[
                  { label: t('dashboard.platform.aging.avgReviewAge'), value: formatMinutes(platform.aging.avg_review_age_minutes) },
                  { label: t('dashboard.platform.aging.maxReviewAge'), value: formatMinutes(platform.aging.max_review_age_minutes) },
                  { label: t('dashboard.platform.aging.avgExecutionWait'), value: formatMinutes(platform.aging.avg_execution_wait_age_minutes) },
                  { label: t('dashboard.platform.aging.maxExecutionWait'), value: formatMinutes(platform.aging.max_execution_wait_age_minutes) },
                  { label: t('dashboard.platform.aging.avgExecutionDuration'), value: formatDurationMs(platform.aging.avg_execution_duration_ms) },
                  { label: t('dashboard.platform.aging.avgReviewDuration'), value: formatMinutes(platform.aging.avg_review_duration_7d_minutes) },
                  { label: t('dashboard.platform.aging.avgExecutionWait7d'), value: formatMinutes(platform.aging.avg_execution_wait_7d_minutes) },
                  { label: t('dashboard.platform.aging.avgCompletionTime'), value: formatMinutes(platform.aging.avg_completion_time_7d_minutes) },
                ]}
              />
            </DashboardPanel>
          </div>

          <div className="grid gap-4 xl:grid-cols-2">
            <DashboardPanel flush title={t('dashboard.platform.recentAttention')} action={<Link to="/tickets?status=needs_admin_attention,executing,pending_execution,failed,stopped,interrupted,rejected" className="text-[12px] font-medium text-muted hover:text-ink">{t('dashboard.viewAll')}</Link>}>
              <TicketTable tickets={platform.recent_attention.slice(0, DASHBOARD_TICKET_ROWS)} empty={t('dashboard.platform.noAttention')} />
            </DashboardPanel>
            <DashboardPanel flush title={t('dashboard.platform.longPendingTickets')} action={<Link to="/tickets?status=pending_review,pending_execution" className="text-[12px] font-medium text-muted hover:text-ink">{t('dashboard.viewAll')}</Link>}>
              <TicketTable tickets={platform.long_pending_tickets.slice(0, DASHBOARD_TICKET_ROWS)} empty={t('dashboard.platform.noLongPending')} />
            </DashboardPanel>
          </div>

          <div className="grid gap-4 xl:grid-cols-2">
            <DashboardPanel title={t('dashboard.platform.risk.title')}>
              <div className="grid gap-4">
                <MetricGrid
                  items={[
                    { label: t('dashboard.platform.risk.recentFailed'), value: platform.execution_risk.recent_failed, tone: platform.execution_risk.recent_failed > 0 ? 'danger' : 'neutral' },
                    { label: t('dashboard.platform.risk.manualStop'), value: platform.execution_risk.manually_stopped, tone: platform.execution_risk.manually_stopped > 0 ? 'warning' : 'neutral' },
                    { label: t('dashboard.platform.risk.serviceShutdown'), value: platform.execution_risk.service_shutdown, tone: platform.execution_risk.service_shutdown > 0 ? 'danger' : 'neutral' },
                    { label: t('dashboard.platform.risk.outcomeUnknown'), value: platform.execution_risk.outcome_unknown, tone: platform.execution_risk.outcome_unknown > 0 ? 'danger' : 'neutral' },
                    { label: t('dashboard.platform.risk.notSent'), value: platform.execution_risk.not_sent },
                    { label: t('dashboard.platform.risk.dbError'), value: platform.execution_risk.db_explicit_error, tone: platform.execution_risk.db_explicit_error > 0 ? 'warning' : 'neutral' },
                  ]}
                />
                <CountList items={platform.execution_risk.by_outcome} empty={t('dashboard.platform.risk.empty')} />
              </div>
            </DashboardPanel>
            <DashboardPanel flush title={t('dashboard.platform.recentFailedTickets')} action={<Link to="/tickets?status=failed,stopped,interrupted" className="text-[12px] font-medium text-muted hover:text-ink">{t('dashboard.viewAll')}</Link>}>
              <TicketTable tickets={platform.recent_failed_tickets.slice(0, DASHBOARD_TICKET_ROWS)} empty={t('dashboard.platform.noRecentFailed')} />
            </DashboardPanel>
          </div>

          <div className="grid gap-4 xl:grid-cols-2">
            <DashboardPanel title={t('dashboard.platform.governance.title')}>
              <MetricGrid
                items={[
                  { label: t('dashboard.platform.governance.activeRules'), value: platform.access_governance.active_rules },
                  { label: t('dashboard.platform.governance.expiring'), value: platform.access_governance.expiring_soon, tone: platform.access_governance.expiring_soon > 0 ? 'warning' : 'neutral' },
                  { label: t('dashboard.platform.governance.longLived'), value: platform.access_governance.long_lived, tone: platform.access_governance.long_lived > 0 ? 'warning' : 'neutral' },
                  { label: t('dashboard.platform.governance.neverExpires'), value: platform.access_governance.never_expires, tone: platform.access_governance.never_expires > 0 ? 'danger' : 'neutral' },
                  { label: t('dashboard.platform.governance.revoked'), value: platform.access_governance.recently_revoked },
                  { label: t('dashboard.platform.governance.sensitive'), value: platform.access_governance.sensitive_requests_7d },
                  { label: t('dashboard.platform.governance.exports'), value: platform.access_governance.sql_export_requests_7d },
                ]}
              />
            </DashboardPanel>
            <DashboardPanel title={t('dashboard.platform.connectionHealth')}>
              {platform.db_connection_failures.length === 0 ? (
                <EmptyBlock size="compact">{t('dashboard.platform.noConnectionFailures')}</EmptyBlock>
              ) : (
                <div className="grid gap-2">
                  {platform.db_connection_failures.slice(0, 8).map((conn) => (
                    <Link key={conn.id} to="/db-connections" className="flex items-start gap-3 rounded-lg border border-rose-100 bg-rose-50/60 px-3 py-2 hover:bg-rose-50 dark:border-rose-900 dark:bg-rose-950/40 dark:hover:bg-rose-950/60">
                      <AlertTriangle className="mt-0.5 h-4 w-4 text-danger" />
                      <span className="min-w-0">
                        <span className="block truncate text-[12px] font-medium text-ink">{conn.name}</span>
                        <span className="block truncate text-[11px] text-muted">{conn.last_test_error || t('dashboard.platform.connectionTestFailed')}</span>
                      </span>
                    </Link>
                  ))}
                </div>
              )}
            </DashboardPanel>
          </div>

          <div className="grid gap-4 xl:grid-cols-2">
            <DashboardPanel title={t('dashboard.platform.metadata.title')}>
              <div className="grid gap-4">
                <MetricGrid
                  items={[
                    { label: t('dashboard.platform.metadata.enabled'), value: platform.db_metadata_health.enabled_metadata_connection_count },
                    { label: t('dashboard.platform.metadata.snapshots'), value: platform.db_metadata_health.object_snapshot_connection_count },
                    { label: t('dashboard.platform.metadata.stale'), value: platform.db_metadata_health.stale_object_connection_count, tone: platform.db_metadata_health.stale_object_connection_count > 0 ? 'warning' : 'neutral' },
                    { label: t('dashboard.platform.metadata.objects'), value: platform.db_metadata_health.object_count },
                  ]}
                />
                <div className="grid gap-2 sm:grid-cols-3">
                  <MetadataJobRow label={t('dashboard.platform.metadata.inventorySync')} status={platform.db_metadata_health.inventory_job?.status} updatedAt={platform.db_metadata_health.inventory_job?.updated_at} />
                  <MetadataJobRow label={t('dashboard.platform.metadata.objectSync')} status={platform.db_metadata_health.object_job?.status} updatedAt={platform.db_metadata_health.object_job?.updated_at} />
                  <MetadataJobRow label={t('dashboard.platform.metadata.accountSync')} status={platform.db_metadata_health.account_job?.status} updatedAt={platform.db_metadata_health.account_job?.updated_at} />
                </div>
                <CountList items={platform.db_metadata_health.db_type_counts} empty={t('dashboard.platform.metadata.empty')} />
              </div>
            </DashboardPanel>
            <DashboardPanel title={t('dashboard.platform.notification.title')}>
              <div className="grid gap-4">
                <MetricGrid
                  items={[
                    { label: t('dashboard.platform.notification.larkFailed'), value: platform.notification_health.lark_failed_7d, tone: platform.notification_health.lark_failed_7d > 0 ? 'danger' : 'neutral' },
                    { label: t('dashboard.platform.notification.callbackFailed'), value: platform.notification_health.interactive_callback_failed_7d, tone: platform.notification_health.interactive_callback_failed_7d > 0 ? 'danger' : 'neutral' },
                    { label: t('dashboard.platform.notification.retryFailure'), value: platform.notification_health.retry_or_failure_7d, tone: platform.notification_health.retry_or_failure_7d > 0 ? 'warning' : 'neutral' },
                    { label: t('dashboard.platform.notification.missingRecipient'), value: platform.notification_health.missing_lark_recipient_7d, tone: platform.notification_health.missing_lark_recipient_7d > 0 ? 'warning' : 'neutral' },
                    { label: t('dashboard.platform.notification.recipientConflict'), value: platform.notification_health.recipient_conflict_7d, tone: platform.notification_health.recipient_conflict_7d > 0 ? 'warning' : 'neutral' },
                  ]}
                />
                <CountList items={platform.notification_health.by_type} empty={t('dashboard.platform.notification.empty')} />
              </div>
            </DashboardPanel>
          </div>

          <div className="grid gap-4 xl:grid-cols-4">
            <DashboardPanel title={t('dashboard.platform.top.submitters')}>
              <UserCountList items={platform.top_usage.submitters} />
            </DashboardPanel>
            <DashboardPanel title={t('dashboard.platform.top.connections')}>
              <CountList items={platform.top_usage.db_connections_by_tickets} />
            </DashboardPanel>
            <DashboardPanel title={t('dashboard.platform.top.failedDB')}>
              <CountList items={platform.top_usage.failed_db_connections} />
            </DashboardPanel>
            <DashboardPanel title={t('dashboard.platform.top.exportUsers')}>
              <UserCountList items={platform.top_usage.sql_exports_by_user} />
            </DashboardPanel>
          </div>
        </div>
      ) : null}

    </div>
  )
}
