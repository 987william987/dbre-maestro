import { useEffect, useRef, useState } from 'react'
import { CalendarDays, ChevronLeft, ChevronRight } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { formatDateTime, getDisplayLocale } from '@/shared/lib/format'

// Date-and-time filter field with a calendar, a time list and presets. The
// tickets and audit log filters each carried their own copy of this.

export function toRFC3339(value: string) {
  if (!value) {
    return ''
  }
  const date = new Date(value)
  return Number.isNaN(date.getTime()) ? '' : date.toISOString()
}

export const FROM_DATE_PRESETS = [
  { labelKey: 'today', getValue: () => toLocalInputValue(startOfDay(new Date())) },
  { labelKey: 'yesterday', getValue: () => toLocalInputValue(startOfDay(addDays(new Date(), -1))) },
  { labelKey: 'last7Days', getValue: () => toLocalInputValue(startOfDay(addDays(new Date(), -6))) },
  { labelKey: 'thisMonth', getValue: () => toLocalInputValue(startOfMonth(new Date())) },
  { labelKey: 'clear', getValue: () => '' },
] as const

export const TO_DATE_PRESETS = [
  { labelKey: 'now', getValue: () => toLocalInputValue(new Date()) },
  { labelKey: 'endToday', getValue: () => toLocalInputValue(endOfDay(new Date())) },
  { labelKey: 'endYesterday', getValue: () => toLocalInputValue(endOfDay(addDays(new Date(), -1))) },
  { labelKey: 'endMonth', getValue: () => toLocalInputValue(endOfMonth(new Date())) },
  { labelKey: 'clear', getValue: () => '' },
] as const

export function DateTimeField({
  value,
  onChange,
  placeholder,
  presets,
}: {
  value: string
  onChange: (value: string) => void
  placeholder: string
  presets: ReadonlyArray<{ labelKey: string; getValue: () => string }>
}) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const [viewDate, setViewDate] = useState(() => parseLocalDateTime(value) ?? new Date())
  const rootRef = useRef<HTMLDivElement | null>(null)
  const selectedDate = parseLocalDateTime(value)
  const valueTime = selectedDate ? formatTimePart(selectedDate) : ''

  useEffect(() => {
    if (!open) {
      setViewDate(parseLocalDateTime(value) ?? new Date())
    }
  }, [open, value])

  useEffect(() => {
    if (!open) {
      return
    }
    function handlePointerDown(event: MouseEvent) {
      if (rootRef.current?.contains(event.target as Node)) {
        return
      }
      setOpen(false)
    }
    function handleEscape(event: KeyboardEvent) {
      if (event.key === 'Escape') {
        setOpen(false)
      }
    }
    window.addEventListener('mousedown', handlePointerDown)
    window.addEventListener('keydown', handleEscape)
    return () => {
      window.removeEventListener('mousedown', handlePointerDown)
      window.removeEventListener('keydown', handleEscape)
    }
  }, [open])

  const monthLabel = new Intl.DateTimeFormat(getDisplayLocale(), { month: 'long', year: 'numeric' }).format(viewDate)
  const weekdayNames = Array.from({ length: 7 }, (_, index) => new Intl.DateTimeFormat(getDisplayLocale(), { weekday: 'short' }).format(new Date(2026, 0, 4 + index)))
  const cells = buildCalendarCells(viewDate)

  function applyDate(nextDate: Date) {
    const base = selectedDate ?? nextDate
    const merged = new Date(nextDate)
    merged.setHours(base.getHours(), base.getMinutes(), 0, 0)
    onChange(toLocalInputValue(merged))
    setViewDate(merged)
  }

  function applyTime(nextTime: string) {
    const base = selectedDate ?? viewDate
    const [hoursText, minutesText] = nextTime.split(':')
    const hours = Number(hoursText)
    const minutes = Number(minutesText)
    if (Number.isNaN(hours) || Number.isNaN(minutes)) {
      return
    }
    const merged = new Date(base)
    merged.setHours(hours, minutes, 0, 0)
    onChange(toLocalInputValue(merged))
  }

  function clearValue() {
    onChange('')
    setOpen(false)
  }

  return (
    <div ref={rootRef} className="relative">
      <button
        type="button"
        onClick={() => setOpen((current) => !current)}
        aria-label={placeholder}
        className="inline-flex h-9 w-full items-center justify-between gap-2 rounded-lg border border-border bg-panel px-3 text-left text-[13px] outline-none transition hover:border-border-strong focus:border-border-strong"
      >
        <span className={value ? 'text-ink' : 'text-muted'}>{value ? formatDateTimeSummary(value) : placeholder}</span>
        <CalendarDays className="h-4 w-4 text-muted" />
      </button>
      {open ? (
        <div className="motion-pop absolute left-0 top-[calc(100%+8px)] z-30 w-[320px] rounded-xl border border-border bg-panel p-3 shadow-card">
          <div className="mb-3 flex items-center justify-between">
            <button
              type="button"
              onClick={() => setViewDate((current) => addMonths(current, -1))}
              className="inline-flex h-8 w-8 items-center justify-center rounded-lg border border-border bg-panel-soft text-muted transition hover:bg-page hover:text-ink"
              aria-label={t('common.date.previousMonth')}
            >
              <ChevronLeft className="h-4 w-4" />
            </button>
            <p className="text-[13px] font-semibold text-ink">{monthLabel}</p>
            <button
              type="button"
              onClick={() => setViewDate((current) => addMonths(current, 1))}
              className="inline-flex h-8 w-8 items-center justify-center rounded-lg border border-border bg-panel-soft text-muted transition hover:bg-page hover:text-ink"
              aria-label={t('common.date.nextMonth')}
            >
              <ChevronRight className="h-4 w-4" />
            </button>
          </div>

          <div className="grid grid-cols-7 gap-1 text-center text-[11px] font-semibold text-muted">
            {weekdayNames.map((name, index) => (
              <span key={index} className="py-1">{name}</span>
            ))}
          </div>

          <div className="mt-1 grid grid-cols-7 gap-1">
            {cells.map((cell) => {
              const isSelected = selectedDate != null && isSameDay(cell.date, selectedDate)
              const isCurrentMonth = cell.date.getMonth() === viewDate.getMonth()
              return (
                <button
                  key={cell.key}
                  type="button"
                  onClick={() => applyDate(cell.date)}
                  className={`h-9 rounded-md text-[12px] transition ${
                    isSelected
                      ? 'bg-brand font-semibold text-brand-fg'
                      : isCurrentMonth
                        ? 'text-ink hover:bg-page'
                        : 'text-faint hover:bg-page'
                  }`}
                >
                  {cell.date.getDate()}
                </button>
              )
            })}
          </div>

          <div className="mt-3 flex items-center gap-2">
            <input
              type="time"
              value={valueTime}
              onChange={(event) => applyTime(event.target.value)}
              className="h-9 flex-1 rounded-lg border border-border bg-panel-soft px-3 text-[13px] text-ink outline-none transition focus:border-accent focus:ring-2 focus:ring-accent/20"
            />
            {value ? (
              <button
                type="button"
                onClick={clearValue}
                className="inline-flex h-9 items-center justify-center rounded-lg border border-border bg-panel-soft px-3 text-[12px] font-semibold text-muted transition hover:bg-page hover:text-ink"
              >
                {t('common.date.clear')}
              </button>
            ) : null}
          </div>

          <div className="mt-3 flex flex-wrap gap-2">
            {presets.map((preset) => (
              <button
                key={preset.labelKey}
                type="button"
                onClick={() => {
                  onChange(preset.getValue())
                  setOpen(false)
                }}
                className="inline-flex h-8 items-center justify-center rounded-full border border-border bg-panel-soft px-3 text-[11px] font-semibold text-muted transition hover:bg-page hover:text-ink"
              >
                {t(`common.date.${preset.labelKey}`)}
              </button>
            ))}
          </div>
        </div>
      ) : null}
    </div>
  )
}

