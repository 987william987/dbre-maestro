import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { DBConnectionsPage } from '@/modules/db-connections/pages/DBConnectionsPage'
import { DEFAULT_LOCALE, i18n } from '@/shared/i18n/i18n'
import type { DBConnection } from '@/shared/types/dbConnection'
import { ToastProvider } from '@/shared/ui/ToastContext'

vi.mock('@/modules/db-connections/api', () => ({
  listDBConnections: vi.fn(),
  createDBConnection: vi.fn(),
  testDBConnection: vi.fn(),
  testRollbackCapability: vi.fn(),
  deleteDBConnection: vi.fn(),
  patchDBConnection: vi.fn(),
  testCredentialSecret: vi.fn(),
}))
vi.mock('@/shared/auth/AuthContext', () => ({
  useAuth: () => ({
    user: { permissions: ['db_connections.read', 'db_connections.write'] },
  }),
}))

import { createDBConnection, deleteDBConnection, listDBConnections, patchDBConnection, testCredentialSecret, testDBConnection } from '@/modules/db-connections/api'

const mockedListDBConnections = vi.mocked(listDBConnections)
const mockedCreateDBConnection = vi.mocked(createDBConnection)
const mockedTestDBConnection = vi.mocked(testDBConnection)
const mockedDeleteDBConnection = vi.mocked(deleteDBConnection)
const mockedTestCredentialSecret = vi.mocked(testCredentialSecret)

function selectOption(label: string, option: string) {
  fireEvent.click(screen.getByRole('button', { name: label }))
  fireEvent.click(screen.getByRole('option', { name: option }))
}
const mockedPatchDBConnection = vi.mocked(patchDBConnection)

const connection: DBConnection = {
  id: 5,
  name: 'analytics',
  db_type: 'mysql',
  host: 'db.internal',
  port: 3306,
  readonly_host: 'db.internal',
  readonly_port: 3306,
  readwrite_host: 'db.internal',
  readwrite_port: 3306,
  database_name: 'analytics',
  username: 'readonly',
  encryption_key_version: 1,
  ssl_mode: 'prefer',
  extra_params: null,
  last_test_status: null,
  last_test_error: null,
  last_tested_at: null,
  created_by: 1,
  created_at: '2026-06-09T10:00:00Z',
  updated_at: '2026-06-09T10:00:00Z',
}

function renderPage() {
  return render(
    <ToastProvider>
      <MemoryRouter>
        <DBConnectionsPage />
      </MemoryRouter>
    </ToastProvider>,
  )
}

