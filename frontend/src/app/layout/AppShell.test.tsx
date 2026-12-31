import { lazy } from 'react'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router-dom'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { AppShell } from '@/app/layout/AppShell'
import { LanguageProvider } from '@/shared/i18n/LanguageContext'
import { ThemeProvider } from '@/shared/theme/ThemeContext'
import { ToastProvider } from '@/shared/ui/ToastContext'

vi.mock('@/shared/auth/AuthContext', () => ({
  useAuth: vi.fn(),
}))

vi.mock('@/modules/notifications/api', () => ({
  listNotifications: vi.fn(),
  listNotificationSummary: vi.fn(),
  markNotificationRead: vi.fn(),
  markAllNotificationsRead: vi.fn(),
}))

vi.mock('@/shared/api/client', async () => {
  const actual = await vi.importActual<typeof import('@/shared/api/client')>('@/shared/api/client')
  return {
    ...actual,
    openEventStream: vi.fn(() => () => undefined),
  }
})

vi.mock('@/app/router/routeChunks', () => ({
  preloadRouteChunk: vi.fn(),
}))

import { preloadRouteChunk } from '@/app/router/routeChunks'
import { listNotifications, listNotificationSummary, markAllNotificationsRead, markNotificationRead } from '@/modules/notifications/api'
import { openEventStream } from '@/shared/api/client'
import { useAuth } from '@/shared/auth/AuthContext'

const mockedUseAuth = vi.mocked(useAuth)
const mockedListNotifications = vi.mocked(listNotifications)
const mockedListNotificationSummary = vi.mocked(listNotificationSummary)
const mockedMarkNotificationRead = vi.mocked(markNotificationRead)
const mockedMarkAllNotificationsRead = vi.mocked(markAllNotificationsRead)
const mockedOpenEventStream = vi.mocked(openEventStream)
const storage = new Map<string, string>()
// A routed page whose code never finishes downloading.
const PendingPage = lazy(() => new Promise<never>(() => undefined))

function createShell(initialEntry = '/tickets') {
  return (
    <MemoryRouter initialEntries={[initialEntry]}>
      <LanguageProvider>
        <ThemeProvider>
          <ToastProvider>
            <Routes>
              <Route element={<AppShell />}>
            <Route path="/tickets" element={<div>tickets page<input aria-label="draft" defaultValue="preserved" /></div>} />
            <Route path="/tickets/new" element={<div>new ticket page</div>} />
            <Route path="/audit-logs/pending" element={<PendingPage />} />
            <Route path="/tickets/change-plans/new" element={<div>new change plan page</div>} />
            <Route path="/tickets/:id" element={<div>ticket detail page</div>} />
            <Route path="/tickets/change-plans" element={<div>change plans page</div>} />
            <Route path="/tickets/change-plans/:id" element={<div>change plan detail page</div>} />
            <Route path="/sql-editor" element={<div>sql editor page</div>} />
            <Route path="/scheduled-sql-reports" element={<div>scheduled reports page</div>} />
            <Route path="/dba-tools/binlog-export" element={<div>binlog export page</div>} />
            <Route path="/dba-tools/table-schemas" element={<div>table schemas page</div>} />
            <Route path="/users" element={<div>users page</div>} />
            <Route path="/users/groups" element={<div>auth groups page</div>} />
            <Route path="/users/resources" element={<div>resources page</div>} />
            <Route path="/users/query-access" element={<div>query access page</div>} />
            <Route path="/db-connections" element={<div>db connections page</div>} />
            <Route path="/db-metadata/inventory" element={<div>inventory page</div>} />
            <Route path="/db-metadata/objects" element={<div>objects page</div>} />
            <Route path="/masking-rules" element={<div>masking rules page</div>} />
            <Route path="/sql-review-rules/mysql" element={<div>sql review page</div>} />
            <Route path="/audit-logs" element={<div>audit logs page</div>} />
            <Route path="/settings" element={<div>settings page</div>} />
            <Route path="/settings/workflow" element={<div>workflow settings page</div>} />
            <Route path="/settings/scans" element={<div>scan settings page</div>} />
            <Route path="/settings/query-execution" element={<div>query execution settings page</div>} />
            <Route path="/settings/integrations" element={<div>integration settings page</div>} />
              </Route>
            </Routes>
          </ToastProvider>
        </ThemeProvider>
      </LanguageProvider>
    </MemoryRouter>
  )
}

