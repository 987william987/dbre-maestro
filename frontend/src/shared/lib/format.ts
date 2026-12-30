import { i18n, normalizeLocale } from '@/shared/i18n/i18n'

export function getDisplayLocale() {
  return normalizeLocale(i18n.resolvedLanguage ?? i18n.language)
}

export function getBrowserTimeZone() {
  return Intl.DateTimeFormat().resolvedOptions().timeZone
}

export function formatDateTime(value?: string | null, withSeconds = false) {
  if (!value) {
    return '—'
  }

  const date = new Date(value)
  if (Number.isNaN(date.getTime())) {
    return value
  }

  return new Intl.DateTimeFormat(getDisplayLocale(), {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: withSeconds ? '2-digit' : undefined,
    hour12: false,
    timeZone: getBrowserTimeZone(),
  }).format(date)
}

// One short line for a moment in a timeline: month, day, hour and minute, with the year only when it is not
// the current one.
export function formatShortDateTime(value?: string | null, now: Date = new Date()) {
  if (!value) {
    return ''
  }
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) {
    return value
  }
  const timeZone = getBrowserTimeZone()
  const yearOf = (moment: Date) => new Intl.DateTimeFormat('en-US', { year: 'numeric', timeZone }).format(moment)
  return new Intl.DateTimeFormat(getDisplayLocale(), {
    year: yearOf(date) === yearOf(now) ? undefined : 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
    timeZone,
  }).format(date).replace(', ', ' ')
}

// A length of time in its two largest units: 45s, 3m 12s, 2h 5m, 1d 3h.
export function formatElapsed(milliseconds: number) {
  const seconds = Math.max(0, Math.round(milliseconds / 1000))
  const units: Array<[string, number]> = [['d', 86400], ['h', 3600], ['m', 60], ['s', 1]]
  const first = units.findIndex(([, size]) => seconds >= size)
  if (first === -1) {
    return '0s'
  }
  const [unit, size] = units[first]
  const whole = Math.floor(seconds / size)
  const next = units[first + 1]
  const rest = next ? Math.floor((seconds - whole * size) / next[1]) : 0
  return next && rest > 0 ? `${whole}${unit} ${rest}${next[0]}` : `${whole}${unit}`
}

export function formatNumber(value: number, options?: Intl.NumberFormatOptions) {
  return new Intl.NumberFormat(getDisplayLocale(), options).format(value)
}

export function formatUTCDate(value: string, options: Intl.DateTimeFormatOptions) {
  const date = new Date(`${value}T00:00:00Z`)
  if (Number.isNaN(date.getTime())) {
    return value
  }
  return new Intl.DateTimeFormat(getDisplayLocale(), { ...options, timeZone: 'UTC' }).format(date)
}
