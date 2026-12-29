import { Fragment, useEffect, useMemo, useState } from 'react'
import { ChevronDown, ChevronRight, Copy } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Link } from 'react-router-dom'
import { DBMetadataSectionTabs } from '@/modules/db-metadata/components/DBMetadataSectionTabs'
import { listDBPartitionSnapshots } from '@/modules/db-metadata/api'
import { listPartitionPolicies } from '@/modules/partition-policies/api'
import { useAuth } from '@/shared/auth/AuthContext'
import { cn } from '@/lib/utils'
import { STALE_ROWS_CLASS, useCachedQuery } from '@/shared/lib/useCachedQuery'
import { ApiError } from '@/shared/api/client'
import { i18n } from '@/shared/i18n/i18n'
import { formatDateTime, formatNumber } from '@/shared/lib/format'
import type { DBPartitionLevel, DBPartitionSnapshot } from '@/shared/types/dbMetadata'
import { EmptyBlock } from '@/shared/ui/EmptyBlock'
import { DropdownSelect } from '@/shared/ui/DropdownSelect'
import { InlineAlert } from '@/shared/ui/InlineAlert'
import { LoadingBlock } from '@/shared/ui/LoadingBlock'
import { Pagination } from '@/shared/ui/Pagination'
import { SearchInput } from '@/shared/ui/SearchInput'
import { DataTable, DataTableBody, DataTableCell, DataTableContent, DataTableHead, DataTableHeaderCell, DataTableRow, DataTableScroll, DataTableSurface } from '@/shared/ui/DataTable'

const PAGE_SIZE = 20
const COLUMN_COUNT = 9

const LEVEL_TONE: Record<DBPartitionLevel, string> = {
  critical: 'border-rose-200 bg-rose-50 text-rose-700 dark:border-rose-900 dark:bg-rose-950/50 dark:text-rose-300',
  warning: 'border-amber-200 bg-amber-50 text-amber-700 dark:border-amber-900 dark:bg-amber-950/50 dark:text-amber-300',
  ok: 'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-900 dark:bg-emerald-950/50 dark:text-emerald-300',
  info: 'border-border bg-panel-soft text-muted',
}

const EMPTY_ITEMS: DBPartitionSnapshot[] = []

