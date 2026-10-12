import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router-dom'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { SetupWizard } from './SetupWizard'
import { getSetupStatus } from '@/shared/setup/api'
import { DEFAULT_LOCALE, i18n } from '@/shared/i18n/i18n'

vi.mock('@/shared/setup/api', () => ({ getSetupStatus: vi.fn() }))
const mockedGetSetupStatus = vi.mocked(getSetupStatus)

function renderWizard() {
  return render(
    <MemoryRouter initialEntries={['/setup']}>
      <Routes>
        <Route path="/setup" element={<SetupWizard />} />
        <Route path="/login" element={<div>Login destination</div>} />
      </Routes>
    </MemoryRouter>,
  )
}

describe('SetupWizard', () => {
  beforeEach(async () => {
    await i18n.changeLanguage(DEFAULT_LOCALE)
    vi.clearAllMocks()
    vi.unstubAllGlobals()
  })

  it('平台已完成設定時導向登入頁', async () => {
    mockedGetSetupStatus.mockResolvedValue({ setup_completed: true })
    renderWizard()
    expect(await screen.findByText('Login destination')).toBeInTheDocument()
  })

  it('阻擋無效表單，並顯示欄位驗證訊息', async () => {
    mockedGetSetupStatus.mockResolvedValue({ setup_completed: false })
    renderWizard()
    fireEvent.click(await screen.findByRole('button', { name: /Get started/ }))
    fireEvent.click(screen.getByRole('button', { name: /Create account/ }))
    expect(screen.getByText('Username is required')).toBeInTheDocument()
    expect(screen.getByText('Email is required')).toBeInTheDocument()
  })

  it('建立 admin 成功後顯示完成頁面', async () => {
    mockedGetSetupStatus.mockResolvedValue({ setup_completed: false })
    const fetchMock = vi.fn(async () => new Response('{}', { status: 201 }))
    vi.stubGlobal('fetch', fetchMock)
    renderWizard()
    fireEvent.click(await screen.findByRole('button', { name: /Get started/ }))
    fireEvent.change(screen.getByPlaceholderText('e.g. admin'), { target: { value: 'admin' } })
    fireEvent.change(screen.getByPlaceholderText('you@company.com'), { target: { value: 'admin@example.com' } })
    fireEvent.change(screen.getByPlaceholderText('Min. 8 chars with upper, lower & number'), { target: { value: 'Admin1234' } })
    fireEvent.change(screen.getByPlaceholderText('Re-enter your password'), { target: { value: 'Admin1234' } })
    fireEvent.click(screen.getByRole('button', { name: /Create account/ }))

    expect(await screen.findByText('Setup complete!')).toBeInTheDocument()
    await waitFor(() => expect(fetchMock).toHaveBeenCalledWith('/api/setup', expect.objectContaining({ method: 'POST' })))
  })

  it('建立 admin API 失敗時停留在表單並顯示錯誤', async () => {
    mockedGetSetupStatus.mockResolvedValue({ setup_completed: false })
    vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify({ error: 'Username already exists' }), { status: 400 })))
    renderWizard()
    fireEvent.click(await screen.findByRole('button', { name: /Get started/ }))
    fireEvent.change(screen.getByPlaceholderText('e.g. admin'), { target: { value: 'admin' } })
    fireEvent.change(screen.getByPlaceholderText('you@company.com'), { target: { value: 'admin@example.com' } })
    fireEvent.change(screen.getByPlaceholderText('Min. 8 chars with upper, lower & number'), { target: { value: 'Admin1234' } })
    fireEvent.change(screen.getByPlaceholderText('Re-enter your password'), { target: { value: 'Admin1234' } })
    fireEvent.click(screen.getByRole('button', { name: /Create account/ }))
    expect(await screen.findByText('Username already exists')).toBeInTheDocument()
    expect(screen.queryByText('Setup complete!')).not.toBeInTheDocument()
  })

  it('繁中介面建立 admin 時保持原始帳號 payload', async () => {
    await i18n.changeLanguage('zh-TW')
    mockedGetSetupStatus.mockResolvedValue({ setup_completed: false })
    const fetchMock = vi.fn(async () => new Response('{}', { status: 201 }))
    vi.stubGlobal('fetch', fetchMock)
    renderWizard()

    fireEvent.click(await screen.findByRole('button', { name: /開始設定/ }))
    fireEvent.change(screen.getByPlaceholderText('例如 admin'), { target: { value: 'admin_tw' } })
    fireEvent.change(screen.getByPlaceholderText('you@company.com'), { target: { value: 'admin@example.com' } })
    fireEvent.change(screen.getByPlaceholderText('至少 8 字元，包含大小寫字母與數字'), { target: { value: 'Admin1234' } })
    fireEvent.change(screen.getByPlaceholderText('再次輸入密碼'), { target: { value: 'Admin1234' } })
    fireEvent.click(screen.getByRole('button', { name: /建立帳號/ }))

    await waitFor(() => expect(fetchMock).toHaveBeenCalledWith('/api/setup', expect.objectContaining({
      method: 'POST',
      body: JSON.stringify({ username: 'admin_tw', email: 'admin@example.com', password: 'Admin1234' }),
    })))
    expect(await screen.findByText('設定完成！')).toBeInTheDocument()
  })
})