function renderShell(initialEntry = '/tickets') {
  return render(createShell(initialEntry))
}

describe('AppShell notifications', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    storage.clear()
    Object.defineProperty(window, 'localStorage', {
      value: {
        getItem: (key: string) => storage.get(key) ?? null,
        setItem: (key: string, value: string) => {
          storage.set(key, value)
        },
        removeItem: (key: string) => {
          storage.delete(key)
        },
        clear: () => {
          storage.clear()
        },
      },
      configurable: true,
    })
    window.localStorage.removeItem('dbre-maestro.sidebarCollapsed')
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: {
        id: 1,
        username: 'reviewer',
        authGroups: ['reviewer'],
        authGroupDetails: [],
        permissions: ['tickets.review'],
        dbConnectionIds: [],
        protected: false,
        isActive: true,
      },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedListNotifications.mockResolvedValue({
      notifications: [
        {
          id: 101,
          user_id: 1,
          type: 'ticket_pending_review',
          title: '工單待審批',
          body: '工單 T-101 等待審核',
          resource_type: 'ticket',
          resource_id: 101,
          resource_ref: 'T-101',
          is_read: false,
          created_at: new Date().toISOString(),
        },
      ],
      total: 1,
      unread: 1,
      limit: 8,
      offset: 0,
    })
    mockedListNotificationSummary.mockResolvedValue({
      pending: 2,
      review_required: 1,
      execution_required: 3,
    })
    mockedMarkNotificationRead.mockResolvedValue(undefined)
    mockedMarkAllNotificationsRead.mockResolvedValue(undefined)
    mockedOpenEventStream.mockReturnValue(() => undefined)
  })

  it('user 從 null 變成 authenticated 時會安全掛載 shell', async () => {
    const authenticated = mockedUseAuth()
    mockedUseAuth.mockReturnValue({
      ...authenticated,
      status: 'anonymous',
      isAuthenticated: false,
      user: null,
      accessToken: null,
    })

    const view = renderShell()
    expect(screen.queryByText('tickets page')).not.toBeInTheDocument()
    expect(mockedListNotifications).not.toHaveBeenCalled()

    mockedUseAuth.mockReturnValue(authenticated)
    view.rerender(createShell())

    expect(await screen.findByText('tickets page')).toBeInTheDocument()
    await waitFor(() => expect(mockedListNotifications).toHaveBeenCalled())
  })

  // The account lives in one place, the menu at the top right (username, sign-in method, groups, sessions,
  // sign out). The sidebar used to repeat the username, groups and a sign-out button at its bottom.
  it('側邊欄不重複顯示帳號與登出，登出在右上角的帳號選單', async () => {
    const { container } = renderShell()
    await waitFor(() => expect(mockedListNotifications).toHaveBeenCalled())

    const sidebar = container.querySelector('aside') as HTMLElement
    expect(sidebar).not.toBeNull()
    expect(within(sidebar).queryByTitle('Sign out')).not.toBeInTheDocument()
    expect(within(sidebar).queryByRole('button', { name: /sign out/i })).not.toBeInTheDocument()
    // The mobile header keeps its own button; the desktop one is inside the account menu.
    expect(screen.getAllByRole('button', { name: /sign out/i }).length).toBeGreaterThan(0)
  })

  it('會顯示鈴鐺待辦總數並可展開通知下拉', async () => {
    renderShell()

    await waitFor(() => expect(mockedListNotifications).toHaveBeenCalled())
    expect(screen.getByLabelText(/Notifications/)).toBeInTheDocument()
    expect(screen.getByLabelText(/6 pending actions/)).toBeInTheDocument()

    fireEvent.click(screen.getByLabelText(/Notifications/))

    expect(screen.getByText('Notifications')).toBeInTheDocument()
    expect(screen.getByText('Pending')).toBeInTheDocument()
    expect(screen.getByText('Review')).toBeInTheDocument()
    expect(screen.getByText('Execute')).toBeInTheDocument()
    expect(screen.getByText('T-101')).toBeInTheDocument()
    expect(screen.getByText('Pending review')).toBeInTheDocument()
  })

  it('可切換顯示模式並持久化選擇', async () => {
    renderShell()

    await waitFor(() => expect(mockedListNotifications).toHaveBeenCalled())
    fireEvent.click(screen.getByRole('button', { name: 'Theme: System' }))
    fireEvent.click(screen.getByRole('button', { name: 'Dark Theme' }))

    expect(document.documentElement).toHaveClass('dark')
    expect(window.localStorage.getItem('dbre-theme-mode')).toBe('dark')
    expect(screen.getByRole('button', { name: 'Theme: Dark' })).toBeInTheDocument()
  })

  it('可獨立切換並持久化色彩主題', async () => {
    renderShell()

    await waitFor(() => expect(mockedListNotifications).toHaveBeenCalled())
    fireEvent.click(screen.getByRole('button', { name: 'Color theme: Default' }))
    fireEvent.click(screen.getByRole('button', { name: 'Ocean Color theme' }))

    expect(document.documentElement).toHaveAttribute('data-theme', 'ocean')
    expect(window.localStorage.getItem('dbre-theme-preset')).toBe('ocean')
    expect(window.localStorage.getItem('dbre-theme-mode')).toBeNull()
    expect(screen.getByRole('button', { name: 'Color theme: Ocean' })).toBeInTheDocument()
  })

  it('切換語言不會刷新頁面、重建通知連線或清除 Outlet 狀態', async () => {
    renderShell('/tickets')

    await waitFor(() => expect(mockedListNotifications).toHaveBeenCalledTimes(1))
    const draft = screen.getByRole('textbox', { name: 'draft' })
    fireEvent.change(draft, { target: { value: 'unsaved value' } })

    fireEvent.click(screen.getByRole('button', { name: 'Language: en' }))
    fireEvent.click(screen.getByRole('button', { name: '繁體中文' }))

    expect(screen.getAllByText('儀表板').length).toBeGreaterThan(0)
    expect(document.documentElement).toHaveAttribute('lang', 'zh-TW')
    expect(screen.getByRole('textbox', { name: 'draft' })).toHaveValue('unsaved value')
    expect(screen.getByText('tickets page')).toBeInTheDocument()
    fireEvent.click(screen.getByLabelText(/通知/))
    expect(screen.getByText('T-101')).toBeInTheDocument()
    expect(screen.getByText('等待審批')).toBeInTheDocument()
    expect(screen.getByText('剛剛')).toBeInTheDocument()
    expect(window.localStorage.getItem('dbre-language')).toBe('zh-TW')
    expect(mockedListNotifications).toHaveBeenCalledTimes(1)
    expect(mockedOpenEventStream).toHaveBeenCalledTimes(1)
  })

  it('可將全部通知標示已讀', async () => {
    renderShell()

    await waitFor(() => expect(mockedListNotifications).toHaveBeenCalled())
    fireEvent.click(screen.getByLabelText(/Notifications/))
    fireEvent.click(screen.getByText('Mark all read'))

    await waitFor(() => expect(mockedMarkAllNotificationsRead).toHaveBeenCalled())
  })

  it('ticket.updated realtime event 會刷新待辦計數', async () => {
    let onEvent: Parameters<typeof openEventStream>[1]['onEvent'] | undefined
    mockedOpenEventStream.mockImplementation((_path, callbacks) => {
      onEvent = callbacks.onEvent
      return () => undefined
    })
    mockedListNotificationSummary
      .mockResolvedValueOnce({ pending: 0, review_required: 1, execution_required: 0 })
      .mockResolvedValueOnce({ pending: 0, review_required: 0, execution_required: 2 })

    renderShell()

    await waitFor(() => expect(mockedListNotificationSummary).toHaveBeenCalledTimes(1))
    expect(screen.getByLabelText(/1 pending actions/)).toBeInTheDocument()

    onEvent?.({ event: 'ticket.updated', data: { ticket_id: 101, status: 'pending_execution' } })

    await waitFor(() => expect(mockedListNotificationSummary).toHaveBeenCalledTimes(2))
    expect(screen.getByLabelText(/2 pending actions/)).toBeInTheDocument()
    fireEvent.click(screen.getByLabelText(/Notifications/))

    expect(screen.getByText('Review')).toBeInTheDocument()
    expect(screen.getByText('Execute')).toBeInTheDocument()
    expect(mockedListNotifications).toHaveBeenCalledTimes(1)
  })

  it('有子項目的主導航會自動展開目前所在頁面', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: {
        id: 1,
        username: 'dba',
        authGroups: ['dba'],
        authGroupDetails: [],
        permissions: ['tickets.read', 'tickets.apply', 'db_metadata.read'],
        dbConnectionIds: [],
        protected: false,
        isActive: true,
      },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })

    renderShell('/db-metadata/objects')

    await waitFor(() => expect(mockedListNotifications).toHaveBeenCalled())
    expect(screen.getByRole('button', { name: /DB Metadata/i })).toHaveAttribute('aria-expanded', 'true')
    expect(screen.getAllByText('Governance').length).toBeGreaterThan(0)
    expect(screen.getAllByText('DB Metadata').length).toBeGreaterThan(0)
    expect(screen.getAllByText('Objects').length).toBeGreaterThan(0)
    expect(screen.getByText('Inventory')).toBeInTheDocument()
  })

  it('Settings 子路由會自動展開並顯示目前子頁', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: {
        id: 1,
        username: 'admin',
        authGroups: ['admin'],
        authGroupDetails: [],
        permissions: ['settings.read'],
        dbConnectionIds: [],
        protected: false,
        isActive: true,
      },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })

    renderShell('/settings/scans')

    await waitFor(() => expect(mockedListNotifications).toHaveBeenCalled())
    expect(screen.getByRole('button', { name: 'Settings' })).toHaveAttribute('aria-expanded', 'true')
    expect(screen.getAllByText('Settings').length).toBeGreaterThan(0)
    expect(screen.getAllByText('Scans').length).toBeGreaterThan(0)
  })

  it('可手動展開與收合子導航', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: {
        id: 1,
        username: 'operator',
        authGroups: ['operator'],
        authGroupDetails: [],
        permissions: ['tickets.read', 'tickets.apply'],
        dbConnectionIds: [],
        protected: false,
        isActive: true,
      },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })

    renderShell('/tickets')

    await waitFor(() => expect(mockedListNotifications).toHaveBeenCalled())
    expect(screen.getAllByText('Workbench').length).toBeGreaterThan(0)
    const ticketsToggle = screen.getByRole('button', { name: 'Tickets' })
    expect(ticketsToggle).toHaveAttribute('aria-expanded', 'true')
    expect(screen.getByText('New Single Ticket')).toBeInTheDocument()
    expect(screen.getByText('All Change Plans')).toBeInTheDocument()
    expect(screen.getByText('New Change Plan')).toBeInTheDocument()

    fireEvent.click(ticketsToggle)
    expect(ticketsToggle).toHaveAttribute('aria-expanded', 'false')

    fireEvent.click(ticketsToggle)
    expect(ticketsToggle).toHaveAttribute('aria-expanded', 'true')
  })

  it('Table Schemas 導航只對具有 read permission 的使用者顯示', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: {
        id: 1,
        username: 'dba',
        authGroups: ['dba'],
        authGroupDetails: [],
        permissions: ['table_schemas.read'],
        dbConnectionIds: [],
        protected: false,
        isActive: true,
      },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })

    const view = renderShell('/dba-tools/table-schemas')
    await waitFor(() => expect(mockedListNotifications).toHaveBeenCalled())
    expect(screen.getAllByRole('link', { name: 'Table Schemas' }).length).toBeGreaterThan(0)

    view.unmount()
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: {
        id: 2,
        username: 'reader',
        authGroups: ['reader'],
        authGroupDetails: [],
        permissions: ['tickets.read'],
        dbConnectionIds: [],
        protected: false,
        isActive: true,
      },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })

    renderShell('/tickets')
    expect(screen.queryAllByRole('link', { name: 'Table Schemas' })).toHaveLength(0)
  })

  // The trail is built from the sidebar, which has no item for one ticket: a ticket page said "Tickets / All
  // Tickets" and every ticket tab in the browser was titled "All Tickets". The number ends the trail and
  // names the tab; the list pages themselves are unchanged.
  describe('detail page trail', () => {
    beforeEach(() => {
      mockedUseAuth.mockReturnValue({
        status: 'authenticated',
        isAuthenticated: true,
        user: { id: 1, username: 'operator', authGroups: ['operator'], authGroupDetails: [], permissions: ['tickets.read', 'tickets.apply'], dbConnectionIds: [], protected: false, isActive: true },
        accessToken: 'token',
        login: vi.fn(),
        logout: vi.fn(),
        clearAuth: vi.fn(),
      })
    })

    it.each([
      { path: '/tickets/TK-20261229-000000000-ABC123', list: 'All Tickets', number: 'TK-20261229-000000000-ABC123' },
      { path: '/tickets/change-plans/CP-20261229-000000000-abc123', list: 'All Change Plans', number: 'CP-20261229-000000000-abc123' },
    ])('$path ends with the record number, which also names the tab', async ({ path, list, number }) => {
      renderShell(path)
      await waitFor(() => expect(document.title).toBe(`${number} · DBRE Maestro`))
      const trail = screen.getByText(number).parentElement?.parentElement as HTMLElement
      expect(within(trail).getByText(list)).toBeInTheDocument()
    })

    // The detail pages have no "back to list" button of their own: the list step of the trail is the way back.
    it.each([
      { path: '/tickets/TK-20261229-000000000-ABC123', list: 'All Tickets', to: '/tickets' },
      { path: '/tickets/change-plans/CP-20261229-000000000-abc123', list: 'All Change Plans', to: '/tickets/change-plans' },
    ])('$path links its list step back to the list', async ({ path, list, to }) => {
      renderShell(path)
      const trail = (await screen.findByText(path.split('/').pop() as string)).parentElement?.parentElement as HTMLElement
      expect(within(trail).getByRole('link', { name: list })).toHaveAttribute('href', to)
    })

    it('a list page has no link in its trail', async () => {
      renderShell('/tickets')
      await waitFor(() => expect(document.title).toBe('All Tickets · DBRE Maestro'))
      const trail = screen.getByText('DBRE Maestro', { selector: 'span' }).parentElement?.parentElement as HTMLElement
      expect(within(trail).queryByRole('link')).not.toBeInTheDocument()
    })

    it.each([
      { path: '/tickets', title: 'All Tickets' },
      { path: '/tickets/change-plans', title: 'All Change Plans' },
    ])('$path, a list, gets no extra step', async ({ path, title }) => {
      renderShell(path)
      await waitFor(() => expect(document.title).toBe(`${title} · DBRE Maestro`))
    })
  })

  it('tickets breadcrumb 會顯示頁面說明 popover', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: {
        id: 1,
        username: 'operator',
        authGroups: ['operator'],
        authGroupDetails: [],
        permissions: ['tickets.read', 'tickets.apply'],
        dbConnectionIds: [],
        protected: false,
        isActive: true,
      },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })

    renderShell('/tickets')

    await waitFor(() => expect(mockedListNotifications).toHaveBeenCalled())
    fireEvent.click(screen.getByRole('button', { name: 'Show All Tickets Guide' }))

    expect(screen.getByText('All Tickets Guide')).toBeInTheDocument()
    expect(screen.getByText(/Description is hidden by default/)).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Language: en' }))
    fireEvent.click(screen.getByRole('button', { name: '繁體中文' }))

    expect(screen.getByRole('button', { name: '顯示所有工單說明' })).toHaveAttribute('aria-expanded', 'true')
    expect(screen.getByText('所有工單說明')).toBeInTheDocument()
    expect(screen.getByText('此工作區的快速說明。')).toBeInTheDocument()
    expect(screen.getByText(/描述預設隱藏/)).toBeInTheDocument()
  })

  it('sql editor breadcrumb 會顯示頁面說明 popover', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: {
        id: 1,
        username: 'developer',
        authGroups: ['developer'],
        authGroupDetails: [],
        permissions: ['sql_editor.read'],
        dbConnectionIds: [],
        protected: false,
        isActive: true,
      },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })

    renderShell('/sql-editor')

    await waitFor(() => expect(mockedListNotifications).toHaveBeenCalled())
    fireEvent.click(screen.getByRole('button', { name: 'Show SQL Editor Guide' }))

    expect(screen.getByText('SQL Editor Guide')).toBeInTheDocument()
    expect(screen.getByText(/Select a DB connection/)).toBeInTheDocument()
  })

  it('new change plan breadcrumb 會在頁面說明中顯示執行順序限制', async () => {
    renderShell('/tickets/change-plans/new')

    await waitFor(() => expect(mockedListNotifications).toHaveBeenCalled())
    expect(screen.getByText('Beta')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Show New Change Plan Guide' }))

    expect(screen.getByText(/Change Plans may still encounter unknown Review or execution errors/)).toBeInTheDocument()
    expect(screen.getByText('SQL blocks execute from top to bottom. Confirm the order before preview; the generated Stage Plan is read-only.')).toBeInTheDocument()
  })

  it('all change plans breadcrumb 會在問號旁顯示 Beta 並在說明中顯示風險', async () => {
    renderShell('/tickets/change-plans')

    await waitFor(() => expect(mockedListNotifications).toHaveBeenCalled())
    expect(screen.getByText('Beta')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Show All Change Plans Guide' }))

    expect(screen.getByText(/Change Plans may still encounter unknown Review or execution errors/)).toBeInTheDocument()
  })

  it('binlog export breadcrumb 會顯示頁面說明 popover', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: {
        id: 1,
        username: 'dba',
        authGroups: ['dba'],
        authGroupDetails: [],
        permissions: ['binlog_exports.read', 'binlog_exports.execute'],
        dbConnectionIds: [],
        protected: false,
        isActive: true,
      },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })

    renderShell('/dba-tools/binlog-export')

    await waitFor(() => expect(mockedListNotifications).toHaveBeenCalled())
    fireEvent.click(screen.getByRole('button', { name: 'Show Binlog Export Guide' }))

    expect(screen.getByText('Binlog Export Guide')).toBeInTheDocument()
    expect(screen.getByText(/Limit the export to a database and tables/)).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Language: en' }))
    fireEvent.click(screen.getByRole('button', { name: '繁體中文' }))
    expect(screen.getByText(/請盡可能限制匯出的資料庫及資料表/)).toBeInTheDocument()
  })

  it('db connections 頁面說明可切換繁體中文內容', async () => {
    const auth = mockedUseAuth()
    mockedUseAuth.mockReturnValue({
      ...auth,
      user: { ...auth.user!, permissions: ['db_connections.read'] },
    })
    renderShell('/db-connections')

    fireEvent.click(await screen.findByRole('button', { name: 'Show DB Connections Guide' }))
    fireEvent.click(screen.getByRole('button', { name: 'Language: en' }))
    fireEvent.click(screen.getByRole('button', { name: '繁體中文' }))

    expect(screen.getByText(/SQL Editor 與 metadata 瀏覽使用 readonly credential/)).toBeInTheDocument()
  })

  it('platform settings 頁面說明可切換繁體中文內容', async () => {
    const auth = mockedUseAuth()
    mockedUseAuth.mockReturnValue({
      ...auth,
      user: { ...auth.user!, permissions: ['settings.read'] },
    })
    renderShell('/settings/workflow')

    fireEvent.click(await screen.findByRole('button', { name: 'Show Platform Settings Guide' }))
    fireEvent.click(screen.getByRole('button', { name: 'Language: en' }))
    fireEvent.click(screen.getByRole('button', { name: '繁體中文' }))

    expect(screen.getByText(/AWS 存取仍依賴 runtime IAM role/)).toBeInTheDocument()
  })

  it('桌面側欄可以收合成 icon rail 並再展開', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: {
        id: 1,
        username: 'operator',
        authGroups: ['operator'],
        authGroupDetails: [],
        permissions: ['tickets.read', 'tickets.apply', 'sql_editor.read'],
        dbConnectionIds: [],
        protected: false,
        isActive: true,
      },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })

    renderShell('/tickets')

    await waitFor(() => expect(mockedListNotifications).toHaveBeenCalled())
    const sidebarSubtitle = screen.getByText('Operations Control Plane')
    expect(sidebarSubtitle).toBeInTheDocument()
    expect(sidebarSubtitle.closest('aside')).toHaveClass('bg-panel', 'dark:bg-sidebar')

    fireEvent.click(screen.getByRole('button', { name: 'Collapse sidebar' }))

    expect(screen.getByRole('button', { name: 'Expand sidebar' })).toBeInTheDocument()
    expect(sidebarSubtitle.parentElement).toHaveClass('opacity-0')
    expect(sidebarSubtitle.parentElement).toHaveClass('max-w-0')
    expect(window.localStorage.getItem('dbre-maestro.sidebarCollapsed')).toBe('true')

    fireEvent.click(screen.getByRole('button', { name: 'Expand sidebar' }))

    expect(screen.getByRole('button', { name: 'Collapse sidebar' })).toBeInTheDocument()
    expect(sidebarSubtitle.parentElement).toHaveClass('opacity-100')
  })

  it.each([
    { path: '/users/groups', label: 'Auth Groups' },
    { path: '/users/resources', label: 'Resources' },
    { path: '/users/query-access', label: 'Query Access' },
  ])('$path 會展開 Users 導航並顯示 $label breadcrumb', async ({ path, label }) => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: {
        id: 1,
        username: 'admin',
        authGroups: ['admin'],
        authGroupDetails: [],
        permissions: ['users.read'],
        dbConnectionIds: [],
        protected: false,
        isActive: true,
      },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })

    renderShell(path)

    await waitFor(() => expect(mockedListNotifications).toHaveBeenCalled())
    expect(screen.getByRole('button', { name: /Users/i })).toHaveAttribute('aria-expanded', 'true')
    expect(screen.getAllByText('Governance').length).toBeGreaterThan(0)
    expect(screen.getAllByText(label).length).toBeGreaterThan(0)
  })

  it.each([
    { path: '/tickets', read: 'tickets.read', label: 'Tickets' },
    { path: '/tickets/TK-1', read: 'tickets.read', label: 'Tickets' },
    { path: '/sql-editor', read: 'sql_editor.read', label: 'SQL Editor' },
    { path: '/scheduled-sql-reports', read: 'scheduled_sql_reports.read', label: 'Scheduled Reports' },
    { path: '/dba-tools/binlog-export', read: 'binlog_exports.read', label: 'Binlog Export' },
    { path: '/dba-tools/table-schemas', read: 'table_schemas.read', label: 'Table Schemas' },
    { path: '/users', read: 'users.read', label: 'Users' },
    { path: '/users/groups', read: 'users.read', label: 'Auth Groups' },
    { path: '/db-connections', read: 'db_connections.read', label: 'DB Connections' },
    { path: '/masking-rules', read: 'masking_rules.read', label: 'Masking Rules' },
    { path: '/sql-review-rules/mysql', read: 'sql_review.read', label: 'SQL Review' },
    { path: '/audit-logs', read: 'audit_logs.read', label: 'Audit Logs' },
    { path: '/settings', read: 'settings.read', label: 'Settings' },
  ])('$label 只有讀取權限時在標題列顯示唯讀提示', async ({ path, read, label }) => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: {
        id: 1,
        username: 'reviewer',
        authGroups: ['reviewer'],
        authGroupDetails: [],
        permissions: [read],
        dbConnectionIds: [],
        protected: false,
        isActive: true,
      },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })

    renderShell(path)

    await waitFor(() => expect(mockedListNotifications).toHaveBeenCalled())
    expect(screen.getAllByText(label).length).toBeGreaterThan(0)
    expect(screen.getByText('Read-only mode')).toBeInTheDocument()
  })

  it('Governance 有寫入權限時不顯示唯讀提示', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: {
        id: 1,
        username: 'dba',
        authGroups: ['dba'],
        authGroupDetails: [],
        permissions: ['sql_review.read', 'sql_review.write'],
        dbConnectionIds: [],
        protected: false,
        isActive: true,
      },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })

    renderShell('/sql-review-rules/mysql')

    await waitFor(() => expect(mockedListNotifications).toHaveBeenCalled())
    expect(screen.queryByText('Read-only mode')).not.toBeInTheDocument()
  })

  function mockUserWithPermissions(permissions: string[]) {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: {
        id: 1,
        username: 'dba',
        authGroups: ['dba'],
        authGroupDetails: [],
        permissions,
        dbConnectionIds: [],
        protected: false,
        isActive: true,
      },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
  }

  // While a page's code downloads only the content area may wait. If the
  // suspense boundary moves back outside the shell, the sidebar and header
  // vanish on every first visit to a page.
  it('頁面程式還在下載時外殼保留，只有內容區顯示載入骨架', async () => {
    mockUserWithPermissions(['tickets.read', 'sql_editor.read'])

    renderShell('/audit-logs/pending')

    await waitFor(() => expect(screen.getByRole('status')).toBeInTheDocument())
    expect(screen.getAllByRole('link', { name: /SQL Editor/i }).length).toBeGreaterThan(0)
  })

  // Hovering a sidebar item is the earliest signal of where the user is going;
  // starting the download there is what makes the first click feel instant.
  it('滑鼠移到側邊欄項目時預先下載該頁程式', async () => {
    mockUserWithPermissions(['tickets.read', 'sql_editor.read'])

    renderShell('/tickets')
    await waitFor(() => expect(mockedListNotifications).toHaveBeenCalled())

    fireEvent.mouseEnter(screen.getAllByRole('link', { name: /SQL Editor/i })[0])

    expect(vi.mocked(preloadRouteChunk)).toHaveBeenCalledWith('/sql-editor')
  })

  // Every tab used to be titled "DBRE Maestro", so several open tabs could not
  // be told apart. The tab is named after the page the shell is showing.
  it('瀏覽器分頁標題跟著目前頁面', async () => {
    mockUserWithPermissions(['tickets.read', 'sql_editor.read'])

    const view = renderShell('/sql-editor')
    await waitFor(() => expect(document.title).toBe('SQL Editor · DBRE Maestro'))

    view.unmount()
    expect(document.title).toBe('DBRE Maestro')
  })

  // Pages no longer print their own title and description; the shell's "?"
  // help is the only place a page is explained, so a page without an entry
  // has no explanation at all.
  it('原本沒有說明的頁面現在都有「?」說明', async () => {
    mockUserWithPermissions(['tickets.read', 'table_schemas.read'])

    renderShell('/dba-tools/table-schemas')

    expect(await screen.findByRole('button', { name: /Table Schemas Guide/ })).toBeInTheDocument()
  })
})