export function DBMetadataPartitionsPage() {
  const { t } = useTranslation()
  const [offset, setOffset] = useState(0)
  const [keyword, setKeyword] = useState('')
  const [levelFilter, setLevelFilter] = useState<'all' | DBPartitionLevel>('all')
  const [expanded, setExpanded] = useState<Set<number>>(new Set())

  const snapshotsQuery = useCachedQuery('db-metadata:partitions', () => listDBPartitionSnapshots())
  const items = snapshotsQuery.data?.items ?? EMPTY_ITEMS
  const loading = !snapshotsQuery.loaded
  const error = snapshotsQuery.error
    ? (snapshotsQuery.error instanceof ApiError ? snapshotsQuery.error.message : i18n.t('dbMetadataPage.partitions.errors.load'))
    : ''
  const alertDays = snapshotsQuery.data?.alert_days ?? 30

  // Which tables already have a partition policy, for those who may see policies.
  const { user } = useAuth()
  const canReadPolicies = user?.permissions.includes('partition_policies.read') ?? false
  const canManagePolicies = user?.permissions.includes('partition_policies.manage') ?? false
  const [policyTables, setPolicyTables] = useState<Map<string, boolean>>(new Map())
  useEffect(() => {
    if (!canReadPolicies) return
    let cancelled = false
    listPartitionPolicies()
      .then((policies) => !cancelled && setPolicyTables(new Map(policies.map((policy) => [`${policy.db_connection_id}|${policy.database_name}|${policy.table_name}`, policy.enabled]))))
      .catch(() => undefined)
    return () => { cancelled = true }
  }, [canReadPolicies])

  // The API already sorts tables that need action first; filtering keeps that order.
  const filteredItems = useMemo(() => {
    const lowered = keyword.trim().toLowerCase()
    return items.filter((item) => {
      if (levelFilter !== 'all' && item.assessment.level !== levelFilter) {
        return false
      }
      return !lowered || [item.connection_name, item.database_name, item.table_name].some((value) => value.toLowerCase().includes(lowered))
    })
  }, [items, keyword, levelFilter])

  const criticalCount = useMemo(() => items.filter((item) => item.assessment.level === 'critical').length, [items])
  const pagedItems = filteredItems.slice(offset, offset + PAGE_SIZE)

  function toggle(id: number) {
    setExpanded((current) => {
      const next = new Set(current)
      if (next.has(id)) {
        next.delete(id)
      } else {
        next.add(id)
      }
      return next
    })
  }

  return (
    <div className="flex min-h-full flex-col gap-3 p-3 sm:p-4">
      <DBMetadataSectionTabs />

      <section className="grid grid-cols-[minmax(0,1fr)_200px] gap-3">
        <SearchInput
          aria-label={t('dbMetadataPage.partitions.searchLabel')}
          value={keyword}
          onChange={(event) => {
            setKeyword(event.target.value)
            setOffset(0)
          }}
          placeholder={t('dbMetadataPage.partitions.searchPlaceholder')}
        />
        <DropdownSelect
          ariaLabel={t('dbMetadataPage.partitions.levelFilter')}
          value={levelFilter}
          onChange={(value) => {
            setLevelFilter(value as 'all' | DBPartitionLevel)
            setOffset(0)
          }}
          options={(['all', 'critical', 'warning', 'ok', 'info'] as const).map((value) => ({
            value,
            label: value === 'all' ? t('dbMetadataPage.partitions.levels.all') : t(`dbMetadataPage.partitions.levels.${value}`),
          }))}
        />
      </section>

      {error ? <InlineAlert>{error}</InlineAlert> : null}
      {!loading && criticalCount > 0 ? (
        <InlineAlert>{t('dbMetadataPage.partitions.criticalSummary', { count: criticalCount, days: alertDays })}</InlineAlert>
      ) : null}

      <DataTableSurface>
        {loading ? (
          <LoadingBlock message={t('dbMetadataPage.partitions.loading')} className="min-h-[320px] rounded-none border-0 bg-transparent" />
        ) : error && items.length === 0 ? (
          <EmptyBlock>{t('common.loadFailed')}</EmptyBlock>
        ) : items.length === 0 ? (
          <EmptyBlock>
            {t('dbMetadataPage.partitions.empty')}
          </EmptyBlock>
        ) : filteredItems.length === 0 ? (
          <EmptyBlock>
            {t('dbMetadataPage.partitions.noMatches')}
          </EmptyBlock>
        ) : (
          <DataTableContent>
            <DataTableScroll aria-busy={snapshotsQuery.stale} className={snapshotsQuery.stale ? STALE_ROWS_CLASS : undefined}>
              <DataTable>
                <DataTableHead>
                  <DataTableRow>
                    <DataTableHeaderCell className="w-8" />
                    <DataTableHeaderCell>{t('dbMetadataPage.partitions.columns.status')}</DataTableHeaderCell>
                    <DataTableHeaderCell>{t('dbMetadataPage.partitions.columns.connection')}</DataTableHeaderCell>
                    <DataTableHeaderCell>{t('dbMetadataPage.partitions.columns.table')}</DataTableHeaderCell>
                    <DataTableHeaderCell>{t('dbMetadataPage.partitions.columns.rule')}</DataTableHeaderCell>
                    <DataTableHeaderCell>{t('dbMetadataPage.partitions.columns.partitions')}</DataTableHeaderCell>
                    <DataTableHeaderCell>{t('dbMetadataPage.partitions.columns.maxvalue')}</DataTableHeaderCell>
                    <DataTableHeaderCell>{t('dbMetadataPage.partitions.columns.lastBound')}</DataTableHeaderCell>
                    <DataTableHeaderCell>{t('dbMetadataPage.partitions.columns.snapshotTime')}</DataTableHeaderCell>
                  </DataTableRow>
                </DataTableHead>
                <DataTableBody>
                  {pagedItems.map((item) => {
                    const open = expanded.has(item.id)
                    const assessment = item.assessment
                    return (
                      <Fragment key={item.id}>
                        <DataTableRow
                          className={cn('cursor-pointer', assessment.level === 'critical' && 'bg-rose-50/70 hover:bg-rose-50 dark:bg-rose-950/30 dark:hover:bg-rose-950/40')}
                          onClick={() => toggle(item.id)}
                          aria-expanded={open}
                        >
                          <DataTableCell>{open ? <ChevronDown className="h-4 w-4" /> : <ChevronRight className="h-4 w-4" />}</DataTableCell>
                          <DataTableCell>
                            <span className={cn('inline-flex whitespace-nowrap rounded-md border px-1.5 py-0.5 font-semibold', LEVEL_TONE[assessment.level])}>
                              {t(`dbMetadataPage.partitions.levels.${assessment.level}`)}
                            </span>
                          </DataTableCell>
                          <DataTableCell>{item.connection_name}</DataTableCell>
                          <DataTableCell className="font-mono">
                            {item.database_name}.{item.table_name}
                            {(() => {
                              const key = `${item.db_connection_id}|${item.database_name}|${item.table_name}`
                              const supported = item.assessment.kind === 'time' || item.assessment.kind === 'auto_increment'
                              if (policyTables.has(key)) {
                                return (
                                  <Link to={`/dba-tools/partition-policies?table=${encodeURIComponent(key)}`} className="ml-2 inline-flex whitespace-nowrap rounded-full border border-emerald-200 bg-emerald-50 px-2 py-0.5 font-sans text-[10px] font-semibold text-emerald-700 hover:underline dark:border-emerald-800 dark:bg-emerald-950/40 dark:text-emerald-300">
                                    {t(policyTables.get(key) ? 'dbMetadataPage.partitions.policy.managed' : 'dbMetadataPage.partitions.policy.paused')}
                                  </Link>
                                )
                              }
                              return canManagePolicies && supported ? (
                                <Link to={`/dba-tools/partition-policies?table=${encodeURIComponent(key)}`} className="ml-2 whitespace-nowrap font-sans text-[11px] font-semibold text-accent hover:underline">
                                  {t('dbMetadataPage.partitions.policy.create')}
                                </Link>
                              ) : null
                            })()}
                          </DataTableCell>
                          <DataTableCell className="font-mono">
                            {item.partition_method}({item.partition_expression})
                            {item.subpartition_method ? <span className="text-muted"> / {item.subpartition_method}</span> : null}
                          </DataTableCell>
                          <DataTableCell className="tabular-nums">{item.partition_count}</DataTableCell>
                          <DataTableCell>
                            {assessment.has_maxvalue
                              ? t('dbMetadataPage.partitions.maxvalueYes', { rows: formatNumber(assessment.maxvalue_rows) })
                              : item.partition_method.startsWith('RANGE') ? t('dbMetadataPage.partitions.maxvalueNo') : '—'}
                          </DataTableCell>
                          <DataTableCell>{formatLastBound(item)}</DataTableCell>
                          <DataTableCell className="whitespace-nowrap">{formatDateTime(item.snapshot_at)}</DataTableCell>
                        </DataTableRow>
                        {open ? (
                          <DataTableRow className="bg-panel-soft/40">
                            <DataTableCell colSpan={COLUMN_COUNT} className="px-4 py-3">
                              <PartitionDetail item={item} />
                            </DataTableCell>
                          </DataTableRow>
                        ) : null}
                      </Fragment>
                    )
                  })}
                </DataTableBody>
              </DataTable>
            </DataTableScroll>
            <Pagination offset={offset} pageSize={PAGE_SIZE} count={pagedItems.length} total={filteredItems.length} onChange={setOffset} />
          </DataTableContent>
        )}
      </DataTableSurface>
    </div>
  )
}

