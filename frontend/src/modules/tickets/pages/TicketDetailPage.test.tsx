import { formatShortDateTime } from '@/shared/lib/format'
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router-dom'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { Ticket, TicketDetail, TicketStatus, TicketType } from '@/shared/types/ticket'
import { TicketDetailPage } from '@/modules/tickets/pages/TicketDetailPage'
import { DEFAULT_LOCALE, i18n } from '@/shared/i18n/i18n'

vi.mock('@/shared/auth/AuthContext', () => ({
  useAuth: vi.fn(),
}))

vi.mock('@/modules/tickets/api', () => ({
  getTicket: vi.fn(),
  getTicketProgress: vi.fn(),
  previewRollbackTicket: vi.fn(),
  getRollbackSQL: vi.fn(),
  createRollbackTicket: vi.fn(),
  approveTicket: vi.fn(),
  rejectTicket: vi.fn(),
  withdrawTicket: vi.fn(),
  executeTicket: vi.fn(),
  executeTicketStatement: vi.fn(),
  stopTicketStatement: vi.fn(),
  retryTicketStatementLockWait: vi.fn(),
  retryTicketStatement: vi.fn(),
  precheckTicketDDL: vi.fn(),
  warmUpTicketDDLStats: vi.fn(),
  downloadTicketExport: vi.fn(),
  revokeTicket: vi.fn(),
  getOnlineDDLReadiness: vi.fn(),
  confirmExecutionPlan: vi.fn(),
  updateExecutionPlanItem: vi.fn(),
}))

vi.mock('@/shared/ui/ToastContext', () => ({
  useToast: () => ({
    pushToast: vi.fn(),
  }),
}))

import { useAuth } from '@/shared/auth/AuthContext'
import { confirmExecutionPlan, downloadTicketExport, executeTicket, createRollbackTicket, getOnlineDDLReadiness, getRollbackSQL, getTicket, getTicketProgress, precheckTicketDDL, previewRollbackTicket, retryTicketStatement, retryTicketStatementLockWait, withdrawTicket } from '@/modules/tickets/api'
import type { DDLPrecheckResult } from '@/shared/types/ticket'

const mockedUseAuth = vi.mocked(useAuth)
const mockedGetTicket = vi.mocked(getTicket)
const mockedDownloadTicketExport = vi.mocked(downloadTicketExport)
const mockedWithdrawTicket = vi.mocked(withdrawTicket)

const clearPrecheck: DDLPrecheckResult = {
  status: 'clear',
  checked_tables: [{ database: 'analytics_app', table: 't_order' }],
  long_transaction_threshold_seconds: 3,
  lock_holders: [],
  long_transactions: [],
  unavailable: [],
}

const baseTicket: Ticket = {
  id: 12,
  ticket_no: 'T-012',
  title: 'Backfill user flags',
  description: 'Fix historical rows',
  sql_content: 'UPDATE users SET flagged = 1 WHERE id < 10;',
  ticket_type: 'dml',
  db_connection_id: 3,
  db_connection_name: 'analytics-primary',
  database_name: 'analytics_app',
  status: 'pending_review',
  submitter_id: 1,
  submitter_name: 'alice',
  reviewer_id: null,
  reviewer_name: null,
  executor_id: null,
  executor_name: null,
  review_comment: null,
  rejection_reason: null,
  scheduled_at: null,
  started_at: null,
  completed_at: null,
  revoked_by: null,
  revoked_by_name: null,
  created_at: '2026-06-09T10:00:00Z',
  updated_at: '2026-06-09T10:00:00Z',
}

function buildDetail(ticket: Ticket, overrides?: Partial<TicketDetail>): TicketDetail {
  return {
    ticket,
    executions: [],
    execution_rollbacks: [],
    review_results: [],
    activity_logs: [],
    scopes: [],
    query_access_items: [],
    export_request: null,
    workflow_participants: {
      reviewers: [],
      executors: [],
    },
    capabilities: {
      can_review: false,
      can_reject: false,
      can_withdraw: false,
      can_revoke: false,
      can_execute: false,
      can_download_export: false,
    },
    ...overrides,
  }
}

function renderPage() {
  return render(
    <MemoryRouter initialEntries={['/tickets/12']}>
      <Routes>
        <Route path="/tickets" element={<div>tickets page</div>} />
        <Route path="/tickets/new" element={<div>new ticket page</div>} />
        <Route path="/tickets/:id" element={<TicketDetailPage />} />
      </Routes>
    </MemoryRouter>,
  )
}

