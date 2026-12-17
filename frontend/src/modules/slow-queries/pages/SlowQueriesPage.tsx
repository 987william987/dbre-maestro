import { useCallback, useEffect, useState } from 'react'
import { RefreshCw } from 'lucide-react'
import { useSearchParams } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { useAuth } from '@/shared/auth/AuthContext'
import { i18n } from '@/shared/i18n/i18n'
import { formatDateTime, formatNumber } from '@/shared/lib/format'
import { cn } from '@/lib/utils'
import {
  DataTable,
  DataTableBody,
  DataTableCell,
  DataTableHead,
  DataTableHeaderCell,
  DataTableRow,
  DataTableScroll,
  DataTableSurface,
  SortableDataTableHeaderCell,
} from '@/shared/ui/DataTable'
import { DropdownSelect } from '@/shared/ui/DropdownSelect'
import { InlineAlert } from '@/shared/ui/InlineAlert'
import { LoadingBlock } from '@/shared/ui/LoadingBlock'
import { Pagination } from '@/shared/ui/Pagination'
import { SearchInput } from '@/shared/ui/SearchInput'
import {
  getSlowQueryDailyNew,
  getSlowQueryStatus,
  getSlowQuerySummary,
  getSlowQueryTrend,
  listSlowQueryClusters,
  listSlowQueryPatterns,
  SLOW_QUERY_DISPLAY_STATUSES,
  type SlowQueryDailyNewPoint,
  type SlowQueryDisplayStatus,
  type SlowQueryPattern,
  type SlowQuerySortKey,
  type SlowQuerySummary,
  type SlowQueryTrendPoint,
  type SlowQueryWindow,
} from '@/modules/slow-queries/api'
import { DailyNewChart, StatusTrendChart } from '@/modules/slow-queries/components/SlowQueryCharts'
import { isSafeTicketURL, SlowQueryDetailDrawer } from '@/modules/slow-queries/components/SlowQueryDetailDrawer'
import { SLOW_QUERY_STATUS_META, SlowQueryStatusBadge, useSlowQueryStatusLabel } from '@/modules/slow-queries/components/SlowQueryStatusBadge'

type Range = '24h' | '7d' | '30d'
type Overview = { summary: SlowQuerySummary; trend: SlowQueryTrendPoint[]; dailyNew: SlowQueryDailyNewPoint[]; clusters: string[] }

const RANGES: Range[] = ['24h', '7d', '30d']
const RANGE_HOURS: Record<Range, number> = { '24h': 24, '7d': 24 * 7, '30d': 24 * 30 }
// 與稽核紀錄、Sessions 等列表頁一致
const PAGE_SIZE = 20
const SEARCH_DEBOUNCE_MS = 300
const METRIC_COLUMNS = [['cnt', 'cnt'], ['total_sec', 'totalSec'], ['avg_sec', 'avgSec'], ['max_sec', 'maxSec']] as const

function toRFC3339(date: Date) {
  return date.toISOString().replace(/\.\d{3}Z$/, 'Z')
}

function windowFor(range: Range): SlowQueryWindow {
  const to = new Date()
  return { from: toRFC3339(new Date(to.getTime() - RANGE_HOURS[range] * 60 * 60 * 1000)), to: toRFC3339(to) }
}

function errorMessage(cause: unknown, fallback: string) {
  return cause instanceof Error && cause.message ? cause.message : fallback
}

const sec = (value: number) => formatNumber(value, { maximumFractionDigits: 2 })

