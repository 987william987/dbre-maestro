import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router-dom'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ChangePlanDetailPage } from '@/modules/tickets/pages/ChangePlanDetailPage'
import { ApiError } from '@/shared/api/client'

vi.mock('@/modules/tickets/api', () => ({ getChangePlan: vi.fn() }))
import { getChangePlan } from '@/modules/tickets/api'

const activePlan = { id: 4, plan_no: 'CP-004', title: 'Release', submitter_id: 1, status: 'active' as const, created_at: '', updated_at: '', stages: [{ id: 1, change_plan_id: 4, position: 1, name: 'Schema', status: 'active' as const, items: [{ id: 2, change_plan_stage_id: 1, position: 1, ticket_type: 'ddl' as const, db_connection_id: 1, db_connection_name: 'Primary MySQL', database_name: 'app', title: 'Create users', sql_content: 'CREATE TABLE users(id int)', status: 'ticket_created' as const, ticket_id: 99 }] }] }

describe('ChangePlanDetailPage', () => {
  beforeEach(() => { vi.mocked(getChangePlan).mockReset(); vi.mocked(getChangePlan).mockResolvedValue(activePlan) })

  it('polls active plans, links materialized tickets, and cleans the timer on unmount', async () => {
    const clearSpy = vi.spyOn(window, 'clearInterval')
    const intervalSpy = vi.spyOn(window, 'setInterval').mockImplementation(() => 42)
    const { unmount } = render(<MemoryRouter initialEntries={['/tickets/change-plans/4']}><Routes><Route path="/tickets/change-plans/:id" element={<ChangePlanDetailPage />} /></Routes></MemoryRouter>)
    await act(async () => { await Promise.resolve() })
    expect(await screen.findByRole('link', { name: 'CP-004' })).toHaveAttribute('href', '/tickets/change-plans/4')
    expect(screen.getByText('Beta')).toBeInTheDocument()
    const childTicketLink = screen.getByRole('link', { name: 'Open child ticket' })
    expect(childTicketLink).toHaveAttribute('href', '/tickets/99')
    expect(screen.getByRole('heading', { name: 'Schema' }).parentElement).toContainElement(childTicketLink)
    await waitFor(() => expect(intervalSpy).toHaveBeenCalledWith(expect.any(Function), 3000))
    const poll = intervalSpy.mock.calls.find((call) => call[1] === 3000)?.[0] as (() => void) | undefined
    await act(async () => { poll?.(); await Promise.resolve() })
    await waitFor(() => expect(getChangePlan).toHaveBeenCalledTimes(2))
    unmount()
    expect(clearSpy).toHaveBeenCalled()
    intervalSpy.mockRestore()
    clearSpy.mockRestore()
  })

  it('shows permission failures without starting background polling', async () => {
    const intervalSpy = vi.spyOn(window, 'setInterval')
    vi.mocked(getChangePlan).mockRejectedValue(new ApiError(403, 'You do not have access to this change plan.', { code: 'change_plan_not_found' }))
    render(<MemoryRouter initialEntries={['/tickets/change-plans/4']}><Routes><Route path="/tickets/change-plans/:id" element={<ChangePlanDetailPage />} /></Routes></MemoryRouter>)

    expect(await screen.findByRole('alert')).toHaveTextContent('You do not have access to this change plan.')
    expect(intervalSpy.mock.calls.some((call) => call[1] === 3000)).toBe(false)
    intervalSpy.mockRestore()
  })

  it('shows every child ticket with approval, upstream, precheck, executable, running, and terminal states', async () => {
    vi.mocked(getChangePlan).mockResolvedValue({
      ...activePlan,
      current_stage_position: 1,
      stages: [
        { ...activePlan.stages[0], items: [
          { ...activePlan.stages[0].items[0], id: 11, ticket_id: 101, child_ticket_no: 'TK-101', child_ticket_status: 'pending_review' },
          { ...activePlan.stages[0].items[0], id: 12, ticket_id: 102, child_ticket_no: 'TK-102', child_ticket_status: 'pending_execution', execution_precheck_status: 'pending', review_snapshots: [{ id: 1, change_plan_item_id: 12, statement_seq: 1, reviewed_sql_sha256: 'hash', review_mode: 'prospective', review_status: 'warning', scan_rows_confidence: 'untrusted', scan_rows: null, reason_code: 'schema_changed_upstream', result_message: 'Prospective review only.', requires_execution_precheck: true, reviewed_at: '' }] },
          { ...activePlan.stages[0].items[0], id: 13, ticket_id: 103, child_ticket_no: 'TK-103', child_ticket_status: 'pending_execution', execution_precheck_status: 'not_required' },
          { ...activePlan.stages[0].items[0], id: 14, ticket_id: 104, child_ticket_no: 'TK-104', child_ticket_status: 'executing' },
          { ...activePlan.stages[0].items[0], id: 15, ticket_id: 105, child_ticket_no: 'TK-105', child_ticket_status: 'completed' },
        ] },
        { id: 2, change_plan_id: 4, position: 2, name: 'Data', status: 'waiting', items: [{ ...activePlan.stages[0].items[0], id: 21, change_plan_stage_id: 2, ticket_id: 106, child_ticket_no: 'TK-106', child_ticket_status: 'pending_execution' }] },
      ],
    })
    render(<MemoryRouter initialEntries={['/tickets/change-plans/4']}><Routes><Route path="/tickets/change-plans/:id" element={<ChangePlanDetailPage />} /></Routes></MemoryRouter>)

    expect(await screen.findByText('Waiting approval')).toBeInTheDocument()
    expect(screen.getByText('Awaiting precheck')).toBeInTheDocument()
    expect(screen.getByText('Ready to execute')).toBeInTheDocument()
    expect(screen.getByText('Running')).toBeInTheDocument()
    expect(screen.getByText('Completed')).toBeInTheDocument()
    expect(screen.getByText('Waiting upstream')).toBeInTheDocument()
    expect(screen.getAllByRole('link', { name: /TK-/ })).toHaveLength(6)
    expect(screen.queryByText('SQL Review')).not.toBeInTheDocument()
    expect(screen.queryByText('Prospective schema')).not.toBeInTheDocument()
    expect(screen.queryByText('Scan rows untrusted')).not.toBeInTheDocument()
  })

  it('labels execution precheck failure separately from database execution failure', async () => {
    vi.mocked(getChangePlan).mockResolvedValue({
      ...activePlan,
      status: 'blocked',
      current_stage_position: 1,
      stable_error_code: 'execution_precheck_failed',
      error_summary: 'statement 1: target column does not exist',
      stages: [{ ...activePlan.stages[0], status: 'blocked', items: [{ ...activePlan.stages[0].items[0], status: 'blocked', execution_precheck_status: 'failed', stable_error_code: 'execution_precheck_failed', error_summary: 'statement 1: target column does not exist' }] }],
    })
    render(<MemoryRouter initialEntries={['/tickets/change-plans/4']}><Routes><Route path="/tickets/change-plans/:id" element={<ChangePlanDetailPage />} /></Routes></MemoryRouter>)

    expect(await screen.findByText('Precheck failed')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: /Stage 1 · Execution precheck failed/ })).toHaveAttribute('href', '#stage-1')
    expect(screen.getByText('Execution precheck failed')).toBeInTheDocument()
    expect(screen.getByText('statement 1: target column does not exist')).toBeInTheDocument()
    expect(screen.queryByText('Execution failed')).not.toBeInTheDocument()
  })

  it('shows the original SQL and expands review failures with target and stable error details', async () => {
    vi.mocked(getChangePlan).mockResolvedValue({
      ...activePlan,
      status: 'blocked',
      current_stage_position: 1,
      stable_error_code: 'sql_review_failed',
      error_summary: 'SQL review failed: statement 1 (validation): table smoke_test does not exist; statement 2 (validation): syntax error near UPDATE',
      stages: [{ ...activePlan.stages[0], status: 'blocked', items: [{ ...activePlan.stages[0].items[0], ticket_id: null, status: 'review_failed', sql_content: 'ALTER TABLE smoke_test\nADD COLUMN name VARCHAR(30)', stable_error_code: 'sql_review_failed', error_summary: 'table smoke_test does not exist' }] }],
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
    vi.mocked(getChangePlan).mockResolvedValue({ ...activePlan, status: 'blocked', current_stage_position: 1, stable_error_code: 'sql_review_failed', error_summary: 'table users does not exist', description: 'Deploy schema changes', source_change_plan_id: 3, source_plan_no: 'CP-003', related_plans: [
      { id: 3, plan_no: 'CP-003', title: 'Original release', status: 'blocked', depth: 0 },
      { id: 4, plan_no: 'CP-004', title: 'Release', status: 'blocked', source_change_plan_id: 3, depth: 1 },
    ] })
    render(<MemoryRouter initialEntries={['/tickets/change-plans/4']}><Routes><Route path="/tickets/change-plans/:id" element={<ChangePlanDetailPage />} /></Routes></MemoryRouter>)

    expect(await screen.findByText('Release')).toBeInTheDocument()
    expect(screen.queryByText('Original release')).not.toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'CP-004' })).toHaveAttribute('href', '/tickets/change-plans/4')
    expect(screen.getByText('Deploy schema changes')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'CP-003' })).toHaveAttribute('href', '/tickets/change-plans/3')
    expect(screen.getByRole('link', { name: /Stage 1 · SQL Review failed/ })).toHaveAttribute('href', '#stage-1')
    expect(screen.getByText('Current')).toHaveClass('bg-accent/10')
    expect(screen.getByRole('link', { name: 'Create continuation' })).toHaveAttribute('href', '/tickets/change-plans/new?continueFrom=4')
    expect(screen.getByRole('link', { name: 'Back to list' })).toHaveAttribute('href', '/tickets/change-plans')
    expect(screen.queryByText('ticket_created')).not.toBeInTheDocument()
  })

  it('keeps long SQL collapsed unless its stage failed', async () => {
    vi.mocked(getChangePlan).mockResolvedValue({ ...activePlan, status: 'completed', stages: [{ ...activePlan.stages[0], status: 'completed', items: [{ ...activePlan.stages[0].items[0], sql_content: `CREATE TABLE users (\n  id BIGINT PRIMARY KEY,\n  email VARCHAR(255) NOT NULL,\n  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP\n)` }] }] })
    render(<MemoryRouter initialEntries={['/tickets/change-plans/4']}><Routes><Route path="/tickets/change-plans/:id" element={<ChangePlanDetailPage />} /></Routes></MemoryRouter>)

    expect(await screen.findByRole('button', { name: 'Show Create users SQL' })).toHaveAttribute('aria-expanded', 'false')
    expect(screen.getByText('Create users')).toBeInTheDocument()
    expect(screen.queryByText('DDL · Create users')).not.toBeInTheDocument()
    expect(screen.queryByText(/CREATE TABLE users/)).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Show Create users SQL' }))
    expect(screen.getByText(/CREATE TABLE users/)).toBeInTheDocument()
  })
})
