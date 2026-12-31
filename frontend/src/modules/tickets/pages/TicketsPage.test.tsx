import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router-dom'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ChangePlansPage, TicketsPage } from '@/modules/tickets/pages/TicketsPage'

vi.mock('@/shared/auth/AuthContext', () => ({
  useAuth: vi.fn(),
}))

vi.mock('@/modules/tickets/api', () => ({
  listTickets: vi.fn(),
  listChangePlans: vi.fn(),
  getChangePlan: vi.fn(),
}))

import { useAuth } from '@/shared/auth/AuthContext'
import { getChangePlan, listChangePlans, listTickets } from '@/modules/tickets/api'
import { DEFAULT_LOCALE, i18n } from '@/shared/i18n/i18n'
import { clearPageCache } from '@/shared/lib/pageCache'
import { MAESTRO_REALTIME_EVENT } from '@/shared/realtime/events'

const mockedUseAuth = vi.mocked(useAuth)
const mockedListTickets = vi.mocked(listTickets)
const mockedListChangePlans = vi.mocked(listChangePlans)
const mockedGetChangePlan = vi.mocked(getChangePlan)

function selectOption(label: string, option: string) {
  fireEvent.click(screen.getByRole('button', { name: label }))
  fireEvent.click(screen.getByRole('option', { name: option }))
}

