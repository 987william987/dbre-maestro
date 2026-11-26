import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { SlowQuerySettingsPage } from '@/modules/settings/pages/SlowQuerySettingsPage'
import { i18n } from '@/shared/i18n/i18n'
import { ToastProvider } from '@/shared/ui/ToastContext'

vi.mock('@/modules/slow-queries/api', () => ({
  getSlowQueryJobSettings: vi.fn(),
  updateSlowQueryJobSettings: vi.fn(),
  listSlowQueryJobRuns: vi.fn(),
  triggerSlowQueryRollup: vi.fn(),
}))

const permissions = { current: ['settings.read', 'settings.write', 'slow_query.read', 'slow_query.write'] }
vi.mock('@/shared/auth/AuthContext', () => ({
  useAuth: () => ({ user: { permissions: permissions.current } }),
}))

import { getSlowQueryJobSettings, listSlowQueryJobRuns, triggerSlowQueryRollup, updateSlowQueryJobSettings } from '@/modules/slow-queries/api'

const mockedGet = vi.mocked(getSlowQueryJobSettings)
const mockedUpdate = vi.mocked(updateSlowQueryJobSettings)
const mockedRuns = vi.mocked(listSlowQueryJobRuns)
const mockedTrigger = vi.mocked(triggerSlowQueryRollup)

function renderPage() {
  render(
    <MemoryRouter initialEntries={['/settings/slow-query']}>
      <ToastProvider>
        <SlowQuerySettingsPage />
      </ToastProvider>
    </MemoryRouter>,
  )
}

describe('SlowQuerySettingsPage', () => {
  beforeEach(async () => {
    vi.clearAllMocks()
    permissions.current = ['settings.read', 'settings.write', 'slow_query.read', 'slow_query.write']
    await i18n.changeLanguage('zh-TW')
    mockedGet.mockResolvedValue({ enabled: true, rollup_enabled: false })
    mockedRuns.mockResolvedValue([
      {
        id: 3, job: 'rollup', period_key: '2026-11-26T09', status: 'failed', triggered_by: 'scheduler',
        started_at: '2026-11-26T09:10:00Z', finished_at: '2026-11-26T09:10:01Z', result: null,
        error_message: 'INSERT command denied',
      },
    ])
  })

  // 排程開關存在 maestro：打開後要送出 rollup_enabled，否則搬遷時無法接手 Lambda 的彙總。
  it('saves the hourly rollup toggle', async () => {
    mockedUpdate.mockResolvedValue({ enabled: true, rollup_enabled: true })
    renderPage()
    const toggle = await screen.findByRole('switch', { name: '啟用每小時彙總' })
    fireEvent.click(toggle)
    fireEvent.click(screen.getByRole('button', { name: '儲存設定' }))
    await waitFor(() => expect(mockedUpdate).toHaveBeenCalledWith({ rollup_enabled: true }))
  })

  // 失敗的執行要直接看到錯誤訊息（例如 DSN 帳號缺 INSERT 權限），才知道排程沒有生效。
  it('shows run history with the failure reason and triggers a manual rollup', async () => {
    mockedTrigger.mockResolvedValue({ run_id: 4 })
    renderPage()
    expect(await screen.findByText('INSERT command denied')).toBeInTheDocument()
    expect(screen.getByText('失敗')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '立即重算最近 3 小時' }))
    await waitFor(() => expect(mockedTrigger).toHaveBeenCalledTimes(1))
    expect(mockedRuns).toHaveBeenCalledTimes(2)
  })

  // 未設定 DSN 時只能存設定，排程不會執行，所以不顯示執行紀錄。
  it('hides runs when SLOW_QUERY_DSN is not configured', async () => {
    mockedGet.mockResolvedValue({ enabled: false, rollup_enabled: false })
    renderPage()
    expect(await screen.findByText(/未設定 SLOW_QUERY_DSN/)).toBeInTheDocument()
    expect(mockedRuns).not.toHaveBeenCalled()
  })

  // 只有 settings.read + slow_query.read 時可看紀錄，但不能改設定或手動重算。
  it('is read-only without settings.write and slow_query.write', async () => {
    permissions.current = ['settings.read', 'slow_query.read']
    mockedGet.mockResolvedValue({ enabled: true, rollup_enabled: true })
    renderPage()
    expect(await screen.findByText('INSERT command denied')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '立即重算最近 3 小時' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '儲存設定' })).not.toBeInTheDocument()
    expect(screen.getByRole('switch', { name: '啟用每小時彙總' })).toBeDisabled()
  })
})
