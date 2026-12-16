import { useEffect, useMemo, useRef, useState } from 'react'
import { Check, SlidersHorizontal } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { DBMetadataSectionTabs } from '@/modules/db-metadata/components/DBMetadataSectionTabs'
import { listDBObjectSnapshots } from '@/modules/db-metadata/api'
import { cn } from '@/lib/utils'
import { ApiError } from '@/shared/api/client'
import { i18n } from '@/shared/i18n/i18n'
import { formatDateTime, formatNumber } from '@/shared/lib/format'
import type { DBObjectSnapshot } from '@/shared/types/dbMetadata'
import { DropdownSelect } from '@/shared/ui/DropdownSelect'
import { InlineAlert } from '@/shared/ui/InlineAlert'
import { LoadingBlock } from '@/shared/ui/LoadingBlock'
import { Pagination } from '@/shared/ui/Pagination'
import { SearchInput } from '@/shared/ui/SearchInput'
import {
  DataTable,
  DataTableBody,
  DataTableCell,
  DataTableContent,
  DataTableHead,
  DataTableHeaderCell,
  DataTableRow,
  DataTableScroll,
  DataTableSurface,
  SortableDataTableHeaderCell,
} from '@/shared/ui/DataTable'

const PAGE_SIZE = 20

const OBJECT_COLUMNS = [
  { key: 'connection', label: 'Connection' },
  { key: 'engine', label: 'Engine' },
  { key: 'databaseSchema', label: 'Database / Schema' },
  { key: 'table', label: 'Table' },
  { key: 'rows', label: 'Rows' },
  { key: 'dataSize', label: 'Data Size' },
  { key: 'indexSize', label: 'Index Size' },
  { key: 'totalSize', label: 'Total Size' },
  { key: 'instantVersions', label: 'Instant Versions' },
  { key: 'fragmentation', label: 'Fragmentation' },
  { key: 'reclaimable', label: 'Reclaimable' },
  { key: 'snapshotTime', label: 'Snapshot Time' },
] as const

// MySQL allows 64 INSTANT row versions per table; beyond that ALGORITHM=INSTANT fails and an
// unqualified ALTER rebuilds the table. Mirrors model.MySQLInstantRowVersion* in the backend.
const INSTANT_ROW_VERSION_LIMIT = 64
const INSTANT_ROW_VERSION_WARNING = 52
const INSTANT_ROW_VERSION_CRITICAL = 58
type InstantFilter = 'all' | 'warning' | 'critical'

// A fragmentation ratio is only worth acting on when the space to win back is large: a 10 MB table at 60%
// needs no OPTIMIZE / pg_repack. The colours apply from 1 GiB of reclaimable space.
const FRAGMENTATION_WARNING_RATIO = 0.3
const FRAGMENTATION_CRITICAL_RATIO = 0.5
const FRAGMENTATION_MIN_RECLAIMABLE_BYTES = 1024 * 1024 * 1024

type ObjectColumnKey = (typeof OBJECT_COLUMNS)[number]['key']
type SortKey = 'rows' | 'dataSize' | 'indexSize' | 'totalSize' | 'instantVersions' | 'fragmentation' | 'reclaimable'
type SortDirection = 'asc' | 'desc'

const DEFAULT_VISIBLE_COLUMNS: ObjectColumnKey[] = OBJECT_COLUMNS.map((column) => column.key)

