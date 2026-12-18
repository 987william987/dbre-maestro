import { useMemo, type ReactNode } from 'react'
import { Bar, BarChart, CartesianGrid, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts'
import { useTranslation } from 'react-i18next'
import { CHART_RESIZE_THROTTLE_MS } from '@/shared/lib/chartResize'
import { formatNumber, getBrowserTimeZone, getDisplayLocale } from '@/shared/lib/format'
import { SLOW_QUERY_DISPLAY_STATUSES, type SlowQueryDailyNewPoint, type SlowQueryPatternTrendPoint, type SlowQueryTrendPoint } from '@/modules/slow-queries/api'
import { SLOW_QUERY_STATUS_META, useSlowQueryStatusLabel } from '@/modules/slow-queries/components/SlowQueryStatusBadge'

const AXIS_TICK = { fill: 'rgb(var(--text-muted))', fontSize: 11 }
const TOOLTIP_STYLE = {
  backgroundColor: 'rgb(var(--panel))',
  border: '1px solid rgb(var(--border))',
  borderRadius: 8,
  boxShadow: 'var(--shadow)',
  color: 'rgb(var(--text))',
  fontSize: 12,
}

export function formatHour(value: string) {
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return value
  return new Intl.DateTimeFormat(getDisplayLocale(), { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false, timeZone: getBrowserTimeZone() }).format(date)
}

function formatDay(value: string) {
  const [, month, day] = value.split('-')
  return month && day ? `${month}/${day}` : value
}

function ChartCard({ title, subtitle, empty, children }: { title: string; subtitle?: string; empty: boolean; children: ReactNode }) {
  const { t } = useTranslation()
  return (
    <section className="overflow-hidden rounded-xl border border-border bg-panel shadow-soft">
      <div className="border-b border-border px-4 py-3">
        <h3 className="text-[13px] font-semibold text-ink">{title}</h3>
        {subtitle ? <p className="text-[11px] text-muted">{subtitle}</p> : null}
      </div>
      <div className="relative h-[260px] min-w-0 p-4" aria-label={title}>
        {children}
        {empty ? (
          <div className="pointer-events-none absolute inset-0 flex items-center justify-center">
            <span className="rounded-md border border-border bg-panel/90 px-3 py-2 text-[11px] text-muted">{t('slowQueriesPage.charts.empty')}</span>
          </div>
        ) : null}
      </div>
    </section>
  )
}

export function StatusTrendChart({ items }: { items: SlowQueryTrendPoint[] }) {
  const { t } = useTranslation()
  const statusLabel = useSlowQueryStatusLabel()
  const data = useMemo(() => {
    const byHour = new Map<string, Record<string, number | string>>()
    items.forEach((item) => {
      const row = byHour.get(item.bucket_hour) ?? { bucket_hour: item.bucket_hour }
      row[item.display_status] = Number(row[item.display_status] ?? 0) + item.total_sec
      byHour.set(item.bucket_hour, row)
    })
    return [...byHour.values()].sort((a, b) => String(a.bucket_hour).localeCompare(String(b.bucket_hour)))
  }, [items])
  const present = SLOW_QUERY_DISPLAY_STATUSES.filter((status) => items.some((item) => item.display_status === status))

  return (
    <ChartCard title={t('slowQueriesPage.charts.trendTitle')} subtitle={t('slowQueriesPage.charts.trendSubtitle')} empty={data.length === 0}>
      <ResponsiveContainer width="100%" height="100%" minWidth={1} minHeight={1} debounce={CHART_RESIZE_THROTTLE_MS}>
        <BarChart data={data} margin={{ top: 8, right: 8, bottom: 0, left: 0 }}>
          <CartesianGrid vertical={false} stroke="rgb(var(--border))" strokeDasharray="3 3" />
          <XAxis dataKey="bucket_hour" axisLine={false} tickLine={false} minTickGap={28} tick={AXIS_TICK} tickFormatter={formatHour} />
          <YAxis axisLine={false} tickLine={false} width={56} tick={AXIS_TICK} />
          <Tooltip
            contentStyle={TOOLTIP_STYLE}
            labelFormatter={(label) => formatHour(String(label))}
            formatter={(value, name) => [`${formatNumber(Number(value ?? 0), { maximumFractionDigits: 2 })} s`, SLOW_QUERY_STATUS_META[name as keyof typeof SLOW_QUERY_STATUS_META] ? statusLabel(name as keyof typeof SLOW_QUERY_STATUS_META) : String(name)]}
          />
          {present.map((status) => (
            <Bar key={status} dataKey={status} name={status} stackId="total" fill={SLOW_QUERY_STATUS_META[status].color} isAnimationActive={false} />
          ))}
        </BarChart>
      </ResponsiveContainer>
    </ChartCard>
  )
}

export function DailyNewChart({ items }: { items: SlowQueryDailyNewPoint[] }) {
  const { t } = useTranslation()
  return (
    <ChartCard title={t('slowQueriesPage.charts.dailyNewTitle')} subtitle={t('slowQueriesPage.charts.dailyNewSubtitle')} empty={items.length === 0}>
      <ResponsiveContainer width="100%" height="100%" minWidth={1} minHeight={1} debounce={CHART_RESIZE_THROTTLE_MS}>
        <BarChart data={items} margin={{ top: 8, right: 8, bottom: 0, left: 0 }}>
          <CartesianGrid vertical={false} stroke="rgb(var(--border))" strokeDasharray="3 3" />
          <XAxis dataKey="day" axisLine={false} tickLine={false} minTickGap={16} tick={AXIS_TICK} tickFormatter={formatDay} />
          <YAxis allowDecimals={false} axisLine={false} tickLine={false} width={40} tick={AXIS_TICK} />
          <Tooltip contentStyle={TOOLTIP_STYLE} formatter={(value) => [formatNumber(Number(value ?? 0)), t('slowQueriesPage.charts.newPatterns')]} />
          <Bar dataKey="count" fill={SLOW_QUERY_STATUS_META.new.color} isAnimationActive={false} />
        </BarChart>
      </ResponsiveContainer>
    </ChartCard>
  )
}

export function PatternTrendChart({ items }: { items: SlowQueryPatternTrendPoint[] }) {
  const { t } = useTranslation()
  return (
    <ChartCard title={t('slowQueriesPage.detail.trendTitle')} empty={items.length === 0}>
      <ResponsiveContainer width="100%" height="100%" minWidth={1} minHeight={1} debounce={CHART_RESIZE_THROTTLE_MS}>
        <BarChart data={items} margin={{ top: 8, right: 8, bottom: 0, left: 0 }}>
          <CartesianGrid vertical={false} stroke="rgb(var(--border))" strokeDasharray="3 3" />
          <XAxis dataKey="bucket_hour" axisLine={false} tickLine={false} minTickGap={28} tick={AXIS_TICK} tickFormatter={formatHour} />
          <YAxis axisLine={false} tickLine={false} width={48} tick={AXIS_TICK} />
          <Tooltip
            contentStyle={TOOLTIP_STYLE}
            labelFormatter={(label) => formatHour(String(label))}
            formatter={(value) => [`${formatNumber(Number(value ?? 0), { maximumFractionDigits: 2 })} s`, t('slowQueriesPage.columns.totalSec')]}
          />
          <Bar dataKey="total_sec" fill={SLOW_QUERY_STATUS_META.optimizing.color} isAnimationActive={false} />
        </BarChart>
      </ResponsiveContainer>
    </ChartCard>
  )
}