describe('DBConnectionsPage', () => {
  beforeEach(async () => {
    await i18n.changeLanguage(DEFAULT_LOCALE)
    vi.restoreAllMocks()
    vi.clearAllMocks()
    mockedListDBConnections.mockResolvedValue({ connections: [connection] })
  })

  it('繁中編輯介面保持 connection 欄位與 API payload 原值', async () => {
    await i18n.changeLanguage('zh-TW')
    mockedPatchDBConnection.mockResolvedValue(connection)
    renderPage()

    await waitFor(() => expect(screen.getByText('analytics')).toBeInTheDocument())
    expect(screen.getAllByText('db.internal:3306')).toHaveLength(2)
    fireEvent.click(screen.getByRole('button', { name: '編輯' }))
    fireEvent.change(screen.getByLabelText('名稱'), { target: { value: 'analytics-raw' } })
    fireEvent.click(screen.getByRole('button', { name: '儲存變更' }))

    await waitFor(() => expect(mockedPatchDBConnection).toHaveBeenCalledWith(5, expect.objectContaining({
      name: 'analytics-raw',
      host: 'db.internal',
      readonly_host: 'db.internal',
      ssl_mode: 'prefer',
    })))
  })

  it('creates a connection from the new connection drawer and reloads the list', async () => {
    mockedListDBConnections
      .mockResolvedValueOnce({ connections: [] })
      .mockResolvedValueOnce({ connections: [connection] })
    mockedCreateDBConnection.mockResolvedValue(connection)

    renderPage()

    await waitFor(() => expect(mockedListDBConnections).toHaveBeenCalledTimes(1))

    fireEvent.click(screen.getByRole('button', { name: 'New Connection' }))
    expect(screen.queryByLabelText('Database Name')).not.toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'analytics' } })
    fireEvent.change(screen.getByLabelText('Readonly Host'), { target: { value: 'db.internal' } })
    fireEvent.change(screen.getByLabelText('Readonly Port'), { target: { value: '3306' } })
    fireEvent.change(screen.getByLabelText('Readonly Username'), { target: { value: 'readonly' } })
    fireEvent.change(screen.getByLabelText('Readonly Password'), { target: { value: 'secret' } })
    fireEvent.change(screen.getByLabelText('Operations Username'), { target: { value: 'operator' } })
    fireEvent.change(screen.getByLabelText('Operations Password'), { target: { value: 'operations-secret' } })
    fireEvent.click(screen.getByRole('button', { name: 'Create Connection' }))

    await waitFor(() => expect(mockedCreateDBConnection).toHaveBeenCalledWith({
      name: 'analytics',
      db_type: 'mysql',
      host: 'db.internal',
      port: 3306,
      readonly_host: 'db.internal',
      readonly_port: 3306,
      readwrite_host: '',
      readwrite_port: 3306,
      database_name: null,
      username: 'readonly',
      password: 'secret',
      ssl_mode: 'prefer',
      credentials: [
        { credential_role: 'readonly', username: 'readonly', password: 'secret' },
        { credential_role: 'operations', username: 'operator', password: 'operations-secret' },
      ],
    }))
    await waitFor(() => expect(mockedListDBConnections).toHaveBeenCalledTimes(2))
  })

  it('uses the postgres database automatically and keeps the database field hidden for postgres', async () => {
    mockedCreateDBConnection.mockResolvedValue({ ...connection, db_type: 'postgres', port: 5432 })

    renderPage()

    await waitFor(() => expect(screen.getAllByText('analytics').length).toBeGreaterThan(0))
    fireEvent.click(screen.getByRole('button', { name: 'New Connection' }))
    fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'warehouse' } })
    selectOption('DB Type', 'PostgreSQL')
    fireEvent.change(screen.getByLabelText('Readonly Host'), { target: { value: 'pg.internal' } })
    fireEvent.change(screen.getByLabelText('Readonly Username'), { target: { value: 'postgres' } })
    fireEvent.change(screen.getByLabelText('Readonly Password'), { target: { value: 'secret' } })
    expect(screen.queryByLabelText('Database Name')).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Create Connection' }))

    await waitFor(() => expect(mockedCreateDBConnection).toHaveBeenCalledWith({
      name: 'warehouse',
      db_type: 'postgres',
      host: 'pg.internal',
      port: 5432,
      readonly_host: 'pg.internal',
      readonly_port: 5432,
      readwrite_host: '',
      readwrite_port: 5432,
      database_name: 'postgres',
      username: 'postgres',
      password: 'secret',
      ssl_mode: 'prefer',
      credentials: [{ credential_role: 'readonly', username: 'postgres', password: 'secret' }],
    }))
  })

  it('does not retain the postgres database name when switching back to mysql', async () => {
    mockedCreateDBConnection.mockResolvedValue(connection)

    renderPage()

    await waitFor(() => expect(screen.getAllByText('analytics').length).toBeGreaterThan(0))
    fireEvent.click(screen.getByRole('button', { name: 'New Connection' }))
    selectOption('DB Type', 'PostgreSQL')
    expect(screen.queryByLabelText('Database Name')).not.toBeInTheDocument()

    selectOption('DB Type', 'MySQL / MariaDB')
    expect(screen.queryByLabelText('Database Name')).not.toBeInTheDocument()
  })

  it('allows redis connections without a username', async () => {
    mockedCreateDBConnection.mockResolvedValue({ ...connection, id: 6, db_type: 'redis', port: 6379, username: '' })

    renderPage()

    await waitFor(() => expect(screen.getAllByText('analytics').length).toBeGreaterThan(0))
    fireEvent.click(screen.getByRole('button', { name: 'New Connection' }))
    expect(screen.queryByLabelText('Database Name')).not.toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'cache-redis' } })
    selectOption('DB Type', 'Redis')
    fireEvent.change(screen.getByLabelText('Readonly Host'), { target: { value: 'redis.internal' } })
    fireEvent.change(screen.getByLabelText('Readonly Password'), { target: { value: 'secret' } })
    fireEvent.change(screen.getByLabelText('Readwrite Password'), { target: { value: 'write-secret' } })
    fireEvent.click(screen.getByRole('button', { name: 'Create Connection' }))

    await waitFor(() => expect(mockedCreateDBConnection).toHaveBeenCalledWith({
      name: 'cache-redis',
      db_type: 'redis',
      host: 'redis.internal',
      port: 6379,
      readonly_host: 'redis.internal',
      readonly_port: 6379,
      readwrite_host: '',
      readwrite_port: 6379,
      database_name: null,
      username: '',
      password: 'secret',
      ssl_mode: 'prefer',
      credentials: [
        { credential_role: 'readonly', username: '', password: 'secret' },
        { credential_role: 'readwrite', username: '', password: 'write-secret' },
      ],
    }))
  })

  it('tests a connection', async () => {
    mockedTestDBConnection.mockResolvedValue({
      ok: true,
      last_test_status: 'passed',
      last_tested_at: '2026-06-16T12:00:00Z',
      results: [
        { credential_role: 'readonly', ok: true },
        { credential_role: 'readwrite', ok: true },
      ],
    })

    renderPage()

    await waitFor(() => expect(screen.getAllByText('analytics').length).toBeGreaterThan(0))
    fireEvent.click(screen.getByRole('button', { name: 'Test' }))

    await waitFor(() => expect(mockedTestDBConnection).toHaveBeenCalledWith(5))
    await waitFor(() => expect(screen.getByText('analytics connection test succeeded for readonly and readwrite')).toBeInTheDocument())
    expect(screen.queryByText((content) => content === 'Connection test succeeded')).not.toBeInTheDocument()
  })

  it('moves a failed connection test row to the top and shows the error', async () => {
    const newerConnection: DBConnection = {
      ...connection,
      id: 6,
      name: 'warehouse',
      created_at: '2026-06-10T12:00:00Z',
      updated_at: '2026-06-10T12:00:00Z',
    }
    mockedListDBConnections.mockResolvedValue({ connections: [connection, newerConnection] })
    mockedTestDBConnection.mockResolvedValueOnce({
      ok: false,
      error: 'readonly: timeout; readwrite: access denied',
      last_test_status: 'failed',
      last_test_error: 'readonly: timeout; readwrite: access denied',
      last_tested_at: '2026-06-16T12:00:00Z',
      results: [
        { credential_role: 'readonly', ok: false, error: 'timeout' },
        { credential_role: 'readwrite', ok: false, error: 'access denied' },
      ],
    })

    renderPage()

    await waitFor(() => expect(screen.getAllByText(/analytics|warehouse/).length).toBeGreaterThan(1))
    fireEvent.click(screen.getAllByRole('button', { name: 'Test' })[0])

    await waitFor(() => expect(screen.getByText('warehouse connection test failed: readonly: timeout; readwrite: access denied')).toBeInTheDocument())

    const rows = screen.getAllByRole('row')
    expect(rows[1]).toHaveTextContent('warehouse')
    expect(rows[1]).not.toHaveTextContent('Connection test failed')
  })

  it('opens the edit drawer and updates the connection', async () => {
    mockedPatchDBConnection.mockResolvedValue({ ...connection, db_type: 'postgres', ssl_mode: 'require' })

    renderPage()

    await waitFor(() => expect(screen.getAllByText('analytics').length).toBeGreaterThan(0))
    fireEvent.click(screen.getByRole('button', { name: 'Edit' }))
    selectOption('DB Type', 'PostgreSQL')
    selectOption('SSL Mode', 'require')
    expect(screen.queryByLabelText('Database Name')).not.toBeInTheDocument()
    expect(screen.getByText('Readonly endpoint changed. Re-enter the readonly password before saving.')).toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('Readonly Password'), { target: { value: 'secret' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save Changes' }))

    await waitFor(() => expect(mockedPatchDBConnection).toHaveBeenCalledWith(5, {
      name: 'analytics',
      db_type: 'postgres',
      host: 'db.internal',
      port: 5432,
      readonly_host: 'db.internal',
      readonly_port: 5432,
      readwrite_host: 'db.internal',
      readwrite_port: 5432,
      database_name: 'postgres',
      username: 'readonly',
      password: 'secret',
      ssl_mode: 'require',
      credentials: [{ credential_role: 'readonly', username: 'readonly', password: 'secret' }],
    }))
  })

  it('switches one account to AWS SM, shows the user the secret holds, and saves only the secret reference', async () => {
    // 每組帳號各自切換；切到 AWS SM 後不送帳號密碼，換 endpoint 也不需要重新輸入密碼（帳密由 secret 提供）。
    mockedPatchDBConnection.mockResolvedValue(connection)
    mockedTestCredentialSecret.mockResolvedValue({ ok: true, username: 'db_readonly_prod' })
    renderPage()

    await waitFor(() => expect(screen.getAllByText('analytics').length).toBeGreaterThan(0))
    fireEvent.click(screen.getByRole('button', { name: 'Edit' }))
    const readonlySource = screen.getByRole('radiogroup', { name: 'Credential source for Read-only account' })
    fireEvent.click(within(readonlySource).getByRole('radio', { name: 'AWS SM' }))
    expect(screen.queryByLabelText('Readonly Password')).not.toBeInTheDocument()
    expect(within(screen.getByRole('radiogroup', { name: 'Credential source for Read-write account' })).getByRole('radio', { name: 'Manual' })).toHaveAttribute('aria-checked', 'true')

    fireEvent.change(screen.getByLabelText('Secret name or ARN'), { target: { value: ' example/db/readonly ' } })
    fireEvent.click(screen.getByRole('button', { name: 'Test read' }))
    expect(await screen.findByText('Read user db_readonly_prod')).toBeInTheDocument()
    expect(mockedTestCredentialSecret).toHaveBeenCalledWith('example/db/readonly')

    fireEvent.change(screen.getByLabelText('Readonly Host'), { target: { value: 'new-db.internal' } })
    expect(screen.queryByText('Readonly endpoint changed. Re-enter the readonly password before saving.')).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Save Changes' }))

    await waitFor(() => expect(mockedPatchDBConnection).toHaveBeenCalledWith(5, expect.objectContaining({
      readonly_host: 'new-db.internal',
      username: '',
      password: '',
      credentials: [{ credential_role: 'readonly', username: '', password: '', secret_ref: 'example/db/readonly' }],
    })))
  })

  it('shows why a secret cannot be read', async () => {
    // 讀不到的原因（不存在、沒有權限）要讓人看得到，才知道是改名稱還是去開 IAM 權限。
    const { ApiError } = await import('@/shared/api/client')
    mockedTestCredentialSecret.mockRejectedValue(new ApiError(422, 'example/db/operations: access denied to secret; check the service\'s IAM permissions', null))
    renderPage()

    await waitFor(() => expect(screen.getAllByText('analytics').length).toBeGreaterThan(0))
    fireEvent.click(screen.getByRole('button', { name: 'Edit' }))
    fireEvent.click(within(screen.getByRole('radiogroup', { name: 'Credential source for Operations account' })).getByRole('radio', { name: 'AWS SM' }))
    fireEvent.change(screen.getByLabelText('Secret name or ARN'), { target: { value: 'example/db/operations' } })
    fireEvent.click(screen.getByRole('button', { name: 'Test read' }))

    expect(await screen.findByRole('alert')).toHaveTextContent('access denied to secret')
  })

  it('loads AWS SM accounts and requires a password before switching one back to manual', async () => {
    // 使用 secret 期間 Maestro 沒有存密碼；切回手動不填密碼，該角色就沒有密碼可用，必須擋下儲存。
    const secretConnection: DBConnection = {
      ...connection,
      credentials: [{
        id: 1, db_connection_id: 5, credential_role: 'readonly', username: '', encryption_key_version: 1,
        created_at: '2026-06-09T10:00:00Z', updated_at: '2026-06-09T10:00:00Z', has_password: false, secret_ref: 'example/db/readonly',
      }],
    }
    mockedListDBConnections.mockResolvedValue({ connections: [secretConnection] })
    renderPage()

    await waitFor(() => expect(screen.getAllByText('analytics').length).toBeGreaterThan(0))
    expect(screen.getByText('AWS SM 1/1')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Edit' }))
    expect(screen.getByLabelText('Secret name or ARN')).toHaveValue('example/db/readonly')

    fireEvent.click(within(screen.getByRole('radiogroup', { name: 'Credential source for Read-only account' })).getByRole('radio', { name: 'Manual' }))
    fireEvent.change(screen.getByLabelText('Readonly Username'), { target: { value: 'db_readonly_prod' } })
    expect(screen.getByText('Enter a password for Read-only account before saving: it is switching from AWS SM back to manual credentials.')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Save Changes' })).toBeDisabled()
  })

  it('requires the affected role password when editing an endpoint', async () => {
    mockedPatchDBConnection.mockResolvedValue(connection)

    renderPage()

    await waitFor(() => expect(screen.getAllByText('analytics').length).toBeGreaterThan(0))
    fireEvent.click(screen.getByRole('button', { name: 'Edit' }))
    fireEvent.change(screen.getByLabelText('Readonly Host'), { target: { value: 'new-db.internal' } })

    expect(screen.getByText('Readonly endpoint changed. Re-enter the readonly password before saving.')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Save Changes' })).toBeDisabled()

    fireEvent.change(screen.getByLabelText('Readonly Password'), { target: { value: 'secret' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save Changes' }))

    await waitFor(() => expect(mockedPatchDBConnection).toHaveBeenCalledWith(5, expect.objectContaining({
      readonly_host: 'new-db.internal',
      password: 'secret',
      credentials: [{ credential_role: 'readonly', username: 'readonly', password: 'secret' }],
    })))
  })

  it('keeps the database field hidden for mysql and always submits null', async () => {
    mockedCreateDBConnection.mockResolvedValue(connection)

    renderPage()

    await waitFor(() => expect(screen.getAllByText('analytics').length).toBeGreaterThan(0))
    fireEvent.click(screen.getByRole('button', { name: 'New Connection' }))
    expect(screen.queryByLabelText('Database Name')).not.toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'mysql-conn' } })
    fireEvent.change(screen.getByLabelText('Readonly Host'), { target: { value: 'db.internal' } })
    fireEvent.change(screen.getByLabelText('Readonly Port'), { target: { value: '3306' } })
    fireEvent.change(screen.getByLabelText('Readonly Username'), { target: { value: 'root' } })
    fireEvent.change(screen.getByLabelText('Readonly Password'), { target: { value: 'secret' } })
    fireEvent.click(screen.getByRole('button', { name: 'Create Connection' }))

    await waitFor(() => expect(mockedCreateDBConnection).toHaveBeenCalledWith({
      name: 'mysql-conn',
      db_type: 'mysql',
      host: 'db.internal',
      port: 3306,
      readonly_host: 'db.internal',
      readonly_port: 3306,
      readwrite_host: '',
      readwrite_port: 3306,
      database_name: null,
      username: 'root',
      password: 'secret',
      ssl_mode: 'prefer',
      credentials: [{ credential_role: 'readonly', username: 'root', password: 'secret' }],
    }))
  })

  it('calls the delete API after confirmation', async () => {
    mockedListDBConnections
      .mockResolvedValueOnce({ connections: [connection] })
      .mockResolvedValueOnce({ connections: [] })
    mockedDeleteDBConnection.mockResolvedValue(undefined)

    renderPage()

    await waitFor(() => expect(screen.getAllByText('analytics').length).toBeGreaterThan(0))
    fireEvent.click(screen.getByRole('button', { name: 'Delete' }))
    fireEvent.click(screen.getByRole('button', { name: 'Confirm Delete' }))

    await waitFor(() => expect(mockedDeleteDBConnection).toHaveBeenCalledWith(5))
  })

  it('supports pagination for the connection list', async () => {
    mockedListDBConnections.mockResolvedValue({
      connections: Array.from({ length: 21 }, (_, index) => ({
        ...connection,
        id: index + 1,
        name: `conn-${index + 1}`,
        created_at: `2026-06-${String(index + 1).padStart(2, '0')}T10:00:00Z`,
        updated_at: `2026-06-${String(index + 1).padStart(2, '0')}T10:00:00Z`,
      })),
    })

    renderPage()

    await waitFor(() => expect(screen.getByText('conn-21')).toBeInTheDocument())
    expect(screen.queryByText('conn-1')).not.toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Next' }))

    await waitFor(() => expect(screen.getByText('conn-1')).toBeInTheDocument())
    expect(screen.queryByText('conn-21')).not.toBeInTheDocument()
  })
})