describe('TicketsPage', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    clearPageCache()
  })

  it('lists owned change plans and links to the live stage progress page', async () => {
    mockedListChangePlans.mockResolvedValue({
      items: [{ id: 4, plan_no: 'CP-20261007-001', title: 'Release', description: 'Deploy service', submitter_id: 1, submitter_name: 'alice', status: 'active', current_stage_position: 2, created_at: '2026-10-07T08:00:00Z', updated_at: '2026-10-07T08:00:00Z', stages: [] }],
      total: 1,
      limit: 20,
      offset: 0,
    })

    render(<MemoryRouter initialEntries={['/tickets/change-plans']}><ChangePlansPage /></MemoryRouter>)

    expect(screen.queryByRole('heading', { name: 'All Change Plans' })).not.toBeInTheDocument()
    expect(screen.queryByText('Beta')).not.toBeInTheDocument()
    expect(await screen.findByRole('link', { name: 'CP-20261007-001' })).toHaveAttribute('href', '/tickets/change-plans/4')
    expect(screen.getByText('Stage 2')).toBeInTheDocument()
    expect(screen.getByText('Active')).toBeInTheDocument()
    expect(screen.getByText('Deploy service')).toBeInTheDocument()
    expect(screen.getByText('alice')).toBeInTheDocument()
    expect(mockedListTickets).not.toHaveBeenCalled()
  })

  it('does not refetch an unchanged change plan query after rendering the response', async () => {
    mockedListChangePlans.mockResolvedValue({ items: [], total: 0, limit: 20, offset: 0 })
    render(<MemoryRouter initialEntries={['/tickets/change-plans']}><ChangePlansPage /></MemoryRouter>)
    await waitFor(() => expect(mockedListChangePlans).toHaveBeenCalledTimes(1))
    await new Promise((resolve) => window.setTimeout(resolve, 700))
    expect(mockedListChangePlans).toHaveBeenCalledTimes(1)
  })

  it('expands a change plan on demand and links its materialized child ticket', async () => {
    const plan = { id: 4, plan_no: 'CP-1', title: 'Release', submitter_id: 1, submitter_name: 'alice', status: 'active' as const, created_at: '2026-10-07T08:00:00Z', updated_at: '2026-10-07T08:00:00Z', stages: [] }
    mockedListChangePlans.mockResolvedValue({ items: [plan], total: 1, limit: 20, offset: 0 })
    mockedGetChangePlan.mockResolvedValue({ ...plan, stages: [{ id: 8, change_plan_id: 4, position: 1, name: 'Stage 1', status: 'active', items: [{ id: 9, change_plan_stage_id: 8, position: 1, ticket_type: 'ddl', db_connection_id: 2, db_connection_name: 'mysql', database_name: 'app', title: 'Create table', sql_content: 'CREATE TABLE t(id int)', status: 'ticket_created', ticket_id: 11, child_ticket_no: 'TK-001', child_ticket_status: 'pending_review' }] }] })
    render(<MemoryRouter initialEntries={['/tickets/change-plans']}><ChangePlansPage /></MemoryRouter>)
    fireEvent.click(await screen.findByRole('button', { name: 'Expand CP-1' }))
    expect(await screen.findByRole('link', { name: 'TK-001' })).toHaveAttribute('href', '/tickets/TK-001')
    expect(mockedGetChangePlan).toHaveBeenCalledWith('4')
  })

  it('shows one compact stage row with the actual child ticket outcome', async () => {
    const plan = { id: 4, plan_no: 'CP-1', title: 'Release', submitter_id: 1, submitter_name: 'alice', status: 'failed' as const, current_stage_position: 1, created_at: '2026-10-07T08:00:00Z', updated_at: '2026-10-07T08:00:00Z', stages: [] }
    mockedListChangePlans.mockResolvedValue({ items: [plan], total: 1, limit: 20, offset: 0 })
    mockedGetChangePlan.mockResolvedValue({ ...plan, stages: [{ id: 8, change_plan_id: 4, position: 1, name: 'Stage 1', status: 'failed', items: [{ id: 9, change_plan_stage_id: 8, position: 1, ticket_type: 'ddl', db_connection_id: 2, db_connection_name: 'mysql', database_name: 'app', title: 'Generated child title', sql_content: 'CREATE TABLE t(id int)', status: 'ticket_created', ticket_id: 11, child_ticket_no: 'TK-001', child_ticket_status: 'withdrawn' }] }] })

    render(<MemoryRouter initialEntries={['/tickets/change-plans']}><ChangePlansPage /></MemoryRouter>)
    fireEvent.click(await screen.findByRole('button', { name: 'Expand CP-1' }))

    const summary = await screen.findByLabelText('Stage 1 child ticket summary')
    expect(summary.children[0]).toHaveTextContent('TK-001')
    expect(summary.children[1]).toHaveTextContent('Stage 1Withdrawn')
    expect(summary.children[2]).toHaveTextContent('mysql')
    expect(summary.children[3]).toHaveTextContent('app')
    expect(screen.queryByText('Generated child title')).not.toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'TK-001' })).toHaveAttribute('href', '/tickets/TK-001')
  })

  it('submits change plan number, title, submitter, and status filters', async () => {
    mockedListChangePlans.mockResolvedValue({ items: [], total: 0, limit: 20, offset: 0 })
    render(<MemoryRouter initialEntries={['/tickets/change-plans']}><ChangePlansPage /></MemoryRouter>)
    fireEvent.change(screen.getByPlaceholderText('Plan no.'), { target: { value: 'CP-2026' } })
    fireEvent.change(screen.getByPlaceholderText('Title'), { target: { value: 'Release' } })
    fireEvent.change(screen.getByPlaceholderText('Submitter'), { target: { value: 'alice' } })
    selectOption('Plan status', 'Failed')
    await waitFor(() => expect(mockedListChangePlans).toHaveBeenLastCalledWith(expect.objectContaining({ planNo: 'CP-2026', title: 'Release', submitter: 'alice', status: 'failed', limit: 20, offset: 0 })))
  })

  it('繁中 Change Plan 篩選仍送出原始狀態，且保留動態內容', async () => {
    await i18n.changeLanguage('zh-TW')
    mockedListChangePlans.mockResolvedValue({
      items: [{ id: 4, plan_no: 'CP-RAW-001', title: 'Release API v3', description: 'Keep this description', submitter_id: 1, submitter_name: 'alice', status: 'active', current_stage_position: 2, created_at: '2026-10-10T00:00:00Z', updated_at: '2026-10-10T00:00:00Z', stages: [] }],
      total: 1,
      limit: 20,
      offset: 0,
    })

    try {
      render(<MemoryRouter initialEntries={['/tickets/change-plans']}><ChangePlansPage /></MemoryRouter>)
      expect(await screen.findByText('Release API v3')).toBeInTheDocument()
      expect(screen.getByText('CP-RAW-001')).toBeInTheDocument()
      expect(screen.getByText('Keep this description')).toBeInTheDocument()
      expect(screen.getByPlaceholderText('計畫編號')).toBeInTheDocument()
      expect(screen.getByText('階段 2')).toBeInTheDocument()

      selectOption('計畫狀態', '失敗')
      await waitFor(() => expect(mockedListChangePlans).toHaveBeenLastCalledWith(expect.objectContaining({ status: 'failed' })))
    } finally {
      await i18n.changeLanguage(DEFAULT_LOCALE)
    }
  })

  it('redirects the legacy change plan query view to the dedicated route', async () => {
    render(<MemoryRouter initialEntries={['/tickets?view=change-plans']}><Routes><Route path="/tickets" element={<TicketsPage />} /><Route path="/tickets/change-plans" element={<p>Dedicated Change Plans</p>} /></Routes></MemoryRouter>)
    expect(await screen.findByText('Dedicated Change Plans')).toBeInTheDocument()
    expect(mockedListTickets).not.toHaveBeenCalled()
  })

  // The dashboard's ticket lists are each several statuses at once ("failed, stopped or interrupted").
  // "View all" opens this list on the same tickets: the statuses in the link become the status filter, and
  // from there the filter is the person's to change, several statuses at a time.
  it('opens already filtered by the statuses in the link, and lets more be ticked', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dev', authGroups: ['developer'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedListTickets.mockResolvedValue({ tickets: [], total: 0, limit: 20, offset: 0 })

    render(
      <MemoryRouter initialEntries={['/tickets?status=interrupted,failed,not_a_status,stopped']}>
        <TicketsPage />
      </MemoryRouter>,
    )

    // In the list's own order, without the value that is not a status.
    await waitFor(() => expect(mockedListTickets).toHaveBeenLastCalledWith(expect.objectContaining({ statuses: ['failed', 'stopped', 'interrupted'] })))
    const status = screen.getByRole('button', { name: 'Status' })
    expect(status).toHaveTextContent('3 statuses')

    fireEvent.click(status)
    fireEvent.click(screen.getByRole('option', { name: 'Rejected' }))
    await waitFor(() => expect(mockedListTickets).toHaveBeenLastCalledWith(expect.objectContaining({ statuses: ['rejected', 'failed', 'stopped', 'interrupted'] })))
    // The menu stays open for the next tick; the first entry clears the filter.
    fireEvent.click(screen.getByRole('button', { name: 'All Status' }))
    await waitFor(() => expect(mockedListTickets).toHaveBeenLastCalledWith(expect.objectContaining({ statuses: undefined })))
    expect(status).toHaveTextContent('All Status')
  })

  it('切換狀態篩選時會重新請求對應 status', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: {
        id: 1,
        username: 'dev',
        authGroups: ['developer'],
        authGroupDetails: [],
        permissions: ['tickets.apply'],
        dbConnectionIds: [],
        protected: false,
        isActive: true,
      },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })

    mockedListTickets
      .mockResolvedValueOnce({ tickets: [], total: 0, limit: 20, offset: 0 })
      .mockResolvedValueOnce({ tickets: [], total: 0, limit: 20, offset: 0 })

    render(
      <MemoryRouter>
        <TicketsPage />
      </MemoryRouter>,
    )

    expect(screen.getByRole('button', { name: 'Status' })).toHaveTextContent('All Status')

    await waitFor(() => expect(mockedListTickets).toHaveBeenCalledWith({
      statuses: undefined,
      type: undefined,
      ticketNo: undefined,
      title: undefined,
      submitter: undefined,
      dbConnection: undefined,
      database: undefined,
      from: undefined,
      to: undefined,
      limit: 20,
      offset: 0,
    }))

    selectOption('Status', 'Pending Review')

    await waitFor(() => expect(mockedListTickets).toHaveBeenLastCalledWith({
      statuses: ['pending_review'],
      type: undefined,
      ticketNo: undefined,
      title: undefined,
      submitter: undefined,
      dbConnection: undefined,
      database: undefined,
      from: undefined,
      to: undefined,
      limit: 20,
      offset: 0,
    }))
  })

  it('後端回傳 null tickets 時會退化成空狀態，而不是直接白屏', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: {
        id: 1,
        username: 'dev',
        authGroups: ['developer'],
        authGroupDetails: [],
        permissions: ['tickets.apply'],
        dbConnectionIds: [],
        protected: false,
        isActive: true,
      },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedListTickets.mockResolvedValueOnce({ tickets: null as never, total: 0, limit: 20, offset: 0 })

    render(
      <MemoryRouter>
        <TicketsPage />
      </MemoryRouter>,
    )

    expect(await screen.findByText('No ticket history yet')).toBeInTheDocument()
  })

  it('moves to the next page when pagination is used', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: {
        id: 1,
        username: 'dev',
        authGroups: ['developer'],
        authGroupDetails: [],
        permissions: ['tickets.apply'],
        dbConnectionIds: [],
        protected: false,
        isActive: true,
      },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })

    mockedListTickets
      .mockResolvedValueOnce({
        tickets: Array.from({ length: 20 }, (_, index) => ({
          id: index + 1,
          ticket_no: `T-${index + 1}`,
          title: `Ticket ${index + 1}`,
          description: null,
          sql_content: `SELECT ${index + 1};`,
          ticket_type: 'ddl',
          status: 'pending_review',
          submitter_id: 1,
          submitter_name: 'alice',
          created_at: '2026-06-12T00:00:00Z',
          updated_at: '2026-06-12T00:00:00Z',
        })),
        total: 21,
        limit: 20,
        offset: 0,
      })
      .mockResolvedValueOnce({
        tickets: [
          {
            id: 21,
            ticket_no: 'T-21',
            title: 'Ticket 21',
            description: null,
            ticket_type: 'ddl',
            status: 'pending_review',
            submitter_id: 1,
            submitter_name: 'alice',
            created_at: '2026-06-12T00:00:00Z',
            updated_at: '2026-06-12T00:00:00Z',
          },
        ],
        total: 21,
        limit: 20,
        offset: 20,
      })

    render(
      <MemoryRouter>
        <TicketsPage />
      </MemoryRouter>,
    )

    await waitFor(() => expect(screen.getByText('Ticket 1')).toBeInTheDocument())
    fireEvent.click(screen.getByRole('button', { name: 'Next' }))

    await waitFor(() => expect(mockedListTickets).toHaveBeenLastCalledWith({
      statuses: undefined,
      type: undefined,
      ticketNo: undefined,
      title: undefined,
      submitter: undefined,
      dbConnection: undefined,
      database: undefined,
      from: undefined,
      to: undefined,
      limit: 20,
      offset: 20,
    }))
    await waitFor(() => expect(screen.getByText('Ticket 21')).toBeInTheDocument())
  })

  it('列表優先顯示 submitter 名稱而不是 id', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: {
        id: 1,
        username: 'dev',
        authGroups: ['developer'],
        authGroupDetails: [],
        permissions: ['tickets.apply'],
        dbConnectionIds: [],
        protected: false,
        isActive: true,
      },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })

    mockedListTickets.mockResolvedValueOnce({
      tickets: [
        {
          id: 1,
          ticket_no: 'T-001',
          title: 'Stage 1',
          description: null,
          ticket_type: 'ddl',
          db_connection_name: 'example-mysql',
          database_name: 'testnet_user_server',
          status: 'pending_review',
          submitter_id: 99,
          submitter_name: 'alice',
          source_change_plan_id: 4,
          source_change_plan_no: 'CP-20261007-001',
          created_at: '2026-06-12T00:00:00Z',
          updated_at: '2026-06-12T00:00:00Z',
        },
      ],
      total: 1,
      limit: 20,
      offset: 0,
    })

    render(
      <MemoryRouter>
        <TicketsPage />
      </MemoryRouter>,
    )

    expect(await screen.findByText('alice')).toBeInTheDocument()
    expect(screen.getByText('example-mysql')).toBeInTheDocument()
    expect(screen.getByText('testnet_user_server')).toBeInTheDocument()
    expect(screen.queryByText(/^99$/)).not.toBeInTheDocument()
    const changePlanBadge = screen.getByRole('link', { name: 'Open Change Plan CP-20261007-001' })
    expect(changePlanBadge).toHaveAttribute('href', '/tickets/change-plans/4')
    expect(changePlanBadge).toHaveTextContent('CP-20261007-001')
    expect(screen.getByText('Stage 1')).toBeInTheDocument()
    expect(screen.queryByText('Change Plan CP-20261007-001')).not.toBeInTheDocument()
  })

  it('description 欄位預設隱藏，但可以透過欄位 filter 顯示', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: {
        id: 1,
        username: 'dev',
        authGroups: ['developer'],
        authGroupDetails: [],
        permissions: ['tickets.apply'],
        dbConnectionIds: [],
        protected: false,
        isActive: true,
      },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })

    mockedListTickets.mockResolvedValueOnce({
      tickets: [
        {
          id: 1,
          ticket_no: 'T-001',
          title: 'Column filter ticket',
          description: 'Description should be hideable',
          ticket_type: 'ddl',
          status: 'pending_review',
          submitter_id: 99,
          submitter_name: 'alice',
          created_at: '2026-06-12T00:00:00Z',
          updated_at: '2026-06-12T00:00:00Z',
        },
      ],
      total: 1,
      limit: 20,
      offset: 0,
    })

    render(
      <MemoryRouter>
        <TicketsPage />
      </MemoryRouter>,
    )

    await screen.findByText('Column filter ticket')
    expect(screen.queryByRole('columnheader', { name: 'Description' })).not.toBeInTheDocument()
    expect(screen.queryByText('Description should be hideable')).not.toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Visible Columns' }))
    fireEvent.click(screen.getByRole('menuitemcheckbox', { name: 'Description' }))

    expect(screen.getByRole('columnheader', { name: 'Description' })).toBeInTheDocument()
    expect(screen.getByText('Description should be hideable')).toBeInTheDocument()
  })

  // Too many filters used to push the column button onto a second row and clip its menu.
  it('窄畫面只保留放得下的篩選框，其餘收在「更多篩選」並可展開', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dev', authGroups: ['developer'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedListTickets.mockResolvedValue({ tickets: [], total: 0, limit: 20, offset: 0 })
    // 600px fits Ticket no. (170) + Title (170) + Type (160) with 10px gaps; Status would overflow.
    const widthSpy = vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(600)
    try {
      render(
        <MemoryRouter>
          <TicketsPage />
        </MemoryRouter>,
      )

      await waitFor(() => expect(mockedListTickets).toHaveBeenCalled())
      expect(screen.getByPlaceholderText('Title')).toBeInTheDocument()
      expect(screen.queryByPlaceholderText('Submitter')).not.toBeInTheDocument()
      expect(screen.getByRole('button', { name: 'Visible Columns' })).toBeInTheDocument()

      const toggle = screen.getByRole('button', { name: 'More filters (6)' })
      fireEvent.click(toggle)
      expect(toggle).toHaveAttribute('aria-expanded', 'true')
      expect(screen.getByPlaceholderText('Submitter')).toBeInTheDocument()
      expect(screen.getByPlaceholderText('Database')).toBeInTheDocument()
    } finally {
      widthSpy.mockRestore()
    }
  })

  it('submits keyword, type, and status filters with audit-log-style controls', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: {
        id: 1,
        username: 'dev',
        authGroups: ['developer'],
        authGroupDetails: [],
        permissions: ['tickets.apply'],
        dbConnectionIds: [],
        protected: false,
        isActive: true,
      },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })

    mockedListTickets.mockResolvedValue({ tickets: [], total: 0, limit: 20, offset: 0 })

    render(
      <MemoryRouter>
        <TicketsPage />
      </MemoryRouter>,
    )

    await waitFor(() => expect(mockedListTickets).toHaveBeenCalledTimes(1))

    fireEvent.change(screen.getByPlaceholderText('Ticket no.'), { target: { value: 'TK-2026' } })
    fireEvent.change(screen.getByPlaceholderText('Title'), { target: { value: 'Export' } })
    fireEvent.change(screen.getByPlaceholderText('Submitter'), { target: { value: 'alice' } })
    fireEvent.change(screen.getByPlaceholderText('DB Connection'), { target: { value: 'mainapp' } })
    fireEvent.change(screen.getByPlaceholderText('Database'), { target: { value: 'app_db' } })
    selectOption('Type', 'SQL Export')
    selectOption('Status', 'Approved')

    await waitFor(() => expect(mockedListTickets).toHaveBeenLastCalledWith({
      statuses: ['approved'],
      type: 'sql_export',
      ticketNo: 'TK-2026',
      title: 'Export',
      submitter: 'alice',
      dbConnection: 'mainapp',
      database: 'app_db',
      from: undefined,
      to: undefined,
      limit: 20,
      offset: 0,
    }))

    // Filters follow the table column order so each box sits above the column it searches.
    const filterOrder = [
      screen.getByPlaceholderText('Ticket no.'),
      screen.getByPlaceholderText('Title'),
      screen.getByRole('button', { name: 'Type' }),
      screen.getByRole('button', { name: 'Status' }),
      screen.getByPlaceholderText('Submitter'),
      screen.getByPlaceholderText('DB Connection'),
      screen.getByPlaceholderText('Database'),
    ]
    filterOrder.slice(1).forEach((element, index) => {
      expect(filterOrder[index].compareDocumentPosition(element) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    })
  })

  it('繁中篩選仍送出原始 enum，且保留工單動態內容', async () => {
    await i18n.changeLanguage('zh-TW')
    mockedListTickets.mockResolvedValue({
	  tickets: [{ id: 1, ticket_no: 'TK-RAW', title: 'Release API v2', description: null, ticket_type: 'ddl', status: 'pending_review', submitter_id: 1, submitter_name: 'alice', created_at: '2026-10-10T00:00:00Z', updated_at: '2026-10-10T00:00:00Z' }],
      total: 1, limit: 20, offset: 0,
    })

    try {
      render(<MemoryRouter><TicketsPage /></MemoryRouter>)
      expect(await screen.findByText('Release API v2')).toBeInTheDocument()
      expect(screen.getByPlaceholderText('工單編號')).toBeInTheDocument()

      selectOption('狀態', '等待審批')
      await waitFor(() => expect(mockedListTickets).toHaveBeenLastCalledWith(expect.objectContaining({ statuses: ['pending_review'] })))
      expect(screen.getByText('TK-RAW')).toBeInTheDocument()
    } finally {
      await i18n.changeLanguage(DEFAULT_LOCALE)
    }
  })
})

