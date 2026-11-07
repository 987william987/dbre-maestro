import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { oneDark } from '@codemirror/theme-one-dark'
import { NewTicketPage } from '@/modules/tickets/pages/NewTicketPage'
import { DEFAULT_LOCALE, i18n } from '@/shared/i18n/i18n'

const { captureCodeMirrorProps, mockedNavigate, themeState } = vi.hoisted(() => ({
  captureCodeMirrorProps: vi.fn(),
  mockedNavigate: vi.fn(),
  themeState: { resolvedMode: 'light' as 'light' | 'dark' },
}))

vi.mock('@uiw/react-codemirror', () => ({
  default: (props: {
    value: string
    onChange: (value: string) => void
    editable?: boolean
    readOnly?: boolean
    basicSetup?: { lineNumbers?: boolean; highlightActiveLine?: boolean }
    placeholder?: string
    extensions?: unknown[]
    theme?: unknown
    'aria-label'?: string
  }) => {
    captureCodeMirrorProps(props)
    return (
      <textarea
        aria-label={props['aria-label']}
        value={props.value}
        onChange={(event) => props.onChange(event.target.value)}
        disabled={props.editable === false || props.readOnly === true}
        placeholder={props.placeholder}
      />
    )
  },
}))

vi.mock('react-router-dom', async () => {
  const actual = await vi.importActual<typeof import('react-router-dom')>('react-router-dom')
  return {
    ...actual,
    useNavigate: () => mockedNavigate,
  }
})

vi.mock('@/shared/theme/ThemeContext', () => ({
  useTheme: () => themeState,
}))

vi.mock('@/modules/tickets/api', () => ({
  createTicket: vi.fn(),
  listConnections: vi.fn(),
  listTicketDatabases: vi.fn(),
  reviewTicketSQL: vi.fn(),
}))

import { createTicket, listConnections, listTicketDatabases, reviewTicketSQL } from '@/modules/tickets/api'

const mockedCreateTicket = vi.mocked(createTicket)
const mockedListConnections = vi.mocked(listConnections)
const mockedListTicketDatabases = vi.mocked(listTicketDatabases)
const mockedReviewTicketSQL = vi.mocked(reviewTicketSQL)