export function DBMetadataObjectsPage() {
  const { t } = useTranslation()
  const [items, setItems] = useState<DBObjectSnapshot[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [offset, setOffset] = useState(0)
  const [engineFilter, setEngineFilter] = useState('all')
  const [connectionKeyword, setConnectionKeyword] = useState('')
  const [databaseSchemaKeyword, setDatabaseSchemaKeyword] = useState('')
  const [tableKeyword, setTableKeyword] = useState('')
  const [instantFilter, setInstantFilter] = useState<InstantFilter>('all')
  const [visibleColumns, setVisibleColumns] = useState<ObjectColumnKey[]>(DEFAULT_VISIBLE_COLUMNS)
  const [columnMenuOpen, setColumnMenuOpen] = useState(false)
  const [sortState, setSortState] = useState<{ key: SortKey; direction: SortDirection }>({ key: 'rows', direction: 'desc' })
  const columnMenuRef = useRef<HTMLDivElement | null>(null)

  useEffect(() => {
    let active = true

    async function bootstrap() {
      setLoading(true)
      setError('')
      try {
        const response = await listDBObjectSnapshots()
        if (active) {
          setItems(response.items)
        }
      } catch (loadError) {
        if (active) {
          setError(loadError instanceof ApiError ? loadError.message : i18n.t('dbMetadataPage.objects.errors.load'))
        }
      } finally {
        if (active) {
          setLoading(false)
        }
      }
    }

    void bootstrap()
    return () => {
      active = false
    }
  }, [])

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

  const engineOptions = useMemo(() => {
    const engines = Array.from(new Set(items.map((item) => item.engine).filter(Boolean))).sort((a, b) => a.localeCompare(b))
    return ['all', ...engines]
  }, [items])

  const filteredItems = useMemo(() => {
    const loweredConnectionKeyword = connectionKeyword.trim().toLowerCase()
    const loweredDatabaseSchemaKeyword = databaseSchemaKeyword.trim().toLowerCase()
    const loweredTableKeyword = tableKeyword.trim().toLowerCase()
    return items.filter((item) => {
      if (engineFilter !== 'all' && item.engine !== engineFilter) {
        return false
      }
      if (loweredConnectionKeyword && !item.connection_name.toLowerCase().includes(loweredConnectionKeyword)) {
        return false
      }
      if (loweredDatabaseSchemaKeyword && ![item.database_name, item.schema_name].some((value) => value.toLowerCase().includes(loweredDatabaseSchemaKeyword))) {
        return false
      }
      if (instantFilter !== 'all') {
        const minimum = instantFilter === 'critical' ? INSTANT_ROW_VERSION_CRITICAL : INSTANT_ROW_VERSION_WARNING
        if ((item.instant_row_versions ?? 0) < minimum) {
          return false
        }
      }
      return !loweredTableKeyword || item.table_name.toLowerCase().includes(loweredTableKeyword)
    })
  }, [connectionKeyword, databaseSchemaKeyword, engineFilter, instantFilter, items, tableKeyword])

  const sortedItems = useMemo(() => {
    return [...filteredItems].sort((left, right) => compareObjectSnapshots(left, right, sortState))
  }, [filteredItems, sortState])

  const pagedItems = sortedItems.slice(offset, offset + PAGE_SIZE)

  function toggleSort(key: SortKey) {
    setSortState((current) => ({
      key,
      direction: current.key === key && current.direction === 'desc' ? 'asc' : 'desc',
    }))
    setOffset(0)
  }

  function toggleColumn(columnKey: ObjectColumnKey) {
    setVisibleColumns((current) => {
      if (current.includes(columnKey)) {
        if (current.length === 1) {
          return current
        }
        return current.filter((item) => item !== columnKey)
      }
      return OBJECT_COLUMNS.map((column) => column.key).filter((key) => current.includes(key) || key === columnKey)
    })
  }

  return (
    <div className="flex min-h-full flex-col gap-3 p-3 sm:p-4">
      <DBMetadataSectionTabs />

      <section>
        <div className="grid grid-cols-[minmax(0,1fr)_minmax(0,1fr)_minmax(0,1fr)_180px_180px_auto] gap-3">
          <label className="block">
            <SearchInput
              aria-label={t('dbMetadataPage.objects.search.connectionLabel')}
              value={connectionKeyword}
              onChange={(event) => {
                setConnectionKeyword(event.target.value)
                setOffset(0)
              }}
              placeholder={t('dbMetadataPage.objects.search.connectionPlaceholder')}
            />
          </label>

          <label className="block">
            <SearchInput
              aria-label={t('dbMetadataPage.objects.search.databaseSchemaLabel')}
              value={databaseSchemaKeyword}
              onChange={(event) => {
                setDatabaseSchemaKeyword(event.target.value)
                setOffset(0)
              }}
              placeholder={t('dbMetadataPage.objects.search.databaseSchemaPlaceholder')}
            />
          </label>

          <label className="block">
            <SearchInput
              aria-label={t('dbMetadataPage.objects.search.tableLabel')}
              value={tableKeyword}
              onChange={(event) => {
                setTableKeyword(event.target.value)
                setOffset(0)
              }}
              placeholder={t('dbMetadataPage.objects.search.tablePlaceholder')}
            />
          </label>

          <div>
            <DropdownSelect
              ariaLabel={t('dbMetadataPage.objects.columns.engine')}
              value={engineFilter}
              onChange={(value) => {
                setEngineFilter(value)
                setOffset(0)
              }}
              options={engineOptions.map((option) => ({
                value: option,
                label: option === 'all' ? t('dbMetadataPage.allEngines') : option,
              }))}
            />
          </div>

          <div>
            <DropdownSelect
              ariaLabel={t('dbMetadataPage.objects.instant.filterLabel')}
              value={instantFilter}
              onChange={(value) => {
                setInstantFilter(value as InstantFilter)
                setOffset(0)
              }}
              options={[
                { value: 'all', label: t('dbMetadataPage.objects.instant.filterAll') },
                { value: 'warning', label: t('dbMetadataPage.objects.instant.filterWarning', { count: INSTANT_ROW_VERSION_WARNING }) },
                { value: 'critical', label: t('dbMetadataPage.objects.instant.filterCritical', { count: INSTANT_ROW_VERSION_CRITICAL }) },
              ]}
            />
          </div>

          <div ref={columnMenuRef} className="flex items-end justify-end">
            <div className="flex items-center gap-2">
              <button
                type="button"
                aria-haspopup="menu"
                aria-expanded={columnMenuOpen}
                aria-label={t('dbMetadataPage.visibleColumns')}
                onClick={() => setColumnMenuOpen((current) => !current)}
                className={cn(
                  'inline-flex h-9 w-9 items-center justify-center rounded-xl border border-border bg-panel text-ink shadow-soft transition',
                  columnMenuOpen ? 'border-border-strong' : 'hover:border-border-strong',
                )}
              >
                <SlidersHorizontal className="h-4 w-4" />
              </button>
            </div>

            {columnMenuOpen ? (
              <div className="relative">
                <div className="absolute right-0 top-2 z-20 w-[280px] max-w-[calc(100vw-2rem)] overflow-hidden rounded-2xl border border-border bg-panel p-2 shadow-card">
                  <div className="px-3 py-2">
                    <p className="text-[12px] font-bold uppercase tracking-[0.16em] text-faint">{t('dbMetadataPage.tableFields')}</p>
                    <p className="mt-1 text-[14px] font-semibold text-ink">{t('dbMetadataPage.columnFilter')}</p>
                  </div>
                  <div role="menu" aria-label={t('dbMetadataPage.visibleColumnsMenu')} className="grid gap-1">
                    {OBJECT_COLUMNS.map((column) => {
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
                          <span>{t(`dbMetadataPage.objects.columns.${column.key}`, { defaultValue: column.label })}</span>
                        </button>
                      )
                    })}
                  </div>
                </div>
              </div>
            ) : null}
          </div>
        </div>
      </section>

      {error ? <InlineAlert>{error}</InlineAlert> : null}

      <DataTableSurface>
        {loading ? (
          <LoadingBlock message={t('dbMetadataPage.objects.loading')} className="min-h-[320px] rounded-none border-0 bg-transparent" />
        ) : items.length === 0 ? (
          <div className="m-4 flex min-h-[240px] items-center justify-center rounded-xl border border-dashed border-border bg-panel-soft text-sm text-muted">
            {t('dbMetadataPage.objects.empty')}
          </div>
        ) : filteredItems.length === 0 ? (
          <div className="m-4 flex min-h-[240px] items-center justify-center rounded-xl border border-dashed border-border bg-panel-soft text-sm text-muted">
            {t('dbMetadataPage.objects.noMatches')}
          </div>
        ) : (
          <DataTableContent>
            <DataTableScroll>
              <DataTable>
                <DataTableHead>
                  <tr>
                    {visibleColumns.includes('connection') ? <DataTableHeaderCell>{t('dbMetadataPage.objects.columns.connection')}</DataTableHeaderCell> : null}
                    {visibleColumns.includes('engine') ? <DataTableHeaderCell>{t('dbMetadataPage.objects.columns.engine')}</DataTableHeaderCell> : null}
                    {visibleColumns.includes('databaseSchema') ? <DataTableHeaderCell>{t('dbMetadataPage.objects.columns.databaseSchema')}</DataTableHeaderCell> : null}
                    {visibleColumns.includes('table') ? <DataTableHeaderCell>{t('dbMetadataPage.objects.columns.table')}</DataTableHeaderCell> : null}
                    {visibleColumns.includes('rows') ? <SortableDataTableHeaderCell label={t('dbMetadataPage.objects.columns.rows')} sortKey="rows" sortState={sortState} onSort={toggleSort} /> : null}
                    {visibleColumns.includes('dataSize') ? <SortableDataTableHeaderCell label={t('dbMetadataPage.objects.columns.dataSize')} sortKey="dataSize" sortState={sortState} onSort={toggleSort} /> : null}
                    {visibleColumns.includes('indexSize') ? <SortableDataTableHeaderCell label={t('dbMetadataPage.objects.columns.indexSize')} sortKey="indexSize" sortState={sortState} onSort={toggleSort} /> : null}
                    {visibleColumns.includes('totalSize') ? <SortableDataTableHeaderCell label={t('dbMetadataPage.objects.columns.totalSize')} sortKey="totalSize" sortState={sortState} onSort={toggleSort} /> : null}
                    {visibleColumns.includes('instantVersions') ? <SortableDataTableHeaderCell label={t('dbMetadataPage.objects.columns.instantVersions')} sortKey="instantVersions" sortState={sortState} onSort={toggleSort} /> : null}

                    {visibleColumns.includes('fragmentation') ? <SortableDataTableHeaderCell label={t('dbMetadataPage.objects.columns.fragmentation')} sortKey="fragmentation" sortState={sortState} onSort={toggleSort} /> : null}

                    {visibleColumns.includes('reclaimable') ? <SortableDataTableHeaderCell label={t('dbMetadataPage.objects.columns.reclaimable')} sortKey="reclaimable" sortState={sortState} onSort={toggleSort} /> : null}
                    {visibleColumns.includes('snapshotTime') ? <DataTableHeaderCell>{t('dbMetadataPage.objects.columns.snapshotTime')}</DataTableHeaderCell> : null}
                  </tr>
                </DataTableHead>
                <DataTableBody>
                  {pagedItems.map((item) => (
                    <DataTableRow key={item.id}>
                      {visibleColumns.includes('connection') ? (
                        <DataTableCell>{item.connection_name}</DataTableCell>
                      ) : null}
                      {visibleColumns.includes('engine') ? (
                        <DataTableCell>{item.engine}</DataTableCell>
                      ) : null}
                      {visibleColumns.includes('databaseSchema') ? (
                        <DataTableCell>
                          {formatDatabaseSchema(item)}
                        </DataTableCell>
                      ) : null}
                      {visibleColumns.includes('table') ? (
                        <DataTableCell>{item.table_name}</DataTableCell>
                      ) : null}
                      {visibleColumns.includes('rows') ? (
                        <DataTableCell className="tabular-nums">{formatRows(item.row_count)}</DataTableCell>
                      ) : null}
                      {visibleColumns.includes('dataSize') ? (
                        <DataTableCell>{formatGB(item.data_size_bytes)}</DataTableCell>
                      ) : null}
                      {visibleColumns.includes('indexSize') ? (
                        <DataTableCell>{formatGB(item.index_size_bytes)}</DataTableCell>
                      ) : null}
                      {visibleColumns.includes('totalSize') ? (
                        <DataTableCell>{formatGB(item.data_size_bytes + item.index_size_bytes)}</DataTableCell>
                      ) : null}
                      {visibleColumns.includes('instantVersions') ? (
                        <DataTableCell><InstantVersionBadge versions={item.instant_row_versions} /></DataTableCell>
                      ) : null}
                      {visibleColumns.includes('fragmentation') ? (
                        <DataTableCell><FragmentationBadge item={item} /></DataTableCell>
                      ) : null}
                      {visibleColumns.includes('reclaimable') ? (
                        <DataTableCell className="tabular-nums">
                          {item.fragmentation_bytes === null || item.fragmentation_bytes === undefined ? <span className="text-muted">—</span> : formatGB(item.fragmentation_bytes)}
                        </DataTableCell>
                      ) : null}
                      {visibleColumns.includes('snapshotTime') ? (
                        <DataTableCell className="whitespace-nowrap">{formatDateTime(item.snapshot_at)}</DataTableCell>
                      ) : null}
                    </DataTableRow>
                  ))}
                </DataTableBody>
              </DataTable>
            </DataTableScroll>
            <Pagination
              offset={offset}
              pageSize={PAGE_SIZE}
              count={pagedItems.length}
              total={sortedItems.length}
              onChange={setOffset}
            />
          </DataTableContent>
        )}
      </DataTableSurface>
    </div>
  )
}

