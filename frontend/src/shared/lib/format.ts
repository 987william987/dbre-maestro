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
