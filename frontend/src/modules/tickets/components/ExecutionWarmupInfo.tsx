import { useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Flame } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import type { DDLStatsWarmupResult } from '@/shared/types/ticket'

type Props = {
  warmup: DDLStatsWarmupResult
  durationMs?: number | null
}

function seconds(ms: number) {
  return `${(ms / 1000).toFixed(3)}s`
}

// Small icon next to the execution time: hovering or clicking shows each ANALYZE warm-up round and the
// actual execution time, so the estimate can be compared with how long the table was really blocked.
export function ExecutionWarmupInfo({ warmup, durationMs }: Props) {
  const { t } = useTranslation()
  const buttonRef = useRef<HTMLButtonElement>(null)
  const [pinned, setPinned] = useState(false)
  const [hovered, setHovered] = useState(false)
  const [position, setPosition] = useState<{ top: number; right: number } | null>(null)
  const open = pinned || hovered

  function place() {
    const rect = buttonRef.current?.getBoundingClientRect()
    if (rect) setPosition({ top: rect.bottom + 6, right: Math.max(8, window.innerWidth - rect.right) })
  }

  const popover = open && position ? (
    <div role="tooltip" style={{ top: position.top, right: position.right }} className="fixed z-50 w-72 space-y-2 rounded-lg border border-border bg-panel p-3 text-[12px] text-ink shadow-lg">
      {warmup.tables.map((table) => (
        <div key={`${table.database}.${table.table}`} className="space-y-1">
          <p className="break-all font-semibold">{table.database}.{table.table}</p>
          <ul className="space-y-0.5 font-mono">
            {table.rounds_ms.map((ms, index) => (
              <li key={index} className="flex justify-between gap-3">
                <span className="text-muted">{t('tickets.executionWarmup.round', { round: index + 1 })}</span>
                <span>{seconds(ms)}</span>
              </li>
            ))}
          </ul>
          {table.error ? <p className="break-words text-rose-700 dark:text-rose-300">{table.error}</p> : null}
        </div>
      ))}
      <div className="space-y-0.5 border-t border-border pt-2 font-mono">
        {typeof warmup.warmup_ms === 'number' ? (
          <p className="flex justify-between gap-3"><span className="text-muted">{t('tickets.executionWarmup.total')}</span><span>{seconds(warmup.warmup_ms)}</span></p>
        ) : null}
        {typeof durationMs === 'number' ? (
          <p className="flex justify-between gap-3 font-semibold"><span>{t('tickets.executionWarmup.execution')}</span><span>{seconds(durationMs)}</span></p>
        ) : null}
      </div>
    </div>
  ) : null

  return (
    <>
      <button
        ref={buttonRef}
        type="button"
        aria-label={t('tickets.executionWarmup.label')}
        aria-expanded={open}
        onClick={() => {
          place()
          setPinned((value) => !value)
        }}
        onMouseEnter={() => {
          place()
          setHovered(true)
        }}
        onMouseLeave={() => setHovered(false)}
        onBlur={() => setPinned(false)}
        className="ml-1.5 inline-flex h-5 w-5 items-center justify-center rounded text-muted transition hover:bg-panel-soft hover:text-ink"
      >
        <Flame className="h-3.5 w-3.5" />
      </button>
      {popover ? createPortal(popover, document.body) : null}
    </>
  )
}
