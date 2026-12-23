import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { UsersPage } from '@/modules/users/pages/UsersPage'
import { DEFAULT_LOCALE, i18n } from '@/shared/i18n/i18n'
import { ToastProvider } from '@/shared/ui/ToastContext'

const authMock = vi.hoisted(() => ({
  currentUser: {
    id: 99,
    username: 'testdba',
    authGroups: ['dba'],
    authGroupDetails: [{ id: 3, group_key: 'dba', name: 'DBA', is_system: true, is_protected: false }],
    permissions: ['users.read', 'users.write'],
    dbConnectionIds: [],
    protected: false,
    isActive: true,
  },
}))

vi.mock('@/shared/auth/AuthContext', () => ({
  useAuth: () => ({
    user: authMock.currentUser,
  }),
}))

vi.mock('@/modules/users/api', () => ({
  listUsers: vi.fn(),
  getUser: vi.fn(),
  createUser: vi.fn(),
  patchUser: vi.fn(),
  deleteUser: vi.fn(),
  listUserDBConnections: vi.fn(),
  listUserSessions: vi.fn(),
  revokeUserSession: vi.fn(),
  revokeUserSessions: vi.fn(),
  resetUserMFA: vi.fn(),
  listQueryAccessRules: vi.fn(),
  createQueryAccessRule: vi.fn(),
  revokeQueryAccessRule: vi.fn(),
}))

vi.mock('@/modules/db-connections/api', () => ({
  getDBConnectionBindingsBatch: vi.fn(),
}))

vi.mock('@/modules/auth-groups/api', () => ({
  listAuthGroups: vi.fn(),
  getAuthGroup: vi.fn(),
  createAuthGroup: vi.fn(),
  patchAuthGroup: vi.fn(),
  deleteAuthGroup: vi.fn(),
}))

vi.mock('@/modules/sql-editor/api', () => ({
  listMetadata: vi.fn(),
}))

import { createAuthGroup, deleteAuthGroup, getAuthGroup, listAuthGroups, patchAuthGroup } from '@/modules/auth-groups/api'
import { getDBConnectionBindingsBatch } from '@/modules/db-connections/api'
import { listMetadata } from '@/modules/sql-editor/api'
import { createQueryAccessRule, createUser, deleteUser, getUser, listQueryAccessRules, listUserDBConnections, listUserSessions, listUsers, patchUser, resetUserMFA, revokeQueryAccessRule, revokeUserSession, revokeUserSessions } from '@/modules/users/api'

const mockedListUsers = vi.mocked(listUsers)
const mockedGetUser = vi.mocked(getUser)
const mockedCreateUser = vi.mocked(createUser)
const mockedPatchUser = vi.mocked(patchUser)
const mockedDeleteUser = vi.mocked(deleteUser)
const mockedListUserDBConnections = vi.mocked(listUserDBConnections)
const mockedListUserSessions = vi.mocked(listUserSessions)
const mockedRevokeUserSession = vi.mocked(revokeUserSession)
const mockedRevokeUserSessions = vi.mocked(revokeUserSessions)
const mockedResetUserMFA = vi.mocked(resetUserMFA)
const mockedListQueryAccessRules = vi.mocked(listQueryAccessRules)
const mockedCreateQueryAccessRule = vi.mocked(createQueryAccessRule)
const mockedRevokeQueryAccessRule = vi.mocked(revokeQueryAccessRule)
const mockedListAuthGroups = vi.mocked(listAuthGroups)
const mockedGetAuthGroup = vi.mocked(getAuthGroup)
const mockedCreateAuthGroup = vi.mocked(createAuthGroup)
const mockedPatchAuthGroup = vi.mocked(patchAuthGroup)
const mockedGetDBConnectionBindingsBatch = vi.mocked(getDBConnectionBindingsBatch)
const mockedListMetadata = vi.mocked(listMetadata)

function selectOption(label: string, option: string) {
  fireEvent.click(screen.getByRole('button', { name: label }))
  fireEvent.click(screen.getByRole('option', { name: option }))
}

function renderPage() {
  return render(
    <MemoryRouter>
      <ToastProvider>
        <UsersPage />
      </ToastProvider>
    </MemoryRouter>,
  )
}

// The page builds its group list from GET /auth-groups alone, so the list and
// the single-group response are seeded from the same description of a group.
function seedAuthGroupDetails(detail: (group: string) => Awaited<ReturnType<typeof getAuthGroup>>) {
  mockedGetAuthGroup.mockImplementation(async (group) => detail(String(group)))
  mockedListAuthGroups.mockResolvedValue({
    auth_groups: ['developer', 'reviewer', 'dba', 'admin'].map((group) => {
      const item = detail(group)
      return { ...item, user_count: item.users.length, permission_count: item.permissions?.length ?? 0, db_connection_count: item.db_connection_ids?.length ?? 0 }
    }),
  })
}

function seedAuthGroups() {
  seedAuthGroupDetails((group) => ({
    id: 1,
    name: group,
    label: group.charAt(0).toUpperCase() + group.slice(1),
    description: '',
    system_defined: group !== 'ops',
    protected: group === 'admin',
    users: [],
    permissions: [],
    db_connection_ids: [],
    created_at: '2026-06-10T00:00:00Z',
    updated_at: '2026-06-10T00:00:00Z',
  }))
}