describe('TicketDetailPage role visibility', () => {
  beforeEach(async () => {
    await i18n.changeLanguage(DEFAULT_LOCALE)
    mockedGetTicket.mockReset()
    mockedDownloadTicketExport.mockReset()
    mockedWithdrawTicket.mockReset()
  })

  it('繁中詳情只翻譯固定文案，保留工單與資料庫原始內容', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dev', authGroups: ['developer'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedGetTicket.mockResolvedValue(buildDetail(baseTicket))
    await i18n.changeLanguage('zh-TW')

    try {
      renderPage()
      expect(await screen.findByText('審批流程')).toBeInTheDocument()
      expect(screen.getByText('概覽')).toBeInTheDocument()
      expect(screen.getByText('SQL 內容')).toBeInTheDocument()
      expect(screen.getByText('Backfill user flags')).toBeInTheDocument()
      expect(screen.getByText('Fix historical rows')).toBeInTheDocument()
      expect(screen.getByText('analytics-primary')).toBeInTheDocument()
      expect(screen.getByText('analytics_app')).toBeInTheDocument()
      expect(screen.getByText(/UPDATE users SET flagged = 1/)).toBeInTheDocument()
    } finally {
      cleanup()
      await i18n.changeLanguage(DEFAULT_LOCALE)
    }
  })

  it('reviewer 在 pending_review 狀態可見 approve / reject', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 2, username: 'reviewer', authGroups: ['reviewer'], authGroupDetails: [], permissions: ['tickets.review'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedGetTicket.mockResolvedValue(buildDetail({ ...baseTicket, status: 'pending_review' }, {
      workflow_participants: {
        reviewers: ['reviewer.bob'],
        executors: ['dba.cindy'],
      },
      capabilities: {
        can_review: true,
        can_reject: true,
        can_withdraw: false,
        can_revoke: false,
        can_execute: false,
        can_download_export: false,
      },
    }))

    renderPage()

    await waitFor(() => expect(screen.getByText('Approve')).toBeInTheDocument())
    expect(screen.getByText('Approval Flow')).toBeInTheDocument()
    expect(screen.getByText('reviewer.bob')).toBeInTheDocument()
    expect(screen.getByText('dba.cindy')).toBeInTheDocument()
    expect(screen.queryByText('Waiting for review')).not.toBeInTheDocument()
    expect(screen.getByText('Reject')).toBeInTheDocument()
    expect(screen.queryByText('Request Execution')).not.toBeInTheDocument()
  })

  it('dba 在 approved 狀態不再顯示 request execution', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 3, username: 'dba', authGroups: ['dba'], authGroupDetails: [], permissions: ['tickets.execute'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedGetTicket.mockResolvedValue(buildDetail({ ...baseTicket, status: 'approved' }, {
      workflow_participants: {
        reviewers: ['reviewer.bob'],
        executors: ['dba.cindy', 'dba.edgar'],
      },
      capabilities: {
        can_review: false,
        can_reject: true,
        can_withdraw: false,
        can_revoke: false,
        can_execute: true,
        can_download_export: false,
      },
    }))

    renderPage()

    await waitFor(() => expect(screen.getByText('dba.cindy, dba.edgar')).toBeInTheDocument())
    expect(screen.queryByText('Review completed')).not.toBeInTheDocument()
    expect(screen.getByText('dba.cindy, dba.edgar')).toBeInTheDocument()
    expect(screen.queryByText('Waiting for DBA execution')).not.toBeInTheDocument()
    expect(screen.queryByText('Request Execution')).not.toBeInTheDocument()
    expect(screen.queryByText('Execute')).not.toBeInTheDocument()
  })

  it('dba 在 pending_execution 狀態不顯示 request execution，但可見 execution reject', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 3, username: 'dba', authGroups: ['dba'], authGroupDetails: [], permissions: ['tickets.execute'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedGetTicket.mockResolvedValue(buildDetail({ ...baseTicket, status: 'pending_execution' }, {
      capabilities: {
        can_review: false,
        can_reject: true,
        can_withdraw: false,
        can_revoke: false,
        can_execute: true,
        can_download_export: false,
      },
    }))

    renderPage()

    await waitFor(() => expect(screen.getByText('Execute ticket')).toBeInTheDocument())
    expect(screen.queryByText('Request Execution')).not.toBeInTheDocument()
    expect(screen.getByText('Reject')).toBeInTheDocument()
  })

  it('免審批但人工執行的 DDL 工單，Review 顯示 System 且 Execution 顯示執行者', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dev', authGroups: ['developer'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedGetTicket.mockResolvedValue(buildDetail({
      ...baseTicket,
      ticket_type: 'ddl',
      status: 'completed',
      reviewer_id: null,
      reviewer_name: null,
      executor_id: 3,
      executor_name: 'william',
      sql_content: 'ALTER TABLE users ADD COLUMN note VARCHAR(255);',
    }, {
      workflow_participants: {
        reviewers: ['admin_sre_test', 'william', 'kirin'],
        executors: ['william'],
      },
      workflow_resolution: {
        approval_enabled: false,
        execution_mode: 'manual',
      },
    }))

    renderPage()

    await waitFor(() => expect(screen.getByText('Approval Flow')).toBeInTheDocument())
    // Only the approval flow names who acted; the overview no longer repeats it. Review is the one System step.
    expect(screen.getAllByText('System')).toHaveLength(1)
    expect(screen.getAllByText('william').length).toBeGreaterThan(0)
    expect(screen.queryByText('admin_sre_test, william, kirin')).not.toBeInTheDocument()
  })

  it('免審批且自動執行的 DML 工單，Review 和 Execution 都顯示 System', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dev', authGroups: ['developer'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedGetTicket.mockResolvedValue(buildDetail({
      ...baseTicket,
      ticket_type: 'dml',
      status: 'failed',
      reviewer_id: null,
      reviewer_name: null,
      executor_id: 0,
      executor_name: null,
      sql_content: 'UPDATE users SET flagged = 1 WHERE id < 10;',
    }, {
      workflow_participants: {
        reviewers: ['admin_sre_test', 'william', 'kirin'],
        executors: [],
      },
      workflow_resolution: {
        approval_enabled: false,
        execution_mode: 'auto_after_approval',
      },
    }))

    renderPage()

    await waitFor(() => expect(screen.getByText('Approval Flow')).toBeInTheDocument())
    // Review and Execution, each once, in the approval flow.
    expect(screen.getAllByText('System')).toHaveLength(2)
    expect(screen.queryByText(/^0$/)).not.toBeInTheDocument()
    expect(screen.queryByText('admin_sre_test, william, kirin')).not.toBeInTheDocument()
  })

  it('submitter 在 pending_review 狀態可填寫原因並 withdraw', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'alice', authGroups: ['developer'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedGetTicket.mockResolvedValue(buildDetail({ ...baseTicket, status: 'pending_review' }, {
      capabilities: {
        can_review: false,
        can_reject: false,
        can_withdraw: true,
        can_revoke: false,
        can_execute: false,
        can_download_export: false,
      },
    }))
    mockedWithdrawTicket.mockResolvedValue({ ...baseTicket, status: 'withdrawn', rejection_reason: '需求改變，先撤回' })

    renderPage()

    const reasonInput = await screen.findByPlaceholderText('Withdraw reason (optional)')
    fireEvent.change(reasonInput, { target: { value: '需求改變，先撤回' } })
    fireEvent.click(screen.getByText('Withdraw Ticket'))
    fireEvent.click(await screen.findByRole('button', { name: 'Withdraw' }))

    await waitFor(() => expect(mockedWithdrawTicket).toHaveBeenCalledWith('T-012', '需求改變，先撤回'))
  })

  it('developer 不會看到審核或 DBA 操作面板', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dev', authGroups: ['developer'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedGetTicket.mockResolvedValue(buildDetail({ ...baseTicket, status: 'pending_review' }))

    renderPage()

    await waitFor(() => expect(screen.getByText('SQL Content')).toBeInTheDocument())
    expect(screen.queryByText('審核操作')).not.toBeInTheDocument()
    expect(screen.queryByText('執行流程')).not.toBeInTheDocument()
  })

  it.each([
    ['completed', 'ddl'],
    ['completed', 'dml'],
    ['completed', 'redis_command'],
    ['failed', 'ddl'],
    ['failed', 'dml'],
    ['failed', 'redis_command'],
    ['interrupted', 'ddl'],
    ['interrupted', 'dml'],
    ['interrupted', 'redis_command'],
    ['rejected', 'ddl'],
    ['rejected', 'dml'],
    ['rejected', 'redis_command'],
    ['withdrawn', 'ddl'],
    ['withdrawn', 'dml'],
    ['withdrawn', 'redis_command'],
  ] satisfies Array<[TicketStatus, TicketType]>)('%s %s 工單可一鍵重提到新建工單頁', async (status, ticketType) => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dev', authGroups: ['developer'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedGetTicket.mockResolvedValue(buildDetail({
      ...baseTicket,
      status,
      ticket_type: ticketType,
      sql_content: ticketType === 'redis_command' ? 'SET user:1 active' : 'UPDATE users SET flagged = 1 WHERE id < 10;',
    }))

    renderPage()

    fireEvent.click(await screen.findByRole('button', { name: 'Resubmit' }))
    expect(screen.getByText('new ticket page')).toBeInTheDocument()
  })

  it('非一般工單即使 rejected 也不顯示一鍵重提', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dev', authGroups: ['developer'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedGetTicket.mockResolvedValue(buildDetail({
      ...baseTicket,
      status: 'rejected',
      ticket_type: 'sql_export',
      sql_content: 'SELECT * FROM users;',
    }))

    renderPage()

    await waitFor(() => expect(screen.getByText('SQL Content')).toBeInTheDocument())
    expect(screen.queryByRole('button', { name: 'Resubmit' })).not.toBeInTheDocument()
  })

  it('工單詳情 SQL 內容會以格式化後的形式顯示', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dev', authGroups: ['developer'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedGetTicket.mockResolvedValue(buildDetail({
      ...baseTicket,
      sql_content: 'select id,name from users where id < 10 order by id',
    }))

    renderPage()

    const sqlLabel = await screen.findByText('SQL Content')
    const sqlBlock = sqlLabel.closest('section')?.querySelector('pre')
    expect(sqlBlock?.textContent).toContain('SELECT\n  id,')
    expect(sqlBlock?.textContent).toContain('FROM\n  users')
    expect(sqlBlock?.textContent).toContain('ORDER BY\n  id')
  })

  // The generic formatter printed NOW() as NOW () (a stored function call in MySQL) and split
  // ON DUPLICATE KEY UPDATE; SQL copied from the page then failed. Formatting may only change layout.
  it('工單詳情以目標資料庫的方言排版，不改變 SQL 的意思', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dev', authGroups: ['developer'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    const submitted = "insert into t (a, b) values ('x', NOW()) on duplicate key update a = a"
    mockedGetTicket.mockResolvedValue(buildDetail({ ...baseTicket, sql_content: submitted, db_connection_type: 'mysql' }))

    renderPage()

    const sqlBlock = (await screen.findByText('SQL Content')).closest('section')?.querySelector('pre')
    expect(sqlBlock?.textContent).toContain('INSERT INTO')
    expect(sqlBlock?.textContent).toContain("('x', NOW())")
    expect(sqlBlock?.textContent).toContain('ON DUPLICATE KEY UPDATE')
    expect(sqlBlock?.textContent).not.toContain('NOW ()')
  })

  it('連線類型未知時，排版若會改變函式呼叫就顯示原文', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dev', authGroups: ['developer'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    const submitted = "insert into t (a, b) values ('x', NOW())"
    mockedGetTicket.mockResolvedValue(buildDetail({ ...baseTicket, sql_content: submitted, db_connection_type: null }))

    renderPage()

    const sqlBlock = (await screen.findByText('SQL Content')).closest('section')?.querySelector('pre')
    expect(sqlBlock?.textContent).toBe(submitted)
  })

  // Rule rows used to show their database ids (74, 75 ...), which hints at how many rules exist overall.
  it('查詢權限規則依顯示順序從 1 編號，不顯示資料庫 ID', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dev', authGroups: ['developer'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedGetTicket.mockResolvedValue(buildDetail({ ...baseTicket, ticket_type: 'query_access', sql_content: 'QUERY ACCESS REQUEST', approved_duration_minutes: 10080 }, {
      query_access_items: [
        { id: 74, ticket_id: 12, connection_id: 3, db_connection_name: 'spot-share', scope_mode: 'table', database_name: 'asset_db', table_name: 't_asset_flow', effect: 'allow', database_pattern: 'asset_db', table_pattern: 't_asset_flow', created_at: '2026-11-07T00:00:00Z' },
        { id: 75, ticket_id: 12, connection_id: 3, db_connection_name: 'spot-share', scope_mode: 'table', database_name: 'asset_db', table_name: 't_user_asset', effect: 'allow', database_pattern: 'asset_db', table_pattern: 't_user_asset', created_at: '2026-11-07T00:00:00Z' },
      ],
    }))

    renderPage()

    const firstRow = (await screen.findByText('t_asset_flow')).closest('tr')
    const secondRow = screen.getByText('t_user_asset').closest('tr')
    expect(firstRow?.querySelector('td')?.textContent).toBe('1')
    expect(secondRow?.querySelector('td')?.textContent).toBe('2')
    expect(screen.queryByText('74')).not.toBeInTheDocument()
  })

  it('非 admin 使用者不顯示 workflow resolution debug trace', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dev', authGroups: ['developer'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedGetTicket.mockResolvedValue(buildDetail(baseTicket, {
      workflow_resolution_trace: {
        workflow_rule_id: 15,
        workflow_rule_name: 'Global DDL',
        approval_enabled: true,
        approval_user_ids: [2],
        executor_user_ids: [3],
        admin_user_ids: [],
        error_code: '',
        error_message: '',
        resolved_at: '2026-06-23T13:24:45Z',
        resolution_trace: {
          missing_approval_groups: ['data_owner'],
          missing_executor_groups: [],
        },
      },
    }))

    renderPage()

    await waitFor(() => expect(screen.getByText('SQL Content')).toBeInTheDocument())
    expect(screen.queryByText('Debug / Resolution Trace')).not.toBeInTheDocument()
    expect(screen.queryByText('Workflow Resolution Trace')).not.toBeInTheDocument()
    expect(screen.queryByText('Global DDL')).not.toBeInTheDocument()
  })

  it('admin 可在底部展開可讀的 workflow resolution debug trace', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 2, username: 'admin_sre', authGroups: ['admin'], authGroupDetails: [], permissions: ['tickets.review'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedGetTicket.mockResolvedValue(buildDetail({ ...baseTicket, status: 'needs_admin_attention' }, {
      workflow_participants: {
        reviewers: ['reviewer.bob'],
        executors: ['dba.cindy'],
      },
      workflow_resolution_trace: {
        workflow_rule_id: 15,
        workflow_rule_name: 'Global DDL',
        approval_enabled: true,
        approval_user_ids: [2],
        executor_user_ids: [3],
        admin_user_ids: [4],
        approval_users: [{ id: 2, username: 'reviewer.bob' }],
        executor_users: [{ id: 3, username: 'dba.cindy' }],
        admin_users: [{ id: 4, username: 'admin.sre' }],
        missing_approval_groups: [{ group_key: 'data_owner', name: 'Data Owner' }],
        missing_executor_groups: [],
        error_code: '',
        error_message: '',
        resolved_at: '2026-06-23T13:24:45Z',
        resolution_trace: {
          missing_approval_groups: ['data_owner'],
          missing_executor_groups: [],
        },
      },
    }))

    renderPage()

    const toggle = await screen.findByRole('button', { name: /Debug \/ Resolution Trace/i })
    expect(screen.queryByText('Global DDL')).not.toBeInTheDocument()

    fireEvent.click(toggle)

    expect(screen.getByText('Global DDL')).toBeInTheDocument()
    expect(screen.getAllByText('reviewer.bob').length).toBeGreaterThan(0)
    expect(screen.getAllByText('dba.cindy').length).toBeGreaterThan(0)
    expect(screen.getByText('admin.sre (#4)')).toBeInTheDocument()
    expect(screen.getByText('Approval: Data Owner (data_owner)')).toBeInTheDocument()
    expect(screen.getByText('Raw resolution trace')).toBeInTheDocument()
    expect(screen.getByText(/2 \(reviewer\.bob\)/)).toBeInTheDocument()
    expect(screen.getByText(/3 \(analytics-primary\)/)).toBeInTheDocument()
    expect(screen.queryByText('Workflow Resolution Trace')).not.toBeInTheDocument()
  })

  it('admin 查看非 needs_admin_attention 工單時不顯示 workflow resolution debug trace', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 2, username: 'admin_sre', authGroups: ['admin'], authGroupDetails: [], permissions: ['tickets.review'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedGetTicket.mockResolvedValue(buildDetail(baseTicket, {
      workflow_resolution_trace: {
        workflow_rule_id: 15,
        workflow_rule_name: 'Global DDL',
        approval_enabled: true,
        approval_user_ids: [2],
        executor_user_ids: [3],
        admin_user_ids: [4],
        error_code: '',
        error_message: '',
        resolved_at: '2026-06-23T13:24:45Z',
        resolution_trace: {
          missing_approval_groups: ['data_owner'],
          missing_executor_groups: [],
        },
      },
    }))

    renderPage()

    await waitFor(() => expect(screen.getByText('SQL Content')).toBeInTheDocument())
    expect(screen.queryByText('Debug / Resolution Trace')).not.toBeInTheDocument()
    expect(screen.queryByText('Global DDL')).not.toBeInTheDocument()
  })

  it('sql export submitter 在 ready export 存在時可看到下載入口', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dev', authGroups: ['developer'], authGroupDetails: [], permissions: ['sql_editor.export'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedGetTicket.mockResolvedValue(buildDetail({
      ...baseTicket,
      ticket_type: 'sql_export',
      status: 'approved',
      sql_content: 'SELECT * FROM users;',
    }, {
      export_request: {
        id: 123,
        status: 'ready',
        expires_at: '2026-06-12T01:00:00Z',
        downloaded_at: null,
        download_url: '/api/exports/123/download',
      },
      capabilities: {
        can_review: false,
        can_reject: false,
        can_withdraw: false,
        can_revoke: false,
        can_execute: false,
        can_download_export: true,
      },
    }))

    renderPage()

    await waitFor(() => expect(screen.getByRole('button', { name: 'Download Export' })).toBeInTheDocument())
    expect(screen.queryByText('Export Download')).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Download Export' })).toBeInTheDocument()
  })

  it('敏感 SQL export scope 只顯示命中的敏感欄位', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 2, username: 'reviewer', authGroups: ['reviewer'], authGroupDetails: [], permissions: ['tickets.review'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedGetTicket.mockResolvedValue(buildDetail({
      ...baseTicket,
      ticket_type: 'sql_export',
      sql_content: 'SELECT * FROM users;',
    }, {
      scopes: [
        {
          id: 1,
          ticket_id: 12,
          connection_id: 3,
          database_name: 'nacos',
          schema_name: null,
          table_name: 'accounts',
          column_name: 'phone_number',
          is_sensitive: true,
          source_kind: 'QUERY_COLUMN',
          created_at: '2026-06-09T10:00:00Z',
        },
      ],
    }))

    renderPage()

    await waitFor(() => expect(screen.getByText('Scopes')).toBeInTheDocument())
    expect(screen.getByText('phone_number')).toBeInTheDocument()
    expect(screen.getByText('Sensitive column')).toBeInTheDocument()
    expect(screen.queryByText('nacos')).not.toBeInTheDocument()
    expect(screen.queryByText('accounts')).not.toBeInTheDocument()
    expect(screen.queryByText('QUERY_COLUMN')).not.toBeInTheDocument()
  })

  it('敏感查詢查看 scope 只顯示命中的敏感欄位', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 2, username: 'reviewer', authGroups: ['reviewer'], authGroupDetails: [], permissions: ['sql_editor.sensitive_review'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedGetTicket.mockResolvedValue(buildDetail({
      ...baseTicket,
      ticket_type: 'sensitive_query_access',
      sql_content: 'SELECT * FROM users;',
    }, {
      scopes: [
        {
          id: 1,
          ticket_id: 12,
          connection_id: 3,
          database_name: 'nacos',
          schema_name: null,
          table_name: 'users',
          column_name: 'username',
          is_sensitive: true,
          source_kind: 'QUERY_COLUMN',
          created_at: '2026-06-09T10:00:00Z',
        },
      ],
    }))

    renderPage()

    await waitFor(() => expect(screen.getByText('Scopes')).toBeInTheDocument())
    expect(screen.getByText('username')).toBeInTheDocument()
    expect(screen.getByText('Sensitive column')).toBeInTheDocument()
    expect(screen.queryByText('nacos')).not.toBeInTheDocument()
    expect(screen.queryByText('users')).not.toBeInTheDocument()
    expect(screen.queryByText('QUERY_COLUMN')).not.toBeInTheDocument()
  })

  it('sensitive access 在 stopped 狀態時，approval flow 不應顯示等待審批完成', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 2, username: 'admin', authGroups: ['admin'], authGroupDetails: [], permissions: ['sql_editor.sensitive_review'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedGetTicket.mockResolvedValue(buildDetail({
      ...baseTicket,
      ticket_type: 'sensitive_query_access',
      status: 'stopped',
      sql_content: 'SELECT * FROM users;',
    }, {
      capabilities: {
        can_review: false,
        can_reject: false,
        can_withdraw: false,
        can_revoke: false,
        can_execute: false,
        can_download_export: false,
      },
    }))

    renderPage()

    expect(await screen.findByText('Approval Flow')).toBeInTheDocument()
    expect(screen.getByText('Approval outcome')).toBeInTheDocument()
    expect(screen.queryByText('Sensitive access was revoked and the ticket is closed')).not.toBeInTheDocument()
    expect(screen.queryByText('Waiting for approval to complete the request')).not.toBeInTheDocument()
  })

  it('approved sensitive access 的 revoke 按鈕保持一般 action button 尺寸', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 2, username: 'admin', authGroups: ['admin'], authGroupDetails: [], permissions: ['sql_editor.sensitive_review'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedGetTicket.mockResolvedValue(buildDetail({
      ...baseTicket,
      ticket_type: 'sensitive_query_access',
      status: 'approved',
      sql_content: 'SELECT * FROM users;',
    }, {
      capabilities: {
        can_review: false,
        can_reject: true,
        can_withdraw: false,
        can_revoke: true,
        can_execute: false,
        can_download_export: false,
      },
    }))

    renderPage()

    const revokeButton = await screen.findByRole('button', { name: 'Revoke Access' })
    expect(revokeButton).toHaveClass('h-9')
    expect(revokeButton).toHaveClass('w-auto')
    expect(revokeButton).toHaveClass('self-start')
  })

  it('工單資訊優先顯示人類可讀名稱而不是純 id', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dev', authGroups: ['developer'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedGetTicket.mockResolvedValue(buildDetail({
      ...baseTicket,
      reviewer_id: 2,
      reviewer_name: 'reviewer.bob',
      executor_id: 3,
      executor_name: 'dba.cindy',
      revoked_by: 4,
      revoked_by_name: 'ops.dan',
      revoked_at: '2026-06-10T10:00:00Z',
    }))

    renderPage()

    expect(await screen.findByText('analytics-primary')).toBeInTheDocument()
    expect(screen.getByText('analytics_app')).toBeInTheDocument()
    expect(screen.getAllByText('alice').length).toBeGreaterThan(0)
    expect(screen.getAllByText('reviewer.bob').length).toBeGreaterThan(0)
    expect(screen.getAllByText('dba.cindy').length).toBeGreaterThan(0)
    expect(screen.queryByText('ops.dan')).not.toBeInTheDocument()
    expect(screen.queryByText(/^3$/)).not.toBeInTheDocument()
  })

  it('顯示逐句 SQL review 結果', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dev', authGroups: ['developer'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedGetTicket.mockResolvedValue(buildDetail(baseTicket, {
      executions: [{ id: 21, ticket_id: 12, seq: 1, sql_stmt: "UPDATE users SET flagged = 'william' WHERE id < 10", status: 'completed', rows_affected: 1 }],
      review_results: [
        {
          id: 1,
          ticket_id: 12,
          seq: 1,
          sql_stmt: "UPDATE `users` SET `flagged` = _UTF8MB4'william' WHERE `id` < 10",
          phase: 'validation',
          scan_rows: 10,
          status: 'pass',
          message: null,
        },
      ],
    }))

    renderPage()

    expect(await screen.findByText('Statement Results')).toBeInTheDocument()
    expect(screen.getByText("UPDATE users SET flagged = 'william' WHERE id < 10")).toBeInTheDocument()
    expect(screen.queryByText(/_UTF8MB4/)).not.toBeInTheDocument()
    expect(screen.getByText('10')).toBeInTheDocument()
    expect(screen.getByText('pass')).toBeInTheDocument()
  })

  // The stored message is the backend's zh-TW text; an English UI must show the finding in English, while a
  // record saved before issues existed still shows its stored message.
  it('審查訊息依介面語系顯示，舊紀錄沒有 issues 時顯示原文', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dev', authGroups: ['developer'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedGetTicket.mockResolvedValue(buildDetail(baseTicket, {
      review_results: [
        {
          id: 1, ticket_id: 12, seq: 1, sql_stmt: 'UPDATE t_order SET a = 1', phase: 'validation', scan_rows: 200, status: 'warn',
          message: '[warn] 欄位 a 缺少 COMMENT',
          issues: [{ level: 'warn', code: 'require_column_comment', params: { column: 'a' }, text: '欄位 a 缺少 COMMENT' }],
        },
        { id: 2, ticket_id: 12, seq: 2, sql_stmt: 'UPDATE t_order SET b = 1', phase: 'validation', scan_rows: 1, status: 'warn', message: '[warn] legacy stored message' },
      ],
    }))

    renderPage()

    expect(await screen.findByText('[warn] Column a is missing a COMMENT')).toBeInTheDocument()
    expect(screen.queryByText('[warn] 欄位 a 缺少 COMMENT')).not.toBeInTheDocument()
    expect(screen.getByText('[warn] legacy stored message')).toBeInTheDocument()
  })

  it('同一 statement 的 warning 不會被後續 pass 覆蓋', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dev', authGroups: ['developer'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedGetTicket.mockResolvedValue(buildDetail(baseTicket, {
      review_results: [
        {
          id: 1,
          ticket_id: 12,
          seq: 1,
          sql_stmt: 'CREATE TABLE users (rank INT);',
          phase: 'validation',
          scan_rows: 0,
          status: 'warn',
          message: '禁止使用 MySQL 保留字 "rank" 作為欄位名稱',
        },
        {
          id: 2,
          ticket_id: 12,
          seq: 1,
          sql_stmt: 'CREATE TABLE users (rank INT);',
          phase: 'validation',
          scan_rows: 0,
          status: 'pass',
          message: null,
        },
      ],
    }))

    renderPage()

    expect(await screen.findByText('Statement Results')).toBeInTheDocument()
    expect(screen.getByText('warn')).toHaveClass('bg-amber-50', 'text-amber-700')
    expect(screen.getByText('禁止使用 MySQL 保留字 "rank" 作為欄位名稱')).toBeInTheDocument()
  })

  it('DDL 工單詳情顯示表行數與大小且隱藏 Scan Rows', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dev', authGroups: ['developer'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedGetTicket.mockResolvedValue(buildDetail({
      ...baseTicket,
      ticket_type: 'ddl',
      sql_content: 'ALTER TABLE orders ADD COLUMN note VARCHAR(255);',
    }, {
      review_results: [
        {
          id: 1,
          ticket_id: 12,
          seq: 1,
          sql_stmt: 'ALTER TABLE orders ADD COLUMN note VARCHAR(255);',
          phase: 'validation',
          tables: [{ table_name: 'orders', row_count: 123456, data_size_bytes: 2147483648 }],
          scan_rows: 0,
          status: 'pass',
          message: null,
        },
      ],
    }))

    renderPage()

    expect(await screen.findByText('Statement Results')).toBeInTheDocument()
    expect(screen.getByText('Table Rows')).toBeInTheDocument()
    expect(screen.getByText('Table Size')).toBeInTheDocument()
    expect(screen.getByText('123,456')).toBeInTheDocument()
    expect(screen.getByText('2.00 GB')).toBeInTheDocument()
    expect(screen.queryByText('Scan Rows')).not.toBeInTheDocument()
    expect(screen.queryByText('Rows Affected')).not.toBeInTheDocument()
  })

  // Each step of the approval flow says when it happened, from the ticket's own timestamps; a step that has not
  // happened yet shows no time.
  describe('審批流程的時間', () => {
    const asUser = () => mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dev', authGroups: ['developer'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    const stepOf = (title: string) => screen.getByText(title).closest('div.relative') as HTMLElement

    it('已完成的工單顯示提交、審批、開始執行與完成時間，執行步驟帶耗時', async () => {
      asUser()
      mockedGetTicket.mockResolvedValue(buildDetail({
        ...baseTicket,
        ticket_type: 'ddl',
        status: 'completed',
        reviewer_id: 2,
        reviewer_name: 'reviewer',
        executor_id: 3,
        executor_name: 'executor',
        created_at: '2026-06-09T10:00:00Z',
        approved_at: '2026-06-09T10:05:00Z',
        started_at: '2026-06-09T10:10:00Z',
        completed_at: '2026-06-09T10:13:12Z',
      }))

      renderPage()

      await screen.findByText('Approval Flow')
      expect(within(stepOf('Submitted')).getByText(formatShortDateTime('2026-06-09T10:00:00Z'))).toBeInTheDocument()
      expect(within(stepOf('Review')).getByText(formatShortDateTime('2026-06-09T10:05:00Z'))).toBeInTheDocument()
      expect(within(stepOf('Execution')).getByText(`${formatShortDateTime('2026-06-09T10:10:00Z')} · 3m 12s`)).toBeInTheDocument()
      expect(within(stepOf('Complete')).getByText(formatShortDateTime('2026-06-09T10:13:12Z'))).toBeInTheDocument()
    })

    // The lines between the steps show progress: green up to the step the flow has reached, grey after it.
    it.each([
      { name: '等待審批：只有提交到審批是綠的', ticket: { status: 'pending_review' as const }, reached: [true, false, false] },
      { name: '等待執行：走到執行為止是綠的', ticket: { status: 'pending_execution' as const, reviewer_id: 2, reviewer_name: 'reviewer', approved_at: '2026-06-09T10:05:00Z' }, reached: [true, true, false] },
      { name: '已完成：全部是綠的', ticket: { status: 'completed' as const, reviewer_id: 2, reviewer_name: 'reviewer', executor_id: 3, executor_name: 'executor', approved_at: '2026-06-09T10:05:00Z', started_at: '2026-06-09T10:10:00Z', completed_at: '2026-06-09T10:13:12Z' }, reached: [true, true, true] },
      { name: '執行失敗：失敗之後維持灰色', ticket: { status: 'failed' as const, reviewer_id: 2, reviewer_name: 'reviewer', executor_id: 3, executor_name: 'executor', approved_at: '2026-06-09T10:05:00Z', started_at: '2026-06-09T10:10:00Z', completed_at: '2026-06-09T10:10:45Z' }, reached: [true, true, false] },
      { name: '撤回：沒有走到審批，全部灰色', ticket: { status: 'withdrawn' as const, withdrawn_at: '2026-06-09T10:02:00Z' }, reached: [false, false, false] },
    ])('$name', async ({ ticket, reached }) => {
      asUser()
      mockedGetTicket.mockResolvedValue(buildDetail({ ...baseTicket, ticket_type: 'ddl', ...ticket }))

      renderPage()

      await screen.findByText('Approval Flow')
      const lines = ['Submitted', 'Review', 'Execution'].map((title) => stepOf(title).parentElement?.querySelector(':scope > span[aria-hidden="true"]') as HTMLElement)
      expect(lines.map((line) => line.classList.contains('bg-emerald-500'))).toEqual(reached)
    })

    it('等待審批的工單只有提交時間', async () => {
      asUser()
      mockedGetTicket.mockResolvedValue(buildDetail({ ...baseTicket, ticket_type: 'ddl', status: 'pending_review', created_at: '2026-06-09T10:00:00Z' }))

      renderPage()

      await screen.findByText('Approval Flow')
      expect(within(stepOf('Submitted')).getByText(formatShortDateTime('2026-06-09T10:00:00Z'))).toBeInTheDocument()
      for (const title of ['Review', 'Execution', 'Complete']) {
        expect(within(stepOf(title)).queryByText(/\d{2}:\d{2}/)).not.toBeInTheDocument()
      }
    })

    it('失敗的工單在執行步驟顯示開始時間、耗時與失敗時間，完成步驟沒有時間', async () => {
      asUser()
      mockedGetTicket.mockResolvedValue(buildDetail({
        ...baseTicket,
        ticket_type: 'ddl',
        status: 'failed',
        reviewer_id: 2,
        reviewer_name: 'reviewer',
        executor_id: 3,
        executor_name: 'executor',
        created_at: '2026-06-09T10:00:00Z',
        approved_at: '2026-06-09T10:05:00Z',
        started_at: '2026-06-09T10:10:00Z',
        completed_at: '2026-06-09T10:10:45Z',
      }))

      renderPage()

      await screen.findByText('Approval Flow')
      const execution = stepOf('Execution')
      // Two labelled lines: when it started (with how long it ran) and when it failed.
      expect(within(execution).getByText('Started').nextElementSibling).toHaveTextContent(`${formatShortDateTime('2026-06-09T10:10:00Z')} · 45s`)
      expect(within(execution).getByText('Failed').nextElementSibling).toHaveTextContent(formatShortDateTime('2026-06-09T10:10:45Z'))
      expect(within(stepOf('Complete')).queryByText(/\d{2}:\d{2}/)).not.toBeInTheDocument()
    })

    it('撤回的工單在提交步驟顯示撤回時間', async () => {
      asUser()
      mockedGetTicket.mockResolvedValue(buildDetail({ ...baseTicket, ticket_type: 'ddl', status: 'withdrawn', created_at: '2026-06-09T10:00:00Z', withdrawn_at: '2026-06-09T10:02:00Z' }))

      renderPage()

      await screen.findByText('Approval Flow')
      expect(within(stepOf('Submitted')).getByText('Withdrawn').nextElementSibling).toHaveTextContent(formatShortDateTime('2026-06-09T10:02:00Z'))
    })
  })

  // The page used to open with a row repeating the ticket's number and status, and a long description wrapped
  // over many lines. The title now sits in the overview, and long text is one line with a control to show it all.
  it('標題在概覽中、頁首不再重複工單號與返回按鈕；過長的描述預設一行並可展開', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dev', authGroups: ['developer'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    const scrollWidth = vi.spyOn(HTMLElement.prototype, 'scrollWidth', 'get').mockImplementation(function (this: HTMLElement) {
      return (this.textContent ?? '').length > 40 ? 900 : 100
    })
    const clientWidth = vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(360)
    const description = 'Backfill the flags for every historical row.\nSecond line with the reason and the ticket it follows up on.'
    mockedGetTicket.mockResolvedValue(buildDetail({ ...baseTicket, description }))

    try {
      renderPage()

      const title = await screen.findByText(baseTicket.title)
      expect(title.closest('table')).not.toBeNull()
      expect(screen.queryByText(baseTicket.ticket_no)).not.toBeInTheDocument()
      expect(screen.queryByRole('link', { name: /back to list/i })).not.toBeInTheDocument()
      // The short title fits, so it has no control.
      expect(screen.queryByRole('button', { name: 'Show full Title' })).not.toBeInTheDocument()

      const text = screen.getByText(/Backfill the flags for every historical row/)
      expect(text).toHaveClass('truncate')
      fireEvent.click(screen.getByRole('button', { name: 'Show full Description' }))
      expect(text).not.toHaveClass('truncate')
      expect(text).toHaveClass('whitespace-pre-line')
      fireEvent.click(screen.getByRole('button', { name: 'Collapse Description' }))
      expect(text).toHaveClass('truncate')
    } finally {
      scrollWidth.mockRestore()
      clientWidth.mockRestore()
    }
  })

  // A DML statement cut off by a platform restart was reported as "Online DDL failed ... Tool error": the
  // platform marks the outcome unknown for every interruption, and that wording belongs to gh-ost and pt-osc.
  it.each([
    {
      name: '服務重啟中斷的 DML 語句說明是服務重啟，不提 Online DDL',
      reason: 'service_restart',
      error: 'service restarted during execution; database outcome unknown; last known mysql_thread_id=20549934',
      expected: /Service restarted during execution\. DB outcome may require verification: service restarted during execution/,
    },
    {
      name: '執行期間連線中斷的 DML 語句說明是連線中斷，不提 Online DDL',
      reason: 'connection_interrupted',
      error: 'invalid connection',
      expected: /The connection to the database was lost during execution.*Error: invalid connection/,
    },
  ])('$name', async ({ reason, error, expected }) => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dev', authGroups: ['developer'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedGetTicket.mockResolvedValue(buildDetail({ ...baseTicket, ticket_type: 'dml', status: 'failed' }, {
      executions: [{
        id: 21, ticket_id: 12, seq: 1, sql_stmt: 'UPDATE users SET flagged = 1 WHERE id < 10', status: 'failed', rows_affected: null,
        error_msg: error, interruption_reason: reason, outcome_confidence: 'outcome_unknown',
      }],
    }))

    renderPage()

    expect(await screen.findByText(expected)).toBeInTheDocument()
    expect(screen.queryByText(/Online DDL/)).not.toBeInTheDocument()
    expect(screen.queryByText(/Tool error/)).not.toBeInTheDocument()
  })

  // A tool's error output can run to a dozen lines in a 220px column and stretched the statement row; it is one
  // line until the DBA opens it.
  it('過長的錯誤訊息預設一行，可展開看完整內容', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dev', authGroups: ['developer'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    const scrollWidth = vi.spyOn(HTMLElement.prototype, 'scrollWidth', 'get').mockImplementation(function (this: HTMLElement) {
      return (this.textContent ?? '').length > 40 ? 900 : 100
    })
    const clientWidth = vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(196)
    const errorMessage = 'SQL was not sent to DB. Connection/setup failed before execution: the gh-ost dry-run failed, so the statement was not run.'
    mockedGetTicket.mockResolvedValue(buildDetail({ ...baseTicket, status: 'failed' }, {
      executions: [{ id: 21, ticket_id: 12, seq: 1, sql_stmt: 'UPDATE users SET flagged = 1 WHERE id < 10', status: 'failed', rows_affected: 0, error_msg: errorMessage }],
    }))

    try {
      renderPage()

      const text = await screen.findByText(/SQL was not sent to DB/)
      expect(text).toHaveClass('truncate')
      fireEvent.click(screen.getByRole('button', { name: 'Show full Error Message' }))
      expect(text).not.toHaveClass('truncate')
      expect(text).toHaveTextContent(errorMessage)
    } finally {
      scrollWidth.mockRestore()
      clientWidth.mockRestore()
    }
  })

  // Rollback and resubmit used to sit in the heading row; a finished ticket has no other action, so the
  // actions section must still appear for them.
  // An agent can file a ticket in someone's name. The submitter shown is that person, so a reviewer must also
  // see that they did not file it on the platform themselves; a ticket filed by the person shows no such line.
  it('由 agent 代為提交的工單在提交步驟註明是哪個 agent', async () => {
    mockedGetTicket.mockResolvedValue(buildDetail({ ...baseTicket, status: 'pending_review', submitted_via_agent_id: 50, submitted_via_agent_name: 'andy-the-bot' }))
    const { unmount } = renderPage()
    expect(await screen.findByText('Submitted by andy-the-bot on their behalf')).toBeInTheDocument()
    unmount()

    mockedGetTicket.mockResolvedValue(buildDetail({ ...baseTicket, status: 'pending_review' }))
    renderPage()
    await screen.findByText('Approval Flow')
    expect(screen.queryByText(/on their behalf/)).not.toBeInTheDocument()
  })

  it('已結束的工單在操作區提供重新提交', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dev', authGroups: ['developer'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedGetTicket.mockResolvedValue(buildDetail({ ...baseTicket, status: 'rejected' }))

    renderPage()

    const resubmit = await screen.findByRole('button', { name: 'Resubmit' })
    const section = resubmit.closest('div.border-t') as HTMLElement
    expect(within(section).getByRole('heading', { name: 'Actions' })).toBeInTheDocument()
  })

  // A short statement used to be reformatted over several lines, which gave it an expand control although
  // nothing was hidden; expanding it only narrowed the column. Only SQL that does not fit one line expands.
  it('一行寫得下的短語句維持單行、不提供展開；長語句才可展開', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dev', authGroups: ['developer'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    const longSQL = `ALTER TABLE orders ${Array.from({ length: 8 }, (_, index) => `ADD COLUMN extra_${index} VARCHAR(64) NULL`).join(', ')}`
    const review = (seq: number, sql: string) => ({ id: seq, ticket_id: 12, seq, sql_stmt: sql, phase: 'validation', scan_rows: 0, status: 'pass', message: null })
    mockedGetTicket.mockResolvedValue(buildDetail(baseTicket, {
      review_results: [
        review(1, 'alter table t_part add partition (partition p4 values less than (40))'),
        review(2, longSQL),
      ],
    }))

    renderPage()

    expect(await screen.findByText('Statement Results')).toBeInTheDocument()
    const short = screen.getByText(/alter table t_part add partition/i)
    expect(short.textContent).not.toContain('\n')
    expect(screen.getAllByRole('button', { name: /Show full SQL/i })).toHaveLength(1)
    expect(screen.getByRole('button', { name: /Show full SQL statement 2/i })).toBeInTheDocument()
  })

  it('可一次展開與收合所有長 SQL，且逐列 SQL 仍可獨立控制', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dev', authGroups: ['developer'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedGetTicket.mockResolvedValue(buildDetail(baseTicket, {
      review_results: [
        {
          id: 1,
          ticket_id: 12,
          seq: 1,
          sql_stmt: 'CREATE TABLE IF NOT EXISTS very_long_table_one (id BIGINT AUTO_INCREMENT PRIMARY KEY, user_id BIGINT NOT NULL, encrypted_secret VARCHAR(4096) NOT NULL, created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;',
          phase: 'validation',
          scan_rows: 0,
          status: 'pass',
          message: null,
        },
        {
          id: 2,
          ticket_id: 12,
          seq: 2,
          sql_stmt: 'CREATE TABLE IF NOT EXISTS very_long_table_two (id BIGINT AUTO_INCREMENT PRIMARY KEY, action VARCHAR(64) NOT NULL, operator_id BIGINT DEFAULT NULL, request_payload VARCHAR(4096) NOT NULL, created_at BIGINT NOT NULL) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;',
          phase: 'validation',
          scan_rows: 0,
          status: 'pass',
          message: null,
        },
      ],
    }))

    renderPage()

    const showAll = await screen.findByRole('button', { name: /Show all SQL/i })
    expect(screen.getAllByRole('button', { name: /Show full SQL/i })).toHaveLength(2)

    fireEvent.click(showAll)

    expect(screen.getByRole('button', { name: /Collapse all SQL/i })).toBeInTheDocument()
    expect(screen.getAllByRole('button', { name: /Collapse SQL/i })).toHaveLength(2)

    fireEvent.click(screen.getAllByRole('button', { name: /Collapse SQL/i })[0])

    expect(screen.getByRole('button', { name: /Show all SQL/i })).toBeInTheDocument()
    expect(screen.getAllByRole('button', { name: /Show full SQL/i })).toHaveLength(1)
    expect(screen.getAllByRole('button', { name: /Collapse SQL/i })).toHaveLength(1)
  })

  it('顯示關鍵工單資訊與逐句 SQL 執行結果', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dev', authGroups: ['developer'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedGetTicket.mockResolvedValue(buildDetail({
      ...baseTicket,
      status: 'completed',
      reviewer_id: 2,
      reviewer_name: 'reviewer.bob',
      executor_id: 3,
      executor_name: 'dba.cindy',
    }, {
      executions: [
        {
          id: 21,
          ticket_id: 12,
          seq: 1,
          sql_stmt: 'UPDATE users SET flagged = 1 WHERE id < 10;',
          status: 'completed',
          rows_affected: 9,
          error_msg: null,
          started_at: '2026-06-09T10:00:00.000Z',
          completed_at: '2026-06-09T10:00:01.250Z',
        },
      ],
    }))

    renderPage()

    expect(await screen.findByText('Overview')).toBeInTheDocument()
    expect(screen.getByText('analytics-primary')).toBeInTheDocument()
    expect(screen.getByText('analytics_app')).toBeInTheDocument()
    expect(screen.getAllByText('dba.cindy').length).toBeGreaterThan(0)
    expect(screen.getByText('Statement Results')).toBeInTheDocument()
    expect(screen.getAllByText('Completed').length).toBeGreaterThan(0)
    expect(screen.getByText('1.250s')).toBeInTheDocument()
  })

  it('Online DDL outcome 不明時同時顯示工具錯誤與人工確認提示', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dev', authGroups: ['developer'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedGetTicket.mockResolvedValue(buildDetail({
      ...baseTicket,
      ticket_type: 'ddl',
      status: 'failed',
      sql_content: 'ALTER TABLE users ADD COLUMN note VARCHAR(255);',
    }, {
      executions: [{
        id: 21,
        ticket_id: 12,
        seq: 1,
        sql_stmt: 'ALTER TABLE users ADD COLUMN note VARCHAR(255);',
        status: 'failed',
        rows_affected: null,
        error_msg: 'Error 1419: You do not have the SUPER privilege',
        interruption_reason: 'outcome_unknown',
        outcome_confidence: 'outcome_unknown',
        started_at: '2026-06-09T10:00:00.000Z',
        completed_at: '2026-06-09T10:00:05.000Z',
      }],
    }))

    renderPage()

    expect(await screen.findByText(/Tool error: Error 1419: You do not have the SUPER privilege/)).toBeInTheDocument()
    expect(screen.getByText(/final DB outcome is unknown; verify on target DB/)).toBeInTheDocument()
  })

  // A native DDL that failed on lock_wait_timeout made no change, so the executor may re-run it; any other
  // failure, or a statement already at the retry limit, must keep the original "failed stays failed" rule.
  it.each([
    { name: 'lock_wait_timeout 且未達上限時顯示重試並呼叫 API', reason: 'lock_wait_timeout', retried: 1, retryable: true, durationMs: 1003 },
    { name: '已達重試上限時不顯示重試', reason: 'lock_wait_timeout', retried: 3, retryable: false, durationMs: 1003 },
    { name: '其他錯誤不顯示重試', reason: null, retried: 0, retryable: false, durationMs: 1003 },
    { name: '耗時遠超過等鎖上限時說明重建已 rollback', reason: 'lock_wait_timeout', retried: 0, retryable: true, durationMs: 3_600_000 },
  ])('原生 DDL 失敗語句：$name', async ({ reason, retried, retryable, durationMs }) => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 8, username: 'dba', authGroups: ['dba'], authGroupDetails: [], permissions: ['tickets.execute'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    const failedTicket = { ...baseTicket, ticket_type: 'ddl' as TicketType, status: 'failed' as TicketStatus, sql_content: 'ALTER TABLE t_order ADD COLUMN c INT;', execution_run_mode: 'batch' }
    mockedGetTicket.mockResolvedValue(buildDetail(failedTicket, {
      executions: [{
        id: 21,
        ticket_id: 12,
        seq: 1,
        sql_stmt: 'ALTER TABLE t_order ADD COLUMN c INT;',
        status: 'failed',
        rows_affected: 0,
        error_msg: 'Error 1205 (HY000): Lock wait timeout exceeded; try restarting transaction',
        duration_ms: durationMs,
        interruption_reason: reason,
        outcome_confidence: 'failed',
        lock_wait_retry_count: retried,
        started_at: '2026-06-09T10:00:00.000Z',
        completed_at: '2026-06-09T10:00:01.000Z',
      }],
      capabilities: {
        can_review: false,
        can_reject: false,
        can_withdraw: false,
        can_revoke: false,
        can_execute: false,
        can_stop: false,
        can_retry_lock_wait: true,
        lock_wait_max_retries: 3,
        lock_wait_timeout_seconds: 1,
        can_download_export: false,
      },
    }))
    vi.mocked(retryTicketStatementLockWait).mockResolvedValue(failedTicket as Ticket)
    vi.mocked(precheckTicketDDL).mockResolvedValue(clearPrecheck)

    renderPage()

    expect(await screen.findByText('Statement Results')).toBeInTheDocument()
    const retryButton = screen.queryByRole('button', { name: /Retry \(/ })
    if (!retryable) {
      expect(retryButton).not.toBeInTheDocument()
      return
    }
    expect(retryButton).toHaveTextContent(`Retry (${retried}/3)`)
    // The raw 1205 text duplicates the explanation; only a rebuild-length failure gets the rollback note.
    expect(screen.queryByText(/try restarting transaction/)).not.toBeInTheDocument()
    if (durationMs > 3000) {
      expect(screen.getByText(/rebuild timed out on its final lock and was rolled back/)).toBeInTheDocument()
    } else {
      expect(screen.getByText('1.003s')).toBeInTheDocument()
      expect(screen.getByText('Timed out waiting for the metadata lock; the statement made no change and can be retried.')).toBeInTheDocument()
    }
    vi.mocked(retryTicketStatementLockWait).mockClear()
    fireEvent.click(retryButton!)
    // A clean check still opens the confirmation, so the executor can warm up an ADD/DROP COLUMN first.
    expect(await screen.findByText('Pre-flight check')).toBeInTheDocument()
    expect(precheckTicketDDL).toHaveBeenCalledWith('T-012', 21)
    expect(screen.getByRole('button', { name: 'Warm up and estimate' })).toBeInTheDocument()
    expect(retryTicketStatementLockWait).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Execute' }))
    await waitFor(() => expect(retryTicketStatementLockWait).toHaveBeenCalledWith('T-012', 21))
  })

  // A statement whose dry-run failed was never sent to the database. Whoever may take the ticket over (its
  // executors, DBA, admin) must be able to try again from the page, and to choose another mode first even
  // though the whole-ticket run has started; anyone else must not see the button.
  it.each([
    { name: '可重試的人看得到「重試」並呼叫 API，該句可改方式', canRetry: true },
    { name: '不可重試的人看不到「重試」，該句也不能改方式', canRetry: false },
  ])('Dry-run 失敗的語句：$name', async ({ canRetry }) => {
    mockDDLExecutor()
    const failedTicket = { ...baseTicket, ticket_type: 'ddl' as TicketType, status: 'failed' as TicketStatus, execution_run_mode: 'plan_batch' }
    mockedGetTicket.mockResolvedValue(buildDetail(failedTicket, {
      executions: [
        { id: 7, ticket_id: 12, seq: 1, sql_stmt: 'ALTER TABLE users ADD COLUMN note text', status: 'completed' },
        { id: 8, ticket_id: 12, seq: 2, sql_stmt: 'ALTER TABLE users ADD INDEX idx_note (note)', status: 'failed', interruption_reason: 'dry_run_failed', outcome_confidence: 'not_sent',
          error_msg: 'Statement #2 was not run: The gh-ost dry-run failed, so the statement was not run.' },
      ],
      execution_plan: [
        { id: 1, ticket_id: 12, execution_id: 7, mode: 'native', preset: '', category: 5, reasons: { reason: 'instant' }, status: 'confirmed', source: 'suggested', version: 1 },
        { id: 2, ticket_id: 12, execution_id: 8, mode: 'gh-ost', preset: 'standard', category: 6, reasons: { reason: 'add_index' }, status: 'needs_manual', source: 'suggested', version: 3 },
      ],
      online_ddl_modes: { 'gh-ost': { enabled: true }, 'pt-osc': { enabled: true } },
      online_ddl_eligible_execution_ids: [7, 8],
      capabilities: { can_review: false, can_reject: false, can_withdraw: false, can_revoke: false, can_execute: false, can_retry_statement: canRetry, can_download_export: false },
    }))
    vi.mocked(retryTicketStatement).mockResolvedValue(failedTicket as Ticket)

    renderPage()

    expect(await screen.findByText('Statement Results')).toBeInTheDocument()
    const failedMode = screen.getByRole('button', { name: 'Statement 2 execution mode' })
    // The statement that already ran can never change, whoever looks at it.
    expect(screen.getByRole('button', { name: 'Statement 1 execution mode' })).toBeDisabled()
    if (!canRetry) {
      expect(screen.queryByRole('button', { name: 'Retry' })).not.toBeInTheDocument()
      return
    }
    expect(failedMode).toBeEnabled()
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(retryTicketStatement).toHaveBeenCalledWith('T-012', 8))
  })

  function mockDDLExecutor() {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 8, username: 'dba', authGroups: ['dba'], authGroupDetails: [], permissions: ['tickets.execute'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
  }

  function failedLockWaitDetail() {
    const failedTicket = { ...baseTicket, ticket_type: 'ddl' as TicketType, status: 'failed' as TicketStatus, sql_content: 'ALTER TABLE t_order ADD COLUMN c INT;', execution_run_mode: 'batch' }
    return buildDetail(failedTicket, {
      executions: [{
        id: 21, ticket_id: 12, seq: 1, sql_stmt: 'ALTER TABLE t_order ADD COLUMN c INT;', status: 'failed', rows_affected: 0,
        error_msg: 'Error 1205', duration_ms: 1003, interruption_reason: 'lock_wait_timeout', outcome_confidence: 'failed', lock_wait_retry_count: 0,
        started_at: '2026-06-09T10:00:00.000Z', completed_at: '2026-06-09T10:00:01.000Z',
      }],
      capabilities: {
        can_review: false, can_reject: false, can_withdraw: false, can_revoke: false, can_execute: false, can_stop: false,
        can_retry_lock_wait: true, lock_wait_max_retries: 3, lock_wait_timeout_seconds: 1, can_download_export: false,
      },
    })
  }

  // The incident case: an open transaction holds the target table's MDL. The executor must see who holds
  // it and explicitly choose to proceed; nothing may be sent to the DB before that choice.
  it('原生 DDL 執行前檢查發現 MDL 持有者時先提示，確認「仍要執行」才送出', async () => {
    mockDDLExecutor()
    mockedGetTicket.mockResolvedValue(failedLockWaitDetail())
    vi.mocked(precheckTicketDDL).mockResolvedValue({
      ...clearPrecheck,
      status: 'warning',
      lock_holders: [{ thread_id: 104, user: 'app_rw', host: '10.0.0.1', command: 'Sleep', time_seconds: 8, info: '', database: 'analytics_app', table: 't_order', lock_type: 'SHARED_WRITE', lock_status: 'GRANTED' }],
    })
    vi.mocked(retryTicketStatementLockWait).mockClear()

    renderPage()
    fireEvent.click(await screen.findByRole('button', { name: /Retry \(/ }))

    expect(await screen.findByText(/thread 104 · app_rw@10.0.0.1 · analytics_app.t_order · SHARED_WRITE GRANTED/)).toBeInTheDocument()
    expect(retryTicketStatementLockWait).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Execute anyway' }))
    await waitFor(() => expect(retryTicketStatementLockWait).toHaveBeenCalledWith('T-012', 21))
  })

  // A missing grant must not block execution (option B), but the executor needs to know nothing was checked and why.
  it('執行前檢查無法執行時列出原因並仍可選擇執行', async () => {
    mockDDLExecutor()
    mockedGetTicket.mockResolvedValue(failedLockWaitDetail())
    vi.mocked(precheckTicketDDL).mockResolvedValue({
      ...clearPrecheck,
      status: 'unavailable',
      unavailable: [{ check: 'long_transactions', reason: 'permission_denied', detail: 'Error 1227: Access denied; you need the PROCESS privilege' }],
    })

    renderPage()
    fireEvent.click(await screen.findByRole('button', { name: /Retry \(/ }))

    expect(await screen.findByText(/the long transaction check needs PROCESS/)).toBeInTheDocument()
    expect(screen.getByText(/you need the PROCESS privilege/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Execute anyway' })).toBeInTheDocument()
  })

  // The DDL's own duration is how long the table was blocked; mixing in the ANALYZE warm-up would hide that.
  it('耗時欄只顯示執行時間，預熱每輪與實際執行時間在圖示中查看', async () => {
    mockDDLExecutor()
    const detail = failedLockWaitDetail()
    detail.executions = [{ ...detail.executions[0], status: 'completed', error_msg: null, interruption_reason: null, outcome_confidence: 'confirmed', duration_ms: 712,
      stats_warmup: { warmup_ms: 4300, tables: [{ database: 'hist', table: 't_order', rounds_ms: [3500, 790], estimated_block_ms: 790, stop_reason: 'max_rounds' }] } }]
    mockedGetTicket.mockResolvedValue(detail)

    renderPage()

    expect(await screen.findByText('0.712s')).toBeInTheDocument()
    expect(screen.queryByText('4.300s')).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Show warm-up and execution time' }))
    const popover = screen.getByRole('tooltip')
    expect(popover).toHaveTextContent('Warm-up round 13.500s')
    expect(popover).toHaveTextContent('Warm-up round 20.790s')
    expect(popover).toHaveTextContent('Warm-up total4.300s')
    expect(popover).toHaveTextContent('Execution0.712s')
  })

  it('DDL 整張執行的確認框顯示執行前檢查結果', async () => {
    mockDDLExecutor()
    mockedGetTicket.mockResolvedValue(buildDetail({ ...baseTicket, ticket_type: 'ddl', status: 'pending_execution', sql_content: 'ALTER TABLE t_order ADD COLUMN c INT;' }, {
      capabilities: { can_review: false, can_reject: false, can_withdraw: false, can_revoke: false, can_execute: true, can_stop: false, can_download_export: false },
    }))
    vi.mocked(precheckTicketDDL).mockResolvedValue({
      ...clearPrecheck,
      status: 'warning',
      long_transactions: [{ thread_id: 55, age_seconds: 12, state: 'RUNNING', user: 'batch', host: '10.0.0.9', database: 'analytics_app', command: 'Sleep', time_seconds: 12, info: '' }],
    })
    vi.mocked(executeTicket).mockResolvedValue(baseTicket)

    renderPage()
    fireEvent.click(await screen.findByRole('button', { name: 'Execute ticket' }))

    expect(await screen.findByText(/thread 55 · batch@10.0.0.9 · open 12s/)).toBeInTheDocument()
    expect(precheckTicketDDL).toHaveBeenCalledWith('T-012')
    fireEvent.click(screen.getByRole('button', { name: 'Execute anyway' }))
    await waitFor(() => expect(executeTicket).toHaveBeenCalled())
  })

  it('Stop 按鈕由 can_stop 決定，即使該使用者不是 can_execute 的指派執行者', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 9, username: 'co-executor', authGroups: ['dba'], authGroupDetails: [], permissions: ['tickets.execute'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedGetTicket.mockResolvedValue(buildDetail({
      ...baseTicket,
      status: 'executing',
      reviewer_id: 2,
      reviewer_name: 'reviewer.bob',
      executor_id: 8,
      executor_name: 'other.executor',
    }, {
      executions: [
        {
          id: 21,
          ticket_id: 12,
          seq: 1,
          sql_stmt: 'UPDATE users SET flagged = 1 WHERE id < 10;',
          status: 'running',
          rows_affected: 0,
          error_msg: null,
          started_at: '2026-06-09T10:00:00.000Z',
          completed_at: null,
        },
      ],
      capabilities: {
        can_review: false,
        can_reject: false,
        can_withdraw: false,
        can_revoke: false,
        can_execute: false,
        can_stop: true,
        can_download_export: false,
      },
    }))

    renderPage()

    expect(await screen.findByText('Statement Results')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /Stop/i })).toBeInTheDocument()
  })

  it('rejected 工單不把未執行 statement 顯示成 Pending Execution', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dev', authGroups: ['developer'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedGetTicket.mockResolvedValue(buildDetail({
      ...baseTicket,
      status: 'rejected',
      rejection_reason: 'reject at execution stage',
    }, {
      executions: [
        {
          id: 21,
          ticket_id: 12,
          seq: 1,
          sql_stmt: 'CREATE TABLE test_i (id int);',
          status: 'pending',
          rows_affected: 0,
          error_msg: null,
          started_at: null,
          completed_at: null,
        },
      ],
    }))

    renderPage()

    expect(await screen.findByText('Statement Results')).toBeInTheDocument()
    expect(screen.queryByText('Pending Execution')).not.toBeInTheDocument()
  })

  it('執行階段 reject 的 Approval Flow 會顯示 review completed 且 execution failed', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dev', authGroups: ['developer'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedGetTicket.mockResolvedValue(buildDetail({
      ...baseTicket,
      ticket_type: 'ddl',
      status: 'rejected',
      reviewer_id: 2,
      reviewer_name: 'reviewer.bob',
      rejection_reason: 'reject at execution stage',
    }, {
      workflow_participants: {
        reviewers: ['reviewer.bob'],
        executors: ['dba.cindy'],
      },
      activity_logs: [
        {
          id: 1,
          actor_id: 2,
          actor_name: 'reviewer.bob',
          action_type: 'ticket_approve',
          resource_type: 'ticket',
          resource_id: 12,
          details: null,
          ip_address: null,
          created_at: '2026-06-09T10:01:00Z',
        },
        {
          id: 2,
          actor_id: 3,
          actor_name: 'dba.cindy',
          action_type: 'ticket_reject',
          resource_type: 'ticket',
          resource_id: 12,
          details: { reason: 'reject at execution stage' },
          ip_address: null,
          created_at: '2026-06-09T10:02:00Z',
        },
      ],
    }))

    renderPage()

    expect(await screen.findByLabelText('Review: completed')).toBeInTheDocument()
    expect(screen.getByLabelText('Execution: failed')).toBeInTheDocument()
  })

  // Submitters need the rejection reason at a glance instead of digging through the activity log.
  it('審批流程節點依階段顯示審批 comment、執行 comment 與執行駁回原因，點擊展開全文', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dev', authGroups: ['developer'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedGetTicket.mockResolvedValue(buildDetail({
      ...baseTicket,
      ticket_type: 'dml',
      status: 'rejected',
      reviewer_name: 'reviewer.bob',
      rejection_reason: 'use the user_id index instead',
      execution_rejected_at: '2026-06-09T10:03:00Z',
    }, {
      activity_logs: [
        { id: 3, actor_id: 3, actor_name: 'dba.cindy', action_type: 'ticket_reject', resource_type: 'ticket', resource_id: 12, details: { reason: 'use the user_id index instead' }, ip_address: null, created_at: '2026-06-09T10:03:00Z' },
        { id: 1, actor_id: 2, actor_name: 'reviewer.bob', action_type: 'ticket_approve', resource_type: 'ticket', resource_id: 12, details: { comment: 'ok after peak hours' }, ip_address: null, created_at: '2026-06-09T10:01:00Z' },
        { id: 2, actor_id: 3, actor_name: 'dba.cindy', action_type: 'ticket_schedule', resource_type: 'ticket', resource_id: 12, details: { comment: 'scheduled for tonight' }, ip_address: null, created_at: '2026-06-09T10:02:00Z' },
      ],
    }))

    renderPage()

    // The node names the stage, so the toggle only says Comment / Rejected; hover shows the latest text.
    const reviewToggle = await screen.findByRole('button', { name: 'Review · Comment' })
    const executionToggle = screen.getByRole('button', { name: 'Execution · Rejected (2)' })
    expect(reviewToggle).toHaveAttribute('title', 'ok after peak hours')
    expect(executionToggle).toHaveAttribute('title', 'use the user_id index instead')
    expect(screen.queryByText('scheduled for tonight')).not.toBeInTheDocument()

    fireEvent.click(executionToggle)
    expect(executionToggle).toHaveAttribute('aria-expanded', 'true')
    expect(screen.getByText('scheduled for tonight')).toBeInTheDocument()
    expect(screen.getByText('use the user_id index instead')).toBeInTheDocument()
    // Several actions can land in the same minute, so comment timestamps include seconds.
    expect(screen.getAllByText(/^dba\.cindy · .*\d{2}:\d{2}:\d{2}$/)).toHaveLength(2)
  })

  it('審批階段駁回且沒有 activity log 時仍以 rejection_reason 顯示為審批駁回', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dev', authGroups: ['developer'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedGetTicket.mockResolvedValue(buildDetail({
      ...baseTicket,
      status: 'rejected',
      rejection_reason: 'missing rollback plan',
      review_rejected_at: '2026-06-09T10:03:00Z',
    }, { activity_logs: [] }))

    renderPage()

    expect(await screen.findByRole('button', { name: 'Review · Rejected' })).toHaveAttribute('title', 'missing rollback plan')
    expect(screen.getByLabelText('Review: failed')).toBeInTheDocument()
  })

  // Only the node where the flow stopped is marked. A withdrawal is the submitter's choice, not a
  // failure, so no node turns red and its reason belongs to the Submitted node, not to reviewers.
  it('撤回的工單只有 Submitted 打勾並掛撤回原因，後續節點皆為灰色且不列候選人', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dev', authGroups: ['developer'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedGetTicket.mockResolvedValue(buildDetail({
      ...baseTicket,
      ticket_type: 'ddl',
      status: 'withdrawn',
      rejection_reason: 'wrong database',
    }, {
      workflow_participants: { reviewers: ['reviewer.bob'], executors: ['dba.cindy'] },
      activity_logs: [
        { id: 5, actor_id: 1, actor_name: 'alice', action_type: 'ticket_withdraw', resource_type: 'ticket', resource_id: 12, details: { reason: 'wrong database' }, ip_address: null, created_at: '2026-06-09T10:01:00Z' },
      ],
    }))

    renderPage()

    expect(await screen.findByLabelText('Submitted: completed')).toBeInTheDocument()
    expect(screen.getByLabelText('Review: upcoming')).toBeInTheDocument()
    expect(screen.getByLabelText('Execution: upcoming')).toBeInTheDocument()
    expect(screen.getByLabelText('Complete: upcoming')).toBeInTheDocument()
    expect(screen.queryByLabelText(/: failed$/)).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Submitted · Withdrawn' })).toHaveAttribute('title', 'wrong database')
    expect(screen.queryByText('reviewer.bob')).not.toBeInTheDocument()
    expect(screen.queryByText('dba.cindy')).not.toBeInTheDocument()
  })

  it('審批階段駁回只有 Review 標紅，Execution 與 Complete 為灰色且不列候選執行者', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dev', authGroups: ['developer'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedGetTicket.mockResolvedValue(buildDetail({
      ...baseTicket,
      ticket_type: 'ddl',
      status: 'rejected',
      reviewer_name: 'reviewer.bob',
      rejection_reason: 'no',
      review_rejected_at: '2026-06-09T10:01:00Z',
    }, { workflow_participants: { reviewers: ['reviewer.bob'], executors: ['dba.cindy'] }, activity_logs: [] }))

    renderPage()

    expect(await screen.findByLabelText('Review: failed')).toBeInTheDocument()
    expect(screen.getByLabelText('Execution: upcoming')).toBeInTheDocument()
    expect(screen.getByLabelText('Complete: upcoming')).toBeInTheDocument()
    expect(screen.queryByText('dba.cindy')).not.toBeInTheDocument()
  })

  // Like a CI pipeline: the failed stage is red and the stages after it are skipped (gray), not failed.
  it('執行失敗只有 Execution 標紅，Complete 為灰色', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dev', authGroups: ['developer'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    mockedGetTicket.mockResolvedValue(buildDetail({
      ...baseTicket,
      ticket_type: 'ddl',
      status: 'failed',
      reviewer_name: 'reviewer.bob',
      executor_name: 'dba.cindy',
    }, { activity_logs: [] }))

    renderPage()

    expect(await screen.findByLabelText('Review: completed')).toBeInTheDocument()
    expect(screen.getByLabelText('Execution: failed')).toBeInTheDocument()
    expect(screen.getByLabelText('Complete: upcoming')).toBeInTheDocument()
  })

  // gh-ost tails row events from the binlog; on a cluster without ROW binlog it would fail, so
  // the executor must not be able to pick it, while pt-osc (trigger based) stays available.
  // A tool the target database cannot run must not be selectable, and the option must say why. gh-ost needs
  // ROW binlog; pt-osc needs to create triggers and otherwise passes its dry-run only to fail in the real run.
  it.each([
    { name: '未開 ROW binlog 時不能選 gh-ost，但 pt-osc 仍可選', readiness: { checked: true, ghost_binlog_ready: false, ptosc_trigger_ready: true },
      blocked: 'gh-ost (needs ROW binlog with FULL row image)', usable: 'pt-osc' },
    { name: '不允許建立 trigger 時不能選 pt-osc，但 gh-ost 仍可選', readiness: { checked: true, ghost_binlog_ready: true, ptosc_trigger_ready: false },
      blocked: 'pt-osc (this database refuses triggers)', usable: 'gh-ost' },
  ])('目標叢集$name', async ({ readiness, blocked, usable }) => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dba', authGroups: ['dba'], authGroupDetails: [], permissions: ['tickets.execute'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    vi.mocked(getOnlineDDLReadiness).mockResolvedValue(readiness)
    mockedGetTicket.mockResolvedValue(buildDetail({
      ...baseTicket,
      ticket_type: 'ddl',
      status: 'pending_execution',
      reviewer_name: 'reviewer.bob',
    }, {
      executions: [{ id: 7, ticket_id: 12, seq: 1, sql_stmt: 'ALTER TABLE users ADD COLUMN note text', status: 'pending' }],
      online_ddl_modes: { 'gh-ost': { enabled: true }, 'pt-osc': { enabled: true } },
      online_ddl_eligible_execution_ids: [7],
      capabilities: { can_review: false, can_reject: true, can_withdraw: false, can_revoke: false, can_execute: true, can_download_export: false },
    }))

    renderPage()

    await waitFor(() => expect(getOnlineDDLReadiness).toHaveBeenCalledWith('T-012'))
    fireEvent.click(await screen.findByRole('button', { name: 'Statement 1 execution mode' }))
    await waitFor(() => expect(screen.getByRole('option', { name: blocked })).toBeDisabled())
    expect(screen.getByRole('option', { name: usable })).toBeEnabled()
  })

  // Whole-ticket execution follows the plan. Starting it while a statement still waits for a decision
  // would be rejected by the server, so the page must say what is missing and offer the way forward.
  it('計畫未確認完時停用整單執行，說明缺什麼，並可確認計畫', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dba', authGroups: ['dba'], authGroupDetails: [], permissions: ['tickets.execute'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    vi.mocked(getOnlineDDLReadiness).mockResolvedValue({ checked: true, ghost_binlog_ready: true })
    const pending = buildDetail({ ...baseTicket, ticket_type: 'ddl', status: 'pending_execution' }, {
      executions: [
        { id: 7, ticket_id: 12, seq: 1, sql_stmt: 'ALTER TABLE users ADD COLUMN note text', status: 'pending' },
        { id: 8, ticket_id: 12, seq: 2, sql_stmt: 'ALTER TABLE users ADD INDEX idx_note (note)', status: 'pending' },
      ],
      execution_plan: [
        { id: 1, ticket_id: 12, execution_id: 7, mode: 'native', preset: '', category: 5, reasons: { reason: 'instant' }, status: 'confirmed', source: 'suggested', version: 1 },
        { id: 2, ticket_id: 12, execution_id: 8, mode: 'gh-ost', preset: 'standard', category: 6, reasons: { reason: 'add_index', rows: 9000000, threshold: 5000000 }, status: 'needs_confirm', source: 'suggested', version: 1 },
      ],
      online_ddl_modes: { 'gh-ost': { enabled: true }, 'pt-osc': { enabled: true } },
      online_ddl_eligible_execution_ids: [7, 8],
      capabilities: { can_review: false, can_reject: true, can_withdraw: false, can_revoke: false, can_execute: true, can_download_export: false },
    })
    mockedGetTicket.mockResolvedValue(pending)
    vi.mocked(confirmExecutionPlan).mockResolvedValue({ items: [] })

    renderPage()

    await screen.findByRole('button', { name: 'Confirm plan' })
    // The statement rows default to what the platform suggested, not to Native.
    expect(screen.getByRole('button', { name: 'Statement 2 execution mode' })).toHaveTextContent('gh-ost')
    // The row of the statement that waits for confirmation cannot be executed; the confirmed one can.
    const rowExecutes = screen.getAllByRole('button', { name: 'Execute' })
    expect(rowExecutes[0]).toBeEnabled()
    expect(rowExecutes[1]).toBeDisabled()
    // The whole-ticket button says what is still open on this ticket; the general rule is in the page help.
    const wholeTicket = screen.getByRole('button', { name: 'Execute ticket' })
    expect(wholeTicket).toBeDisabled()
    expect(wholeTicket).toHaveAttribute('title', '1 statement(s) wait for confirmation (press "Confirm plan").')

    fireEvent.click(screen.getByRole('button', { name: 'Confirm plan' }))
    await waitFor(() => expect(confirmExecutionPlan).toHaveBeenCalledWith('T-012'))
  })

  it('計畫全部確認後可以整單執行', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dba', authGroups: ['dba'], authGroupDetails: [], permissions: ['tickets.execute'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    vi.mocked(getOnlineDDLReadiness).mockResolvedValue({ checked: true, ghost_binlog_ready: true })
    mockedGetTicket.mockResolvedValue(buildDetail({ ...baseTicket, ticket_type: 'ddl', status: 'pending_execution' }, {
      executions: [{ id: 7, ticket_id: 12, seq: 1, sql_stmt: 'ALTER TABLE users ADD COLUMN note text', status: 'pending' }],
      execution_plan: [{ id: 1, ticket_id: 12, execution_id: 7, mode: 'native', preset: '', category: 5, reasons: { reason: 'instant' }, status: 'confirmed', source: 'suggested', version: 1 }],
      online_ddl_modes: { 'gh-ost': { enabled: true }, 'pt-osc': { enabled: true } },
      online_ddl_eligible_execution_ids: [7],
      capabilities: { can_review: false, can_reject: true, can_withdraw: false, can_revoke: false, can_execute: true, can_download_export: false },
    }))

    renderPage()

    const wholeTicket = await screen.findByRole('button', { name: 'Execute ticket' })
    expect(screen.queryByRole('button', { name: 'Confirm plan' })).not.toBeInTheDocument()
    expect(wholeTicket).toBeEnabled()
    expect(wholeTicket).not.toHaveAttribute('title')
  })

  // A failed Change Plan rejects pending-execution children and overwrites review_comment with
  // the same reason; it must show once, on the Execution node, not as a fake approval note.
  it('Change Plan 自動駁回的子工單只在執行節點顯示一次駁回原因', async () => {
    mockedUseAuth.mockReturnValue({
      status: 'authenticated',
      isAuthenticated: true,
      user: { id: 1, username: 'dev', authGroups: ['developer'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true },
      accessToken: 'token',
      login: vi.fn(),
      logout: vi.fn(),
      clearAuth: vi.fn(),
    })
    const reason = 'Automatically rejected because Change Plan CP-1 failed at Stage 3.'
    mockedGetTicket.mockResolvedValue(buildDetail({
      ...baseTicket,
      ticket_type: 'dml',
      status: 'rejected',
      review_comment: reason,
      rejection_reason: reason,
      execution_rejected_at: '2026-10-09T08:25:00Z',
    }, {
      activity_logs: [
        { id: 9, actor_id: null, actor_name: 'system', action_type: 'ticket_reject', resource_type: 'ticket', resource_id: 12, details: { reason }, ip_address: null, created_at: '2026-10-09T08:25:00Z' },
      ],
    }))

    renderPage()

    expect(await screen.findByLabelText('Review: completed')).toBeInTheDocument()
    expect(screen.getByLabelText('Execution: failed')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Execution · Rejected' })).toHaveAttribute('title', reason)
    expect(screen.getByLabelText('Complete: upcoming')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /^Review · / })).not.toBeInTheDocument()
  })

  // A ticket with hundreds of statements sends an update per statement. Fetching the whole detail each time
  // (megabytes of SQL and review results) is what made the page crawl and the server run out of memory, so
  // while a DML ticket executes the page asks only for its progress, and never for two refreshes at once.
  describe('while a DML ticket executes', () => {
    const execution = (id: number, status: string, rows: number | null = null) => ({ id, ticket_id: 12, seq: id - 20, sql_stmt: `UPDATE users SET flagged = ${id} WHERE id < 10;`, status, rows_affected: rows, error_msg: null, started_at: '2026-06-09T10:00:00.000Z', completed_at: null })
    const executing = () => buildDetail({ ...baseTicket, status: 'executing' }, { executions: [execution(21, 'running'), execution(22, 'pending')] as TicketDetail['executions'] })
    beforeEach(() => { vi.mocked(getTicketProgress).mockReset() })
    const update = () => act(() => { window.dispatchEvent(new CustomEvent('maestro:realtime', { detail: { event: 'ticket.updated', data: { ticket_id: 12 } } })) })

    it('takes only the progress on an update and keeps the SQL it already has', async () => {
      mockedGetTicket.mockResolvedValue(executing())
      vi.mocked(getTicketProgress).mockResolvedValue({ status: 'executing', updated_at: '', execution_rollbacks: [], executions: [{ ...execution(21, 'completed', 7), sql_stmt: '' }, { ...execution(22, 'running'), sql_stmt: '' }] as TicketDetail['executions'] })
      renderPage()
      expect(await screen.findByText('Statement Results')).toBeInTheDocument()
      await new Promise((resolve) => setTimeout(resolve, 50))
      const loads = mockedGetTicket.mock.calls.length

      update()
      // The page has moved to the ticket number by now; the progress is asked for by that reference.
      await waitFor(() => expect(getTicketProgress).toHaveBeenCalledWith(baseTicket.ticket_no))
      await waitFor(() => expect(screen.getAllByText(/UPDATE users SET flagged = 21/).length).toBeGreaterThan(0))
      await new Promise((resolve) => setTimeout(resolve, 50))
      expect(mockedGetTicket).toHaveBeenCalledTimes(loads)
    })

    it('loads the full detail once when the progress says the ticket is no longer executing', async () => {
      mockedGetTicket.mockResolvedValueOnce(executing()).mockResolvedValueOnce(executing()).mockResolvedValue(buildDetail({ ...baseTicket, status: 'completed' }, { executions: [execution(21, 'completed', 7), execution(22, 'completed', 3)] as TicketDetail['executions'] }))
      vi.mocked(getTicketProgress).mockResolvedValue({ status: 'completed', updated_at: '', execution_rollbacks: [], executions: [] })
      renderPage()
      expect(await screen.findByText('Statement Results')).toBeInTheDocument()
      await new Promise((resolve) => setTimeout(resolve, 50))
      const loads = mockedGetTicket.mock.calls.length

      update()
      await waitFor(() => expect(mockedGetTicket).toHaveBeenCalledTimes(loads + 1))
      await new Promise((resolve) => setTimeout(resolve, 50))
      expect(mockedGetTicket).toHaveBeenCalledTimes(loads + 1)
    })

    it('never runs two refreshes at once: updates that arrive meanwhile become one more refresh', async () => {
      mockedGetTicket.mockResolvedValue(executing())
      let release: (value: Awaited<ReturnType<typeof getTicketProgress>>) => void = () => undefined
      const progress = { status: 'executing' as const, updated_at: '', execution_rollbacks: [], executions: [{ ...execution(21, 'running'), sql_stmt: '' }, { ...execution(22, 'pending'), sql_stmt: '' }] as TicketDetail['executions'] }
      vi.mocked(getTicketProgress).mockImplementationOnce(() => new Promise((resolve) => { release = resolve })).mockResolvedValue(progress)
      renderPage()
      expect(await screen.findByText('Statement Results')).toBeInTheDocument()
      await new Promise((resolve) => setTimeout(resolve, 50))

      update()
      await waitFor(() => expect(getTicketProgress).toHaveBeenCalledTimes(1))
      update()
      update()
      update()
      expect(getTicketProgress).toHaveBeenCalledTimes(1)
      await act(async () => { release(progress) })
      await waitFor(() => expect(getTicketProgress).toHaveBeenCalledTimes(2))
      await new Promise((resolve) => setTimeout(resolve, 50))
      expect(getTicketProgress).toHaveBeenCalledTimes(2)
    })
  })

  // One statement of a bulk copy has megabytes of rollback SQL and a ticket has hundreds of statements.
  // Loading them all to open this dialog took the server down, so the dialog lists sizes and fetches the SQL
  // of a statement only when the DBA asks for it.
  describe('the rollback dialog', () => {
    const rollback = (id: number, bytes: number, status = 'generated') => ({ id, ticket_id: 12, execution_id: id + 20, seq: id, status, source_connection_id: 3, statement_count: 120000, rollback_sql_bytes: bytes, created_at: '', updated_at: '' })
    const completed = (rollbacks: ReturnType<typeof rollback>[]) => buildDetail({ ...baseTicket, status: 'completed' }, {
      executions: rollbacks.map((item) => ({ id: item.execution_id, ticket_id: 12, seq: item.seq, sql_stmt: `INSERT INTO snap_new SELECT * FROM snap WHERE h = ${item.seq};`, status: 'completed', rows_affected: 120000, error_msg: null, started_at: null, completed_at: null })) as TicketDetail['executions'],
      execution_rollbacks: rollbacks as TicketDetail['execution_rollbacks'],
    })
    const asApplicant = () => mockedUseAuth.mockReturnValue({
      status: 'authenticated', isAuthenticated: true, accessToken: 'token', login: vi.fn(), logout: vi.fn(), clearAuth: vi.fn(),
      user: { id: 1, username: 'alice', authGroups: ['dba'], authGroupDetails: [], permissions: ['tickets.apply'], dbConnectionIds: [], protected: false, isActive: true },
    })
    beforeEach(() => {
      vi.mocked(previewRollbackTicket).mockReset()
      vi.mocked(getRollbackSQL).mockReset()
      vi.mocked(createRollbackTicket).mockReset()
    })

    it('lists each statement with its size and reads the SQL of one statement only when asked', async () => {
      asApplicant()
      const rollbacks = [rollback(1, 6_600_000), rollback(2, 3_300_000)]
      mockedGetTicket.mockResolvedValue(completed(rollbacks))
      vi.mocked(previewRollbackTicket).mockResolvedValue({ max_ticket_sql_bytes: 15 * 1048576, items: rollbacks.map((item) => ({ rollback: item as TicketDetail['execution_rollbacks'][number], original_sql: `INSERT ${item.seq}` })) })
      vi.mocked(getRollbackSQL).mockResolvedValue({ rollback_sql: 'DELETE FROM snap_new WHERE id=1;', truncated: true, total_bytes: 6_600_000 })
      renderPage()
      fireEvent.click(await screen.findByRole('button', { name: 'Rollback' }))

      expect(await screen.findByText('2 of 2 statements selected, 9.4 MB of rollback SQL.')).toBeInTheDocument()
      expect(screen.getByText(/120,000 rollback statements, 6\.3 MB/)).toBeInTheDocument()
      expect(getRollbackSQL).not.toHaveBeenCalled()

      fireEvent.click(screen.getAllByRole('button', { name: 'Show rollback SQL' })[0])
      expect(await screen.findByText('DELETE FROM snap_new WHERE id=1;')).toBeInTheDocument()
      expect(getRollbackSQL).toHaveBeenCalledTimes(1)
      expect(getRollbackSQL).toHaveBeenCalledWith(baseTicket.ticket_no, 1)
      expect(screen.getByText(/Showing the beginning only; the full rollback SQL is 6\.3 MB/)).toBeInTheDocument()
    })

    it('preselects nothing and refuses to create when the selection would not fit in one ticket', async () => {
      asApplicant()
      const rollbacks = [rollback(1, 9_000_000), rollback(2, 9_000_000)]
      mockedGetTicket.mockResolvedValue(completed(rollbacks))
      vi.mocked(previewRollbackTicket).mockResolvedValue({ max_ticket_sql_bytes: 15 * 1048576, items: rollbacks.map((item) => ({ rollback: item as TicketDetail['execution_rollbacks'][number], original_sql: `INSERT ${item.seq}` })) })
      renderPage()
      fireEvent.click(await screen.findByRole('button', { name: 'Rollback' }))

      expect(await screen.findByText('0 of 2 statements selected, 0 B of rollback SQL.')).toBeInTheDocument()
      const create = screen.getByRole('button', { name: 'Create Ticket' })
      expect(create).toBeDisabled()
      const boxes = screen.getAllByRole('checkbox')
      fireEvent.click(boxes[0])
      expect(create).toBeEnabled()
      fireEvent.click(boxes[1])
      expect(screen.getByText(/The selected rollback SQL is 17\.2 MB; one ticket holds at most 15\.0 MB/)).toBeInTheDocument()
      expect(create).toBeDisabled()
    })

    // A statement that changed nothing has nothing to undo: that is not a failed rollback.
    it('says "No rows changed" for a statement that changed nothing', async () => {
      mockedGetTicket.mockResolvedValue(completed([rollback(1, 0, 'no_changes')]))
      renderPage()
      expect(await screen.findByText('No rows changed')).toBeInTheDocument()
      expect(screen.queryByText('Generation Failed')).not.toBeInTheDocument()
    })
  })
})
