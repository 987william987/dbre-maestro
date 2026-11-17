import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useAuth } from '@/shared/auth/AuthContext'
import { ApiError } from '@/shared/api/client'
import * as api from '@/modules/data-archive/api'
import { DataArchivePage } from '@/modules/data-archive/pages/DataArchivePage'
import { DEFAULT_LOCALE, i18n } from '@/shared/i18n/i18n'
import { MAESTRO_REALTIME_EVENT } from '@/shared/realtime/events'

vi.mock('@/shared/auth/AuthContext', () => ({ useAuth: vi.fn() }))
vi.mock('@/modules/data-archive/api', async () => {
  const actual = await vi.importActual<typeof import('@/modules/data-archive/api')>('@/modules/data-archive/api')
  return {
    ...actual,
    getArchiveReadiness: vi.fn(), listArchiveConnections: vi.fn(), listArchiveDatabases: vi.fn(), listArchiveTables: vi.fn(), listArchiveIndexes: vi.fn(),
    previewArchive: vi.fn(), listArchiveTasks: vi.fn(), getArchiveTask: vi.fn(), createArchiveTask: vi.fn(), updateArchiveTask: vi.fn(),
    setArchiveTaskActive: vi.fn(), deleteArchiveTask: vi.fn(), startArchiveRun: vi.fn(), getArchiveRun: vi.fn(), listArchiveRunEvents: vi.fn(), stopArchiveRun: vi.fn(),
  }
})

const mockedAuth = vi.mocked(useAuth)
const mockedAPI = vi.mocked(api)

function task(overrides: Partial<api.ArchiveTask> = {}): api.ArchiveTask {
  return { id: 5, name: 'spot_order cleanup', mode: 'purge', source_connection_id: 1, source_database: 'app', source_table: 'orders', where_clause: '`status`=5', tool_options: { limit: 5000, sleep_coef: 0.1 }, schedule_type: 'cron', cron_expression: '0 3 * * *', timezone: 'Asia/Taipei', is_active: true, next_run_at: '2026-10-22T19:00:00Z', created_by: 7, updated_by: 7, version: 3, created_at: '2026-10-21T00:00:00Z', updated_at: '2026-10-21T00:00:00Z', ...overrides }
}
function run(overrides: Partial<api.ArchiveRun> = {}): api.ArchiveRun {
  return { id: 21, run_no: 2, task_id: 5, trigger_type: 'manual', status: 'running', forced_kill: false, queued_at: '2026-10-21T00:00:00Z', started_at: '2026-10-21T00:00:01Z', ...overrides }
}
function preview(overrides: Partial<api.ArchivePreview> = {}): api.ArchivePreview {
  return { preview_token: 'tok-1', expires_at: new Date(Date.now() + 10 * 60 * 1000).toISOString(), normalized_where: '`status`=5', options: { limit: 5000, sleep_coef: 0.1 }, explain: { key: 'PRIMARY', type: 'range', estimated_rows: 5000 }, estimate: { key: '', type: 'ALL', estimated_rows: 1250000 }, dry_run_statements: ['SELECT /*!40001 SQL_NO_CACHE */ `id` FROM `app`.`orders` FORCE INDEX(`PRIMARY`) WHERE (`status`=5) ORDER BY `id` LIMIT 5000'], warnings: [], source_version: '8.0.39', ...overrides }
}

// ConfirmDialog renders last, so its button is the last one with that name.
function dialogButton(name: string) {
  const buttons = screen.getAllByRole('button', { name })
  return buttons[buttons.length - 1]
}

function choose(label: string, option: string) {
  fireEvent.click(screen.getByRole('button', { name: label }))
  fireEvent.click(screen.getByRole('option', { name: option }))
}

async function fillPurge(labels = { connection: 'Source connection', database: 'Source database', table: 'Source table', name: 'Name', where: 'WHERE condition' }) {
  fireEvent.change(screen.getByLabelText(labels.name), { target: { value: 'spot_order cleanup' } })
  await waitFor(() => expect(mockedAPI.listArchiveConnections).toHaveBeenCalled())
  choose(labels.connection, 'app')
  await waitFor(() => expect(mockedAPI.listArchiveDatabases).toHaveBeenCalledWith(1, expect.anything()))
  choose(labels.database, 'app')
  await waitFor(() => expect(mockedAPI.listArchiveTables).toHaveBeenCalled())
  choose(labels.table, 'orders')
  fireEvent.change(screen.getByLabelText(labels.where), { target: { value: 'status = 5' } })
}

