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
  previewSlowQueryDigest: vi.fn(),
  sendSlowQueryDigest: vi.fn(),
}))

const permissions = { current: ['settings.read', 'settings.write', 'slow_query.read', 'slow_query.write'] }
vi.mock('@/shared/auth/AuthContext', () => ({
  useAuth: () => ({ user: { permissions: permissions.current } }),
}))

import {
  getSlowQueryJobSettings,
  listSlowQueryJobRuns,
  previewSlowQueryDigest,
  sendSlowQueryDigest,
  triggerSlowQueryRollup,
  updateSlowQueryJobSettings,
} from '@/modules/slow-queries/api'
import type { SlowQueryJobRun, SlowQueryJobSettings } from '@/modules/slow-queries/api'
import { ApiError } from '@/shared/api/client'

const mockedGet = vi.mocked(getSlowQueryJobSettings)
const mockedUpdate = vi.mocked(updateSlowQueryJobSettings)
const mockedRuns = vi.mocked(listSlowQueryJobRuns)
const mockedTrigger = vi.mocked(triggerSlowQueryRollup)
const mockedPreview = vi.mocked(previewSlowQueryDigest)
const mockedSend = vi.mocked(sendSlowQueryDigest)

const baseSettings: SlowQueryJobSettings = {
  enabled: true,
  rollup_enabled: false,
  daily_digest_enabled: false,
  weekly_digest_enabled: false,
  daily_chat_id: '',
  weekly_chat_id: 'oc_weekly',
  excluded_users: ['dbadmin'],
  excluded_clusters: [],
  grafana_datasource_uid: '',
}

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
    mockedGet.mockResolvedValue(baseSettings)
    mockedRuns.mockImplementation(async (jobs): Promise<SlowQueryJobRun[]> => (jobs.includes('rollup')
      ? [{
          id: 3, job: 'rollup', period_key: '2026-11-26T09:10', status: 'failed', triggered_by: 'scheduler',
          started_at: '2026-11-26T09:10:00Z', finished_at: '2026-11-26T09:10:01Z', result: null,
          error_message: 'INSERT command denied',
        }]
      : [{
          id: 1, job: 'daily_digest', period_key: '2026-11-26', status: 'success', triggered_by: 'scheduler',
          started_at: '2026-11-26T02:00:00Z', finished_at: '2026-11-26T02:00:02Z', error_message: null,
          result: { from: '', to: '', chat_id: 'oc_daily', total_count: 53, regressed: 0, new: 5, untriaged: 8, mute_expired: 0, optimizing: 0, known: 3 },
        }]))
  })

  // 排程開關存在 maestro：打開後要送出 rollup_enabled，否則搬遷時無法接手 Lambda 的彙總。
  it('saves the hourly rollup toggle', async () => {
    mockedUpdate.mockResolvedValue({ ...baseSettings, rollup_enabled: true })
    renderPage()
    const toggle = await screen.findByRole('switch', { name: '啟用彙總（每 10 分鐘）' })
    fireEvent.click(toggle)
    fireEvent.click(screen.getByRole('button', { name: '儲存設定' }))
    const { enabled: _enabled, ...input } = baseSettings
    await waitFor(() => expect(mockedUpdate).toHaveBeenCalledWith({ ...input, rollup_enabled: true }))
  })

  // PUT 會整包取代設定：存每日摘要時必須帶上其他欄位，排除清單要轉成陣列，否則 Lambda 搬來的設定會被清掉。
  it('saves digest settings with the full payload', async () => {
    mockedUpdate.mockResolvedValue(baseSettings)
    renderPage()
    fireEvent.click(await screen.findByRole('switch', { name: '啟用每日摘要' }))
    fireEvent.change(screen.getByLabelText('每日摘要群 chat_id'), { target: { value: ' oc_daily ' } })
    fireEvent.change(screen.getByLabelText('排除的 DB 帳號'), { target: { value: 'dbadmin, db_backup_prod,db_readonly_prod' } })
    fireEvent.click(screen.getByRole('button', { name: '儲存設定' }))
    await waitFor(() => expect(mockedUpdate).toHaveBeenCalledWith({
      rollup_enabled: false,
      daily_digest_enabled: true,
      weekly_digest_enabled: false,
      daily_chat_id: 'oc_daily',
      weekly_chat_id: 'oc_weekly',
      excluded_users: ['dbadmin', 'db_backup_prod', 'db_readonly_prod'],
      excluded_clusters: [],
      grafana_datasource_uid: '',
    }))
  })

  // 預覽讓 DBA 在打開排程前先看卡片內容（含收合面板裡的 SQL），且不會發送。
  it('previews a digest as plain text', async () => {
    mockedPreview.mockResolvedValue({
      card: { body: { elements: [
        { tag: 'markdown', content: '**近 7 天**　**總筆數** 42' },
        { tag: 'collapsible_panel', elements: [{ tag: 'markdown', content: 'select * from t' }] },
      ] } },
      result: { from: '', to: '', chat_id: 'oc_weekly', total_count: 42, regressed: 1, new: 0, untriaged: 0, mute_expired: 0, optimizing: 0, known: 0 },
    })
    renderPage()
    fireEvent.click(await screen.findByRole('button', { name: '預覽每週摘要' }))
    expect(await screen.findByText(/select \* from t/)).toBeInTheDocument()
    expect(screen.getByText(/發送至 oc_weekly：總筆數 42，復發 1/)).toBeInTheDocument()
    expect(mockedPreview).toHaveBeenCalledWith('weekly')
    expect(mockedSend).not.toHaveBeenCalled()
  })

  // 本期已發（409）時不能默默重發，確認後才帶 force，避免群裡收到重複卡片。
  it('asks before resending a digest that was already sent this period', async () => {
    mockedSend.mockRejectedValueOnce(new ApiError(409, 'already sent', null)).mockResolvedValueOnce({ run_id: 9 })
    renderPage()
    fireEvent.click(await screen.findByRole('button', { name: '立即發送每日摘要' }))
    fireEvent.click(await screen.findByRole('button', { name: '重發' }))
    await waitFor(() => expect(mockedSend).toHaveBeenLastCalledWith('daily', true))
    expect(mockedSend).toHaveBeenNthCalledWith(1, 'daily', false)
  })

  // 失敗的執行要直接看到錯誤訊息（例如 DSN 帳號缺 INSERT 權限），才知道排程沒有生效。
  it('shows run history with the failure reason and triggers a manual rollup', async () => {
    mockedTrigger.mockResolvedValue({ run_id: 4 })
    renderPage()
    expect(await screen.findByText('INSERT command denied')).toBeInTheDocument()
    expect(screen.getByText('失敗')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '立即重算最近 3 小時' }))
    await waitFor(() => expect(mockedTrigger).toHaveBeenCalledTimes(1))
    expect(mockedRuns).toHaveBeenCalledTimes(4)
  })

  // 彙總每 10 分鐘一筆紀錄：摘要和彙總要分開查、分開列，每日／每週摘要的紀錄才不會被擠掉。
  it('lists digest runs separately from rollup runs', async () => {
    renderPage()
    expect(await screen.findByText(/發送至 oc_daily：總筆數 53/)).toBeInTheDocument()
    expect(screen.getByText('摘要發送紀錄（最近 10 次）')).toBeInTheDocument()
    expect(mockedRuns).toHaveBeenCalledWith(['daily_digest', 'weekly_digest'], 10, expect.anything())
    expect(mockedRuns).toHaveBeenCalledWith(['rollup'], 20, expect.anything())
  })

  // 未設定 DSN 時只能存設定，排程不會執行，所以不顯示執行紀錄。
  it('hides runs when SLOW_QUERY_DSN is not configured', async () => {
    mockedGet.mockResolvedValue({ ...baseSettings, enabled: false })
    renderPage()
    expect(await screen.findByText(/未設定 SLOW_QUERY_DSN/)).toBeInTheDocument()
    expect(mockedRuns).not.toHaveBeenCalled()
  })

  // 只有 settings.read + slow_query.read 時可看紀錄，但不能改設定或手動重算。
  it('is read-only without settings.write and slow_query.write', async () => {
    permissions.current = ['settings.read', 'slow_query.read']
    mockedGet.mockResolvedValue({ ...baseSettings, rollup_enabled: true })
    renderPage()
    expect(await screen.findByText('INSERT command denied')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '立即重算最近 3 小時' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '儲存設定' })).not.toBeInTheDocument()
    expect(screen.getByRole('switch', { name: '啟用彙總（每 10 分鐘）' })).toBeDisabled()
    expect(screen.getByRole('button', { name: '預覽每日摘要' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '立即發送每日摘要' })).not.toBeInTheDocument()
  })
})