function compareObjectSnapshots(left: DBObjectSnapshot, right: DBObjectSnapshot, sortState: { key: SortKey; direction: SortDirection }) {
  const leftValue = getSortValue(left, sortState.key)
  const rightValue = getSortValue(right, sortState.key)
  const direction = sortState.direction === 'desc' ? -1 : 1
  if (leftValue !== rightValue) {
    return leftValue < rightValue ? -direction : direction
  }
  const leftTotal = getTotalSize(left)
  const rightTotal = getTotalSize(right)
  if (leftTotal !== rightTotal) {
    return rightTotal - leftTotal
  }
  return left.table_name.localeCompare(right.table_name)
}

function getSortValue(item: DBObjectSnapshot, key: SortKey) {
  switch (key) {
    case 'rows':
      return item.row_count
    case 'dataSize':
      return item.data_size_bytes
    case 'indexSize':
      return item.index_size_bytes
    case 'totalSize':
      return getTotalSize(item)
    case 'instantVersions':
      return item.instant_row_versions ?? -1
    case 'fragmentation':
      return item.fragmentation_ratio ?? -1
    case 'reclaimable':
      return item.fragmentation_bytes ?? -1
  }
}

function FragmentationBadge({ item }: { item: DBObjectSnapshot }) {
  const { t } = useTranslation()
  const ratio = item.fragmentation_ratio
  if (ratio === null || ratio === undefined) {
    return <span className="text-muted" title={t('dbMetadataPage.objects.fragmentation.notMeasured')}>—</span>
  }
  const worthActing = (item.fragmentation_bytes ?? 0) >= FRAGMENTATION_MIN_RECLAIMABLE_BYTES
  const tone = worthActing && ratio >= FRAGMENTATION_CRITICAL_RATIO
    ? 'border-rose-200 bg-rose-50 text-rose-700 dark:border-rose-900 dark:bg-rose-950/50 dark:text-rose-300'
    : worthActing && ratio >= FRAGMENTATION_WARNING_RATIO
      ? 'border-amber-200 bg-amber-50 text-amber-700 dark:border-amber-900 dark:bg-amber-950/50 dark:text-amber-300'
      : 'border-transparent text-ink'
  const percent = (value?: number | null) => (value === null || value === undefined ? '—' : `${formatNumber(value * 100, { maximumFractionDigits: 1 })}%`)
  const title = item.engine === 'mysql'
    ? t('dbMetadataPage.objects.fragmentation.mysqlHint')
    : t('dbMetadataPage.objects.fragmentation.postgresHint', { table: percent(item.table_fragmentation_ratio), index: percent(item.index_fragmentation_ratio) })
  return (
    <span className={cn('inline-flex rounded-md border px-1.5 py-0.5 tabular-nums', tone)} title={title}>
      {percent(ratio)}
    </span>
  )
}