describe('DataArchivePage', () => {
  beforeEach(async () => {
    await i18n.changeLanguage(DEFAULT_LOCALE)
    vi.clearAllMocks()
    mockedAuth.mockReturnValue({ user: { permissions: ['data_archive.read', 'data_archive.execute'] } } as ReturnType<typeof useAuth>)
    mockedAPI.getArchiveReadiness.mockResolvedValue({ enabled: true, tool: { available: true, version: '3.7.1' } })
    mockedAPI.listArchiveTasks.mockResolvedValue({ items: [], total: 0 })
    mockedAPI.listArchiveConnections.mockResolvedValue([{ id: 1, name: 'app' }, { id: 2, name: 'archive' }])
    mockedAPI.listArchiveDatabases.mockResolvedValue(['app', 'archive'])
    mockedAPI.listArchiveTables.mockResolvedValue(['orders'])
    mockedAPI.listArchiveIndexes.mockResolvedValue([{ name: 'PRIMARY', unique: true, columns: ['id'] }, { name: 'idx_ct', unique: false, columns: ['created_time', 'status'] }, { name: 'uk_order_no', unique: true, columns: ['order_no'] }])
    mockedAPI.listArchiveRunEvents.mockResolvedValue([])
  })

  it('lists tasks with schedule details', async () => {
    mockedAPI.listArchiveTasks.mockResolvedValue({ items: [task(), task({ id: 6, name: 'move once', mode: 'move_same_instance', dest_database: 'archive', dest_table: 'orders', schedule_type: 'once', cron_expression: undefined, is_active: false })], total: 2 })
    render(<DataArchivePage />)
    expect(await screen.findByText('spot_order cleanup')).toBeInTheDocument()
    expect(screen.getByText('pt-archiver 3.7.1')).toBeInTheDocument()
    expect(screen.getByText('0 3 * * *')).toBeInTheDocument()
    expect(screen.getByText('→ archive.orders', { exact: false })).toBeInTheDocument()
    expect(screen.getByText('Run manually')).toBeInTheDocument()
  })

  it('shows the empty state, a disabled-feature warning and list errors', async () => {
    mockedAPI.getArchiveReadiness.mockResolvedValue({ enabled: false, tool: { available: false } })
    render(<DataArchivePage />)
    expect(await screen.findByText('No archive tasks yet.')).toBeInTheDocument()
    expect(screen.getByText(/disabled in Settings/)).toBeInTheDocument()
    expect(screen.getByText(/pt-archiver is not available/)).toBeInTheDocument()
    // Preview stays disabled while the feature is off.
    fireEvent.click(screen.getByRole('button', { name: 'New task' }))
    await fillPurge()
    expect(screen.getByRole('button', { name: 'Preview' })).toBeDisabled()
  })

  it('reports a failed task list', async () => {
    mockedAPI.listArchiveTasks.mockRejectedValue(new ApiError(500, 'list archive tasks failed', null))
    render(<DataArchivePage />)
    expect(await screen.findByText('list archive tasks failed')).toBeInTheDocument()
  })

  // Translated UI must still send stable codes and the user's own SQL.
  it('creates a scheduled purge in zh-TW after preview and typed confirmation', async () => {
    await i18n.changeLanguage('zh-TW')
    mockedAPI.previewArchive.mockResolvedValue(preview())
    mockedAPI.createArchiveTask.mockResolvedValue(task())
    render(<DataArchivePage />)
    fireEvent.click(await screen.findByRole('button', { name: '新增任務' }))
    await fillPurge({ connection: '來源連線', database: '來源資料庫', table: '來源資料表', name: '名稱', where: 'WHERE 條件' })
    choose('排程類型', 'Cron 排程')
    fireEvent.change(screen.getByLabelText('Cron 表達式'), { target: { value: '0 3 * * *' } })
    fireEvent.click(screen.getByRole('button', { name: '預覽' }))
    expect(await screen.findByText('`status`=5')).toBeInTheDocument()
    expect(mockedAPI.previewArchive).toHaveBeenCalledWith({ mode: 'purge', source: { connection_id: 1, database: 'app', table: 'orders' }, where: 'status = 5', options: { limit: 5000, sleep_coef: 0.1 } }, expect.anything())
    fireEvent.click(screen.getByRole('button', { name: '建立任務' }))
    const typed = await screen.findByLabelText('來源資料表名稱確認')
    const confirm = dialogButton('建立任務')
    expect(confirm).toBeDisabled()
    fireEvent.change(typed, { target: { value: 'order' } })
    expect(confirm).toBeDisabled()
    fireEvent.change(typed, { target: { value: 'orders' } })
    fireEvent.click(confirm)
    await waitFor(() => expect(mockedAPI.createArchiveTask).toHaveBeenCalledWith({
      mode: 'purge', source: { connection_id: 1, database: 'app', table: 'orders' }, where: 'status = 5', options: { limit: 5000, sleep_coef: 0.1 },
      name: 'spot_order cleanup', schedule_type: 'cron', cron_expression: '0 3 * * *', timezone: 'Asia/Taipei', preview_token: 'tok-1',
    }))
    expect(await screen.findByText('已建立任務 spot_order cleanup。')).toBeInTheDocument()
  })

  it('keeps the form and shows the backend reason when saving fails', async () => {
    mockedAPI.previewArchive.mockResolvedValue(preview())
    mockedAPI.createArchiveTask.mockRejectedValue(new ApiError(409, 'destination table already belongs to another archive task', null))
    render(<DataArchivePage />)
    fireEvent.click(await screen.findByRole('button', { name: 'New task' }))
    await fillPurge()
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Create task' }))
    fireEvent.change(await screen.findByLabelText('Source table name confirmation'), { target: { value: 'orders' } })
    fireEvent.click(dialogButton('Create task'))
    expect(await screen.findByText('destination table already belongs to another archive task')).toBeInTheDocument()
    expect(screen.getByLabelText('Name')).toHaveValue('spot_order cleanup')
  })

  // A preview is bound to the exact definition; edits void it, and a slow
  // response for an older definition must not resurrect it.
  it('drops the preview when the definition changes, including late responses', async () => {
    let resolve: (value: api.ArchivePreview) => void = () => undefined
    mockedAPI.previewArchive.mockImplementation(() => new Promise((done) => { resolve = done }))
    render(<DataArchivePage />)
    fireEvent.click(await screen.findByRole('button', { name: 'New task' }))
    await fillPurge()
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    fireEvent.change(screen.getByLabelText('WHERE condition'), { target: { value: 'status = 4' } })
    await act(async () => { resolve(preview()) })
    expect(screen.queryByText('`status`=5')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Create task' })).not.toBeInTheDocument()

    mockedAPI.previewArchive.mockResolvedValue(preview({ normalized_where: '`status`=4' }))
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    expect(await screen.findByText('`status`=4')).toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('Rows per batch'), { target: { value: '1000' } })
    expect(screen.queryByText('`status`=4')).not.toBeInTheDocument()
  })

  it('blocks saving once the preview token expired', async () => {
    mockedAPI.previewArchive.mockResolvedValue(preview({ expires_at: new Date(Date.now() - 1000).toISOString() }))
    render(<DataArchivePage />)
    fireEvent.click(await screen.findByRole('button', { name: 'New task' }))
    await fillPurge()
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    expect(await screen.findByText(/preview expired/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Create task' })).toBeDisabled()
  })

  // Move modes delete chunks by key range, so only unique indexes are offered.
  it('offers only unique indexes and a destination for move modes', async () => {
    render(<DataArchivePage />)
    fireEvent.click(await screen.findByRole('button', { name: 'New task' }))
    await fillPurge()
    await waitFor(() => expect(mockedAPI.listArchiveIndexes).toHaveBeenCalled())
    fireEvent.click(screen.getByRole('button', { name: 'Index' }))
    expect(screen.getByRole('option', { name: 'idx_ct (created_time, status)' })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('option', { name: 'PRIMARY (default)' }))
    choose('Mode', 'Move (same instance)')
    expect(screen.getByRole('heading', { name: 'Destination' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Destination connection' })).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Index' }))
    expect(screen.queryByRole('option', { name: 'idx_ct (created_time, status)' })).not.toBeInTheDocument()
    expect(screen.getByRole('option', { name: 'uk_order_no (order_no)' })).toBeInTheDocument()
  })

  it('hides mutations for read-only users', async () => {
    mockedAuth.mockReturnValue({ user: { permissions: ['data_archive.read'] } } as ReturnType<typeof useAuth>)
    mockedAPI.listArchiveTasks.mockResolvedValue({ items: [task()], total: 1 })
    render(<DataArchivePage />)
    await screen.findByText('spot_order cleanup')
    expect(screen.queryByRole('button', { name: 'Run spot_order cleanup now' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Delete spot_order cleanup' })).not.toBeInTheDocument()
    expect(screen.getByRole('switch', { name: 'Enable schedule for spot_order cleanup' })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: 'New task' }))
    await fillPurge()
    expect(screen.getByRole('button', { name: 'Preview' })).toBeDisabled()
  })

  it('runs, deletes and toggles a task with the current version', async () => {
    const current = task()
    mockedAPI.listArchiveTasks.mockResolvedValue({ items: [current], total: 1 })
    mockedAPI.startArchiveRun.mockResolvedValue(run({ id: 30, run_no: 3, status: 'queued' }))
    mockedAPI.getArchiveTask.mockResolvedValue({ task: current, runs: [] })
    mockedAPI.deleteArchiveTask.mockResolvedValue({ deleted: true })
    mockedAPI.setArchiveTaskActive.mockResolvedValue({ ...current, is_active: false })
    render(<DataArchivePage />)
    fireEvent.click(await screen.findByRole('button', { name: 'Run spot_order cleanup now' }))
    await screen.findByText('Run archive task')
    fireEvent.click(dialogButton('Run now'))
    await waitFor(() => expect(mockedAPI.startArchiveRun).toHaveBeenCalledWith(5))
    // Runs are numbered per task; the table-wide id (30) would reveal how many runs exist overall.
    expect(await screen.findByText('Run #3 of spot_order cleanup queued.')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('switch', { name: 'Enable schedule for spot_order cleanup' }))
    await waitFor(() => expect(mockedAPI.setArchiveTaskActive).toHaveBeenCalledWith(current, false))

    fireEvent.click(screen.getByRole('button', { name: 'Delete spot_order cleanup' }))
    await screen.findByText('Delete archive task')
    fireEvent.click(dialogButton('Delete'))
    await waitFor(() => expect(mockedAPI.deleteArchiveTask).toHaveBeenCalledWith(current))
  })

  it('shows a busy-source rejection when running a task', async () => {
    mockedAPI.listArchiveTasks.mockResolvedValue({ items: [task()], total: 1 })
    mockedAPI.startArchiveRun.mockRejectedValue(new ApiError(409, 'the source table already has a queued or running archive run', null))
    render(<DataArchivePage />)
    fireEvent.click(await screen.findByRole('button', { name: 'Run spot_order cleanup now' }))
    await screen.findByText('Run archive task')
    fireEvent.click(dialogButton('Run now'))
    expect(await screen.findByText('the source table already has a queued or running archive run')).toBeInTheDocument()
  })

  // An active run is polled until it ends; stop asks pt-archiver to finish its batch.
  // Live state comes from SSE pushes, not timers: only an event naming the open
  // task or run (or a stream reconnect) re-reads it, and nothing polls.
  it('refreshes an open run from realtime events and stops it', async () => {
    const realtime = (event: string, data: unknown) => act(() => { window.dispatchEvent(new CustomEvent(MAESTRO_REALTIME_EVENT, { detail: { event, data } })) })
    mockedAPI.listArchiveTasks.mockResolvedValue({ items: [task()], total: 1 })
    mockedAPI.getArchiveTask.mockResolvedValue({ task: task(), runs: [run()] })
    mockedAPI.getArchiveRun.mockResolvedValue(run())
    mockedAPI.listArchiveRunEvents.mockResolvedValue([{ id: 1, run_id: 21, event_type: 'progress', rows_processed: 2000, created_at: '2026-10-21T00:00:30Z' }])
    mockedAPI.stopArchiveRun.mockResolvedValue(run({ status: 'stop_requested' }))
    render(<DataArchivePage />)
    fireEvent.click(await screen.findByRole('button', { name: 'View runs of spot_order cleanup' }))
    fireEvent.click(await screen.findByRole('button', { name: 'View run #2' }))
    expect(await screen.findByRole('heading', { name: 'Run #2' })).toBeInTheDocument()
    expect(screen.getByText('2,000')).toBeInTheDocument()

    const runCalls = mockedAPI.getArchiveRun.mock.calls.length
    const taskCalls = mockedAPI.getArchiveTask.mock.calls.length
    await new Promise((done) => setTimeout(done, 2300))
    expect(mockedAPI.getArchiveRun.mock.calls.length).toBe(runCalls)
    realtime('data_archive.run.updated', { task_id: 9, run_id: 99 })
    expect(mockedAPI.getArchiveRun.mock.calls.length).toBe(runCalls)
    expect(mockedAPI.getArchiveTask.mock.calls.length).toBe(taskCalls)

    mockedAPI.getArchiveRun.mockResolvedValue(run({ status: 'running' }))
    mockedAPI.listArchiveRunEvents.mockResolvedValue([{ id: 2, run_id: 21, event_type: 'progress', rows_processed: 5000, created_at: '2026-10-21T00:00:40Z' }])
    realtime('data_archive.run.updated', { task_id: 5, run_id: 21 })
    expect(await screen.findByText('5,000')).toBeInTheDocument()
    expect(mockedAPI.getArchiveTask.mock.calls.length).toBe(taskCalls + 1)

    fireEvent.click(screen.getByRole('button', { name: 'Stop' }))
    await screen.findByText('Stop run')
    fireEvent.click(dialogButton('Stop'))
    await waitFor(() => expect(mockedAPI.stopArchiveRun).toHaveBeenCalledWith(21))

    mockedAPI.getArchiveRun.mockResolvedValue(run({ status: 'stopped', why_quit: 'Exiting because sentinel file /w/sentinel exists.', rows_deleted: 3000, completed_at: '2026-10-21T00:01:00Z' }))
    realtime('ready', { ok: true })
    expect(await screen.findByText('Exiting because sentinel file /w/sentinel exists.')).toBeInTheDocument()
  })

  // pt-archiver --sleep only takes whole seconds; a decimal must be caught in the
  // form with an explanation instead of failing as an opaque request error.
  it('explains sleep modes, accepts only whole seconds and scrolls to the preview', async () => {
    const scrollIntoView = vi.fn()
    Element.prototype.scrollIntoView = scrollIntoView
    mockedAPI.previewArchive.mockResolvedValue(preview())
    render(<DataArchivePage />)
    fireEvent.click(await screen.findByRole('button', { name: 'New task' }))
    await fillPurge()
    expect(screen.getByText(/previous SELECT time × this multiple/)).toBeInTheDocument()
    choose('Sleep mode', 'Fixed seconds')
    fireEvent.change(screen.getByRole('spinbutton', { name: 'Sleep between batches' }), { target: { value: '0.5' } })
    expect(screen.getByText(/must be a whole number from 0 to 60/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Preview' })).toBeDisabled()
    fireEvent.change(screen.getByRole('spinbutton', { name: 'Sleep between batches' }), { target: { value: '2' } })
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    await waitFor(() => expect(mockedAPI.previewArchive).toHaveBeenCalledWith(expect.objectContaining({ options: expect.objectContaining({ sleep_seconds: 2 }) }), expect.anything()))
    expect(await screen.findByText('`status`=5')).toBeInTheDocument()
    expect(scrollIntoView).toHaveBeenCalled()
  })

  // Going back to the list abandons the edit, so the second tab offers a new task again.
  it('leaves edit mode when returning to the task list', async () => {
    mockedAPI.listArchiveTasks.mockResolvedValue({ items: [task()], total: 1 })
    render(<DataArchivePage />)
    fireEvent.click(await screen.findByRole('button', { name: 'Edit spot_order cleanup' }))
    expect(screen.getAllByRole('button', { name: 'Edit spot_order cleanup' })).toHaveLength(1)
    expect(screen.queryByRole('button', { name: 'New task' })).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Tasks' }))
    expect(await screen.findByRole('button', { name: 'New task' })).toBeInTheDocument()
  })

  // A skipped scheduled run must say why in words and keep the backend detail,
  // otherwise a DBA cannot tell what to fix before the next schedule.
  it('shows why a scheduled run was skipped and scrolls to what was opened', async () => {
    const scrollIntoView = vi.fn()
    Element.prototype.scrollIntoView = scrollIntoView
    const skipped = run({ status: 'skipped', trigger_type: 'schedule', started_at: undefined, completed_at: '2026-10-21T00:00:00Z', skip_reason: 'schema_incompatible', error_message: 'source_index_missing: index idx_ct does not exist' })
    mockedAPI.listArchiveTasks.mockResolvedValue({ items: [task()], total: 1 })
    mockedAPI.getArchiveTask.mockResolvedValue({ task: task(), runs: [skipped] })
    mockedAPI.getArchiveRun.mockResolvedValue(skipped)
    render(<DataArchivePage />)
    fireEvent.click(await screen.findByRole('button', { name: 'View runs of spot_order cleanup' }))
    expect(await screen.findByText('Table structure changed and the task no longer fits it')).toBeInTheDocument()
    await waitFor(() => expect(scrollIntoView).toHaveBeenCalledTimes(1))
    fireEvent.click(screen.getByRole('button', { name: 'View run #2' }))
    expect(await screen.findByText('Skip reason')).toBeInTheDocument()
    expect(screen.getByText('source_index_missing: index idx_ct does not exist')).toBeInTheDocument()
    await waitFor(() => expect(scrollIntoView).toHaveBeenCalledTimes(2))
  })
})
