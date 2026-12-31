import { Fragment, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import type { CSSProperties, ReactNode } from 'react'
import { Check, ChevronDown, ListFilter, SlidersHorizontal } from 'lucide-react'
import { Link, Navigate, useSearchParams } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { EmptyState } from '@/components/tickets/EmptyState'
import { ApiError } from '@/shared/api/client'
import { cn } from '@/lib/utils'
import { formatDateTime } from '@/shared/lib/format'
import { i18n } from '@/shared/i18n/i18n'
import { STALE_ROWS_CLASS, useCachedQuery } from '@/shared/lib/useCachedQuery'
import { useDebouncedValue } from '@/shared/lib/useDebouncedValue'
import { MAESTRO_REALTIME_EVENT } from '@/shared/realtime/events'
import type { TicketStatus, TicketType } from '@/shared/types/ticket'
import { DateTimeField, FROM_DATE_PRESETS, TO_DATE_PRESETS, toRFC3339 } from '@/shared/ui/DateTimeField'
import { EmptyBlock } from '@/shared/ui/EmptyBlock'
import { InlineAlert } from '@/shared/ui/InlineAlert'
import { LoadingBlock } from '@/shared/ui/LoadingBlock'
import { DropdownSelect } from '@/shared/ui/DropdownSelect'
import { MultiDropdownSelect } from '@/shared/ui/MultiDropdownSelect'
import { Pagination } from '@/shared/ui/Pagination'
import { SearchInput } from '@/shared/ui/SearchInput'
import { StatusBadge, changePlanStatusClass } from '@/shared/ui/StatusBadge'
import { connectionLabel, connectionLabelTitle } from '@/shared/lib/connectionLabel'
import {
  DataTable,
  DataTableBody,
  DataTableCell,
  DataTableHead,
  DataTableHeaderCell,
  DataTableRow,
  DataTableScroll,
  DataTableSurface,
} from '@/shared/ui/DataTable'
import { getChangePlan, listChangePlans, listTickets } from '@/modules/tickets/api'
import type { ChangePlan, TicketListItem } from '@/modules/tickets/api'

const PAGE_SIZE = 20

const STATUS_OPTIONS: Array<{ value: '' | TicketStatus; label: string }> = [
  { value: '', label: 'All Status' },
  { value: 'pending_review', label: 'Pending Review' },
  { value: 'approved', label: 'Approved' },
  { value: 'rejected', label: 'Rejected' },
  { value: 'withdrawn', label: 'Withdrawn' },
  { value: 'pending_execution', label: 'Pending Execution' },
  { value: 'executing', label: 'Executing' },
  { value: 'completed', label: 'Completed' },
  { value: 'failed', label: 'Failed' },
  { value: 'stopped', label: 'Stopped' },
  { value: 'interrupted', label: 'Interrupted' },
  { value: 'needs_admin_attention', label: 'Needs Admin Attention' },
]

const TYPE_OPTIONS: Array<{ value: '' | TicketType; label: string }> = [
  { value: '', label: 'All Types' },
  { value: 'ddl', label: 'DDL' },
  { value: 'dml', label: 'DML' },
  { value: 'redis_command', label: 'Redis' },
  { value: 'query_access', label: 'Query Access' },
  { value: 'sql_export', label: 'SQL Export' },
  { value: 'sensitive_query_access', label: 'Sensitive Query Access' },
]

type TicketColumnKey = 'ticketNo' | 'title' | 'description' | 'type' | 'status' | 'submitter' | 'dbConnection' | 'database' | 'created'

const TICKET_COLUMNS: Array<{ key: TicketColumnKey; label: string }> = [
  { key: 'ticketNo', label: 'Ticket No.' },
  { key: 'title', label: 'Title' },
  { key: 'description', label: 'Description' },
  { key: 'type', label: 'Type' },
  { key: 'status', label: 'Status' },
  { key: 'submitter', label: 'Submitter' },
  { key: 'dbConnection', label: 'DB Connection' },
  { key: 'database', label: 'Database' },
  { key: 'created', label: 'Created' },
]

const DEFAULT_VISIBLE_COLUMNS: TicketColumnKey[] = ['ticketNo', 'title', 'type', 'status', 'submitter', 'dbConnection', 'database', 'created']

function formatTicketTypeLabel(ticketType: TicketType) {
  switch (ticketType) {
    case 'ddl':
      return 'DDL'
    case 'dml':
      return 'DML'
    case 'redis_command':
      return 'Redis'
    case 'query_access':
      return 'Query Access'
    case 'sql_export':
      return 'SQL Export'
    case 'sensitive_query_access':
      return 'Sensitive Query Access'
    default:
      return ticketType
  }
}

function typeTranslationKey(ticketType: TicketType) {
  return {
    ddl: 'ddl', dml: 'dml', redis_command: 'redis', query_access: 'queryAccess',
    sql_export: 'sqlExport', sensitive_query_access: 'sensitiveQueryAccess',
  }[ticketType]
}

function statusTranslationKey(status: Exclude<TicketStatus, 'interrupted'>) {
  return {
    pending_review: 'pendingReview', approved: 'approved', rejected: 'rejected', withdrawn: 'withdrawn',
    pending_execution: 'pendingExecution', executing: 'executing', completed: 'completed', failed: 'failed',
    stopped: 'stopped', needs_admin_attention: 'needsAdminAttention',
  }[status]
}

// Pixel widths of the ticket filters in display order; must match filterItems below.
const TICKET_FILTER_WIDTHS = [170, 170, 160, 160, 160, 180, 170, 180, 180]
const FILTER_GAP = 10

type TicketFilters = {
  ticketNo: string
  title: string
  submitter: string
  dbConnection: string
  database: string
  type: '' | TicketType
  statuses: TicketStatus[]
  from: string
  to: string
}

const EMPTY_TICKETS: TicketListItem[] = []
const EMPTY_PLANS: ChangePlan[] = []

const EMPTY_FILTERS: TicketFilters = {
  ticketNo: '',
  title: '',
  submitter: '',
  dbConnection: '',
  database: '',
  type: '',
  statuses: [],
  from: '',
  to: '',
}

/** The statuses named in a link's "status" parameter, in the list's own order; anything else is ignored. */
function statusesFromSearch(raw: string | null): TicketStatus[] {
  const asked = new Set((raw ?? '').split(',').map((part) => part.trim()))
  return STATUS_OPTIONS.map((option) => option.value).filter((value): value is TicketStatus => value !== '' && asked.has(value))
}

export function TicketsPage() {
  const [searchParams] = useSearchParams()
  if (searchParams.get('view') === 'change-plans') {
    return <Navigate to="/tickets/change-plans" replace />
  }
  return <TicketList />
}

export function ChangePlansPage() { return <ChangePlanList /> }

function TicketList() {
  const { t } = useTranslation()
  // A link may open the list already filtered ("?status=failed,stopped,interrupted"): that is how the
  // dashboard's ticket lists lead to all the tickets behind them. The link sets the filters when the page
  // opens and again whenever its "status" changes (the sidebar's plain "All Tickets" clears them); after
  // that the filters are the person's to change.
  const [searchParams] = useSearchParams()
  const linkedStatuses = searchParams.get('status') ?? ''
  const [filters, setFilters] = useState<TicketFilters>(() => ({ ...EMPTY_FILTERS, statuses: statusesFromSearch(linkedStatuses) }))
  const appliedLinkRef = useRef(linkedStatuses)
  useEffect(() => {
    if (appliedLinkRef.current === linkedStatuses) {
      return
    }
    appliedLinkRef.current = linkedStatuses
    setFilters({ ...EMPTY_FILTERS, statuses: statusesFromSearch(linkedStatuses) })
    setOffset(0)
  }, [linkedStatuses])
  const [offset, setOffset] = useState(0)
  const [visibleColumns, setVisibleColumns] = useState<TicketColumnKey[]>(DEFAULT_VISIBLE_COLUMNS)
  const [columnMenuOpen, setColumnMenuOpen] = useState(false)
  const columnMenuRef = useRef<HTMLDivElement | null>(null)
  const filterRowRef = useRef<HTMLDivElement | null>(null)
  const [filtersExpanded, setFiltersExpanded] = useState(false)
  // null = not measured yet (e.g. jsdom); show everything rather than hide filters blindly.
  const [fittingFilterCount, setFittingFilterCount] = useState<number | null>(null)
  const query = useMemo(() => ({ filters, offset }), [filters, offset])
  const debouncedQuery = useDebouncedValue(query, 300)

  const ticketsQuery = useCachedQuery(`tickets:${JSON.stringify(debouncedQuery)}`, async () => {
    const { filters: nextFilters, offset: nextOffset } = debouncedQuery
    const response = await listTickets({
      statuses: nextFilters.statuses.length > 0 ? nextFilters.statuses : undefined,
      type: nextFilters.type || undefined,
      ticketNo: nextFilters.ticketNo.trim() || undefined,
      title: nextFilters.title.trim() || undefined,
      submitter: nextFilters.submitter.trim() || undefined,
      dbConnection: nextFilters.dbConnection.trim() || undefined,
      database: nextFilters.database.trim() || undefined,
      from: toRFC3339(nextFilters.from) || undefined,
      to: toRFC3339(nextFilters.to) || undefined,
      limit: PAGE_SIZE,
      offset: nextOffset,
    })
    return { tickets: Array.isArray(response.tickets) ? response.tickets : [], total: response.total }
  })
  const tickets = ticketsQuery.data?.tickets ?? EMPTY_TICKETS
  const total = ticketsQuery.data?.total ?? 0
  const { loaded, stale, reload: reloadTickets } = ticketsQuery
  const error = ticketsQuery.error
    ? (ticketsQuery.error instanceof ApiError ? ticketsQuery.error.message : i18n.t('tickets.list.loadFailed'))
    : ''

  useEffect(() => {
    function handlePointerDown(event: MouseEvent) {
      const target = event.target as Node
      if (!columnMenuRef.current?.contains(target)) {
        setColumnMenuOpen(false)
      }
    }

    function handleKeyDown(event: KeyboardEvent) {
      if (event.key === 'Escape') {
        setColumnMenuOpen(false)
      }
    }

    document.addEventListener('mousedown', handlePointerDown)
    document.addEventListener('keydown', handleKeyDown)
    return () => {
      document.removeEventListener('mousedown', handlePointerDown)
      document.removeEventListener('keydown', handleKeyDown)
    }
  }, [])

  useEffect(() => {
    const handleRealtime = (event: Event) => {
      const realtimeEvent = event as CustomEvent<{ event?: string }>
      if (realtimeEvent.detail?.event !== 'ticket.updated') {
        return
      }
      void reloadTickets()
    }

    window.addEventListener(MAESTRO_REALTIME_EVENT, handleRealtime)
    return () => {
      window.removeEventListener(MAESTRO_REALTIME_EVENT, handleRealtime)
    }
  }, [reloadTickets])

  useLayoutEffect(() => {
    const row = filterRowRef.current
    if (!row) {
      return
    }
    function measure() {
      const available = row?.clientWidth ?? 0
      if (available <= 0) {
        setFittingFilterCount(null)
        return
      }
      let used = 0
      let count = 0
      for (const width of TICKET_FILTER_WIDTHS) {
        const next = used + (count > 0 ? FILTER_GAP : 0) + width
        if (next > available) {
          break
        }
        used = next
        count += 1
      }
      setFittingFilterCount(count)
    }
    measure()
    if (typeof ResizeObserver === 'undefined') {
      window.addEventListener('resize', measure)
      return () => window.removeEventListener('resize', measure)
    }
    const observer = new ResizeObserver(measure)
    observer.observe(row)
    return () => observer.disconnect()
  }, [])

  const hasActiveFilters = useMemo(
    () => Boolean(filters.ticketNo.trim() || filters.title.trim() || filters.submitter.trim() || filters.dbConnection.trim() || filters.database.trim() || filters.type || filters.statuses.length > 0 || filters.from || filters.to),
    [filters],
  )
  const statusOptions = STATUS_OPTIONS.filter((option) => option.value !== '').map((option) => ({
    ...option,
    label: option.value === '' ? t('tickets.list.allStatuses') : option.value === 'interrupted' ? t('tickets.list.interrupted') : t(`common.ticketStatus.${statusTranslationKey(option.value)}`),
  }))
  const typeOptions = TYPE_OPTIONS.map((option) => ({ ...option, label: option.value === '' ? t('tickets.list.allTypes') : t(`tickets.types.${typeTranslationKey(option.value)}`) }))

  function updateFilters(patch: Partial<TicketFilters>) {
    setFilters((current) => ({ ...current, ...patch }))
    setOffset(0)
  }

  function toggleColumn(key: TicketColumnKey) {
    setVisibleColumns((current) => {
      if (current.includes(key)) {
        return current.length === 1 ? current : current.filter((column) => column !== key)
      }
      return [...current, key]
    })
  }

  // Filters keep the table column order. Only the ones that fit stay on the single row;
  // the rest live behind "More filters" so the column button never wraps to a new line.
  const filterItems: Array<{ key: string; width: number; active: boolean; node: ReactNode }> = [
    {
      key: 'ticketNo',
      width: 170,
      active: Boolean(filters.ticketNo.trim()),
      node: (
        <SearchInput
          value={filters.ticketNo}
          onChange={(event) => updateFilters({ ticketNo: event.target.value })}
          placeholder={t('tickets.ticketNoPlaceholder')}
        />
      ),
    },
    {
      key: 'title',
      width: 170,
      active: Boolean(filters.title.trim()),
      node: (
        <SearchInput
          value={filters.title}
          onChange={(event) => updateFilters({ title: event.target.value })}
          placeholder={t('tickets.list.columns.title')}
        />
      ),
    },
    {
      key: 'type',
      width: 160,
      active: Boolean(filters.type),
      node: (
        <SelectField
          ariaLabel={t('tickets.list.columns.type')}
          value={filters.type}
          onChange={(value) => updateFilters({ type: value as '' | TicketType })}
          options={typeOptions}
        />
      ),
    },
    {
      key: 'status',
      width: 160,
      active: filters.statuses.length > 0,
      node: (
        <MultiDropdownSelect
          ariaLabel={t('tickets.list.columns.status')}
          values={filters.statuses}
          onChange={(values) => updateFilters({ statuses: values as TicketStatus[] })}
          options={statusOptions}
          placeholder={t('tickets.list.allStatuses')}
          summary={(count) => t('tickets.list.statusCount', { count })}
        />
      ),
    },
    {
      key: 'submitter',
      width: 160,
      active: Boolean(filters.submitter.trim()),
      node: (
        <SearchInput
          value={filters.submitter}
          onChange={(event) => updateFilters({ submitter: event.target.value })}
          placeholder={t('tickets.list.columns.submitter')}
        />
      ),
    },
    {
      key: 'dbConnection',
      width: 180,
      active: Boolean(filters.dbConnection.trim()),
      node: (
        <SearchInput
          value={filters.dbConnection}
          onChange={(event) => updateFilters({ dbConnection: event.target.value })}
          placeholder={t('tickets.list.columns.dbConnection')}
        />
      ),
    },
    {
      key: 'database',
      width: 170,
      active: Boolean(filters.database.trim()),
      node: (
        <SearchInput
          value={filters.database}
          onChange={(event) => updateFilters({ database: event.target.value })}
          placeholder={t('tickets.list.columns.database')}
        />
      ),
    },
    {
      key: 'from',
      width: 180,
      active: Boolean(filters.from),
      node: (
        <DateTimeField
          value={filters.from}
          onChange={(value) => updateFilters({ from: value })}
          placeholder={t('tickets.list.startDate')}
          presets={FROM_DATE_PRESETS}
        />
      ),
    },
    {
      key: 'to',
      width: 180,
      active: Boolean(filters.to),
      node: (
        <DateTimeField
          value={filters.to}
          onChange={(value) => updateFilters({ to: value })}
          placeholder={t('tickets.list.endDate')}
          presets={TO_DATE_PRESETS}
        />
      ),
    },
  ]
  const shownFilterCount = filtersExpanded ? filterItems.length : Math.min(fittingFilterCount ?? filterItems.length, filterItems.length)
  const hiddenFilters = filterItems.slice(shownFilterCount)

  return (
    <div className="flex min-h-full flex-col gap-3 p-3 sm:p-4">
      <section>
        <div className="py-1">
          <div className="flex w-full items-start gap-2.5">
            <div ref={filterRowRef} className={cn('flex min-w-0 flex-1 items-end gap-2.5', filtersExpanded ? 'flex-wrap' : 'flex-nowrap')}>
              {filterItems.slice(0, shownFilterCount).map((item) => (
                <FilterHint key={item.key} hint={t(`tickets.list.hints.${item.key}`)} className="shrink-0" style={{ width: item.width }}>
                  {item.node}
                </FilterHint>
              ))}
            </div>
            {hiddenFilters.length > 0 || filtersExpanded ? (
              <button
                type="button"
                aria-expanded={filtersExpanded}
                onClick={() => setFiltersExpanded((current) => !current)}
                className="relative inline-flex h-9 shrink-0 items-center gap-1.5 rounded-lg border border-border bg-panel px-3 text-[12px] font-medium text-ink shadow-soft transition hover:border-border-strong hover:bg-panel-soft"
              >
                <ListFilter className="h-4 w-4" />
                {filtersExpanded ? t('tickets.list.lessFilters') : t('tickets.list.moreFilters', { count: hiddenFilters.length })}
                {!filtersExpanded && hiddenFilters.some((item) => item.active) ? (
                  <span className="absolute -right-1 -top-1 h-2.5 w-2.5 rounded-full bg-accent" aria-label={t('tickets.list.hiddenFiltersActive')} />
                ) : null}
              </button>
            ) : null}
            <div ref={columnMenuRef} className="relative flex shrink-0 items-end">
              <button
                type="button"
                aria-haspopup="menu"
                aria-expanded={columnMenuOpen}
                aria-label={t('tickets.list.visibleColumns')}
                title={t('tickets.list.visibleColumns')}
                onClick={() => setColumnMenuOpen((current) => !current)}
                className={cn(
                  'inline-flex h-9 w-9 items-center justify-center rounded-lg border border-border bg-panel text-ink shadow-soft transition',
                  columnMenuOpen ? 'border-border-strong' : 'hover:border-border-strong hover:bg-panel-soft',
                )}
              >
                <SlidersHorizontal className="h-4 w-4" />
              </button>
              {columnMenuOpen ? (
                <div className="motion-pop absolute right-0 top-[calc(100%+8px)] z-30 w-[260px] max-w-[calc(100vw-2rem)] overflow-hidden rounded-2xl border border-border bg-panel p-2 shadow-card">
                  <div className="px-3 py-2">
                    <p className="text-[14px] font-semibold text-ink">{t('tickets.list.columnFilter')}</p>
                  </div>
                  <div role="menu" aria-label={t('tickets.list.visibleColumnsMenu')} className="grid gap-1">
                    {TICKET_COLUMNS.map((column) => {
                      const selected = visibleColumns.includes(column.key)
                      return (
                        <button
                          key={column.key}
                          type="button"
                          role="menuitemcheckbox"
                          aria-checked={selected}
                          onClick={() => toggleColumn(column.key)}
                          className={cn(
                            'flex items-center gap-3 rounded-xl px-4 py-3 text-left text-[13px] transition',
                            selected ? 'bg-panel-soft text-ink' : 'text-ink hover:bg-panel-soft/70',
                          )}
                        >
                          <span className="flex h-4 w-4 shrink-0 items-center justify-center">
                            {selected ? <Check className="h-4 w-4" /> : null}
                          </span>
                          <span>{t(`tickets.list.columns.${column.key}`)}</span>
                        </button>
                      )
                    })}
                  </div>
                </div>
              ) : null}
            </div>
          </div>
        </div>
      </section>

      {error ? <InlineAlert>{error}</InlineAlert> : null}

      <DataTableSurface>
        {!loaded ? (
          <LoadingBlock message={t('tickets.list.loading')} className="h-[320px] rounded-none border-0 bg-transparent" />
        ) : error && tickets.length === 0 ? (
          <EmptyBlock>{t('common.loadFailed')}</EmptyBlock>
        ) : tickets.length === 0 ? (
          <div className="bg-panel">
            <EmptyState variant={hasActiveFilters ? 'search' : 'history'} />
          </div>
        ) : (
          <DataTableScroll aria-busy={stale} className={stale ? STALE_ROWS_CLASS : undefined}>
            <DataTable className="min-w-[1460px] table-fixed">
              <colgroup>
                {visibleColumns.includes('ticketNo') ? <col className="w-[230px]" /> : null}
                {visibleColumns.includes('title') ? <col className="w-[360px]" /> : null}
                {visibleColumns.includes('description') ? <col className="w-[280px]" /> : null}
                {visibleColumns.includes('type') ? <col className="w-[110px]" /> : null}
                {visibleColumns.includes('status') ? <col className="w-[150px]" /> : null}
                {visibleColumns.includes('submitter') ? <col className="w-[110px]" /> : null}
                {visibleColumns.includes('dbConnection') ? <col className="w-[260px]" /> : null}
                {visibleColumns.includes('database') ? <col className="w-[210px]" /> : null}
                {visibleColumns.includes('created') ? <col className="w-[150px]" /> : null}
              </colgroup>
              <DataTableHead>
                <tr>
                  {visibleColumns.map((column) => <DataTableHeaderCell key={column}>{t(`tickets.list.columns.${column}`)}</DataTableHeaderCell>)}
                </tr>
              </DataTableHead>
              <DataTableBody>
                {tickets.map((ticket) => (
                  <DataTableRow key={ticket.id}>
                    {visibleColumns.includes('ticketNo') ? (
                      <DataTableCell>
                        <Link
                          to={`/tickets/${ticket.ticket_no}`}
                          title={ticket.ticket_no}
                          className="inline-flex max-w-full items-center rounded-md border border-transparent px-1.5 py-0.5 text-[12px] font-normal leading-5 text-ink transition hover:border-accent/15 hover:bg-accent-soft hover:text-accent"
                        >
                          <span className="block max-w-[210px] truncate">{ticket.ticket_no}</span>
                        </Link>
                      </DataTableCell>
                    ) : null}
                    {visibleColumns.includes('title') ? (
                      <DataTableCell>
                        <div className="flex min-w-0 items-center gap-2">
                          {ticket.source_change_plan_id && ticket.source_change_plan_no ? (
                            <Link
                              to={`/tickets/change-plans/${ticket.source_change_plan_id}`}
                              aria-label={t('tickets.list.openChangePlan', { planNo: ticket.source_change_plan_no })}
                              title={ticket.source_change_plan_no}
                              className="shrink-0 font-mono text-[11px] font-medium text-accent hover:underline"
                            >
                              {ticket.source_change_plan_no}
                            </Link>
                          ) : null}
                          <p className="min-w-0 truncate text-[12px] font-normal leading-5 text-ink" title={ticket.title}>{ticket.title}</p>
                        </div>
                      </DataTableCell>
                    ) : null}
                    {visibleColumns.includes('description') ? (
                      <DataTableCell>
                        <p className="truncate text-[12px] leading-5 text-ink" title={ticket.description || undefined}>{ticket.description || '-'}</p>
                      </DataTableCell>
                    ) : null}
                    {visibleColumns.includes('type') ? (
                      <DataTableCell className="whitespace-nowrap">
                        <span className="inline-flex items-center text-[10px] font-semibold uppercase leading-none tracking-[0.12em] text-muted">
                          {t(`tickets.types.${typeTranslationKey(ticket.ticket_type)}`, { defaultValue: formatTicketTypeLabel(ticket.ticket_type) })}
                        </span>
                      </DataTableCell>
                    ) : null}
                    {visibleColumns.includes('status') ? (
                      <DataTableCell className="whitespace-nowrap">
                        <StatusBadge status={ticket.status} className="h-6 items-center justify-center px-3 py-0 text-[10px] leading-none" />
                      </DataTableCell>
                    ) : null}
                    {visibleColumns.includes('submitter') ? <DataTableCell><p className="truncate" title={String(ticket.submitter_name || ticket.submitter_id)}>{ticket.submitter_name || ticket.submitter_id}</p></DataTableCell> : null}
                    {visibleColumns.includes('dbConnection') ? (
                      <DataTableCell>
                        <p className="truncate" title={connectionLabelTitle(ticket.db_connection_name, ticket.db_connection_deleted_at)}>{connectionLabel(ticket.db_connection_name, ticket.db_connection_deleted_at) || '-'}</p>
                      </DataTableCell>
                    ) : null}
                    {visibleColumns.includes('database') ? (
                      <DataTableCell>
                        <p className="truncate" title={ticket.database_name || undefined}>{ticket.database_name || '-'}</p>
                      </DataTableCell>
                    ) : null}
                    {visibleColumns.includes('created') ? <DataTableCell className="whitespace-nowrap">{formatDateTime(ticket.created_at)}</DataTableCell> : null}
                  </DataTableRow>
                ))}
              </DataTableBody>
            </DataTable>
          </DataTableScroll>
        )}
      </DataTableSurface>

      <Pagination offset={offset} pageSize={PAGE_SIZE} count={tickets.length} total={total} onChange={setOffset} />
    </div>
  )
}


function changePlanStatusLabel(status: string) {
  const translated = i18n.t(`tickets.changePlans.statuses.${status}`, { defaultValue: '' })
  return translated || status.replace(/_/g, ' ').replace(/\b\w/g, (letter) => letter.toUpperCase())
}

function ChangePlanList() {
  const { t } = useTranslation()
  const [offset, setOffset] = useState(0)
  // Errors from expanding a plan; the list's own load error comes from plansQuery.
  const [error, setError] = useState('')
  const [filters, setFilters] = useState({ planNo: '', title: '', submitter: '', status: '', from: '', to: '' })
  const [expanded, setExpanded] = useState<number | null>(null)
  const [details, setDetails] = useState<Record<number, ChangePlan>>({})
  const queryInput = useMemo(() => ({ filters, offset }), [filters, offset])
  const query = useDebouncedValue(queryInput, 300)

  const plansQuery = useCachedQuery(`change-plans:${JSON.stringify(query)}`, () => listChangePlans({ planNo: query.filters.planNo, title: query.filters.title, submitter: query.filters.submitter, status: query.filters.status as ChangePlan['status'] || undefined, from: toRFC3339(query.filters.from) || undefined, to: toRFC3339(query.filters.to) || undefined, limit: PAGE_SIZE, offset: query.offset }))
  const plans = plansQuery.data?.items ?? EMPTY_PLANS
  const total = plansQuery.data?.total ?? 0
  const loading = !plansQuery.loaded
  const loadError = plansQuery.error
    ? (plansQuery.error instanceof ApiError ? plansQuery.error.message : i18n.t('tickets.changePlans.errors.load'))
    : ''

  function updateFilters(patch: Partial<typeof filters>) { setFilters((current) => ({ ...current, ...patch })); setOffset(0) }
  async function togglePlan(plan: ChangePlan) {
    if (expanded === plan.id) { setExpanded(null); return }
    setExpanded(plan.id)
    setError('')
    if (details[plan.id]) return
    try { const detail = await getChangePlan(String(plan.id)); setDetails((current) => ({ ...current, [plan.id]: detail })) }
    catch (loadError) { setError(loadError instanceof ApiError ? loadError.message : t('tickets.changePlans.errors.children')) }
  }

  return <div className="flex min-h-full flex-col gap-3 p-3 sm:p-4">
    <section className="flex w-full flex-nowrap items-end gap-2.5 overflow-x-auto py-1">
      <FilterHint hint={t('tickets.changePlans.filters.planNoHint')} className="w-[170px] shrink-0"><SearchInput value={filters.planNo} onChange={(event) => updateFilters({ planNo: event.target.value })} placeholder={t('tickets.changePlans.filters.planNo')} /></FilterHint>
      <FilterHint hint={t('tickets.changePlans.filters.titleHint')} className="w-[170px] shrink-0"><SearchInput value={filters.title} onChange={(event) => updateFilters({ title: event.target.value })} placeholder={t('tickets.changePlans.filters.title')} /></FilterHint>
      <FilterHint hint={t('tickets.changePlans.filters.submitterHint')} className="w-[160px] shrink-0"><SearchInput value={filters.submitter} onChange={(event) => updateFilters({ submitter: event.target.value })} placeholder={t('tickets.changePlans.filters.submitter')} /></FilterHint>
      <FilterHint hint={t('tickets.changePlans.filters.statusHint')} className="w-[190px] shrink-0"><SelectField ariaLabel={t('tickets.changePlans.filters.status')} value={filters.status} onChange={(status) => updateFilters({ status })} options={['', 'draft', 'active', 'needs_admin_attention', 'failed', 'withdrawn', 'completed'].map((status) => ({ value: status, label: status ? changePlanStatusLabel(status) : t('tickets.changePlans.filters.allStatuses') }))} /></FilterHint>
      <FilterHint hint={t('tickets.changePlans.filters.fromHint')} className="w-[180px] shrink-0"><DateTimeField value={filters.from} onChange={(from) => updateFilters({ from })} placeholder={t('tickets.changePlans.filters.from')} presets={FROM_DATE_PRESETS} /></FilterHint>
      <FilterHint hint={t('tickets.changePlans.filters.toHint')} className="w-[180px] shrink-0"><DateTimeField value={filters.to} onChange={(to) => updateFilters({ to })} placeholder={t('tickets.changePlans.filters.to')} presets={TO_DATE_PRESETS} /></FilterHint>
    </section>
    {loadError || error ? <InlineAlert>{loadError || error}</InlineAlert> : null}
    <DataTableSurface>
      {loading ? <LoadingBlock message={t('tickets.changePlans.loading')} className="h-[320px] rounded-none border-0 bg-transparent" /> : loadError && plans.length === 0 ? <EmptyBlock>{t('common.loadFailed')}</EmptyBlock> : plans.length === 0 ? (
        <EmptyBlock>{t('tickets.changePlans.empty')}</EmptyBlock>
      ) : <DataTableScroll aria-busy={plansQuery.stale} className={plansQuery.stale ? STALE_ROWS_CLASS : undefined}>
        <DataTable className="min-w-[1280px] table-fixed">
          <colgroup><col className="w-[44px]" /><col className="w-[230px]" /><col className="w-[220px]" /><col className="w-[280px]" /><col className="w-[130px]" /><col className="w-[130px]" /><col className="w-[140px]" /><col className="w-[170px]" /></colgroup>
          <DataTableHead><tr><DataTableHeaderCell><span className="sr-only">{t('tickets.changePlans.expand')}</span></DataTableHeaderCell><DataTableHeaderCell>{t('tickets.changePlans.columns.planNo')}</DataTableHeaderCell><DataTableHeaderCell>{t('tickets.changePlans.columns.title')}</DataTableHeaderCell><DataTableHeaderCell>{t('tickets.changePlans.columns.description')}</DataTableHeaderCell><DataTableHeaderCell>{t('tickets.changePlans.columns.submitter')}</DataTableHeaderCell><DataTableHeaderCell>{t('tickets.changePlans.columns.status')}</DataTableHeaderCell><DataTableHeaderCell>{t('tickets.changePlans.columns.progress')}</DataTableHeaderCell><DataTableHeaderCell>{t('tickets.changePlans.columns.created')}</DataTableHeaderCell></tr></DataTableHead>
          <DataTableBody>{plans.map((plan) => <Fragment key={plan.id}><DataTableRow>
            <DataTableCell><button type="button" aria-label={t('tickets.changePlanList.expandPlan', { planNo: plan.plan_no })} aria-expanded={expanded === plan.id} onClick={() => void togglePlan(plan)} className="inline-flex h-7 w-7 items-center justify-center rounded hover:bg-panel-soft"><ChevronDown className={cn('h-4 w-4 transition-transform', expanded === plan.id && 'rotate-180')} /></button></DataTableCell>
            <DataTableCell><Link to={`/tickets/change-plans/${plan.id}`} className="inline-flex max-w-full rounded-md px-1.5 py-0.5 text-[12px] text-ink hover:bg-accent-soft hover:text-accent"><span className="truncate">{plan.plan_no}</span></Link></DataTableCell>
            <DataTableCell><p className="truncate text-[12px] text-ink" title={plan.title}>{plan.title}</p></DataTableCell>
            <DataTableCell><p className="truncate text-[12px] text-ink" title={plan.description || undefined}>{plan.description || '-'}</p></DataTableCell>
            <DataTableCell>
              <p className="truncate" title={plan.submitted_via_agent_id ? t('tickets.detail.viaAgent', { agent: plan.submitted_via_agent_name?.trim() || t('tickets.detail.viaAgentUnknown') }) : undefined}>
                {plan.submitter_name || plan.submitter_id}
                {plan.submitted_via_agent_name ? <span className="ml-1.5 text-muted">{t('auditLogsPage.viaAgent', { name: plan.submitted_via_agent_name })}</span> : null}
              </p>
            </DataTableCell>
            <DataTableCell><span className={cn('inline-flex rounded-full border px-2.5 py-1 text-[10px] font-semibold capitalize', changePlanStatusClass(plan.status))}>{changePlanStatusLabel(plan.status)}</span></DataTableCell>
            <DataTableCell>{plan.current_stage_position ? t('tickets.changePlanList.stage', { number: plan.current_stage_position }) : '-'}</DataTableCell>
            <DataTableCell className="whitespace-nowrap">{formatDateTime(plan.created_at)}</DataTableCell>
          </DataTableRow>{expanded === plan.id ? <tr><td colSpan={8} className="border-b border-border bg-panel-soft/50 px-3 py-1">{details[plan.id] ? <div>{details[plan.id].stages.map((stage) => {
            const item = stage.items[0]
            const status = item?.child_ticket_status ?? stage.status
            return <div key={stage.id} aria-label={t('tickets.changePlanList.childSummary', { number: stage.position })} className="grid min-h-10 grid-cols-[minmax(260px,320px)_160px_minmax(220px,300px)_minmax(140px,220px)] items-center gap-4 border-b border-border/70 py-1.5 text-[12px] last:border-b-0">
              <span className="truncate">{item?.ticket_id && item.child_ticket_no ? <Link className="text-accent hover:underline" to={`/tickets/${item.child_ticket_no}`}>{item.child_ticket_no}</Link> : <span className="text-muted">{t('tickets.changePlanList.notCreated')}</span>}</span>
              <div className="flex min-w-0 items-center gap-2"><span className="shrink-0 font-medium text-ink">{t('tickets.changePlanList.stage', { number: stage.position })}</span><span className={cn('inline-flex min-w-0 rounded-full border px-2 py-0.5 text-[10px] font-semibold', changePlanStatusClass(status))}>{changePlanStatusLabel(status)}</span></div>
              <span className="truncate text-muted" title={connectionLabelTitle(item?.db_connection_name, item?.db_connection_deleted_at)}>{connectionLabel(item?.db_connection_name, item?.db_connection_deleted_at) || '-'}</span>
              <span className="truncate text-muted" title={item?.database_name}>{item?.database_name || '-'}</span>
            </div>
          })}</div> : <span className="text-[12px] text-muted">{t('tickets.changePlanList.loadingChildren')}</span>}</td></tr> : null}</Fragment>)}</DataTableBody>
        </DataTable>
      </DataTableScroll>}
    </DataTableSurface>
    <Pagination offset={offset} pageSize={PAGE_SIZE} count={plans.length} total={total} onChange={setOffset} />
  </div>
}

function SelectField({
  ariaLabel,
  value,
  onChange,
  options,
}: {
  ariaLabel: string
  value: string
  onChange: (value: string) => void
  options: ReadonlyArray<{ value: string; label: string }>
}) {
  return (
    <DropdownSelect
      ariaLabel={ariaLabel}
      value={value}
      onChange={onChange}
      options={options}
    />
  )
}

function FilterHint({
  hint,
  className,
  style,
  children,
}: {
  hint: string
  className?: string
  style?: CSSProperties
  children: ReactNode
}) {
  return (
    <div className={`group relative ${className ?? ''}`} style={style}>
      {children}
      <div className="pointer-events-none absolute left-0 top-[calc(100%+8px)] z-20 hidden w-full rounded-lg border border-border bg-panel px-3 py-2 text-[11px] font-medium text-muted shadow-soft group-hover:block">
        {hint}
      </div>
    </div>
  )
}
