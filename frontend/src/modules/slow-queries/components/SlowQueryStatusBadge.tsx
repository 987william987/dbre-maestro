import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/utils'
import type { SlowQueryDisplayStatus } from '@/modules/slow-queries/api'

// Emoji and colors match the Lark cards sent by the collector, so a status reads the same in both places.
export const SLOW_QUERY_STATUS_META: Record<SlowQueryDisplayStatus, { emoji: string; color: string; badge: string }> = {
  new: { emoji: '🆕', color: 'rgb(37 99 235)', badge: 'border-blue-200 bg-blue-50 text-blue-700 dark:border-blue-800 dark:bg-blue-950/40 dark:text-blue-300' },
  untriaged: { emoji: '🟡', color: 'rgb(217 119 6)', badge: 'border-amber-200 bg-amber-50 text-amber-700 dark:border-amber-800 dark:bg-amber-950/40 dark:text-amber-300' },
  optimizing: { emoji: '🔧', color: 'rgb(124 58 237)', badge: 'border-violet-200 bg-violet-50 text-violet-700 dark:border-violet-800 dark:bg-violet-950/40 dark:text-violet-300' },
  known: { emoji: '✅', color: 'rgb(22 163 74)', badge: 'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-800 dark:bg-emerald-950/40 dark:text-emerald-300' },
  mute_expired: { emoji: '⏰', color: 'rgb(234 88 12)', badge: 'border-orange-200 bg-orange-50 text-orange-700 dark:border-orange-800 dark:bg-orange-950/40 dark:text-orange-300' },
  resolved: { emoji: '✔️', color: 'rgb(100 116 139)', badge: 'border-slate-200 bg-slate-100 text-slate-700 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300' },
  regressed: { emoji: '🔁', color: 'rgb(225 29 72)', badge: 'border-rose-200 bg-rose-50 text-rose-700 dark:border-rose-800 dark:bg-rose-950/40 dark:text-rose-300' },
}

export function useSlowQueryStatusLabel() {
  const { t } = useTranslation()
  return (status: SlowQueryDisplayStatus) => `${SLOW_QUERY_STATUS_META[status].emoji} ${t(`slowQueriesPage.status.${status}`)}`
}

export function SlowQueryStatusBadge({ status, className }: { status: SlowQueryDisplayStatus; className?: string }) {
  const label = useSlowQueryStatusLabel()
  return (
    <span className={cn('inline-flex whitespace-nowrap rounded-full border px-2.5 py-1 text-[10px] font-semibold', SLOW_QUERY_STATUS_META[status]?.badge, className)}>
      {SLOW_QUERY_STATUS_META[status] ? label(status) : status}
    </span>
  )
}