function InstantVersionBadge({ versions }: { versions?: number | null }) {
  const { t } = useTranslation()
  if (versions === null || versions === undefined) {
    return <span className="text-muted" title={t('dbMetadataPage.objects.instant.notApplicable')}>—</span>
  }
  const tone = versions >= INSTANT_ROW_VERSION_CRITICAL
    ? 'border-rose-200 bg-rose-50 text-rose-700 dark:border-rose-900 dark:bg-rose-950/50 dark:text-rose-300'
    : versions >= INSTANT_ROW_VERSION_WARNING
      ? 'border-amber-200 bg-amber-50 text-amber-700 dark:border-amber-900 dark:bg-amber-950/50 dark:text-amber-300'
      : 'border-transparent text-ink'
  return (
    <span
      className={cn('inline-flex rounded-md border px-1.5 py-0.5 tabular-nums', tone)}
      title={versions >= INSTANT_ROW_VERSION_WARNING ? t('dbMetadataPage.objects.instant.fixHint') : undefined}
    >
      {versions}/{INSTANT_ROW_VERSION_LIMIT}
    </span>
  )
}

function getTotalSize(item: DBObjectSnapshot) {
  return item.data_size_bytes + item.index_size_bytes
}

function formatDatabaseSchema(item: DBObjectSnapshot) {
  if (item.engine === 'mysql' && item.database_name === item.schema_name) {
    return item.database_name
  }
  return `${item.database_name} / ${item.schema_name}`
}

function formatRows(rows: number) {
  if (!Number.isFinite(rows) || rows <= 0) {
    return '0'
  }
  return formatNumber(Math.round(rows))
}

function formatGB(bytes: number) {
  if (!Number.isFinite(bytes) || bytes <= 0) {
    return '0.00 GB'
  }
  const gb = bytes / 1024 / 1024 / 1024
  return `${formatNumber(gb, {
    minimumFractionDigits: gb < 10 ? 2 : 1,
    maximumFractionDigits: gb < 10 ? 2 : 1,
  })} GB`
}
