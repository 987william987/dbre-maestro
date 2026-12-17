import { useMemo, useState } from 'react'
import { Activity } from 'lucide-react'
import { CartesianGrid, Line, LineChart, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts'
import { useTranslation } from 'react-i18next'
import { CHART_RESIZE_THROTTLE_MS } from '@/shared/lib/chartResize'
import { formatNumber, formatUTCDate } from '@/shared/lib/format'
import type { DashboardOperationTrend, DashboardOperationTrendPoint } from '@/modules/dashboard/api'

type TrendMode = 'all' | 'tickets' | 'queries'
type OperationKey = Exclude<keyof DashboardOperationTrendPoint, 'date'>

const SERIES: Array<{ key: OperationKey; labelKey: string; color: string; group: Exclude<TrendMode, 'all'> }> = [
  { key: 'ddl', labelKey: 'ddl', color: 'rgb(var(--chart-ddl))', group: 'tickets' },
  { key: 'dml', labelKey: 'dml', color: 'rgb(var(--chart-dml))', group: 'tickets' },
  { key: 'redis', labelKey: 'redis', color: 'rgb(var(--chart-redis))', group: 'tickets' },
  { key: 'sql_export', labelKey: 'sqlExport', color: 'rgb(var(--chart-export))', group: 'tickets' },
  { key: 'query_access', labelKey: 'queryAccess', color: 'rgb(var(--chart-access))', group: 'tickets' },
  { key: 'sensitive_query_access', labelKey: 'sensitiveAccess', color: 'rgb(var(--chart-sensitive))', group: 'tickets' },
  { key: 'query', labelKey: 'queries', color: 'rgb(var(--chart-query))', group: 'queries' },
]

const MODES: TrendMode[] = ['all', 'tickets', 'queries']

function formatAxisDate(value: string) {
  const [, month, day] = value.split('-')
  return `${month}/${day}`
}

function formatRangeDate(value: string) {
  if (!value) {
    return '—'
  }
  return formatUTCDate(value, { month: 'short', day: 'numeric' })
}

export function OperationsTrendChart({ trend }: { trend: DashboardOperationTrend }) {
  const { t } = useTranslation()
  const [mode, setMode] = useState<TrendMode>('all')
  const visibleSeries = useMemo(
    () => SERIES.filter((series) => mode === 'all' || series.group === mode),
    [mode],
  )
  const total = useMemo(
    () => trend.points.reduce(
      (sum, point) => sum + visibleSeries.reduce((pointTotal, series) => pointTotal + point[series.key], 0),
      0,
    ),
    [trend.points, visibleSeries],
  )
  const hasData = total > 0

  return (
    <section className="overflow-hidden rounded-xl border border-border bg-panel shadow-soft">
      <div className="flex flex-col gap-3 border-b border-border px-4 py-3 sm:flex-row sm:items-center sm:justify-between">
        <div className="flex min-w-0 items-center gap-3">
          <span className="inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border border-border bg-panel-soft text-muted">
            <Activity className="h-4 w-4" />
          </span>
          <div className="min-w-0">
            <h3 className="text-[13px] font-semibold text-ink">{t('dashboard.trend.title')}</h3>
            <p className="text-[11px] text-muted">{t('dashboard.trend.dailyActivity')} · {trend.timezone || 'UTC'}</p>
          </div>
        </div>
        <div className="inline-flex h-8 w-fit items-center rounded-lg border border-border bg-panel-soft p-0.5" aria-label={t('dashboard.trend.modeLabel')}>
          {MODES.map((item) => (
            <button
              key={item}
              type="button"
              aria-pressed={mode === item}
              onClick={() => setMode(item)}
              className={`h-7 rounded-md px-3 text-[11px] font-semibold transition ${mode === item ? 'bg-panel text-ink shadow-sm' : 'text-muted hover:text-ink'}`}
            >
              {t(`dashboard.trend.modes.${item}`)}
            </button>
          ))}
        </div>
      </div>

      <div className="grid gap-5 p-4 lg:grid-cols-[180px_minmax(0,1fr)]">
        <div className="flex flex-col justify-between gap-5">
          <div>
            <p className="text-[11px] font-medium uppercase text-muted">{t('dashboard.trend.total30d')}</p>
            <p className="mt-1 text-[30px] font-semibold tracking-normal text-ink">{formatNumber(total)}</p>
            <p className="mt-1 text-[11px] text-muted">{formatRangeDate(trend.start_date)} – {formatRangeDate(trend.end_date)}</p>
          </div>
          <div className="flex flex-wrap gap-x-3 gap-y-2 lg:grid">
            {visibleSeries.map((series) => (
              <div key={series.key} className="flex items-center gap-2 text-[11px] text-muted">
                <span className="h-2 w-2 shrink-0 rounded-full" style={{ backgroundColor: series.color }} />
                <span>{t(`dashboard.trend.series.${series.labelKey}`)}</span>
              </div>
            ))}
          </div>
        </div>

        <div className="relative h-[300px] min-w-0" aria-label={t('dashboard.trend.chartLabel')}>
          <ResponsiveContainer width="100%" height="100%" minWidth={1} minHeight={1} debounce={CHART_RESIZE_THROTTLE_MS}>
            <LineChart data={trend.points} margin={{ top: 8, right: 8, bottom: 0, left: 0 }}>
              <CartesianGrid vertical={false} stroke="rgb(var(--border))" strokeDasharray="3 3" />
              <XAxis
                dataKey="date"
                axisLine={false}
                tickLine={false}
                minTickGap={28}
                tick={{ fill: 'rgb(var(--text-muted))', fontSize: 11 }}
                tickFormatter={formatAxisDate}
              />
              <YAxis allowDecimals={false} axisLine={false} tickLine={false} width={56} tick={{ fill: 'rgb(var(--text-muted))', fontSize: 11 }} />
              <Tooltip
                labelFormatter={(label) => String(label)}
                formatter={(value, name) => {
                  const series = SERIES.find((item) => item.key === name)
                  return [formatNumber(Number(value ?? 0)), series ? t(`dashboard.trend.series.${series.labelKey}`) : String(name)]
                }}
                contentStyle={{
                  backgroundColor: 'rgb(var(--panel))',
                  border: '1px solid rgb(var(--border))',
                  borderRadius: 8,
                  boxShadow: 'var(--shadow)',
                  color: 'rgb(var(--text))',
                  fontSize: 12,
                }}
              />
              {visibleSeries.map((series) => (
                <Line
                  key={series.key}
                  type="monotone"
                  dataKey={series.key}
                  name={series.key}
                  stroke={series.color}
                  strokeWidth={2}
                  dot={false}
                  activeDot={{ r: 4, strokeWidth: 0 }}
                  isAnimationActive={false}
                />
              ))}
            </LineChart>
          </ResponsiveContainer>
          {!hasData ? (
            <div className="pointer-events-none absolute inset-0 flex items-center justify-center">
              <span className="rounded-md border border-border bg-panel/90 px-3 py-2 text-[11px] text-muted">{t('dashboard.trend.empty')}</span>
            </div>
          ) : null}
        </div>
      </div>
    </section>
  )
}
