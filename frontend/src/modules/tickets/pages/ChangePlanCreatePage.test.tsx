import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '@/shared/api/client'
import { ChangePlanCreatePage } from '@/modules/tickets/pages/ChangePlanCreatePage'
import { DEFAULT_LOCALE, i18n } from '@/shared/i18n/i18n'

const { navigate } = vi.hoisted(() => ({ navigate: vi.fn() }))
vi.mock('react-router-dom', async () => ({ ...await vi.importActual<typeof import('react-router-dom')>('react-router-dom'), useNavigate: () => navigate }))
vi.mock('@uiw/react-codemirror', () => ({ default: (props: { value: string; onChange: (value: string) => void; 'aria-label'?: string }) => <textarea aria-label={props['aria-label']} value={props.value} onChange={(event) => props.onChange(event.target.value)} /> }))
vi.mock('@/shared/theme/ThemeContext', () => ({ useTheme: () => ({ resolvedMode: 'light' }) }))
vi.mock('@/modules/tickets/api', () => ({ listConnections: vi.fn(), listTicketDatabases: vi.fn(), previewChangePlan: vi.fn(), createChangePlan: vi.fn(), submitChangePlan: vi.fn(), getChangePlanContinuation: vi.fn() }))
import { createChangePlan, getChangePlanContinuation, listConnections, listTicketDatabases, previewChangePlan, submitChangePlan } from '@/modules/tickets/api'

const longDDL = `CREATE TABLE users (
  id BIGINT PRIMARY KEY,
  email VARCHAR(255) NOT NULL,
  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
)`
const preview = {
  title: 'Release', description: null, preview_hash: 'hash-1', full_review_status: 'passed' as const,
  stages: [
    { position: 1, name: 'Stage 1 - DDL', items: [{ position: 1, ticket_type: 'ddl' as const, db_connection_id: 1, database_name: 'app', title: 'Stage 1', sql_content: longDDL, statements: [{ seq: 1, kind: 'create', raw_sql: longDDL, normalized_sql: longDDL, status: 'warn' as const, message: '[warn] CREATE TABLE requires a table comment', review_mode: 'real' as const, scan_rows_confidence: 'not_applicable' as const }], full_review_status: 'passed' as const }] },
    { position: 2, name: 'Stage 2 - DML', items: [{ position: 1, ticket_type: 'dml' as const, db_connection_id: 2, database_name: 'analytics', title: 'Stage 2', sql_content: 'INSERT INTO events VALUES (1)', statements: [
      { seq: 1, kind: 'insert', raw_sql: "insert into events values ('測試')", normalized_sql: "INSERT INTO `events` VALUES (_UTF8MB4'測試')", status: 'pass' as const, review_mode: 'real' as const, scan_rows_confidence: 'trusted' as const, scan_rows: 12, tables: [{ table_name: 'events', row_count: 585, data_size_bytes: 6442450944 }] },
      { seq: 2, kind: 'update', raw_sql: 'update new_events set ready = 1', normalized_sql: 'UPDATE `new_events` SET `ready`=1', status: 'warn' as const, review_mode: 'prospective' as const, scan_rows_confidence: 'untrusted' as const, scan_rows: null, reason_code: 'schema_changed_upstream', message: 'Reviewed against the prospective schema.' },
    ], full_review_status: 'passed' as const }] },
  ],
}