describe('NewTicketPage', () => {
  beforeEach(async () => {
    await i18n.changeLanguage(DEFAULT_LOCALE)
    captureCodeMirrorProps.mockClear()
    mockedNavigate.mockReset()
    mockedCreateTicket.mockReset()
    mockedListConnections.mockReset()
    mockedListTicketDatabases.mockReset()
    mockedReviewTicketSQL.mockReset()
    themeState.resolvedMode = 'light'

    mockedListConnections.mockResolvedValue({
      connections: [
        {
          id: 1,
          name: 'orders-primary',
          db_type: 'mysql',
          host: 'orders-primary.internal',
          port: 3306,
          database_name: 'orders',
          username: 'readonly',
          encryption_key_version: 1,
          ssl_mode: 'prefer',
          extra_params: null,
          created_by: 1,
          created_at: '2026-01-01T00:00:00Z',
          updated_at: '2026-01-01T00:00:00Z',
        },
        {
          id: 2,
          name: 'cache-primary',
          db_type: 'redis',
          host: 'cache-primary.internal',
          port: 6379,
          database_name: null,
          username: 'default',
          encryption_key_version: 1,
          ssl_mode: 'disable',
          extra_params: null,
          created_by: 1,
          created_at: '2026-01-01T00:00:00Z',
          updated_at: '2026-01-01T00:00:00Z',
        },
      ],
    })

    mockedCreateTicket.mockResolvedValue({
      id: 99,
      ticket_no: 'T-099',
      title: 'Add index',
      description: null,
      sql_content: 'ALTER TABLE orders ADD INDEX idx_status (status);',
      ticket_type: 'ddl',
      db_connection_id: 1,
      status: 'pending_review',
      submitter_id: 1,
      created_at: '2026-01-01T00:00:00Z',
      updated_at: '2026-01-01T00:00:00Z',
    })
    mockedReviewTicketSQL.mockResolvedValue({
      passed: true,
      results: [
        {
          id: 1,
          ticket_id: 0,
          seq: 1,
          sql_stmt: 'ALTER TABLE orders ADD INDEX idx_status (status)',
          phase: 'validation',
          scan_rows: 0,
          status: 'pass',
          message: null,
        },
      ],
    })
    mockedListTicketDatabases.mockResolvedValue({
      databases: [{ name: 'orders' }, { name: 'orders_archive' }],
    })
  })

  it('renders only the single-ticket form without an in-page mode switch', async () => {
    render(<MemoryRouter initialEntries={['/tickets/new?ticket_type=dml']}><NewTicketPage /></MemoryRouter>)

    expect(await screen.findByText('Ticket Info')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Single Ticket' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Change Plan' })).not.toBeInTheDocument()
  })

  it('uses a line-numbered CodeMirror editor without changing SQL form state', async () => {
    render(
      <MemoryRouter>
        <NewTicketPage />
      </MemoryRouter>,
    )

    expect(await screen.findByText('Ticket Info')).toBeInTheDocument()
    expect(captureCodeMirrorProps.mock.lastCall?.[0]).toMatchObject({
      basicSetup: { lineNumbers: true, highlightActiveLine: true },
      placeholder: 'Enter SQL statements...',
    })

    const editor = screen.getByLabelText('SQL Content')
    fireEvent.change(editor, { target: { value: 'alter table orders add column note varchar(255);' } })
    fireEvent.click(screen.getByRole('button', { name: 'Format' }))

    expect((editor as HTMLTextAreaElement).value).toContain('ALTER TABLE')
    expect(screen.getByRole('button', { name: 'Format' })).not.toBeDisabled()
  })

  it('切換顯示模式時只更新 CodeMirror theme，不重建 dialect extensions', async () => {
    const renderPage = () => (
      <MemoryRouter>
        <NewTicketPage />
      </MemoryRouter>
    )
    const { rerender } = render(renderPage())

    expect(await screen.findByText('Ticket Info')).toBeInTheDocument()
    const extensionsBeforeThemeChange = captureCodeMirrorProps.mock.lastCall?.[0].extensions
    expect(captureCodeMirrorProps.mock.lastCall?.[0].theme).toBe('light')
    expect(extensionsBeforeThemeChange).toBeDefined()

    themeState.resolvedMode = 'dark'
    rerender(renderPage())

    expect(captureCodeMirrorProps.mock.lastCall?.[0].theme).toBe(oneDark)
    expect(captureCodeMirrorProps.mock.lastCall?.[0].extensions).toBe(extensionsBeforeThemeChange)
  })

  it('renders English copy and target db labels without host or port', async () => {
    render(
      <MemoryRouter>
        <NewTicketPage />
      </MemoryRouter>,
    )

    expect(await screen.findByText('Ticket Info')).toBeInTheDocument()
    expect(screen.getByPlaceholderText('e.g. Add index, backfill order status')).toBeInTheDocument()
    expect(screen.getByPlaceholderText('Add context, affected scope, rollback plan, and execution considerations.')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Target Instance' }))
    expect(await screen.findByRole('option', { name: 'Not Selected' })).toBeInTheDocument()
    expect(screen.getByText('MySQL')).toBeInTheDocument()
    const option = screen.getByRole('option', { name: 'orders-primary' })
    expect(option).toBeInTheDocument()
    expect(screen.queryByText(/orders-primary\.internal/)).not.toBeInTheDocument()
    expect(screen.queryByText(/3306/)).not.toBeInTheDocument()
    fireEvent.click(option)
    await waitFor(() => expect(mockedListTicketDatabases).toHaveBeenCalledWith(1))
    await waitFor(() => expect(screen.getByRole('button', { name: 'Target Database' })).toHaveTextContent('orders'))
  })

  it('filters long database dropdowns by typing into the combined search field', async () => {
    mockedListTicketDatabases.mockResolvedValueOnce({
      databases: [
        { name: 'bot' },
        { name: 'bot-key-manage' },
        { name: 'dev_assets_server' },
        { name: 'dev_cms' },
        { name: 'billing' },
        { name: 'orders_archive' },
        { name: 'reporting' },
        { name: 'warehouse' },
        { name: 'william' },
      ],
    })

    render(
      <MemoryRouter>
        <NewTicketPage />
      </MemoryRouter>,
    )

    expect(await screen.findByText('Ticket Info')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Target Instance' }))
    fireEvent.click(await screen.findByRole('option', { name: 'orders-primary' }))
    await waitFor(() => expect(mockedListTicketDatabases).toHaveBeenCalledWith(1))

    fireEvent.click(screen.getByRole('button', { name: 'Target Database' }))
    fireEvent.change(await screen.findByLabelText('Target Database search'), { target: { value: 'will' } })

    expect(screen.getByRole('option', { name: 'william' })).toBeInTheDocument()
    expect(screen.queryByRole('option', { name: 'warehouse' })).not.toBeInTheDocument()

    fireEvent.click(screen.getByRole('option', { name: 'william' }))
    expect(screen.getByRole('button', { name: 'Target Database' })).toHaveTextContent('william')
  })

  it('prefills fields from a failed ticket reapply draft', async () => {
    render(
      <MemoryRouter initialEntries={[{
        pathname: '/tickets/new',
        state: {
          reapplyTicket: {
            title: 'Retry data patch',
            description: 'Original execution failed',
            ticketType: 'dml',
            dbConnectionId: 1,
            databaseName: 'orders_archive',
            sqlContent: 'UPDATE users SET flagged = 1 WHERE id < 10;',
          },
        },
      }]}>
        <NewTicketPage />
      </MemoryRouter>,
    )

    expect(await screen.findByDisplayValue('Retry data patch')).toBeInTheDocument()
    expect(screen.getByDisplayValue('Original execution failed')).toBeInTheDocument()
    expect(screen.getByDisplayValue('UPDATE users SET flagged = 1 WHERE id < 10;')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Ticket Type' })).toHaveTextContent('DML')
    await waitFor(() => expect(screen.getByRole('button', { name: 'Target Instance' })).toHaveTextContent('orders-primary'))
    await waitFor(() => expect(screen.getByRole('button', { name: 'Target Database' })).toHaveTextContent('orders_archive'))
    expect(screen.getByRole('button', { name: 'Submit Ticket' })).toBeDisabled()
  })

  it('shows Redis instances for query access tickets', async () => {
    render(
      <MemoryRouter initialEntries={['/tickets/new?ticket_type=query_access']}>
        <NewTicketPage />
      </MemoryRouter>,
    )

    expect(await screen.findByText('Query Access Scope')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Query Access Rule 1 Instance' }))

    expect(screen.getByText('MySQL')).toBeInTheDocument()
    expect(screen.getByText('Redis')).toBeInTheDocument()
    expect(screen.getByRole('option', { name: 'cache-primary' })).toBeInTheDocument()
  })

  it('keeps submit disabled until instance, database, and SQL review are completed', async () => {
    render(
      <MemoryRouter>
        <NewTicketPage />
      </MemoryRouter>,
    )

    expect(await screen.findByText('Ticket Info')).toBeInTheDocument()

    fireEvent.change(screen.getByLabelText(/Title/i), { target: { value: 'Add index' } })
    fireEvent.change(screen.getByLabelText('SQL Content'), { target: { value: 'ALTER TABLE orders ADD INDEX idx_status (status);' } })

    expect(screen.getByRole('button', { name: 'Submit Ticket' })).toBeDisabled()

    fireEvent.click(screen.getByRole('button', { name: 'Target Instance' }))
    fireEvent.click(await screen.findByRole('option', { name: 'orders-primary' }))
    await waitFor(() => expect(mockedListTicketDatabases).toHaveBeenCalledWith(1))

    expect(screen.getByRole('button', { name: 'Submit Ticket' })).toBeDisabled()

    fireEvent.click(screen.getByRole('button', { name: 'SQL Review' }))
    await waitFor(() => expect(mockedReviewTicketSQL).toHaveBeenCalled())
    expect(screen.getByRole('button', { name: 'Submit Ticket' })).not.toBeDisabled()
  })

  it('uses the left expand control for long SQL review statements', async () => {
    const longSQL = 'ALTER TABLE orders ADD INDEX idx_status_created_at_customer_id (status, created_at, customer_id), ADD INDEX idx_status_updated_at_customer_id (status, updated_at, customer_id);'
    mockedReviewTicketSQL.mockResolvedValueOnce({
      passed: true,
      results: [
        {
          id: 1,
          ticket_id: 0,
          seq: 1,
          sql_stmt: longSQL,
          phase: 'validation',
          scan_rows: 0,
          status: 'pass',
          message: null,
        },
      ],
    })

    render(
      <MemoryRouter>
        <NewTicketPage />
      </MemoryRouter>,
    )

    expect(await screen.findByText('Ticket Info')).toBeInTheDocument()

    fireEvent.change(screen.getByLabelText(/Title/i), { target: { value: 'Add index' } })
    fireEvent.change(screen.getByLabelText('SQL Content'), { target: { value: longSQL } })
    fireEvent.click(screen.getByRole('button', { name: 'Target Instance' }))
    fireEvent.click(await screen.findByRole('option', { name: 'orders-primary' }))
    await waitFor(() => expect(mockedListTicketDatabases).toHaveBeenCalledWith(1))

    fireEvent.click(screen.getByRole('button', { name: 'SQL Review' }))

    const expandButton = await screen.findByRole('button', { name: /Show full SQL statement 1/i })
    expect(screen.queryByRole('button', { name: /^Show full SQL$/i })).not.toBeInTheDocument()

    fireEvent.click(expandButton)

    expect(screen.getByRole('button', { name: /Collapse SQL statement 1/i })).toBeInTheDocument()
  })

  it('shows concise review summary and keeps detailed checks collapsed by default', async () => {
    mockedReviewTicketSQL.mockResolvedValueOnce({
      passed: false,
      results: [
        {
          id: 1,
          ticket_id: 0,
          seq: 1,
          sql_stmt: 'ALTER TABLE orders ADD INDEX idx_status (status)',
          phase: 'parser',
          statement_kind: 'alter',
          object_type: 'table',
          tables: [{ table_name: 'orders', row_count: 123456, data_size_bytes: 2147483648 }],
          scan_rows: 0,
          status: 'pass',
          message: null,
        },
        {
          id: 2,
          ticket_id: 0,
          seq: 1,
          sql_stmt: 'ALTER TABLE orders ADD INDEX idx_status (status)',
          phase: 'validation',
          validation_method: 'shadow_mysql',
          validation_stage: 'execute',
          statement_kind: 'alter',
          object_type: 'table',
          tables: [{ table_name: 'orders', row_count: 123456, data_size_bytes: 2147483648 }],
          scan_rows: 0,
          status: 'error',
          message: 'CREATE TABLE missing comment; CREATE TABLE must use utf8mb4 charset',
        },
      ],
    })

    render(
      <MemoryRouter>
        <NewTicketPage />
      </MemoryRouter>,
    )

    expect(await screen.findByText('Ticket Info')).toBeInTheDocument()

    fireEvent.change(screen.getByLabelText(/Title/i), { target: { value: 'Add index' } })
    fireEvent.change(screen.getByLabelText('SQL Content'), { target: { value: 'ALTER TABLE orders ADD INDEX idx_status (status);' } })
    fireEvent.click(screen.getByRole('button', { name: 'Target Instance' }))
    fireEvent.click(await screen.findByRole('option', { name: 'orders-primary' }))
    await waitFor(() => expect(mockedListTicketDatabases).toHaveBeenCalledWith(1))
    fireEvent.click(screen.getByRole('button', { name: 'SQL Review' }))

    expect(await screen.findByText('Summary')).toBeInTheDocument()
    expect(screen.getByText('123,456')).toBeInTheDocument()
    expect(screen.getByText('2.00 GB')).toBeInTheDocument()
    expect(screen.getByText(/CREATE TABLE missing comment/)).toBeInTheDocument()
    expect(screen.getByText(/CREATE TABLE must use utf8mb4 charset/)).toBeInTheDocument()
    expect(screen.queryByText('Scan Rows')).not.toBeInTheDocument()
    expect(screen.queryByText('Parser Results')).not.toBeInTheDocument()
    expect(screen.queryByText('Validation Results')).not.toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Show detailed checks' }))

    expect(screen.getByText('Parser Results')).toBeInTheDocument()
    expect(screen.getByText('Validation Results')).toBeInTheDocument()
  })

  // Most standard rules are warnings (prohibited in principle) and do not block submission; showing them in
  // the same red as blocking errors in the detailed checks would read as "this ticket cannot be submitted".
  it('shows warning results in amber, not red, in the detailed checks', async () => {
    mockedReviewTicketSQL.mockResolvedValueOnce({
      passed: true,
      results: [{
        id: 2,
        ticket_id: 0,
        seq: 1,
        sql_stmt: 'CREATE TABLE t (id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY)',
        phase: 'validation',
        validation_method: 'static_rule',
        statement_kind: 'create',
        object_type: 'table',
        scan_rows: 0,
        status: 'warn',
        message: '[warn] 主鍵欄位 id 不是 BIGINT UNSIGNED',
      }],
    })

    render(
      <MemoryRouter>
        <NewTicketPage />
      </MemoryRouter>,
    )

    expect(await screen.findByText('Ticket Info')).toBeInTheDocument()
    fireEvent.change(screen.getByLabelText(/Title/i), { target: { value: 'Create table' } })
    fireEvent.change(screen.getByLabelText('SQL Content'), { target: { value: 'CREATE TABLE t (id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY);' } })
    fireEvent.click(screen.getByRole('button', { name: 'Target Instance' }))
    fireEvent.click(await screen.findByRole('option', { name: 'orders-primary' }))
    await waitFor(() => expect(mockedListTicketDatabases).toHaveBeenCalledWith(1))
    fireEvent.click(screen.getByRole('button', { name: 'SQL Review' }))
    expect(await screen.findByText('Summary')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Show detailed checks' }))

    const validationTable = screen.getByText('Validation Results').parentElement!
    const badge = within(validationTable).getAllByText('warn').find((element) => element.className.includes('rounded-full'))!
    expect(badge.className).toContain('amber')
    expect(badge.className).not.toContain('text-danger')
  })

  it('shows scan rows in the review summary for DML tickets', async () => {
    mockedReviewTicketSQL.mockResolvedValueOnce({
      passed: true,
      results: [
        {
          id: 1,
          ticket_id: 0,
          seq: 1,
          sql_stmt: 'UPDATE orders SET status = "closed" WHERE id = 1',
          phase: 'validation',
          statement_kind: 'update',
          object_type: 'table',
          tables: [{ table_name: 'orders', row_count: 10, data_size_bytes: 1024 }],
          validation_method: 'explain_mysql',
          scan_rows: 42,
          status: 'pass',
          message: null,
        },
      ],
    })

    render(
      <MemoryRouter>
        <NewTicketPage />
      </MemoryRouter>,
    )

    expect(await screen.findByText('Ticket Info')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Ticket Type' }))
    fireEvent.click(await screen.findByRole('option', { name: 'DML' }))
    fireEvent.change(screen.getByLabelText(/Title/i), { target: { value: 'Update order' } })
    fireEvent.change(screen.getByLabelText('SQL Content'), { target: { value: 'UPDATE orders SET status = "closed" WHERE id = 1;' } })
    fireEvent.click(screen.getByRole('button', { name: 'Target Instance' }))
    fireEvent.click(await screen.findByRole('option', { name: 'orders-primary' }))
    await waitFor(() => expect(mockedListTicketDatabases).toHaveBeenCalledWith(1))
    fireEvent.click(screen.getByRole('button', { name: 'SQL Review' }))

    expect(await screen.findByText('Scan Rows')).toBeInTheDocument()
    expect(screen.getByText('42')).toBeInTheDocument()
  })

  it('submits the selected connection id and database name', async () => {
    render(
      <MemoryRouter>
        <NewTicketPage />
      </MemoryRouter>,
    )

    expect(await screen.findByText('Ticket Info')).toBeInTheDocument()

    fireEvent.change(screen.getByLabelText(/Title/i), { target: { value: 'Add index' } })
    fireEvent.change(screen.getByLabelText('SQL Content'), { target: { value: 'ALTER TABLE orders ADD INDEX idx_status (status);' } })
    fireEvent.click(screen.getByRole('button', { name: 'Target Instance' }))
    fireEvent.click(await screen.findByRole('option', { name: 'orders-primary' }))
    await waitFor(() => expect(mockedListTicketDatabases).toHaveBeenCalledWith(1))
    fireEvent.click(screen.getByRole('button', { name: 'SQL Review' }))
    await waitFor(() => expect(mockedReviewTicketSQL).toHaveBeenCalled())
    fireEvent.click(screen.getByRole('button', { name: 'Submit Ticket' }))

    await waitFor(() => {
      expect(mockedCreateTicket).toHaveBeenCalledWith({
        title: 'Add index',
        description: null,
        sql_content: 'ALTER TABLE orders ADD INDEX idx_status (status);',
        ticket_type: 'ddl',
        db_connection_id: 1,
        database_name: 'orders',
      })
    })
    expect(mockedNavigate).toHaveBeenCalledWith('/tickets/T-099', { replace: true })
  })

  it('shows database index selector for redis tickets', async () => {
    mockedListTicketDatabases.mockResolvedValueOnce({
      databases: [{ name: '0' }, { name: '1' }, { name: '2' }],
    })

    render(
      <MemoryRouter>
        <NewTicketPage />
      </MemoryRouter>,
    )

    expect(await screen.findByText('Ticket Info')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Ticket Type' }))
    fireEvent.click(await screen.findByRole('option', { name: 'Redis' }))

    fireEvent.click(screen.getByRole('button', { name: 'Target Instance' }))
    await waitFor(() => expect(screen.getAllByText('Redis').length).toBeGreaterThan(1))
    fireEvent.click(await screen.findByRole('option', { name: 'cache-primary' }))

    await waitFor(() => expect(mockedListTicketDatabases).toHaveBeenCalledWith(2))
    await waitFor(() => expect(screen.getByRole('button', { name: 'Target Database Index' })).toHaveTextContent('Not Selected'))
  })

  it('繁中提交流程仍送出原始 ticket enum、SQL 與 target identifiers', async () => {
    await i18n.changeLanguage('zh-TW')

    try {
      render(
        <MemoryRouter>
          <NewTicketPage />
        </MemoryRouter>,
      )

      expect(await screen.findByText('工單資訊')).toBeInTheDocument()
      fireEvent.change(screen.getByLabelText(/標題/), { target: { value: 'Add raw index' } })
      fireEvent.change(screen.getByLabelText('SQL 內容'), { target: { value: 'ALTER TABLE orders ADD INDEX idx_raw (status);' } })
      fireEvent.click(screen.getByRole('button', { name: '目標實例' }))
      fireEvent.click(await screen.findByRole('option', { name: 'orders-primary' }))
      await waitFor(() => expect(mockedListTicketDatabases).toHaveBeenCalledWith(1))

      fireEvent.click(screen.getByRole('button', { name: 'SQL 審查' }))
      await waitFor(() => {
        expect(mockedReviewTicketSQL).toHaveBeenCalledWith({
          sql_content: 'ALTER TABLE orders ADD INDEX idx_raw (status);',
          ticket_type: 'ddl',
          db_connection_id: 1,
          database_name: 'orders',
        })
      })
      expect(screen.getByText('審查結果')).toBeInTheDocument()
      expect(screen.getByText('摘要')).toBeInTheDocument()
      expect(screen.getAllByText('通過').length).toBeGreaterThan(0)
      fireEvent.click(screen.getByRole('button', { name: '提交工單' }))

      await waitFor(() => {
        expect(mockedCreateTicket).toHaveBeenCalledWith({
          title: 'Add raw index',
          description: null,
          sql_content: 'ALTER TABLE orders ADD INDEX idx_raw (status);',
          ticket_type: 'ddl',
          db_connection_id: 1,
          database_name: 'orders',
        })
      })
    } finally {
      cleanup()
      await i18n.changeLanguage(DEFAULT_LOCALE)
    }
  })

  it('切換語言只更新固定文案，不重新載入資料庫連線', async () => {
    render(
      <MemoryRouter>
        <NewTicketPage />
      </MemoryRouter>,
    )
    expect(await screen.findByText('Ticket Info')).toBeInTheDocument()
    await waitFor(() => expect(mockedListConnections).toHaveBeenCalledTimes(1))

    try {
      await act(() => i18n.changeLanguage('zh-TW'))
      expect(screen.getByText('工單資訊')).toBeInTheDocument()
      expect(mockedListConnections).toHaveBeenCalledTimes(1)
    } finally {
      cleanup()
      await i18n.changeLanguage(DEFAULT_LOCALE)
    }
  })
})
