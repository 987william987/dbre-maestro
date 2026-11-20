import { fireEvent, render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { DDLStatsWarmupPanel } from './DDLStatsWarmupPanel'
import { i18n } from '@/shared/i18n/i18n'

vi.mock('@/modules/tickets/api', () => ({
  warmUpTicketDDLStats: vi.fn(),
}))

import { warmUpTicketDDLStats } from '@/modules/tickets/api'

describe('DDLStatsWarmupPanel', () => {
  beforeEach(async () => {
    vi.mocked(warmUpTicketDDLStats).mockReset()
    await i18n.changeLanguage('zh-TW')
  })

  // The executor decides whether to run the ADD/DROP COLUMN now from this estimate, so each press must
  // show the newest estimate and the rounds behind it.
  it('shows the latest estimated blocking time after each warm-up', async () => {
    vi.mocked(warmUpTicketDDLStats)
      .mockResolvedValueOnce({ tables: [{ database: 'hist', table: 't_fill', rounds_ms: [5500, 3200], estimated_block_ms: 3200, stop_reason: 'no_gain' }] })
      .mockResolvedValueOnce({ tables: [{ database: 'hist', table: 't_fill', rounds_ms: [900, 800], estimated_block_ms: 800, stop_reason: 'no_gain' }] })
    render(<DDLStatsWarmupPanel ticketNo="TK-1" executionID={7} />)

    fireEvent.click(screen.getByRole('button', { name: '預熱並估算' }))
    expect(await screen.findByText(/hist\.t_fill：預估擋表約 3\.20 秒（ANALYZE 5\.50s → 3\.20s）/)).toBeInTheDocument()
    expect(warmUpTicketDDLStats).toHaveBeenCalledWith('TK-1', 7)

    fireEvent.click(screen.getByRole('button', { name: '預熱並估算' }))
    expect(await screen.findByText(/預估擋表約 0\.80 秒/)).toBeInTheDocument()
  })

  it('says no warm-up is needed when the statements do not add or drop columns', async () => {
    vi.mocked(warmUpTicketDDLStats).mockResolvedValueOnce({ tables: [] })
    render(<DDLStatsWarmupPanel ticketNo="TK-1" />)
    fireEvent.click(screen.getByRole('button', { name: '預熱並估算' }))
    expect(await screen.findByText('這些語句沒有 ADD/DROP COLUMN，不需要預熱。')).toBeInTheDocument()
  })
})