// Coming back to the list (from a ticket, from another page) should show what
// was there a moment ago instead of a skeleton, then quietly catch up.
describe('TicketsPage — 先顯示上次看到的列表', () => {
  function ticket(id: number, ticketNo: string, status: string) {
    return {
      id,
      ticket_no: ticketNo,
      title: `title ${ticketNo}`,
      description: null,
      ticket_type: 'ddl',
      db_connection_name: 'conn',
      database_name: 'db',
      status,
      submitter_id: 1,
      submitter_name: 'alice',
      created_at: '2026-12-17T00:00:00Z',
      updated_at: '2026-12-17T00:00:00Z',
    } as never
  }

  function deferred<T>() {
    let resolve!: (value: T) => void
    let reject!: (reason: unknown) => void
    const promise = new Promise<T>((res, rej) => {
      resolve = res
      reject = rej
    })
    return { promise, resolve, reject }
  }

  function renderList() {
    return render(<MemoryRouter><TicketsPage /></MemoryRouter>)
  }

  beforeEach(() => {
    vi.clearAllMocks()
    clearPageCache()
    mockedUseAuth.mockReturnValue({ status: 'authenticated', isAuthenticated: true, user: null, accessToken: 'token', login: vi.fn(), logout: vi.fn(), clearAuth: vi.fn() } as never)
  })

  it('回到列表時立即顯示上次的資料，同時仍向伺服器要最新的並換上', async () => {
    mockedListTickets.mockResolvedValueOnce({ tickets: [ticket(1, 'T-OLD', 'pending_review')], total: 1, limit: 20, offset: 0 })
    const first = renderList()
    expect(await screen.findByText('T-OLD')).toBeInTheDocument()
    first.unmount()

    const refetch = deferred<Awaited<ReturnType<typeof listTickets>>>()
    mockedListTickets.mockReturnValueOnce(refetch.promise)
    renderList()

    // No waiting: the previous rows are on screen before the refetch answers.
    expect(screen.getByText('T-OLD')).toBeInTheDocument()
    expect(screen.queryByRole('status')).not.toBeInTheDocument()
    await waitFor(() => expect(mockedListTickets).toHaveBeenCalledTimes(2))

    refetch.resolve({ tickets: [ticket(2, 'T-NEW', 'pending_execution')], total: 1, limit: 20, offset: 0 })
    expect(await screen.findByText('T-NEW')).toBeInTheDocument()
    expect(screen.queryByText('T-OLD')).not.toBeInTheDocument()
  })

  it('即時更新觸發重新載入時，原本的資料列留在畫面上而不是變回骨架', async () => {
    mockedListTickets.mockResolvedValueOnce({ tickets: [ticket(1, 'T-001', 'pending_review')], total: 1, limit: 20, offset: 0 })
    renderList()
    expect(await screen.findByText('T-001')).toBeInTheDocument()

    const refetch = deferred<Awaited<ReturnType<typeof listTickets>>>()
    mockedListTickets.mockReturnValueOnce(refetch.promise)
    fireEvent(window, new CustomEvent(MAESTRO_REALTIME_EVENT, { detail: { event: 'ticket.updated' } }))
    await waitFor(() => expect(mockedListTickets).toHaveBeenCalledTimes(2))

    expect(screen.getByText('T-001')).toBeInTheDocument()
    expect(screen.queryByRole('status')).not.toBeInTheDocument()

    refetch.resolve({ tickets: [ticket(1, 'T-001', 'pending_execution'), ticket(2, 'T-002', 'pending_review')], total: 2, limit: 20, offset: 0 })
    expect(await screen.findByText('T-002')).toBeInTheDocument()
  })

  // A failed refetch means the remembered rows can no longer be trusted (the
  // session may have lost access). The next visit must not present them as
  // current.
  it('背景更新失敗時顯示錯誤，且下次進來不再拿這份舊資料當開場', async () => {
    mockedListTickets.mockResolvedValueOnce({ tickets: [ticket(1, 'T-OLD', 'pending_review')], total: 1, limit: 20, offset: 0 })
    const first = renderList()
    expect(await screen.findByText('T-OLD')).toBeInTheDocument()
    first.unmount()

    mockedListTickets.mockRejectedValueOnce(new Error('boom'))
    const second = renderList()
    expect(await screen.findByText('Failed to load tickets. Please try again.')).toBeInTheDocument()
    second.unmount()

    mockedListTickets.mockReturnValueOnce(new Promise(() => undefined))
    renderList()
    expect(screen.queryByText('T-OLD')).not.toBeInTheDocument()
    expect(screen.getByRole('status')).toBeInTheDocument()
  })

  // "No tickets" and "could not load tickets" are different facts. Showing the
  // empty state under a load error tells the user there is nothing, when the
  // truth is that we do not know.
  it('第一次載入就失敗時顯示載入失敗，而不是「沒有工單」的空狀態', async () => {
    mockedListTickets.mockRejectedValueOnce(new Error('boom'))

    renderList()

    expect(await screen.findByText('Failed to load tickets. Please try again.')).toBeInTheDocument()
    expect(screen.getByText('Could not load the data. Reload the page to try again.')).toBeInTheDocument()
    expect(screen.queryByText('No ticket history yet')).not.toBeInTheDocument()
  })
})