function formatLastBound(item: DBPartitionSnapshot) {
  const assessment = item.assessment
  if (!assessment.last_bound) {
    return '—'
  }
  if (assessment.kind === 'time' && assessment.last_bound_at) {
    return i18n.t('dbMetadataPage.partitions.timeBound', {
      date: assessment.last_bound_at.slice(0, 10),
      days: assessment.remaining_days ?? 0,
    })
  }
  if (assessment.kind === 'auto_increment' && assessment.remaining_values !== undefined) {
    return i18n.t('dbMetadataPage.partitions.autoIncrementBound', {
      bound: assessment.last_bound,
      current: formatNumber(assessment.current_value ?? 0),
      remaining: formatNumber(assessment.remaining_values),
    })
  }
  return assessment.last_bound
}

function PartitionDetail({ item }: { item: DBPartitionSnapshot }) {
  const { t } = useTranslation()
  const [copied, setCopied] = useState(false)
  const assessment = item.assessment

  async function copySQL() {
    if (!assessment.fix_sql || !navigator.clipboard?.writeText) return
    await navigator.clipboard.writeText(assessment.fix_sql)
    setCopied(true)
  }

  return (
    <div className="grid gap-3 text-[12px] lg:grid-cols-[minmax(0,1fr)_minmax(0,1.2fr)]">
      <div className="space-y-2">
        {assessment.reasons.length > 0 ? (
          <ul className="space-y-1">
            {assessment.reasons.map((reason) => (
              <li key={reason} className="font-semibold text-rose-700 dark:text-rose-300">
                {t(`dbMetadataPage.partitions.reasons.${reason}`, {
                  defaultValue: reason,
                  days: assessment.remaining_days ?? 0,
                  rows: formatNumber(assessment.maxvalue_rows),
                  partition: assessment.maxvalue_partition ?? '',
                })}
              </li>
            ))}
          </ul>
        ) : (
          <p className="text-muted">{t(`dbMetadataPage.partitions.kindHint.${assessment.kind}`)}</p>
        )}
        <div className="max-h-[280px] overflow-y-auto rounded-md border border-border">
          <DataTable>
            <DataTableHead>
              <tr>
                <DataTableHeaderCell className="px-2 py-1">{t('dbMetadataPage.partitions.detail.name')}</DataTableHeaderCell>
                <DataTableHeaderCell className="px-2 py-1">{t('dbMetadataPage.partitions.detail.bound')}</DataTableHeaderCell>
                <DataTableHeaderCell className="px-2 py-1 text-right">{t('dbMetadataPage.partitions.detail.rows')}</DataTableHeaderCell>
              </tr>
            </DataTableHead>
            <DataTableBody>
              {item.partitions.map((partition) => (
                <DataTableRow key={partition.name} className="font-mono">
                  <DataTableCell className="px-2 py-1">{partition.name}</DataTableCell>
                  <DataTableCell className="px-2 py-1">{partition.description || '—'}</DataTableCell>
                  <DataTableCell className="px-2 py-1 text-right tabular-nums">{formatNumber(partition.rows)}</DataTableCell>
                </DataTableRow>
              ))}
            </DataTableBody>
          </DataTable>
        </div>
      </div>
      <div className="space-y-2">
        {assessment.fix_sql ? (
          <>
            <div className="flex items-center justify-between">
              <p className="font-semibold text-ink">{t('dbMetadataPage.partitions.detail.fixTitle')}</p>
              <button
                type="button"
                onClick={() => void copySQL()}
                className="inline-flex h-7 items-center gap-1 rounded-md border border-border bg-panel px-2 font-semibold text-ink hover:bg-panel-soft"
              >
                <Copy className="h-3.5 w-3.5" />
                {copied ? t('dbMetadataPage.partitions.detail.copied') : t('dbMetadataPage.partitions.detail.copy')}
              </button>
            </div>
            <pre className="overflow-x-auto rounded-md border border-border bg-panel p-3 font-mono text-[12px] leading-5 text-ink">{assessment.fix_sql}</pre>
            <ul className="list-disc space-y-1 pl-4 text-muted">
              {assessment.fix_notes.map((note) => (
                <li key={note}>{t(`dbMetadataPage.partitions.notes.${note}`, { defaultValue: note, partition: assessment.maxvalue_partition ?? '' })}</li>
              ))}
            </ul>
          </>
        ) : (
          <p className="text-muted">{t('dbMetadataPage.partitions.detail.noFix')}</p>
        )}
      </div>
    </div>
  )
}
