import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router-dom'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ToastProvider } from '@/shared/ui/ToastContext'
import { SQLReviewRulesPage } from '@/modules/sql-review-rules/pages/SQLReviewRulesPage'
import { DEFAULT_LOCALE, i18n } from '@/shared/i18n/i18n'

vi.mock('@/modules/sql-review-rules/api', () => ({
  listSQLReviewRules: vi.fn(),
  patchSQLReviewRule: vi.fn(),
}))

vi.mock('@/shared/auth/AuthContext', () => ({
  useAuth: () => ({
    user: {
      permissions: ['sql_review.read', 'sql_review.write'],
    },
  }),
}))

import { listSQLReviewRules, patchSQLReviewRule } from '@/modules/sql-review-rules/api'

const mockedListSQLReviewRules = vi.mocked(listSQLReviewRules)
const mockedPatchSQLReviewRule = vi.mocked(patchSQLReviewRule)

describe('SQLReviewRulesPage', () => {
  beforeEach(async () => {
    await i18n.changeLanguage(DEFAULT_LOCALE)
    vi.restoreAllMocks()
    mockedListSQLReviewRules.mockResolvedValue({
      rules: [
        {
          id: 1,
          rule_name: 'high_row_count',
          enabled: true,
          threshold: 10000,
          description: 'Reject queries where estimated row count exceeds threshold',
          updated_by: 1,
          updated_at: '2026-01-01T00:00:00Z',
        },
      ],
    })
  })

  // PostgreSQL rules are set on their own tab: turning a rule off there must not change the MySQL review.
  it('loads and saves PostgreSQL rules on the PostgreSQL tab', async () => {
    mockedListSQLReviewRules.mockImplementation(async (engine) => ({
      rules: engine === 'postgresql'
        ? [{ id: 9, rule_name: 'dml_no_where', engine: 'postgresql', category: 'statement', severity: 'error', enabled: true, description: 'x', updated_at: '2026-01-01T00:00:00Z' }]
        : [],
    }))
    mockedPatchSQLReviewRule.mockResolvedValue({ id: 9, rule_name: 'dml_no_where', engine: 'postgresql', category: 'statement', severity: 'error', enabled: false, description: 'x', updated_at: '2026-01-01T00:00:00Z' })
    render(
      <MemoryRouter initialEntries={['/sql-review-rules/postgresql']}>
        <ToastProvider>
          <Routes><Route path="/sql-review-rules/:engine" element={<SQLReviewRulesPage />} /></Routes>
        </ToastProvider>
      </MemoryRouter>,
    )
    expect(await screen.findByText('dml_no_where')).toBeInTheDocument()
    expect(mockedListSQLReviewRules).toHaveBeenCalledWith('postgresql')
    expect(screen.queryByText('PostgreSQL review rules will be added in a later phase.')).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('switch'))
    fireEvent.click(screen.getByText('Save'))
    await waitFor(() => expect(mockedPatchSQLReviewRule).toHaveBeenCalledWith('postgresql', 'dml_no_where', { enabled: false }))
  })

  it('shows no rule list or paging on the Redis tab', async () => {
    mockedListSQLReviewRules.mockClear()
    render(
      <MemoryRouter initialEntries={['/sql-review-rules/redis']}>
        <ToastProvider>
          <Routes><Route path="/sql-review-rules/:engine" element={<SQLReviewRulesPage />} /></Routes>
        </ToastProvider>
      </MemoryRouter>,
    )
    expect(await screen.findByText('Redis review rules will be added after Redis ticket rules are finalized.')).toBeInTheDocument()
    expect(mockedListSQLReviewRules).not.toHaveBeenCalled()
    expect(screen.queryByText(/Showing/)).not.toBeInTheDocument()
  })

  it('顯示 SQL review rules 載入失敗', async () => {
    mockedListSQLReviewRules.mockRejectedValue(new Error('offline'))
    render(<MemoryRouter><ToastProvider><SQLReviewRulesPage /></ToastProvider></MemoryRouter>)
    expect(await screen.findByText('Failed to load SQL review rules.')).toBeInTheDocument()
  })

  it('更新 rule 失敗時顯示錯誤並保留修改值', async () => {
    mockedPatchSQLReviewRule.mockRejectedValue(new Error('offline'))
    render(<MemoryRouter><ToastProvider><SQLReviewRulesPage /></ToastProvider></MemoryRouter>)
    expect(await screen.findByText('high_row_count')).toBeInTheDocument()
    fireEvent.change(screen.getByPlaceholderText('Row limit'), { target: { value: '5000' } })
    fireEvent.click(screen.getByText('Save'))
    expect(await screen.findByText('Failed to update the SQL review rule.')).toBeInTheDocument()
    expect(screen.getByDisplayValue('5000')).toBeInTheDocument()
  })

  it('updates a SQL review rule', async () => {
    mockedPatchSQLReviewRule.mockResolvedValue({
      id: 1,
      rule_name: 'high_row_count',
      enabled: false,
      threshold: 5000,
      description: 'Reject queries where estimated row count exceeds threshold',
      updated_by: 1,
      updated_at: '2026-01-01T00:00:00Z',
    })

    render(
      <MemoryRouter>
        <ToastProvider>
          <SQLReviewRulesPage />
        </ToastProvider>
      </MemoryRouter>,
    )

    expect(await screen.findByText('high_row_count')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('switch'))
    fireEvent.change(screen.getByPlaceholderText('Row limit'), { target: { value: '5000' } })
    fireEvent.click(screen.getByText('Save'))

    await waitFor(() => {
      expect(mockedPatchSQLReviewRule).toHaveBeenCalledWith('mysql', 'high_row_count', {
        enabled: false,
        threshold: 5000,
      })
    })
  })

  it('paginates the SQL review rule list', async () => {
    mockedListSQLReviewRules.mockResolvedValue({
      rules: Array.from({ length: 21 }, (_, index) => ({
        id: index + 1,
        rule_name: `rule_${index + 1}`,
        enabled: true,
        threshold: 1000 + index,
        description: `Rule ${index + 1}`,
        updated_by: 1,
        updated_at: '2026-01-01T00:00:00Z',
      })),
    })

    render(
      <MemoryRouter>
        <ToastProvider>
          <SQLReviewRulesPage />
        </ToastProvider>
      </MemoryRouter>,
    )

    expect(await screen.findByText('rule_1')).toBeInTheDocument()
    expect(screen.queryByText('rule_21')).not.toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Next' }))

    await waitFor(() => expect(screen.getByText('rule_21')).toBeInTheDocument())
    expect(screen.queryByText('rule_1')).not.toBeInTheDocument()
  })

  it('only allows threshold editing for high_row_count', async () => {
    mockedListSQLReviewRules.mockResolvedValue({
      rules: [
        {
          id: 1,
          rule_name: 'ddl_no_comment',
          enabled: true,
          threshold: null,
          description: 'legacy text',
          updated_by: 1,
          updated_at: '2026-01-01T00:00:00Z',
        },
        {
          id: 2,
          rule_name: 'high_row_count',
          enabled: true,
          threshold: 1000,
          description: 'legacy text',
          updated_by: 1,
          updated_at: '2026-01-01T00:00:00Z',
        },
      ],
    })

    render(
      <MemoryRouter>
        <ToastProvider>
          <SQLReviewRulesPage />
        </ToastProvider>
      </MemoryRouter>,
    )

    expect(await screen.findByText('Require CREATE TABLE statements to include a table comment.')).toBeInTheDocument()
    expect(screen.getByDisplayValue('1000')).toBeInTheDocument()
    expect(screen.getByDisplayValue('N/A')).toBeDisabled()
  })

  // Turning ddl_table_rebuild off looks like silencing one warning, but it also stops the platform from
  // choosing how DDL runs. The admin must see that before saving.
  it('warns that turning off ddl_table_rebuild disables automatic mode selection', async () => {
    mockedListSQLReviewRules.mockResolvedValue({
      rules: [{ id: 2, rule_name: 'ddl_table_rebuild', enabled: true, threshold: 5000000, description: 'legacy text', updated_by: 1, updated_at: '2026-01-01T00:00:00Z' }],
    })

    render(
      <MemoryRouter>
        <ToastProvider>
          <SQLReviewRulesPage />
        </ToastProvider>
      </MemoryRouter>,
    )

    expect(await screen.findByText('ddl_table_rebuild')).toBeInTheDocument()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()

    fireEvent.click(screen.getByRole('switch'))
    expect(screen.getByRole('alert')).toHaveTextContent('every ALTER of a DDL ticket needs a person to choose its mode')
  })

  // Count/width/prefix limits come from the database standard but differ per team, so DBAs must be able to
  // tune them; the placeholder must name the unit (an index count is not a row limit).
  it('lets DBAs tune standard rule thresholds with rule-specific labels', async () => {
    const rule = (id: number, ruleName: string, threshold: number | null) => ({
      id, rule_name: ruleName, enabled: true, threshold, description: 'legacy text', updated_by: 1, updated_at: '2026-01-01T00:00:00Z',
    })
    mockedListSQLReviewRules.mockResolvedValue({
      rules: [rule(1, 'max_index_count', 6), rule(2, 'ddl_table_rebuild', null), rule(3, 'prohibit_utf8mb3', null)],
    })

    render(
      <MemoryRouter>
        <ToastProvider>
          <SQLReviewRulesPage />
        </ToastProvider>
      </MemoryRouter>,
    )

    expect(await screen.findByText('Warn when a table would exceed the configured number of secondary indexes.')).toBeInTheDocument()
    expect(screen.getByDisplayValue('6')).toBeEnabled()
    expect(screen.getByPlaceholderText('Row threshold')).toBeEnabled()
    expect(screen.getByText('Prohibit utf8 (utf8mb3); use utf8mb4.')).toBeInTheDocument()
    expect(screen.getByDisplayValue('N/A')).toBeDisabled()
  })

  it('keeps all rule controls reachable through horizontal scrolling on narrow viewports', async () => {
    render(<MemoryRouter><ToastProvider><SQLReviewRulesPage /></ToastProvider></MemoryRouter>)

    expect(await screen.findByText('high_row_count')).toBeInTheDocument()
    expect(screen.getByRole('table')).toHaveClass('min-w-[920px]')
  })

  it('filters rules by object category and saves warning severity', async () => {
    mockedListSQLReviewRules.mockResolvedValue({
      rules: [
        {
          id: 1,
          rule_name: 'require_primary_key',
          category: 'table',
          severity: 'error',
          enabled: true,
          threshold: null,
          description: 'legacy text',
          updated_at: '2026-01-01T00:00:00Z',
        },
        {
          id: 2,
          rule_name: 'dml_no_where',
          category: 'statement',
          severity: 'error',
          enabled: true,
          threshold: null,
          description: 'legacy text',
          updated_at: '2026-01-01T00:00:00Z',
        },
      ],
    })
    mockedPatchSQLReviewRule.mockResolvedValue({
      id: 1,
      rule_name: 'require_primary_key',
      category: 'table',
      severity: 'warning',
      enabled: true,
      threshold: null,
      description: 'legacy text',
      updated_at: '2026-01-01T00:00:00Z',
    })

    render(
      <MemoryRouter>
        <ToastProvider>
          <SQLReviewRulesPage />
        </ToastProvider>
      </MemoryRouter>,
    )

    expect(await screen.findByText('require_primary_key')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /Table\s*1/ }))
    expect(screen.queryByText('dml_no_where')).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'require_primary_key severity warning' }))
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(() => expect(mockedPatchSQLReviewRule).toHaveBeenCalledWith('mysql', 'require_primary_key', { severity: 'warning' }))
  })

  it('繁中介面仍以 stable severity code 更新規則', async () => {
    await i18n.changeLanguage('zh-TW')
    mockedPatchSQLReviewRule.mockResolvedValue({
      id: 1,
      rule_name: 'high_row_count',
      enabled: true,
      threshold: 5000,
      severity: 'warning',
      description: 'backend text',
      updated_at: '2026-01-01T00:00:00Z',
    })

    render(<MemoryRouter><ToastProvider><SQLReviewRulesPage /></ToastProvider></MemoryRouter>)
    expect(await screen.findByText('當 EXPLAIN 預估行數超過設定門檻時阻擋查詢。')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'high_row_count 嚴重程度 warning' }))
    fireEvent.change(screen.getByPlaceholderText('行數上限'), { target: { value: '5000' } })
    fireEvent.click(screen.getByRole('button', { name: '儲存' }))

    await waitFor(() => expect(mockedPatchSQLReviewRule).toHaveBeenCalledWith('mysql', 'high_row_count', {
      threshold: 5000,
      severity: 'warning',
    }))
  })
})
