import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router-dom'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ChangePlanDetailPage } from '@/modules/tickets/pages/ChangePlanDetailPage'
import { ApiError } from '@/shared/api/client'
import { DEFAULT_LOCALE, i18n } from '@/shared/i18n/i18n'
import { MAESTRO_REALTIME_EVENT } from '@/shared/realtime/events'

vi.mock('@/shared/auth/AuthContext', () => ({ useAuth: vi.fn() }))
vi.mock('@/modules/tickets/api', () => ({ getChangePlan: vi.fn(), withdrawChangePlan: vi.fn(), retryChangePlan: vi.fn() }))
import { useAuth } from '@/shared/auth/AuthContext'
import { getChangePlan, retryChangePlan, withdrawChangePlan } from '@/modules/tickets/api'

const activePlan = { id: 4, plan_no: 'CP-004', title: 'Release', submitter_id: 1, status: 'active' as const, created_at: '', updated_at: '', stages: [{ id: 1, change_plan_id: 4, position: 1, name: 'Schema', status: 'active' as const, items: [{ id: 2, change_plan_stage_id: 1, position: 1, ticket_type: 'ddl' as const, db_connection_id: 1, db_connection_name: 'Primary MySQL', database_name: 'app', title: 'Create users', sql_content: 'CREATE TABLE users(id int)', status: 'ticket_created' as const, ticket_id: 99 }] }] }

