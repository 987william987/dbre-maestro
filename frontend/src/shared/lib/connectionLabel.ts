import { i18n } from '@/shared/i18n/i18n'
import { formatDateTime, getBrowserTimeZone } from '@/shared/lib/format'

// A deleted connection keeps appearing on tickets, change plans, statistics and audit entries, and its name
// can be in use again by a new connection. It is therefore shown with the date it was deleted, which also
// tells apart several deleted connections that had the same name. The date is the viewer's local date.
export function connectionLabel(name?: string | null, deletedAt?: string | null) {
  const label = name ?? ''
  if (!label || !deletedAt) return label
  const date = new Date(deletedAt)
  if (Number.isNaN(date.getTime())) return label
  const parts = new Intl.DateTimeFormat('en-CA', { year: 'numeric', month: '2-digit', day: '2-digit', timeZone: getBrowserTimeZone() }).format(date)
  return i18n.t('common.deletedConnection', { name: label, date: parts })
}

// The tooltip carries the full time: two connections of one name deleted on the same day share a date.
export function connectionLabelTitle(name?: string | null, deletedAt?: string | null) {
  const label = connectionLabel(name, deletedAt)
  if (!label || !deletedAt) return label || undefined
  return `${label} · ${formatDateTime(deletedAt, true)}`
}