export function SlowQueriesPage() {
  const { t } = useTranslation()
  const { user } = useAuth()
  const canWrite = user?.permissions.includes('slow_query.write') ?? false
  const statusLabel = useSlowQueryStatusLabel()
  const [searchParams, setSearchParams] = useSearchParams()
  const selectedHash = (searchParams.get('pattern') ?? '').trim().toLowerCase()
  const [range, setRange] = useState<Range>('24h')
  const [timeWindow, setTimeWindow] = useState(() => windowFor('24h'))
  const [statuses, setStatuses] = useState<SlowQueryDisplayStatus[]>([])
  const [cluster, setCluster] = useState('')
  const [search, setSearch] = useState('')
  const [q, setQ] = useState('')
  const [sort, setSort] = useState<SlowQuerySortKey>('total_sec')
  const [offset, setOffset] = useState(0)
  const [reloadKey, setReloadKey] = useState(0)
  const [overview, setOverview] = useState<Overview | null>(null)
  const [overviewError, setOverviewError] = useState('')
  const [patterns, setPatterns] = useState<{ total: number; items: SlowQueryPattern[] } | null>(null)
  const [listLoading, setListLoading] = useState(true)
  const [listError, setListError] = useState('')
  // null while /status is loading; the data APIs are only called once it reports enabled.
  const [enabled, setEnabled] = useState<boolean | null>(null)
  const [statusError, setStatusError] = useState('')

  useEffect(() => {
    const controller = new AbortController()
    getSlowQueryStatus(controller.signal)
      .then((response) => setEnabled(response.enabled))
      .catch((cause) => {
        if (controller.signal.aborted) return
        setStatusError(errorMessage(cause, i18n.t('slowQueriesPage.errors.overview')))
      })
    return () => controller.abort()
  }, [])

  useEffect(() => {
    if (!enabled) return
    const controller = new AbortController()
    setOverviewError('')
    Promise.all([
      getSlowQuerySummary(timeWindow, controller.signal),
      getSlowQueryTrend(timeWindow, controller.signal),
      getSlowQueryDailyNew(timeWindow, controller.signal),
      listSlowQueryClusters(timeWindow, controller.signal),
    ])
      .then(([summary, trend, dailyNew, clusters]) => setOverview({ summary, trend, dailyNew, clusters }))
      .catch((cause) => {
        if (controller.signal.aborted) return
        setOverviewError(errorMessage(cause, i18n.t('slowQueriesPage.errors.overview')))
      })
    return () => controller.abort()
  }, [enabled, timeWindow, reloadKey])

  useEffect(() => {
    if (!enabled) return
    const controller = new AbortController()
    setListLoading(true)
    setListError('')
    listSlowQueryPatterns(timeWindow, { status: statuses, cluster, q, sort, limit: PAGE_SIZE, offset }, controller.signal)
      .then(setPatterns)
      .catch((cause) => {
        if (controller.signal.aborted) return
        setListError(errorMessage(cause, i18n.t('slowQueriesPage.errors.list')))
      })
      .finally(() => { if (!controller.signal.aborted) setListLoading(false) })
    return () => controller.abort()
  }, [enabled, timeWindow, statuses, cluster, q, sort, offset, reloadKey])

  useEffect(() => {
    const next = search.trim()
    if (next === q) return
    const timer = window.setTimeout(() => { setQ(next); setOffset(0) }, SEARCH_DEBOUNCE_MS)
    return () => window.clearTimeout(timer)
  }, [search, q])

  const openPattern = useCallback((hash: string) => {
    setSearchParams((current) => { const next = new URLSearchParams(current); next.set('pattern', hash); return next })
  }, [setSearchParams])
  const closePattern = useCallback(() => {
    setSearchParams((current) => { const next = new URLSearchParams(current); next.delete('pattern'); return next })
  }, [setSearchParams])
  const handleSaved = useCallback(() => setReloadKey((value) => value + 1), [])

  function changeRange(next: Range) {
    setRange(next)
    setTimeWindow(windowFor(next))
    setOffset(0)
  }

  function toggleStatus(status: SlowQueryDisplayStatus) {
    setStatuses((current) => current.includes(status) ? current.filter((item) => item !== status) : [...current, status])
    setOffset(0)
  }

  // A status card narrows the list to exactly that status; clicking it again clears the filter.
  function focusStatus(status: SlowQueryDisplayStatus) {
    setStatuses((current) => current.length === 1 && current[0] === status ? [] : [status])
    setOffset(0)
  }

  // The page name and its description live in the shell's breadcrumb and "?"
  // help. The page's own controls share a row with the totals line, so they do
  // not sit alone in an otherwise empty row.
  const controls = !enabled ? null : (
    <div className="flex flex-wrap items-center gap-2">
      <div className="inline-flex h-9 items-center rounded-lg border border-border bg-panel-soft p-0.5" role="group" aria-label={t('slowQueriesPage.range.label')}>
        {RANGES.map((item) => (
          <button key={item} type="button" aria-pressed={range === item} onClick={() => changeRange(item)} className={cn('h-8 rounded-md px-3 text-[12px] font-semibold transition', range === item ? 'bg-panel text-ink shadow-sm' : 'text-muted hover:text-ink')}>
            {t(`slowQueriesPage.range.${item}`)}
          </button>
        ))}
      </div>
      <button type="button" onClick={() => setTimeWindow(windowFor(range))} className="inline-flex h-9 items-center gap-1.5 rounded-lg border border-border bg-panel px-3 text-[12px] font-semibold text-ink transition hover:bg-page">
        <RefreshCw className="h-3.5 w-3.5" />{t('slowQueriesPage.refresh')}
      </button>
    </div>
  )

  if (statusError) {
    return <div className="flex min-h-full flex-col gap-3 p-3 sm:p-4"><InlineAlert>{statusError}</InlineAlert></div>
  }
  if (enabled === null) {
    return <div className="flex min-h-full flex-col gap-3 p-3 sm:p-4"><LoadingBlock message={t('slowQueriesPage.loading')} className="min-h-[160px] rounded-xl border-border bg-panel" /></div>
  }
  if (!enabled) {
    return <div className="flex min-h-full flex-col gap-3 p-3 sm:p-4"><InlineAlert tone="info">{t('slowQueriesPage.notEnabled')}</InlineAlert></div>
  }

  const summary = overview?.summary
  return (
    <div className="flex min-h-full flex-col gap-3 p-3 sm:p-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="px-1 text-[12px] text-muted">{summary ? t('slowQueriesPage.totals', { cnt: formatNumber(summary.total_cnt), sec: sec(summary.total_sec) }) : null}</p>
        {controls}
      </div>
      {overviewError ? <InlineAlert>{overviewError}</InlineAlert> : null}
      {!overview && !overviewError ? <LoadingBlock message={t('slowQueriesPage.loading')} className="min-h-[160px] rounded-xl border-border bg-panel" /> : null}
      {summary ? (
        <>
          <div className="grid grid-cols-2 gap-3 sm:grid-cols-4 xl:grid-cols-7">
            {SLOW_QUERY_DISPLAY_STATUSES.map((status) => {
              const active = statuses.length === 1 && statuses[0] === status
              return (
                <button
                  key={status}
                  type="button"
                  aria-pressed={active}
                  aria-label={t('slowQueriesPage.cardAria', { status: statusLabel(status), count: summary.counts?.[status] ?? 0 })}
                  onClick={() => focusStatus(status)}
                  className={cn('rounded-xl border bg-panel p-3 text-left shadow-soft transition hover:border-border-strong', active ? 'border-ink ring-1 ring-ink' : 'border-border')}
                >
                  <span className="block truncate text-[11px] font-medium text-muted">{statusLabel(status)}</span>
                  <span className="mt-1 block text-[24px] font-semibold text-ink" style={{ color: (summary.counts?.[status] ?? 0) > 0 ? SLOW_QUERY_STATUS_META[status].color : undefined }}>{formatNumber(summary.counts?.[status] ?? 0)}</span>
                </button>
              )
            })}
          </div>
        </>
      ) : null}
      {overview ? (
        <div className="grid gap-4 lg:grid-cols-2">
          <StatusTrendChart items={overview.trend} />
          <DailyNewChart items={overview.dailyNew} />
        </div>
      ) : null}

      <DataTableSurface>
        <div className="grid gap-3 border-b border-border p-3">
          <div className="flex flex-wrap items-center gap-2" role="group" aria-label={t('slowQueriesPage.filters.status')}>
            {SLOW_QUERY_DISPLAY_STATUSES.map((status) => (
              <button key={status} type="button" aria-pressed={statuses.includes(status)} onClick={() => toggleStatus(status)} className={cn('h-8 rounded-full border px-3 text-[11px] font-semibold transition', statuses.includes(status) ? 'border-ink bg-ink text-panel' : 'border-border bg-panel text-muted hover:text-ink')}>
                {statusLabel(status)}
              </button>
            ))}
          </div>
          <div className="grid gap-2 sm:grid-cols-[minmax(200px,280px)_minmax(0,1fr)]">
            <DropdownSelect
              ariaLabel={t('slowQueriesPage.filters.cluster')}
              value={cluster}
              onChange={(value) => { setCluster(value); setOffset(0) }}
              options={[{ value: '', label: t('slowQueriesPage.filters.allClusters') }, ...(overview?.clusters ?? []).map((item) => ({ value: item, label: item }))]}
            />
            <SearchInput aria-label={t('slowQueriesPage.filters.search')} placeholder={t('slowQueriesPage.filters.searchPlaceholder')} value={search} onChange={(event) => setSearch(event.target.value)} />
          </div>
        </div>
        {listError ? <div className="p-3"><InlineAlert>{listError}</InlineAlert></div> : null}
        <DataTableScroll>
          <DataTable>
            <DataTableHead>
              <tr>
                <DataTableHeaderCell>{t('slowQueriesPage.columns.status')}</DataTableHeaderCell>
                <DataTableHeaderCell>{t('slowQueriesPage.columns.pattern')}</DataTableHeaderCell>
                <DataTableHeaderCell>{t('slowQueriesPage.columns.clusters')}</DataTableHeaderCell>
                {METRIC_COLUMNS.map(([key, labelKey]) => (
                  <SortableDataTableHeaderCell key={key} className="text-right" label={t(`slowQueriesPage.columns.${labelKey}`)} sortKey={key} sortState={{ key: sort, direction: 'desc' }} onSort={(next) => { setSort(next); setOffset(0) }} />
                ))}
                <DataTableHeaderCell className="text-right">{t('slowQueriesPage.columns.persistence')}</DataTableHeaderCell>
                <DataTableHeaderCell>{t('slowQueriesPage.columns.owner')}</DataTableHeaderCell>
                <DataTableHeaderCell>{t('slowQueriesPage.columns.ticket')}</DataTableHeaderCell>
                <SortableDataTableHeaderCell label={t('slowQueriesPage.columns.lastSeen')} sortKey="last_seen" sortState={{ key: sort, direction: 'desc' }} onSort={(next) => { setSort(next); setOffset(0) }} />
              </tr>
            </DataTableHead>
            <DataTableBody>
              {listLoading && !patterns ? (
                <DataTableRow><DataTableCell colSpan={11} className="py-8 text-center text-muted">{t('slowQueriesPage.loadingList')}</DataTableCell></DataTableRow>
              ) : null}
              {patterns && patterns.items.length === 0 ? (
                <DataTableRow><DataTableCell colSpan={11} className="py-8 text-center text-muted">{t('slowQueriesPage.empty')}</DataTableCell></DataTableRow>
              ) : null}
              {patterns?.items.map((item) => (
                <DataTableRow key={item.pattern_hash} className={cn('cursor-pointer', selectedHash === item.pattern_hash && 'bg-panel-soft')} onClick={() => openPattern(item.pattern_hash)}>
                  <DataTableCell><SlowQueryStatusBadge status={item.display_status} /></DataTableCell>
                  <DataTableCell className="max-w-[420px]">
                    <button type="button" onClick={(event) => { event.stopPropagation(); openPattern(item.pattern_hash) }} className="font-mono text-[11px] font-semibold text-primary hover:underline" aria-label={t('slowQueriesPage.openPattern', { hash: item.pattern_hash })}>
                      {item.pattern_hash.slice(0, 12)}
                    </button>
                    <p translate="no" className="truncate font-mono text-[11px] text-muted" title={item.query_preview}>{item.query_preview}</p>
                  </DataTableCell>
                  <DataTableCell className="max-w-[220px] truncate" title={item.clusters?.join(', ')}>{item.clusters?.join(', ') || '—'}</DataTableCell>
                  <DataTableCell className="text-right tabular-nums">{formatNumber(item.cnt)}</DataTableCell>
                  <DataTableCell className="text-right tabular-nums">{sec(item.total_sec)}</DataTableCell>
                  <DataTableCell className="text-right tabular-nums">{sec(item.avg_sec)}</DataTableCell>
                  <DataTableCell className="text-right tabular-nums">{sec(item.max_sec)}</DataTableCell>
                  <DataTableCell className="text-right tabular-nums">{item.persistence_pct}%</DataTableCell>
                  <DataTableCell>{item.owner || '—'}</DataTableCell>
                  <DataTableCell>
                    {item.ticket_url && isSafeTicketURL(item.ticket_url)
                      ? <a href={item.ticket_url} target="_blank" rel="noreferrer" onClick={(event) => event.stopPropagation()} className="text-primary hover:underline">{t('slowQueriesPage.ticketLink')}</a>
                      : '—'}
                  </DataTableCell>
                  <DataTableCell className="whitespace-nowrap">{formatDateTime(item.last_seen)}</DataTableCell>
                </DataTableRow>
              ))}
            </DataTableBody>
          </DataTable>
        </DataTableScroll>
        {patterns ? <div className="p-3"><Pagination offset={offset} pageSize={PAGE_SIZE} count={patterns.items.length} total={patterns.total} onChange={setOffset} /></div> : null}
      </DataTableSurface>

      {selectedHash ? <SlowQueryDetailDrawer hash={selectedHash} timeWindow={timeWindow} canWrite={canWrite} onClose={closePattern} onSaved={handleSaved} /> : null}
    </div>
  )
}