describe('ChangePlanDetailPage', () => {
  beforeEach(async () => {
    await i18n.changeLanguage(DEFAULT_LOCALE)
    vi.clearAllMocks()
    vi.mocked(getChangePlan).mockResolvedValue(activePlan)
    vi.mocked(useAuth).mockReturnValue({ user: { id: 1, username: 'owner', authGroups: ['developer'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true }, status: 'authenticated', accessToken: 'token', isAuthenticated: true, login: vi.fn(), logout: vi.fn(), clearAuth: vi.fn() })
  })

  // Plan state arrives over SSE instead of a 3-second timer: only an event for
  // this plan (or a stream reconnect) re-reads it, and nothing listens after unmount.
  it('refreshes from change plan events, links materialized tickets, and stops listening on unmount', async () => {
    const realtime = (event: string, data: unknown) => act(() => { window.dispatchEvent(new CustomEvent(MAESTRO_REALTIME_EVENT, { detail: { event, data } })) })
    const intervalSpy = vi.spyOn(window, 'setInterval')
    const { unmount } = render(<MemoryRouter initialEntries={['/tickets/change-plans/4']}><Routes><Route path="/tickets/change-plans/:id" element={<ChangePlanDetailPage />} /></Routes></MemoryRouter>)
    expect(await screen.findByRole('link', { name: 'CP-004' })).toHaveAttribute('href', '/tickets/change-plans/4')
    expect(screen.getByText('Beta')).toBeInTheDocument()
    const childTicketLink = screen.getByRole('link', { name: 'Open child ticket' })
    expect(childTicketLink).toHaveAttribute('href', '/tickets/99')
    expect(screen.getByRole('heading', { name: 'Schema' }).parentElement).toContainElement(childTicketLink)
    expect(intervalSpy.mock.calls.some((call) => call[1] === 3000)).toBe(false)

    realtime('change_plan.updated', { plan_id: 5 })
    expect(getChangePlan).toHaveBeenCalledTimes(1)
    realtime('change_plan.updated', { plan_id: 4 })
    await waitFor(() => expect(getChangePlan).toHaveBeenCalledTimes(2))
    realtime('ready', { ok: true })
    await waitFor(() => expect(getChangePlan).toHaveBeenCalledTimes(3))

    unmount()
    realtime('change_plan.updated', { plan_id: 4 })
    expect(getChangePlan).toHaveBeenCalledTimes(3)
    intervalSpy.mockRestore()
  })

  it('shows permission failures without starting background polling', async () => {
    const intervalSpy = vi.spyOn(window, 'setInterval')
    vi.mocked(getChangePlan).mockRejectedValue(new ApiError(403, 'You do not have access to this change plan.', { code: 'change_plan_not_found' }))
    render(<MemoryRouter initialEntries={['/tickets/change-plans/4']}><Routes><Route path="/tickets/change-plans/:id" element={<ChangePlanDetailPage />} /></Routes></MemoryRouter>)

    expect(await screen.findByRole('alert')).toHaveTextContent('You do not have access to this change plan.')
    expect(intervalSpy.mock.calls.some((call) => call[1] === 3000)).toBe(false)
    intervalSpy.mockRestore()
  })

  it('shows each Stage child ticket status in the Stage header', async () => {
    vi.mocked(getChangePlan).mockResolvedValue({
      ...activePlan,
      current_stage_position: 1,
      stages: [
        { ...activePlan.stages[0], name: 'Review', items: [{ ...activePlan.stages[0].items[0], id: 11, ticket_id: 101, child_ticket_no: 'TK-101', child_ticket_status: 'pending_review' }] },
        { ...activePlan.stages[0], id: 2, position: 2, name: 'Execute', items: [{ ...activePlan.stages[0].items[0], id: 12, change_plan_stage_id: 2, ticket_id: 102, child_ticket_no: 'TK-102', child_ticket_status: 'pending_execution' }] },
        { ...activePlan.stages[0], id: 3, position: 3, name: 'Running', items: [{ ...activePlan.stages[0].items[0], id: 13, change_plan_stage_id: 3, ticket_id: 103, child_ticket_no: 'TK-103', child_ticket_status: 'executing' }] },
        { ...activePlan.stages[0], id: 4, position: 4, name: 'Done', items: [{ ...activePlan.stages[0].items[0], id: 14, change_plan_stage_id: 4, ticket_id: 104, child_ticket_no: 'TK-104', child_ticket_status: 'completed' }] },
      ],
    })
    render(<MemoryRouter initialEntries={['/tickets/change-plans/4']}><Routes><Route path="/tickets/change-plans/:id" element={<ChangePlanDetailPage />} /></Routes></MemoryRouter>)

    expect(await screen.findByText('Pending Review')).toBeInTheDocument()
    expect(screen.getByText('Pending Execution')).toBeInTheDocument()
    expect(screen.getByText('Executing')).toBeInTheDocument()
    expect(screen.getByText('Completed')).toBeInTheDocument()
    expect(screen.getAllByRole('link', { name: /TK-/ })).toHaveLength(4)
    expect(screen.queryByText('SQL Review')).not.toBeInTheDocument()
    expect(screen.queryByText('Prospective schema')).not.toBeInTheDocument()
    expect(screen.queryByText('Scan rows untrusted')).not.toBeInTheDocument()
  })

  it('labels execution precheck failure separately from database execution failure', async () => {
    vi.mocked(getChangePlan).mockResolvedValue({
      ...activePlan,
      status: 'failed',
      current_stage_position: 1,
      stable_error_code: 'execution_precheck_failed',
      error_summary: 'statement 1: target column does not exist',
      stages: [{ ...activePlan.stages[0], status: 'failed', items: [{ ...activePlan.stages[0].items[0], status: 'blocked', execution_precheck_status: 'failed', stable_error_code: 'execution_precheck_failed', error_summary: 'statement 1: target column does not exist' }] }],
    })
    render(<MemoryRouter initialEntries={['/tickets/change-plans/4']}><Routes><Route path="/tickets/change-plans/:id" element={<ChangePlanDetailPage />} /></Routes></MemoryRouter>)

    const stage = (await screen.findByRole('heading', { name: 'Schema' })).closest('section')
    expect(stage).not.toBeNull()
    expect(within(stage!).getByText('Failed')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: /Stage 1 · Execution precheck Failed/ })).toHaveAttribute('href', '#stage-1')
    expect(screen.getByText('Execution precheck failed')).toBeInTheDocument()
    expect(screen.getByText('statement 1: target column does not exist')).toBeInTheDocument()
    expect(screen.queryByText('Execution failed')).not.toBeInTheDocument()
  })

  it('shows each child outcome once instead of repeating the terminal Plan stage status', async () => {
    vi.mocked(getChangePlan).mockResolvedValue({
      ...activePlan,
      status: 'failed',
      current_stage_position: 1,
      stable_error_code: 'upstream_ticket_blocked',
      stages: [
        { ...activePlan.stages[0], name: 'Stage 1 - DML', status: 'failed', items: [{ ...activePlan.stages[0].items[0], child_ticket_status: 'failed' }] },
        { ...activePlan.stages[0], id: 2, position: 2, name: 'Stage 2 - DDL', status: 'failed', items: [{ ...activePlan.stages[0].items[0], id: 3, change_plan_stage_id: 2, child_ticket_status: 'withdrawn' }] },
        { ...activePlan.stages[0], id: 3, position: 3, name: 'Stage 3 - DML', status: 'failed', items: [{ ...activePlan.stages[0].items[0], id: 4, change_plan_stage_id: 3, child_ticket_status: 'rejected' }] },
      ],
    })
    render(<MemoryRouter initialEntries={['/tickets/change-plans/4']}><Routes><Route path="/tickets/change-plans/:id" element={<ChangePlanDetailPage />} /></Routes></MemoryRouter>)

    const failedStage = (await screen.findByRole('heading', { name: 'Stage 1 - DML' })).closest('section')
    const withdrawnStage = screen.getByRole('heading', { name: 'Stage 2 - DDL' }).closest('section')
    const rejectedStage = screen.getByRole('heading', { name: 'Stage 3 - DML' }).closest('section')
    expect(failedStage).not.toBeNull()
    expect(withdrawnStage).not.toBeNull()
    expect(rejectedStage).not.toBeNull()
    expect(within(failedStage!).getByText('Failed')).toBeInTheDocument()
    expect(within(withdrawnStage!).getByText('Withdrawn')).toBeInTheDocument()
    expect(within(rejectedStage!).getByText('Rejected')).toBeInTheDocument()
    expect(within(failedStage!).queryByText('Create users')).not.toBeInTheDocument()
  })

  it('shows the original SQL and expands review failures with target and stable error details', async () => {
    vi.mocked(getChangePlan).mockResolvedValue({
      ...activePlan,
      status: 'failed',
      current_stage_position: 1,
      stable_error_code: 'sql_review_failed',
      error_summary: 'SQL review failed: statement 1 (validation): table smoke_test does not exist; statement 2 (validation): syntax error near UPDATE',
      stages: [{ ...activePlan.stages[0], status: 'failed', items: [{ ...activePlan.stages[0].items[0], ticket_id: null, status: 'review_failed', sql_content: 'ALTER TABLE smoke_test\nADD COLUMN name VARCHAR(30)', stable_error_code: 'sql_review_failed', error_summary: 'table smoke_test does not exist' }] }],
    })
    render(<MemoryRouter initialEntries={['/tickets/change-plans/4']}><Routes><Route path="/tickets/change-plans/:id" element={<ChangePlanDetailPage />} /></Routes></MemoryRouter>)

    expect(await screen.findByText(/ALTER TABLE smoke_test/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Collapse Create users SQL' })).toHaveAttribute('aria-expanded', 'true')
    expect(screen.getByText('Primary MySQL · app')).toBeInTheDocument()
    expect(screen.getByText('Statement 1 (Validation)')).toBeInTheDocument()
    expect(screen.getByText('table smoke_test does not exist')).toBeInTheDocument()
    expect(screen.getByText('Statement 2 (Validation)')).toBeInTheDocument()
    expect(screen.getByText('syntax error near UPDATE')).toBeInTheDocument()
    expect(screen.queryByText('Ticket not created yet')).not.toBeInTheDocument()
  })

  it('matches ticket detail hierarchy and shows real linked plan numbers without item status badges', async () => {
    vi.mocked(getChangePlan).mockResolvedValue({ ...activePlan, status: 'failed', current_stage_position: 1, stable_error_code: 'sql_review_failed', error_summary: 'table users does not exist', description: 'Deploy schema changes', source_change_plan_id: 3, source_plan_no: 'CP-003', related_plans: [
      { id: 3, plan_no: 'CP-003', title: 'Original release', status: 'failed', depth: 0 },
      { id: 4, plan_no: 'CP-004', title: 'Release', status: 'failed', source_change_plan_id: 3, depth: 1 },
    ] })
    render(<MemoryRouter initialEntries={['/tickets/change-plans/4']}><Routes><Route path="/tickets/change-plans/:id" element={<ChangePlanDetailPage />} /></Routes></MemoryRouter>)

    expect(await screen.findByText('Release')).toBeInTheDocument()
    expect(screen.queryByText('Original release')).not.toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'CP-004' })).toHaveAttribute('href', '/tickets/change-plans/4')
    expect(screen.getByText('Deploy schema changes')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'CP-003' })).toHaveAttribute('href', '/tickets/change-plans/3')
    expect(screen.getByRole('link', { name: /Stage 1 · SQL Review Failed/ })).toHaveAttribute('href', '#stage-1')
    expect(screen.getByText('Current')).toHaveClass('bg-accent/10')
    expect(screen.getByRole('link', { name: 'Create continuation' })).toHaveAttribute('href', '/tickets/change-plans/new?continueFrom=4')
    expect(screen.getByRole('link', { name: 'Back to list' })).toHaveAttribute('href', '/tickets/change-plans')
    expect(screen.queryByText('ticket_created')).not.toBeInTheDocument()
  })

  it('keeps long SQL collapsed unless its stage failed', async () => {
    vi.mocked(getChangePlan).mockResolvedValue({ ...activePlan, status: 'completed', stages: [{ ...activePlan.stages[0], status: 'completed', items: [{ ...activePlan.stages[0].items[0], sql_content: `CREATE TABLE users (\n  id BIGINT PRIMARY KEY,\n  email VARCHAR(255) NOT NULL,\n  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP\n)` }] }] })
    render(<MemoryRouter initialEntries={['/tickets/change-plans/4']}><Routes><Route path="/tickets/change-plans/:id" element={<ChangePlanDetailPage />} /></Routes></MemoryRouter>)

    expect(await screen.findByRole('button', { name: 'Show Create users SQL' })).toHaveAttribute('aria-expanded', 'false')
    expect(screen.queryByText('DDL · Create users')).not.toBeInTheDocument()
    expect(screen.queryByText(/CREATE TABLE users/)).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Show Create users SQL' }))
    expect(screen.getByText(/CREATE TABLE users/)).toBeInTheDocument()
  })

  it('lets the owner withdraw an active plan after confirmation', async () => {
    vi.mocked(withdrawChangePlan).mockResolvedValue({ ...activePlan, status: 'withdrawn' })
    render(<MemoryRouter initialEntries={['/tickets/change-plans/4']}><Routes><Route path="/tickets/change-plans/:id" element={<ChangePlanDetailPage />} /></Routes></MemoryRouter>)
    fireEvent.click(await screen.findByRole('button', { name: 'Withdraw' }))
    expect(screen.getByText('Pending child tickets will be withdrawn or rejected. This Change Plan cannot be resumed.')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Withdraw plan' }))
    await waitFor(() => expect(withdrawChangePlan).toHaveBeenCalledWith('4'))
    expect((await screen.findAllByText('Withdrawn')).length).toBeGreaterThan(0)
  })

  it('繁中撤回確認不改變 Change Plan mutation payload', async () => {
    await i18n.changeLanguage('zh-TW')
    vi.mocked(withdrawChangePlan).mockResolvedValue({ ...activePlan, status: 'withdrawn' })
    render(<MemoryRouter initialEntries={['/tickets/change-plans/4']}><Routes><Route path="/tickets/change-plans/:id" element={<ChangePlanDetailPage />} /></Routes></MemoryRouter>)

    fireEvent.click(await screen.findByRole('button', { name: '撤回' }))
    expect(screen.getByText('等待中的子工單將被撤回或拒絕，且此變更計畫無法恢復。')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '撤回計畫' }))
    await waitFor(() => expect(withdrawChangePlan).toHaveBeenCalledWith('4'))
    expect(screen.getByText('Release')).toBeInTheDocument()

    cleanup()
    await i18n.changeLanguage(DEFAULT_LOCALE)
  })

  it('shows retry only to admin or DBA and refreshes after a stale 409', async () => {
    const attentionPlan = { ...activePlan, status: 'needs_admin_attention' as const }
    vi.mocked(getChangePlan).mockResolvedValue(attentionPlan)
    vi.mocked(useAuth).mockReturnValue({ user: { id: 8, username: 'dba', authGroups: ['dba'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true }, status: 'authenticated', accessToken: 'token', isAuthenticated: true, login: vi.fn(), logout: vi.fn(), clearAuth: vi.fn() })
    vi.mocked(retryChangePlan).mockRejectedValue(new ApiError(409, 'Change Plan blocker is not resolved.', null))
    render(<MemoryRouter initialEntries={['/tickets/change-plans/4']}><Routes><Route path="/tickets/change-plans/:id" element={<ChangePlanDetailPage />} /></Routes></MemoryRouter>)
    fireEvent.click(await screen.findByRole('button', { name: 'Retry' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Change Plan blocker is not resolved.')
    await waitFor(() => expect(getChangePlan).toHaveBeenCalledTimes(2))
  })
})