describe('UsersPage', () => {
  beforeEach(async () => {
    await i18n.changeLanguage(DEFAULT_LOCALE)
    vi.restoreAllMocks()
    vi.clearAllMocks()
    authMock.currentUser = {
      id: 99,
      username: 'testdba',
      authGroups: ['dba'],
      authGroupDetails: [{ id: 3, group_key: 'dba', name: 'DBA', is_system: true, is_protected: false }],
      permissions: ['users.read', 'users.write'],
      dbConnectionIds: [],
      protected: false,
      isActive: true,
    }
    mockedListUsers.mockResolvedValue({ users: [] })
    mockedListUserDBConnections.mockResolvedValue({ connections: [] })
    mockedListUserSessions.mockResolvedValue({ sessions: [] })
    mockedRevokeUserSession.mockResolvedValue(undefined)
    mockedRevokeUserSessions.mockResolvedValue(undefined)
    mockedResetUserMFA.mockResolvedValue(undefined)
    mockedListQueryAccessRules.mockResolvedValue({ rules: [] })
    mockedCreateQueryAccessRule.mockResolvedValue({
      id: 1,
      subject_type: 'user',
      subject_id: 1,
      effect: 'allow',
      connection_id: 1,
      database_pattern: '*',
      table_pattern: '*',
      granted_via: 'manual',
      source_ticket_id: null,
      expires_at: '2026-06-11T00:00:00Z',
      revoked_at: null,
      revoked_by: null,
      created_by: 1,
      updated_by: 1,
      created_at: '2026-06-10T00:00:00Z',
      updated_at: '2026-06-10T00:00:00Z',
    })
    mockedRevokeQueryAccessRule.mockResolvedValue({ ok: true })
    mockedListMetadata.mockResolvedValue({
      db_type: 'mysql',
      level: 'database',
      items: [],
    })
    mockedGetDBConnectionBindingsBatch.mockResolvedValue({ bindings: [] })
    seedAuthGroups()
  })

  it('繁中建立使用者時維持原始 API payload', async () => {
    await i18n.changeLanguage('zh-TW')
    mockedCreateUser.mockResolvedValue({ id: 8, username: 'alice_raw', email: 'alice@example.com', lark_recipient: 'ou_raw' })
    mockedGetUser.mockResolvedValue({ id: 8, username: 'alice_raw', email: 'alice@example.com', lark_recipient: 'ou_raw', protected: false, is_active: true, created_at: '2026-06-10T00:00:00Z', updated_at: '2026-06-10T00:00:00Z', memberships: [], permissions: [], db_connection_ids: [], direct_permissions: [], direct_db_connection_ids: [] })

    renderPage()
    fireEvent.click(await screen.findByRole('button', { name: '建立使用者' }))
    fireEvent.change(screen.getByLabelText('使用者名稱'), { target: { value: 'alice_raw' } })
    fireEvent.change(screen.getByLabelText('Email'), { target: { value: 'alice@example.com' } })
    fireEvent.change(screen.getByLabelText('Lark Open ID'), { target: { value: 'ou_raw' } })
    fireEvent.change(screen.getByLabelText('密碼'), { target: { value: 'Secret123!' } })
    fireEvent.click(screen.getByRole('button', { name: '確認建立' }))
    fireEvent.click((await screen.findAllByRole('button', { name: '建立使用者' }))[1])

    await waitFor(() => expect(mockedCreateUser).toHaveBeenCalledWith({
      username: 'alice_raw', email: 'alice@example.com', lark_recipient: 'ou_raw', lark_recipient_type: 'open_id', lark_union_id: '', password: 'Secret123!',
    }))
  })

  it('resource 子分頁會顯示 DB connection 的反查綁定', async () => {
    mockedListUserDBConnections.mockResolvedValue({
      connections: [
        {
          id: 9,
          name: 'analytics-ro',
          db_type: 'mysql',
          host: 'db.internal',
          port: 3306,
          username: 'readonly',
          encryption_key_version: 1,
          ssl_mode: 'prefer',
          created_by: 1,
          created_at: '2026-06-10T00:00:00Z',
          updated_at: '2026-06-10T00:00:00Z',
        },
      ],
    })
    mockedGetDBConnectionBindingsBatch.mockResolvedValue({
      bindings: [{
        db_connection_id: 9,
        direct_users: [{ id: 2, username: 'alan' }],
        effective_users: [{ id: 2, username: 'alan' }, { id: 3, username: 'william' }],
        auth_groups: [{ id: 1, group_key: 'developer', name: 'Developer' }],
      }],
    })

    render(
      <MemoryRouter>
        <ToastProvider>
          <UsersPage initialView="resources" />
        </ToastProvider>
      </MemoryRouter>,
    )

    expect((await screen.findAllByText('analytics-ro')).length).toBeGreaterThan(0)
    expect(screen.getByText('Resources')).toBeInTheDocument()
    expect(screen.getByText('Developer')).toBeInTheDocument()
    expect(screen.getAllByText('alan').length).toBeGreaterThan(0)
    expect(screen.getByText('william')).toBeInTheDocument()
    expect(mockedGetDBConnectionBindingsBatch).toHaveBeenCalledTimes(1)
  })

  it('列表會顯示 auth group label', async () => {
    mockedListUsers.mockResolvedValue({
      users: [
        {
          id: 2,
          username: 'alice',
          email: 'alice@example.com',
          lark_recipient: '',
          auth_groups: ['developer', 'dba'],
          db_connection_ids: [],
          protected: false,
          is_active: true,
          created_at: '2026-06-10T00:00:00Z',
          updated_at: '2026-06-10T00:00:00Z',
        },
      ],
    })

    renderPage()

    const username = await screen.findByText('alice')
    const row = username.closest('tr')

    expect(row).not.toBeNull()
    expect(within(row as HTMLTableRowElement).getByText('Developer')).toBeInTheDocument()
    expect(within(row as HTMLTableRowElement).getByText('Dba')).toBeInTheDocument()
  })

  it('Users 表格可以點擊 Username 表頭切換排序', async () => {
    mockedListUsers.mockResolvedValue({
      users: [
        {
          id: 2,
          username: 'charlie',
          email: 'charlie@example.com',
          lark_recipient: '',
          auth_groups: [],
          db_connection_ids: [],
          protected: false,
          is_active: true,
          created_at: '2026-06-10T00:00:00Z',
          updated_at: '2026-06-10T00:00:00Z',
        },
        {
          id: 3,
          username: 'alice',
          email: 'alice@example.com',
          lark_recipient: '',
          auth_groups: [],
          db_connection_ids: [],
          protected: false,
          is_active: true,
          created_at: '2026-06-11T00:00:00Z',
          updated_at: '2026-06-11T00:00:00Z',
        },
      ],
    })

    renderPage()

    expect(await screen.findByText('alice')).toBeInTheDocument()
    let rows = screen.getAllByRole('row')
    expect(within(rows[1]).getByText('alice')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Username ASC' }))

    rows = screen.getAllByRole('row')
    expect(within(rows[1]).getByText('charlie')).toBeInTheDocument()
  })

  it('Users 表格顯示 Last Login 和 Online，並可依 Online 排序', async () => {
    mockedListUsers.mockResolvedValue({
      users: [
        {
          id: 2,
          username: 'offline_user',
          email: 'offline@example.com',
          lark_recipient: '',
          auth_groups: [],
          db_connection_ids: [],
          protected: false,
          is_active: true,
          online: false,
          last_login_at: null,
          created_at: '2026-06-10T00:00:00Z',
          updated_at: '2026-06-10T00:00:00Z',
        },
        {
          id: 3,
          username: 'online_user',
          email: 'online@example.com',
          lark_recipient: '',
          auth_groups: [],
          db_connection_ids: [],
          protected: false,
          is_active: true,
          online: true,
          last_login_at: '2026-07-22T12:34:56Z',
          created_at: '2026-06-11T00:00:00Z',
          updated_at: '2026-06-11T00:00:00Z',
        },
      ],
    })

    renderPage()

    expect(await screen.findByText('online_user')).toBeInTheDocument()
    expect(screen.getByText(/07\/22\/2026/)).toBeInTheDocument()
    expect(screen.getByText('online')).toBeInTheDocument()
    expect(screen.getByText('offline')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Online' }))
    fireEvent.click(screen.getByRole('button', { name: 'Online ASC' }))

    const rows = screen.getAllByRole('row')
    expect(within(rows[1]).getByText('online_user')).toBeInTheDocument()
  })

  it('Query Access ticket 來源顯示工單號連結', async () => {
    mockedListUsers.mockResolvedValue({
      users: [
        {
          id: 2,
          username: 'alice',
          email: 'alice@example.com',
          lark_recipient: '',
          auth_groups: ['developer'],
          db_connection_ids: [9],
          protected: false,
          is_active: true,
          created_at: '2026-06-10T00:00:00Z',
          updated_at: '2026-06-10T00:00:00Z',
        },
      ],
    })
    mockedListUserDBConnections.mockResolvedValue({
      connections: [
        {
          id: 9,
          name: 'analytics-ro',
          db_type: 'mysql',
          host: 'db.internal',
          port: 3306,
          username: 'readonly',
          encryption_key_version: 1,
          ssl_mode: 'prefer',
          created_by: 1,
          created_at: '2026-06-10T00:00:00Z',
          updated_at: '2026-06-10T00:00:00Z',
        },
      ],
    })
    mockedListQueryAccessRules.mockResolvedValue({
      rules: [
        {
          id: 1,
          subject_type: 'user',
          subject_id: 2,
          effect: 'allow',
          connection_id: 9,
          database_pattern: 'analytics',
          table_pattern: 'events',
          granted_via: 'ticket',
          source_ticket_id: 1,
          source_ticket_no: 'TK-20260713-010101000-ABCDEF',
          expires_at: '2026-07-20T00:00:00Z',
          revoked_at: null,
          revoked_by: null,
          created_by: 1,
          updated_by: 1,
          created_at: '2026-07-13T00:00:00Z',
          updated_at: '2026-07-13T00:00:00Z',
        },
      ],
    })

    render(
      <MemoryRouter>
        <ToastProvider>
          <UsersPage initialView="query-access" />
        </ToastProvider>
      </MemoryRouter>,
    )

    const link = await screen.findByRole('link', { name: 'TK-20260713-010101000-ABCDEF' })

    expect(link).toHaveAttribute('href', '/tickets/TK-20260713-010101000-ABCDEF')
    expect(screen.queryByText('Ticket grant #1')).not.toBeInTheDocument()
  })

  it('建立使用者時可一次提交初始 auth groups', async () => {
    mockedCreateUser.mockResolvedValue({
      id: 8,
      username: 'alice',
      email: 'alice@example.com',
      lark_recipient: '',
    })
    mockedGetUser.mockResolvedValue({
      id: 8,
      username: 'alice',
      email: 'alice@example.com',
      lark_recipient: '',
      protected: false,
      is_active: true,
      created_at: '2026-06-10T00:00:00Z',
      updated_at: '2026-06-10T00:00:00Z',
      memberships: [{ id: 1, user_id: 8, auth_group: 'developer', granted_by: 1, expires_at: null, created_at: '2026-06-10T00:00:00Z' }],
      permissions: [],
      db_connection_ids: [],
      direct_permissions: [],
      direct_db_connection_ids: [],
    })

    renderPage()

    fireEvent.click(await screen.findByRole('button', { name: 'Create User' }))
    fireEvent.change(screen.getByLabelText('Username'), { target: { value: 'alice' } })
    fireEvent.change(screen.getByLabelText('Email'), { target: { value: 'alice@example.com' } })
    fireEvent.change(screen.getByLabelText('Password'), { target: { value: 'Secret123!' } })
    fireEvent.change(screen.getByLabelText('User auth group membership selection'), { target: { value: 'developer' } })
    fireEvent.click(screen.getByRole('button', { name: 'Add to Group' }))
    fireEvent.click(screen.getByRole('button', { name: 'Confirm Create' }))
    fireEvent.click((await screen.findAllByRole('button', { name: 'Create User' }))[1])

    await waitFor(() => {
      expect(mockedCreateUser).toHaveBeenCalledWith({
        username: 'alice',
        email: 'alice@example.com',
        lark_recipient: '',
        lark_recipient_type: 'open_id',
        lark_union_id: '',
        password: 'Secret123!',
      })
    })
    await waitFor(() => {
      expect(mockedPatchUser).toHaveBeenCalledWith(8, {
        auth_groups: ['developer'],
        direct_permissions: [],
        direct_db_connection_ids: [],
      })
    })
  })

  it('使用者編輯只在儲存時才送出 patch', async () => {
    mockedPatchUser.mockClear()
    mockedListUsers.mockResolvedValue({
      users: [
        {
          id: 3,
          username: 'bob',
          email: 'bob@example.com',
          lark_recipient: '',
          auth_groups: ['reviewer'],
          db_connection_ids: [],
          protected: false,
          is_active: true,
          created_at: '2026-06-10T00:00:00Z',
          updated_at: '2026-06-10T00:00:00Z',
        },
      ],
    })
    mockedGetUser.mockResolvedValue({
      id: 3,
      username: 'bob',
      email: 'bob@example.com',
      lark_recipient: '',
      protected: false,
      is_active: true,
      created_at: '2026-06-10T00:00:00Z',
      updated_at: '2026-06-10T00:00:00Z',
      memberships: [{ id: 1, user_id: 3, auth_group: 'reviewer', granted_by: 1, expires_at: null, created_at: '2026-06-10T00:00:00Z' }],
      permissions: [],
      db_connection_ids: [],
      direct_permissions: [],
      direct_db_connection_ids: [],
    })

    renderPage()

    fireEvent.click(await screen.findByRole('button', { name: 'Manage' }))
    fireEvent.change(await screen.findByLabelText('Username'), { target: { value: 'bobby' } })
    fireEvent.change(screen.getByLabelText('Email'), { target: { value: 'bobby@example.com' } })

    expect(mockedPatchUser).not.toHaveBeenCalled()

    fireEvent.click(screen.getByRole('button', { name: 'Save Changes' }))
    fireEvent.click((await screen.findAllByRole('button', { name: 'Save Changes' }))[1])

    await waitFor(() => {
      expect(mockedPatchUser).toHaveBeenCalledWith(3, {
        username: 'bobby',
        email: 'bobby@example.com',
        lark_recipient: '',
        lark_recipient_type: 'open_id',
        lark_union_id: '',
        is_active: true,
        auth_groups: ['reviewer'],
        direct_permissions: [],
        direct_db_connection_ids: [],
      })
    })
  })

  it('非 all-permissions 使用者不能修改 protected admin', async () => {
    mockedListUsers.mockResolvedValue({
      users: [
        {
          id: 1,
          username: 'admin',
          email: 'admin@example.com',
          lark_recipient: '',
          auth_groups: ['admin'],
          db_connection_ids: [],
          protected: true,
          is_active: true,
          created_at: '2026-06-10T00:00:00Z',
          updated_at: '2026-06-10T00:00:00Z',
        },
      ],
    })
    mockedGetUser.mockResolvedValue({
      id: 1,
      username: 'admin',
      email: 'admin@example.com',
      lark_recipient: '',
      protected: true,
      is_active: true,
      created_at: '2026-06-10T00:00:00Z',
      updated_at: '2026-06-10T00:00:00Z',
      memberships: [{ id: 1, user_id: 1, auth_group: 'admin', granted_by: 1, expires_at: null, created_at: '2026-06-10T00:00:00Z' }],
      permissions: ['users.write'],
      db_connection_ids: [],
      direct_permissions: [],
      direct_db_connection_ids: [],
    })

    renderPage()

    fireEvent.click(await screen.findByRole('button', { name: 'Manage' }))
    const username = await screen.findByLabelText('Username')
    const email = screen.getByLabelText('Email')
    const password = screen.getByLabelText('Password')

    expect(username).toBeDisabled()
    expect(email).toBeDisabled()
    expect(password).toBeDisabled()
    expect(screen.queryByRole('button', { name: 'Delete' })).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Save Changes' })).toBeDisabled()
    expect(screen.getByText(/Your account cannot change password/)).toBeInTheDocument()
  })

  it('非 all-permissions 使用者不能移除一般使用者身上的 admin group', async () => {
    mockedListUsers.mockResolvedValue({
      users: [
        {
          id: 7,
          username: 'william',
          email: 'william@example.com',
          lark_recipient: '',
          auth_groups: ['admin', 'dba'],
          db_connection_ids: [],
          protected: false,
          is_active: true,
          created_at: '2026-06-10T00:00:00Z',
          updated_at: '2026-06-10T00:00:00Z',
        },
      ],
    })
    mockedGetUser.mockResolvedValue({
      id: 7,
      username: 'william',
      email: 'william@example.com',
      lark_recipient: '',
      protected: false,
      is_active: true,
      created_at: '2026-06-10T00:00:00Z',
      updated_at: '2026-06-10T00:00:00Z',
      memberships: [
        { id: 1, user_id: 7, auth_group: 'admin', granted_by: 1, expires_at: null, created_at: '2026-06-10T00:00:00Z' },
        { id: 2, user_id: 7, auth_group: 'dba', granted_by: 1, expires_at: null, created_at: '2026-06-10T00:00:00Z' },
      ],
      permissions: [],
      db_connection_ids: [],
      direct_permissions: [],
      direct_db_connection_ids: [],
    })

    renderPage()

    fireEvent.click(await screen.findByRole('button', { name: 'Manage' }))

    expect(await screen.findByRole('button', { name: 'Remove Admin' })).toBeDisabled()
  })

  it('建立 auth group 不需要 group key 且可帶 users / permissions / db scope', async () => {
    await i18n.changeLanguage('zh-TW')
    mockedListUserDBConnections.mockResolvedValue({
      connections: [
        {
          id: 11,
          name: 'analytics',
          db_type: 'mysql',
          host: 'db.local',
          port: 3306,
          username: 'reader',
          database_name: 'analytics',
          encryption_key_version: 1,
          ssl_mode: 'disable',
          created_by: 1,
          created_at: '',
          updated_at: '',
        },
      ],
    })
    mockedListUsers.mockResolvedValue({
      users: [
        {
          id: 7,
          username: 'amy',
          email: 'amy@example.com',
          lark_recipient: '',
          auth_groups: [],
          db_connection_ids: [],
          protected: false,
          is_active: true,
          created_at: '2026-06-10T00:00:00Z',
          updated_at: '2026-06-10T00:00:00Z',
        },
      ],
    })
    mockedCreateAuthGroup.mockResolvedValue({
      id: 9,
      name: 'ops',
      label: 'Ops',
      description: 'operations',
      system_defined: false,
      protected: false,
      users: [],
      permissions: [],
      db_connection_ids: [],
      created_at: '2026-06-10T00:00:00Z',
      updated_at: '2026-06-10T00:00:00Z',
    })

    renderPage()

    fireEvent.click(await screen.findByRole('button', { name: '建立權限群組' }))
    fireEvent.change(screen.getByLabelText('名稱'), { target: { value: 'Ops' } })
    fireEvent.change(screen.getByLabelText('描述'), { target: { value: 'operations' } })
    selectOption('權限群組使用者選擇', 'amy')
    fireEvent.click(screen.getByRole('button', { name: '加入使用者' }))
    expect(screen.getByText('使用者 · 讀取')).toBeInTheDocument()
    expect(screen.getByText('使用者／讀取權限。')).toBeInTheDocument()
    fireEvent.click(screen.getAllByRole('button', { name: '加入' })[0])
    fireEvent.change(screen.getByPlaceholderText('搜尋連線名稱、類型或資料庫'), { target: { value: 'analytics' } })
    const addButtons = screen.getAllByRole('button', { name: '加入' })
    fireEvent.click(addButtons[addButtons.length - 1])
    fireEvent.click(screen.getAllByRole('button', { name: '建立權限群組' })[1])
    fireEvent.click((await screen.findAllByRole('button', { name: '建立權限群組' }))[2])

    await waitFor(() => {
      expect(mockedCreateAuthGroup).toHaveBeenCalledWith({
        name: 'Ops',
        description: 'operations',
        user_ids: [7],
        permissions: ['users.read'],
        db_connection_ids: [11],
      })
    })
  })

  // DBA 工具頁面由這些權限把關；權限目錄缺項時，管理者就無法在權限群組上授予或收回。
  it('權限目錄列出所有 DBA 工具權限', async () => {
    await i18n.changeLanguage('zh-TW')
    renderPage()
    fireEvent.click(await screen.findByRole('button', { name: '建立權限群組' }))
    for (const label of [
      'Binlog 匯出 · 讀取', 'Binlog 匯出 · 執行',
      '連線階段管理 · 讀取', '連線階段管理 · 終止連線', '連線階段管理 · 循環終止',
      '資料表結構 · 讀取', '資料表結構 · 同步',
      '資料歸檔 · 讀取', '資料歸檔 · 執行',
    ]) {
      expect(screen.getByText(label)).toBeInTheDocument()
    }
  })

  it('auth group 編輯顯示 created / updated 並用 patch 儲存', async () => {
    seedAuthGroupDetails((group) => ({
      id: 4,
      name: String(group),
      label: 'DBA',
      description: 'db admins',
      system_defined: true,
      protected: false,
      users: [],
      permissions: ['tickets.execute'],
      db_connection_ids: [],
      created_at: '2026-06-10T00:00:00Z',
      updated_at: '2026-06-11T00:00:00Z',
    }))

    renderPage()

    fireEvent.click(await screen.findByRole('button', { name: 'Auth Groups' }))
    fireEvent.click((await screen.findAllByRole('button', { name: 'Manage' }))[0])
    expect((await screen.findAllByText('Created')).length).toBeGreaterThan(0)
    expect(screen.getAllByText('Updated').length).toBeGreaterThan(0)

    fireEvent.change(screen.getByLabelText('Description'), { target: { value: 'db admin team' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save Auth Group' }))
    fireEvent.click((await screen.findAllByRole('button', { name: 'Save Changes' }))[0])

    await waitFor(() => {
      expect(mockedPatchAuthGroup).toHaveBeenCalledWith('developer', {
        name: 'DBA',
        description: 'db admin team',
        user_ids: [],
        permissions: ['tickets.execute'],
        db_connection_ids: [],
      })
    })
  })

  // Ticket execution and workflow rules depend on the DBA group and the backend refuses to delete it, so
  // the page must not offer a delete it cannot perform. Other groups keep their delete control.
  it.each([
    { name: '一般群組可刪除', label: 'developer', group: 'developer', deletable: true },
    { name: 'DBA 群組不提供刪除', label: 'dba', group: 'dba', deletable: false },
  ])('auth group 編輯：$name', async ({ label, group, deletable }) => {
    seedAuthGroupDetails((name) => ({
      id: 4, name: String(name), label: String(name), description: '', system_defined: true, protected: false,
      users: [], permissions: ['tickets.execute'], db_connection_ids: [], created_at: '2026-06-10T00:00:00Z', updated_at: '2026-06-11T00:00:00Z',
    }))

    renderPage()

    fireEvent.click(await screen.findByRole('button', { name: 'Auth Groups' }))
    await screen.findAllByRole('button', { name: 'Manage' })
    // The list is sorted by name, so the row is found by its group key rather than by position.
    const manage = screen.getAllByRole('button', { name: 'Manage' }).find((button) => (button.parentElement?.parentElement?.textContent || '').startsWith(label))
    expect(manage).toBeDefined()
    mockedGetAuthGroup.mockClear()
    fireEvent.click(manage!)
    expect(await screen.findByRole('button', { name: 'Save Auth Group' })).toBeInTheDocument()
    expect(mockedGetAuthGroup).toHaveBeenLastCalledWith(group)
    if (deletable) {
      expect(screen.getByRole('button', { name: 'Delete' })).toBeInTheDocument()
    } else {
      expect(screen.queryByRole('button', { name: 'Delete' })).not.toBeInTheDocument()
    }
  })

  it('auth group 編輯新增 DB scope 後會送出 patch', async () => {
    mockedListUserDBConnections.mockResolvedValue({
      connections: [
        {
          id: 11,
          name: 'analytics',
          db_type: 'mysql',
          host: 'db.internal',
          port: 3306,
          username: 'readonly',
          encryption_key_version: 1,
          ssl_mode: 'prefer',
          created_by: 1,
          created_at: '2026-06-10T00:00:00Z',
          updated_at: '2026-06-10T00:00:00Z',
        },
      ],
    })
    seedAuthGroupDetails((group) => ({
      id: 4,
      name: String(group),
      label: 'Developer',
      description: '',
      system_defined: true,
      protected: false,
      users: [],
      permissions: [],
      db_connection_ids: [],
      created_at: '2026-06-10T00:00:00Z',
      updated_at: '2026-06-11T00:00:00Z',
    }))

    renderPage()

    fireEvent.click(await screen.findByRole('button', { name: 'Auth Groups' }))
    fireEvent.click((await screen.findAllByRole('button', { name: 'Manage' }))[0])
    fireEvent.change(await screen.findByPlaceholderText('Search connection name, type, database'), { target: { value: 'analytics' } })
    const addButtons = screen.getAllByRole('button', { name: 'Add' })
    fireEvent.click(addButtons[addButtons.length - 1])
    fireEvent.click(screen.getByRole('button', { name: 'Save Auth Group' }))
    fireEvent.click((await screen.findAllByRole('button', { name: 'Save Changes' }))[0])

    await waitFor(() => {
      expect(mockedPatchAuthGroup).toHaveBeenCalledWith('developer', {
        name: 'Developer',
        description: '',
        user_ids: [],
        permissions: [],
        db_connection_ids: [11],
      })
    })
  })

  it('auth group 儲存失敗時會關閉確認彈窗並顯示錯誤', async () => {
    mockedPatchAuthGroup.mockRejectedValue(new Error('network down'))
    seedAuthGroupDetails((group) => ({
      id: 4,
      name: String(group),
      label: 'Developer',
      description: '',
      system_defined: true,
      protected: false,
      users: [],
      permissions: ['tickets.apply'],
      db_connection_ids: [],
      created_at: '2026-06-10T00:00:00Z',
      updated_at: '2026-06-11T00:00:00Z',
    }))

    renderPage()

    fireEvent.click(await screen.findByRole('button', { name: 'Auth Groups' }))
    fireEvent.click((await screen.findAllByRole('button', { name: 'Manage' }))[0])
    fireEvent.click(await screen.findByRole('button', { name: 'Remove Tickets · Apply' }))
    fireEvent.click(screen.getByRole('button', { name: 'Save Auth Group' }))
    expect(await screen.findByText('Confirm Save Auth Group Changes')).toBeInTheDocument()
    fireEvent.click((await screen.findAllByRole('button', { name: 'Save Changes' }))[0])

    await waitFor(() => {
      expect(screen.queryByText('Confirm Save Auth Group Changes')).not.toBeInTheDocument()
    })
    expect(screen.getAllByText('Failed to update the auth group.')).toHaveLength(2)
  })

  it('使用者刪除會先標記，最後儲存才真的送出', async () => {
    mockedListUsers.mockResolvedValue({
      users: [
        {
          id: 6,
          username: 'dave',
          email: 'dave@example.com',
          lark_recipient: '',
          auth_groups: ['developer'],
          db_connection_ids: [],
          protected: false,
          is_active: true,
          created_at: '2026-06-10T00:00:00Z',
          updated_at: '2026-06-10T00:00:00Z',
        },
      ],
    })
    mockedGetUser.mockResolvedValue({
      id: 6,
      username: 'dave',
      email: 'dave@example.com',
      lark_recipient: '',
      protected: false,
      is_active: true,
      created_at: '2026-06-10T00:00:00Z',
      updated_at: '2026-06-10T00:00:00Z',
      memberships: [{ id: 1, user_id: 6, auth_group: 'developer', granted_by: 1, expires_at: null, created_at: '2026-06-10T00:00:00Z' }],
      permissions: [],
      db_connection_ids: [],
      direct_permissions: [],
      direct_db_connection_ids: [],
    })

    renderPage()

    fireEvent.click(await screen.findByRole('button', { name: 'Manage' }))
    // Two steps: the Delete button opens the confirmation, confirming deletes.
    fireEvent.click(await screen.findByRole('button', { name: 'Delete' }))

    expect(mockedDeleteUser).not.toHaveBeenCalled()

    fireEvent.click(await screen.findByRole('button', { name: 'Delete User' }))

    await waitFor(() => {
      expect(mockedDeleteUser).toHaveBeenCalledWith(6)
    })
  })

  it('paginates the users list', async () => {
    mockedListUsers.mockResolvedValue({
      users: Array.from({ length: 21 }, (_, index) => ({
        id: index + 1,
        username: `user-${index + 1}`,
        email: `user-${index + 1}@example.com`,
        lark_recipient: '',
        auth_groups: [],
        db_connection_ids: [],
        protected: false,
        is_active: true,
        created_at: '2026-06-10T00:00:00Z',
        updated_at: '2026-06-10T00:00:00Z',
      })),
    })

    renderPage()

    await waitFor(() => expect(screen.getByText('user-1')).toBeInTheDocument())
    expect(screen.queryByText('user-21')).not.toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Next' }))

    await waitFor(() => expect(screen.getByText('user-21')).toBeInTheDocument())
    expect(screen.queryByText('user-1')).not.toBeInTheDocument()
  })

  it('Query Access 後台會顯示 Redis DB 0 到 15', async () => {
    mockedListUsers.mockResolvedValue({
      users: [
        {
          id: 2,
          username: 'fly',
          email: 'fly@example.com',
          lark_recipient: '',
          auth_groups: ['developer'],
          db_connection_ids: [12],
          protected: false,
          is_active: true,
          created_at: '2026-06-10T00:00:00Z',
          updated_at: '2026-06-10T00:00:00Z',
        },
      ],
    })
    mockedListUserDBConnections.mockResolvedValue({
      connections: [
        {
          id: 12,
          name: 'cache-prod',
          db_type: 'redis',
          host: 'redis.internal',
          port: 6379,
          username: '',
          encryption_key_version: 1,
          ssl_mode: 'prefer',
          created_by: 1,
          created_at: '2026-06-10T00:00:00Z',
          updated_at: '2026-06-10T00:00:00Z',
        },
      ],
    })
    mockedListMetadata.mockResolvedValue({
      db_type: 'redis',
      level: 'redis_db',
      items: Array.from({ length: 16 }, (_, index) => ({
        kind: 'redis_db',
        name: String(index),
        database: String(index),
        schema: String(index),
      })),
    })

    render(
      <MemoryRouter>
        <ToastProvider>
          <UsersPage initialView="query-access" />
        </ToastProvider>
      </MemoryRouter>,
    )

    expect(await screen.findByText('Manual Query Access Rule')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Query Access DB Connection' }))
    expect(screen.getByText('Redis')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('option', { name: 'cache-prod' }))
    await waitFor(() => expect(mockedListMetadata).toHaveBeenCalledWith(12))

    fireEvent.click(screen.getByRole('button', { name: 'Query Access Database' }))

    expect(screen.getByRole('option', { name: '0' })).toBeInTheDocument()
    expect(screen.getByRole('option', { name: '15' })).toBeInTheDocument()
  })

  it('Query Access rule 建立失敗時保留表單並顯示錯誤', async () => {
    await i18n.changeLanguage('zh-TW')
    mockedListUsers.mockResolvedValue({ users: [{
      id: 2, username: 'fly', email: 'fly@example.com', lark_recipient: '', auth_groups: ['developer'],
      db_connection_ids: [12], protected: false, is_active: true,
      created_at: '2026-06-10T00:00:00Z', updated_at: '2026-06-10T00:00:00Z',
    }] })
    mockedListUserDBConnections.mockResolvedValue({ connections: [{
      id: 12, name: 'orders-prod', db_type: 'mysql', host: 'db.internal', port: 3306, username: 'reader',
      encryption_key_version: 1, ssl_mode: 'prefer', created_by: 1,
      created_at: '2026-06-10T00:00:00Z', updated_at: '2026-06-10T00:00:00Z',
    }] })
    mockedCreateQueryAccessRule.mockRejectedValue(new Error('offline'))
    render(<MemoryRouter><ToastProvider><UsersPage initialView="query-access" /></ToastProvider></MemoryRouter>)
    expect(await screen.findByText('手動查詢權限規則')).toBeInTheDocument()
    selectOption('查詢權限 主體', 'fly')
    selectOption('查詢權限 資料庫連線', 'orders-prod')
    fireEvent.click(screen.getByRole('button', { name: '新增' }))
    expect(await screen.findByText('無法儲存查詢權限規則。')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '查詢權限 主體' })).toHaveTextContent('fly')
    expect(mockedCreateQueryAccessRule).toHaveBeenCalledWith({
      subject_type: 'user',
      subject_id: 2,
      effect: 'allow',
      connection_id: 12,
      database_pattern: '*',
      table_pattern: '*',
      duration_minutes: 1440,
    })
  })

  // The page needs five lists and none depends on another. Waiting for the
  // users before asking for the query-access rules and the bindings made the
  // page load in four round trips instead of two.
  it('開頁時不等使用者清單回來，就同時發出查詢權限規則與連線綁定的請求', async () => {
    mockedListUsers.mockReturnValue(new Promise(() => undefined))

    renderPage()

    await waitFor(() => expect(mockedListUsers).toHaveBeenCalledTimes(1))
    expect(mockedListQueryAccessRules).toHaveBeenCalledTimes(1)
    expect(mockedGetDBConnectionBindingsBatch).toHaveBeenCalledTimes(1)
  })

  // The group list carries each group's members, permissions and DB scope.
  // Asking for every group again on page load doubled the requests and made
  // the page wait for a second round trip.
  it('開頁只用群組清單，不逐一請求每個群組的細節', async () => {
    seedAuthGroupDetails((group) => ({
      id: 1, name: group, label: group, description: '', system_defined: true, protected: false,
      users: group === 'dba' ? [{ id: 7, username: 'alice', email: 'alice@example.com', created_at: '', updated_at: '', protected: false }] : [],
      permissions: [], db_connection_ids: [],
    }))

    renderPage()
    fireEvent.click(await screen.findByRole('button', { name: 'Auth Groups' }))
    await screen.findAllByRole('button', { name: 'Manage' })

    expect(mockedListAuthGroups).toHaveBeenCalledTimes(1)
    expect(mockedGetAuthGroup).not.toHaveBeenCalled()
  })

  // Deleting a group used to take three clicks: mark it, press the footer
  // button, then confirm. One confirmation is what protects against a slip;
  // the marking step only added a click.
  it('刪除權限群組只需兩步：按刪除、再確認', async () => {
    vi.mocked(deleteAuthGroup).mockResolvedValue(undefined)

    renderPage()
    fireEvent.click(await screen.findByRole('button', { name: 'Auth Groups' }))
    await screen.findAllByRole('button', { name: 'Manage' })
    const manage = screen.getAllByRole('button', { name: 'Manage' }).find((button) => (button.parentElement?.parentElement?.textContent || '').startsWith('Developer'))
    fireEvent.click(manage!)

    fireEvent.click(await screen.findByRole('button', { name: 'Delete' }))
    expect(vi.mocked(deleteAuthGroup)).not.toHaveBeenCalled()

    fireEvent.click(await screen.findByRole('button', { name: 'Delete Auth Group' }))
    await waitFor(() => expect(vi.mocked(deleteAuthGroup)).toHaveBeenCalledWith('developer'))
  })
})