describe('ChangePlanCreatePage', () => {
  beforeEach(async () => {
    await i18n.changeLanguage(DEFAULT_LOCALE)
    vi.clearAllMocks()
    vi.mocked(listConnections).mockResolvedValue({ connections: [
      { id: 1, name: 'primary', db_type: 'mysql', host: 'db', port: 3306, username: 'user', encryption_key_version: 1, ssl_mode: 'prefer', created_by: 1, created_at: '', updated_at: '' },
      { id: 2, name: 'reporting', db_type: 'postgres', host: 'pg', port: 5432, username: 'user', encryption_key_version: 1, ssl_mode: 'prefer', created_by: 1, created_at: '', updated_at: '' },
    ] })
    vi.mocked(listTicketDatabases).mockImplementation(async (connectionID) => ({ databases: [{ name: connectionID === 1 ? 'app' : 'analytics' }] }))
    vi.mocked(previewChangePlan).mockResolvedValue(preview)
  })

  async function selectTarget(block: number, connection: string, database: string) {
    fireEvent.click(screen.getByRole('button', { name: `SQL block ${block} connection` }))
    fireEvent.click(await screen.findByRole('option', { name: connection }))
    await waitFor(() => expect(listTicketDatabases).toHaveBeenCalled())
    fireEvent.click(screen.getByRole('button', { name: `SQL block ${block} database` }))
    fireEvent.click(await screen.findByRole('option', { name: database }))
  }

  async function fillTwoBlocks() {
    await screen.findByRole('button', { name: 'SQL block 1 connection' })
    fireEvent.change(screen.getByLabelText('Plan title'), { target: { value: 'Release' } })
    await selectTarget(1, 'primary', 'app')
    fireEvent.change(screen.getByLabelText('SQL block 1'), { target: { value: longDDL } })
    fireEvent.click(screen.getByRole('button', { name: 'Add SQL block' }))
    await selectTarget(2, 'reporting', 'analytics')
    fireEvent.change(screen.getByLabelText('SQL block 2'), { target: { value: 'INSERT INTO events VALUES (1)' } })
  }

  it('groups connection choices by database type like Single Ticket', async () => {
    render(<MemoryRouter><ChangePlanCreatePage /></MemoryRouter>)
    fireEvent.click(await screen.findByRole('button', { name: 'SQL block 1 connection' }))

    expect(screen.getByText('MySQL')).toBeInTheDocument()
    expect(screen.getByText('PgSQL')).toBeInTheDocument()
    expect(screen.getByRole('option', { name: 'primary' })).toBeInTheDocument()
    expect(screen.getByRole('option', { name: 'reporting' })).toBeInTheDocument()
  })

  it('sends ordered multi-target SQL blocks and renders a read-only stage preview', async () => {
    render(<MemoryRouter><ChangePlanCreatePage /></MemoryRouter>)
    await fillTwoBlocks()
    fireEvent.click(screen.getByRole('button', { name: 'SQL Review' }))

    await screen.findByText('Review Results')
    expect(previewChangePlan).toHaveBeenCalledWith(expect.objectContaining({
      sql_blocks: [
        expect.objectContaining({ position: 1, db_connection_id: 1, database_name: 'app' }),
        expect.objectContaining({ position: 2, db_connection_id: 2, database_name: 'analytics' }),
      ],
    }), expect.any(AbortSignal))
    expect(screen.getByRole('button', { name: 'Continue to Stage Preview' })).toBeEnabled()
    expect(screen.queryByRole('button', { name: 'Add stage' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /Move item/ })).not.toBeInTheDocument()
    expect(screen.queryByText(/Runs after/)).not.toBeInTheDocument()
    expect(screen.queryByText('3. Review')).not.toBeInTheDocument()
    expect(screen.queryByText('Review Mode')).not.toBeInTheDocument()
    expect(screen.queryByText('Confidence')).not.toBeInTheDocument()
    expect(screen.getAllByText('Table Rows').length).toBeGreaterThan(0)
    expect(screen.getAllByText('Table Size').length).toBeGreaterThan(0)
    expect(screen.getAllByText('Message').length).toBeGreaterThan(0)
    expect(screen.getByText('585')).toBeInTheDocument()
    expect(screen.getByText('6.00 GB')).toBeInTheDocument()
    expect(screen.getByText('12')).toBeInTheDocument()
    expect(screen.getAllByText('pass').length).toBeGreaterThan(0)
    expect(screen.getAllByText('warn')).toHaveLength(2)
    for (const badge of screen.getAllByText('warn')) {
      expect(badge).toHaveClass('bg-amber-50', 'text-amber-700')
    }
    expect(screen.getByText('[warn] CREATE TABLE requires a table comment')).toBeInTheDocument()
    expect(screen.queryByText('passed')).not.toBeInTheDocument()
    expect(screen.getByText("insert into events values ('測試')")).toBeInTheDocument()
    expect(screen.queryByText(/_UTF8MB4/)).not.toBeInTheDocument()
    expect(screen.queryByText('schema_changed_upstream')).not.toBeInTheDocument()
    expect(screen.getByText('Uses an upstream schema change. Scan rows will be checked before execution.')).toBeInTheDocument()
    // The untrusted note is added to, not substituted for, the statement's own review findings.
    expect(screen.getByText('Reviewed against the prospective schema.')).toBeInTheDocument()
    const sqlCell = screen.getByText("insert into events values ('測試')").closest('td')
    expect(sqlCell).toHaveClass('min-w-0', 'overflow-hidden')
    expect(sqlCell?.closest('table')).toHaveClass('min-w-[980px]', 'w-full', 'table-fixed')

    fireEvent.click(screen.getByRole('button', { name: 'Show full review statement 1 SQL' }))
    expect(screen.getByRole('button', { name: 'Collapse review statement 1 SQL' })).toBeInTheDocument()
    expect(screen.queryByText('Collapse SQL')).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Continue to Stage Preview' }))
    expect(await screen.findByText('Stage 1: DDL')).toBeInTheDocument()
    expect(screen.getByText('primary')).toBeInTheDocument()
    expect(screen.getByText('reporting')).toBeInTheDocument()
    expect(screen.queryByText('Table Rows')).not.toBeInTheDocument()
  })

  // Ordinary tickets show the DDL execution method even when the statement passes; Change Plan items run the
  // same shadow rules and must show the same note.
  it('shows review notes for passed statements such as the DDL execution method', async () => {
    vi.mocked(previewChangePlan).mockResolvedValue({
      ...preview,
      stages: [{ ...preview.stages[0], items: [{ ...preview.stages[0].items[0], statements: [{ ...preview.stages[0].items[0].statements[0], status: 'pass' as const, message: '執行方式：INSTANT（只改 metadata，不重建表）' }] }] }],
    })
    render(<MemoryRouter><ChangePlanCreatePage /></MemoryRouter>)
    await fillTwoBlocks()
    fireEvent.click(screen.getByRole('button', { name: 'SQL Review' }))

    expect(await screen.findByText('執行方式：INSTANT（只改 metadata，不重建表）')).toBeInTheDocument()
  })

  it('submits the exact read-only stage preview without a redundant review step', async () => {
    vi.mocked(createChangePlan).mockResolvedValue({ id: 7 } as never)
    vi.mocked(submitChangePlan).mockResolvedValue({ id: 7 } as never)
    render(<MemoryRouter><ChangePlanCreatePage /></MemoryRouter>)
    await fillTwoBlocks()
    fireEvent.click(screen.getByRole('button', { name: 'SQL Review' }))
    await screen.findByText('Review Results')
    fireEvent.click(screen.getByRole('button', { name: 'Continue to Stage Preview' }))
    await screen.findByText('Stage 1: DDL')
    fireEvent.click(await screen.findByRole('button', { name: 'Submit change plan' }))

    await waitFor(() => expect(createChangePlan).toHaveBeenCalledWith(expect.objectContaining({ preview_hash: 'hash-1', stages: preview.stages })))
    expect(previewChangePlan).toHaveBeenCalledTimes(1)
    expect(submitChangePlan).toHaveBeenCalledWith(7, 'hash-1')
    expect(navigate).toHaveBeenCalledWith('/tickets/change-plans/7', { replace: true })
  })

  it('shows submit failures without leaving the reviewed plan', async () => {
    vi.mocked(createChangePlan).mockRejectedValue(new ApiError(409, 'preview is stale', { error_code: 'preview_stale' }))
    render(<MemoryRouter><ChangePlanCreatePage /></MemoryRouter>)
    await fillTwoBlocks()
    fireEvent.click(screen.getByRole('button', { name: 'SQL Review' }))
    await screen.findByText('Review Results')
    fireEvent.click(screen.getByRole('button', { name: 'Continue to Stage Preview' }))
    await screen.findByText('Stage 1: DDL')
    fireEvent.click(await screen.findByRole('button', { name: 'Submit change plan' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('preview is stale')
  })

  it('shows an attributed SQL review error in the review table instead of the SQL block alert', async () => {
    vi.mocked(previewChangePlan).mockRejectedValueOnce(new ApiError(422, 'SQL contains an invalid or unknown statement', {
      code: 'mixed_or_unknown_statement',
      error: 'SQL contains an invalid or unknown statement',
      block_position: 2,
    }))
    render(<MemoryRouter><ChangePlanCreatePage /></MemoryRouter>)
    await fillTwoBlocks()
    fireEvent.click(screen.getByRole('button', { name: 'SQL Review' }))

    expect(await screen.findByText('Review Results')).toBeInTheDocument()
    expect(screen.getByText('SQL review did not pass. Fix the issues before submitting.')).toBeInTheDocument()
    expect(screen.getByText('Failed')).toBeInTheDocument()
    expect(screen.getByText('error')).toBeInTheDocument()
    expect(screen.getByText('SQL contains an invalid or unknown statement')).toBeInTheDocument()
    expect(screen.getAllByText('INSERT INTO events VALUES (1)')).toHaveLength(2)
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Continue to Stage Preview' })).toBeDisabled()

    fireEvent.change(screen.getByLabelText('SQL block 2'), { target: { value: 'INSERT INTO events VALUES (2)' } })
    expect(screen.queryByText('Review Results')).not.toBeInTheDocument()
  })

  it('keeps preview errors without a block position at plan level', async () => {
    vi.mocked(previewChangePlan).mockRejectedValueOnce(new ApiError(422, 'SQL block positions must be contiguous', {
      code: 'invalid_stage_order',
      error: 'SQL block positions must be contiguous',
    }))
    render(<MemoryRouter><ChangePlanCreatePage /></MemoryRouter>)
    await fillTwoBlocks()
    fireEvent.click(screen.getByRole('button', { name: 'SQL Review' }))

    const planError = await screen.findByRole('alert')
    expect(planError).toHaveTextContent('SQL block positions must be contiguous')
    expect(planError.closest('section')).toBeNull()
  })

  it('aborts an in-flight preview when leaving the page so stale data cannot update it', async () => {
    vi.mocked(previewChangePlan).mockReturnValueOnce(new Promise(() => undefined))
    const { unmount } = render(<MemoryRouter><ChangePlanCreatePage /></MemoryRouter>)
    await screen.findByRole('button', { name: 'SQL block 1 connection' })
    fireEvent.change(screen.getByLabelText('Plan title'), { target: { value: 'Release' } })
    await selectTarget(1, 'primary', 'app')
    fireEvent.change(screen.getByLabelText('SQL block 1'), { target: { value: 'CREATE TABLE users(id int)' } })
    fireEvent.click(screen.getByRole('button', { name: 'SQL Review' }))
    await waitFor(() => expect(previewChangePlan).toHaveBeenCalledTimes(1))
    const signal = vi.mocked(previewChangePlan).mock.calls[0][1]
    expect(signal?.aborted).toBe(false)
    unmount()
    expect(signal?.aborted).toBe(true)
  })

  it('renders only the change-plan form without an in-page mode switch', async () => {
    render(<MemoryRouter><ChangePlanCreatePage /></MemoryRouter>)
    const titleInput = await screen.findByLabelText('Plan title')
    const sqlInput = screen.getByLabelText('SQL block 1')
    const reviewButton = screen.getByRole('button', { name: 'SQL Review' })
    expect(titleInput.closest('label')).not.toHaveClass('font-semibold')
    expect(sqlInput.closest('label')).not.toHaveClass('font-semibold')
    expect(screen.getByText('Title')).toHaveClass('font-semibold')
    expect(screen.getByText('Target Instance')).toHaveClass('font-semibold')
    expect(screen.getByText('Target Database')).toHaveClass('font-semibold')
    expect(screen.getByText('SQL Content 1', { selector: 'p' })).toHaveClass('font-semibold')
    expect(screen.getAllByText('*')).toHaveLength(4)
    expect(reviewButton).toBeDisabled()
    expect(reviewButton).toHaveClass('disabled:cursor-not-allowed')
    expect(screen.queryByRole('note', { name: 'Change Plan Beta warning' })).not.toBeInTheDocument()
    expect(screen.queryByText('SQL blocks execute from top to bottom. Confirm the order before preview; the generated Stage Plan is read-only.')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Single Ticket' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Change Plan' })).not.toBeInTheDocument()
  })

  it('loads remaining SQL into an editable continuation draft without submitting it', async () => {
    vi.mocked(getChangePlanContinuation).mockResolvedValue({ source_change_plan_id: 4, source_plan_no: 'CP-004', title: 'Release - continuation', description: null, sql_blocks: [{ position: 1, db_connection_id: 1, database_name: 'app', sql_content: 'ALTER TABLE smoke_test ADD COLUMN name VARCHAR(30)' }] })
    render(<MemoryRouter initialEntries={['/tickets/change-plans/new?continueFrom=4']}><ChangePlanCreatePage /></MemoryRouter>)

    expect(await screen.findByDisplayValue('Release - continuation')).toBeInTheDocument()
    expect(screen.getByLabelText('SQL block 1')).toHaveValue('ALTER TABLE smoke_test ADD COLUMN name VARCHAR(30)')
    expect(screen.getByRole('link', { name: 'CP-004' })).toHaveAttribute('href', '/tickets/change-plans/4')
    expect(createChangePlan).not.toHaveBeenCalled()
    expect(submitChangePlan).not.toHaveBeenCalled()
  })

  it('繁中建立流程保留 SQL 與 preview payload 原值', async () => {
    await i18n.changeLanguage('zh-TW')
    render(<MemoryRouter><ChangePlanCreatePage /></MemoryRouter>)

    fireEvent.change(await screen.findByLabelText('計畫標題'), { target: { value: 'Release 原始標題' } })
    fireEvent.click(screen.getByRole('button', { name: 'SQL 區塊 1 連線' }))
    fireEvent.click(await screen.findByRole('option', { name: 'primary' }))
    await waitFor(() => expect(listTicketDatabases).toHaveBeenCalledWith(1))
    fireEvent.click(screen.getByRole('button', { name: 'SQL 區塊 1 資料庫' }))
    fireEvent.click(await screen.findByRole('option', { name: 'app' }))
    const originalSQL = "insert into events values ('測試')"
    fireEvent.change(screen.getByLabelText('SQL 區塊 1'), { target: { value: originalSQL } })
    fireEvent.click(screen.getByRole('button', { name: 'SQL 審查' }))

    await screen.findByText('審查結果')
    expect(previewChangePlan).toHaveBeenCalledWith(expect.objectContaining({
      title: 'Release 原始標題',
      sql_blocks: [expect.objectContaining({ db_connection_id: 1, database_name: 'app', sql_content: originalSQL })],
    }), expect.any(AbortSignal))
    expect(screen.getAllByText("insert into events values ('測試')")).toHaveLength(2)

    cleanup()
    await i18n.changeLanguage(DEFAULT_LOCALE)
  })
})
