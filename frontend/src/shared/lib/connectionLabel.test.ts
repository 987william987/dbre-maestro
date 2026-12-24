import { beforeEach, describe, expect, it } from 'vitest'
import { i18n } from '@/shared/i18n/i18n'
import { connectionLabel, connectionLabelTitle } from '@/shared/lib/connectionLabel'

// A deleted connection's name can be reused. Old tickets, statistics and audit entries must not look like
// they belong to the connection now in use, and several deleted connections of one name must differ.
describe('connectionLabel', () => {
  beforeEach(async () => {
    await i18n.changeLanguage('zh-TW')
  })

  it('shows a connection in use by its name only', () => {
    expect(connectionLabel('prod-main', null)).toBe('prod-main')
    expect(connectionLabel('prod-main', undefined)).toBe('prod-main')
    expect(connectionLabel(null, '2026-12-24T03:00:00Z')).toBe('')
  })

  it('adds the deletion date to a deleted connection, different for each generation', () => {
    const recent = connectionLabel('prod-main', '2026-12-24T03:00:00Z')
    const earlier = connectionLabel('prod-main', '2026-10-03T03:00:00Z')
    expect(recent).toMatch(/^prod-main（已刪除 2026-12-2[34]）$/)
    expect(earlier).toMatch(/^prod-main（已刪除 2026-10-0[23]）$/)
    expect(recent).not.toBe(earlier)
  })

  it('keeps the full time in the tooltip, for two deletions on one day', () => {
    const morning = connectionLabelTitle('prod-main', '2026-12-24T01:00:00Z')
    const evening = connectionLabelTitle('prod-main', '2026-12-24T09:30:00Z')
    expect(morning).not.toBe(evening)
    expect(connectionLabelTitle('prod-main', null)).toBe('prod-main')
  })

  it('is translated', async () => {
    await i18n.changeLanguage('en')
    expect(connectionLabel('prod-main', '2026-12-24T03:00:00Z')).toMatch(/^prod-main \(deleted 2026-12-2[34]\)$/)
  })
})
