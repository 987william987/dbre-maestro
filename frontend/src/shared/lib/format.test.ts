import { afterEach, describe, expect, it } from 'vitest'
import { DEFAULT_LOCALE, i18n } from '@/shared/i18n/i18n'
import { formatDateTime, formatElapsed, formatNumber, formatShortDateTime, formatUTCDate, getBrowserTimeZone } from '@/shared/lib/format'

afterEach(async () => {
  await i18n.changeLanguage(DEFAULT_LOCALE)
})

describe('locale-aware display formatters', () => {
  it('uses the active application locale for dates and numbers', async () => {
    const value = '2026-01-02T07:04:05Z'

    await i18n.changeLanguage('zh-TW')
    expect(formatDateTime(value, true)).toBe(new Intl.DateTimeFormat('zh-TW', {
      year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false, timeZone: getBrowserTimeZone(),
    }).format(new Date(value)))
    expect(formatNumber(1234.5, { minimumFractionDigits: 2 })).toBe(new Intl.NumberFormat('zh-TW', { minimumFractionDigits: 2 }).format(1234.5))

    await i18n.changeLanguage('en')
    expect(formatUTCDate('2026-01-02', { month: 'short', day: 'numeric' })).toBe(new Intl.DateTimeFormat('en', {
      month: 'short', day: 'numeric', timeZone: 'UTC',
    }).format(new Date('2026-01-02T00:00:00Z')))
  })

  it('preserves invalid source values instead of rewriting business data', () => {
    expect(formatDateTime('not-a-date')).toBe('not-a-date')
    expect(formatUTCDate('not-a-date', { dateStyle: 'medium' })).toBe('not-a-date')
  })
})

// The approval flow shows one short line per step, so the year is noise unless the moment is in another year.
describe('formatShortDateTime', () => {
  const now = new Date('2026-12-30T08:00:00Z')

  it('omits the year for a moment in the current year and keeps it for another year', () => {
    const thisYear = formatShortDateTime('2026-06-09T10:00:00Z', now)
    const lastYear = formatShortDateTime('2025-06-09T10:00:00Z', now)
    expect(thisYear).not.toContain('2026')
    expect(thisYear).toMatch(/\d{2}.\d{2}.*\d{2}:\d{2}/)
    expect(lastYear).toContain('2025')
  })

  it('returns nothing for a missing value, so a step that has not happened shows no time', () => {
    expect(formatShortDateTime(null)).toBe('')
    expect(formatShortDateTime(undefined)).toBe('')
  })
})

describe('formatElapsed', () => {
  it.each([
    [0, '0s'],
    [45_400, '45s'],
    [192_000, '3m 12s'],
    [180_000, '3m'],
    [7_500_000, '2h 5m'],
    [97_200_000, '1d 3h'],
  ])('%d ms reads as %s', (milliseconds, expected) => {
    expect(formatElapsed(milliseconds)).toBe(expected)
  })
})