function buildCalendarCells(viewDate: Date) {
  const start = startOfWeek(startOfMonth(viewDate))
  return Array.from({ length: 42 }, (_, index) => {
    const date = addDays(start, index)
    return {
      key: `${date.getFullYear()}-${date.getMonth()}-${date.getDate()}`,
      date,
    }
  })
}

function startOfWeek(date: Date) {
  const value = new Date(date)
  value.setHours(0, 0, 0, 0)
  value.setDate(value.getDate() - value.getDay())
  return value
}

function startOfDay(date: Date) {
  const value = new Date(date)
  value.setHours(0, 0, 0, 0)
  return value
}

function endOfDay(date: Date) {
  const value = new Date(date)
  value.setHours(23, 59, 0, 0)
  return value
}

function startOfMonth(date: Date) {
  return new Date(date.getFullYear(), date.getMonth(), 1, 0, 0, 0, 0)
}

function endOfMonth(date: Date) {
  return new Date(date.getFullYear(), date.getMonth() + 1, 0, 23, 59, 0, 0)
}

function addDays(date: Date, amount: number) {
  const value = new Date(date)
  value.setDate(value.getDate() + amount)
  return value
}

function addMonths(date: Date, amount: number) {
  return new Date(date.getFullYear(), date.getMonth() + amount, 1, date.getHours(), date.getMinutes(), 0, 0)
}

function isSameDay(left: Date, right: Date) {
  return left.getFullYear() === right.getFullYear()
    && left.getMonth() === right.getMonth()
    && left.getDate() === right.getDate()
}

function parseLocalDateTime(value: string) {
  if (!value) {
    return null
  }
  const date = new Date(value)
  return Number.isNaN(date.getTime()) ? null : date
}

function toLocalInputValue(date: Date) {
  const year = date.getFullYear()
  const month = String(date.getMonth() + 1).padStart(2, '0')
  const day = String(date.getDate()).padStart(2, '0')
  const hours = String(date.getHours()).padStart(2, '0')
  const minutes = String(date.getMinutes()).padStart(2, '0')
  return `${year}-${month}-${day}T${hours}:${minutes}`
}

function formatTimePart(date: Date) {
  const hours = String(date.getHours()).padStart(2, '0')
  const minutes = String(date.getMinutes()).padStart(2, '0')
  return `${hours}:${minutes}`
}

function formatDateTimeSummary(value: string) {
  const date = parseLocalDateTime(value)
  if (!date) {
    return value
  }
  return formatDateTime(date.toISOString())
}
