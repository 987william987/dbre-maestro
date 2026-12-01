import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { OnlineDDLExecutionPanel } from './OnlineDDLExecutionPanel'
import { DEFAULT_LOCALE, i18n } from '@/shared/i18n/i18n'
import type { OnlineDDLRun, TicketExecution } from '@/shared/types/ticket'

vi.mock('@/modules/tickets/api', () => ({
  dryRunOnlineDDL: vi.fn(),
  getOnlineDDLRun: vi.fn(),
  controlOnlineDDL: vi.fn(),
  tuneOnlineDDL: vi.fn(),
}))

import { controlOnlineDDL, dryRunOnlineDDL, getOnlineDDLRun } from '@/modules/tickets/api'

const execution: TicketExecution = { id: 7, ticket_id: 3, seq: 1, sql_stmt: 'ALTER TABLE users ADD COLUMN note text', status: 'pending' }
const modes = { 'gh-ost': { enabled: true }, 'pt-osc': { enabled: false } }
const callbacks = { onExecute: vi.fn(async () => undefined), onRunChange: vi.fn() }

function renderPanel(run?: OnlineDDLRun) {
  return render(<OnlineDDLExecutionPanel ticketRef="TK-3" execution={run ? { ...execution, status: run.status === 'planned' ? 'pending' : 'running' } : execution} run={run} modes={modes} canExecute canStop busy={false} {...callbacks} />)
}

function chooseMode(name: string, label: string) {
  fireEvent.click(screen.getByRole('button', { name }))
  fireEvent.click(screen.getByRole('option', { name: label }))
}

function renderNativeOnlyPanel() {
  return render(<OnlineDDLExecutionPanel ticketRef="TK-3" execution={execution} modes={{}} canExecute canStop busy={false} {...callbacks} />)
}

describe('OnlineDDLExecutionPanel', () => {
  beforeEach(async () => {
    await i18n.changeLanguage(DEFAULT_LOCALE)
    vi.clearAllMocks()
  })

  it('defaults to Native and explains disabled external modes', () => {
    renderPanel()
    // Uses the platform dropdown (not a native select) and keeps disabled tools visible but unselectable.
    expect(screen.getByRole('button', { name: 'Statement 1 execution mode' })).toHaveTextContent('Native')
    fireEvent.click(screen.getByRole('button', { name: 'Statement 1 execution mode' }))
    expect(screen.getByRole('option', { name: /pt-osc \(disabled\)/i })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Execute' })).toBeInTheDocument()
  })

  // gh-ost/pt-osc copy an existing table into a shadow table, so CREATE/DROP must stay Native
  // even when the tools are enabled in Settings.
  it('keeps enabled tools unselectable for statements that are not ALTER TABLE', () => {
    render(<OnlineDDLExecutionPanel ticketRef="TK-3" execution={{ ...execution, sql_stmt: 'CREATE TABLE t (id int)' }} modes={{ 'gh-ost': { enabled: true }, 'pt-osc': { enabled: true } }} onlineDDLEligible={false} canExecute canStop busy={false} {...callbacks} />)
    fireEvent.click(screen.getByRole('button', { name: 'Statement 1 execution mode' }))
    expect(screen.getByRole('option', { name: 'gh-ost' })).toBeDisabled()
    expect(screen.getByRole('option', { name: 'pt-osc' })).toBeDisabled()
    expect(screen.getByRole('option', { name: 'Native' })).toBeEnabled()
  })

  it('does not offer MySQL-only tools when the API returns no supported modes', () => {
	renderNativeOnlyPanel()
	fireEvent.click(screen.getByRole('button', { name: 'Statement 1 execution mode' }))
	const options = screen.getAllByRole('option').map((option) => option.textContent)
	expect(options).toEqual(['Native'])
  })

  it('keeps dry run optional and sends the selected mode only when Execute is clicked', async () => {
    vi.mocked(dryRunOnlineDDL).mockResolvedValue({ success: false, stderr: 'dry run rejected', output_truncated: false, error_code: 'tool_process_failed' })
    renderPanel()
    chooseMode('Statement 1 execution mode', 'gh-ost')
    expect(screen.getByRole('dialog', { name: 'Statement 1 · gh-ost' })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /dry run/i }))
    await waitFor(() => expect(screen.getByText('Dry run failed')).toBeInTheDocument())
	fireEvent.click(screen.getByRole('button', { name: 'Close' }))
	fireEvent.click(screen.getByRole('button', { name: 'Execute' }))
	await waitFor(() => expect(callbacks.onExecute).toHaveBeenCalledWith('gh-ost', expect.objectContaining({ ghost: expect.any(Object) })))
  })

  it('keeps gh-ost parameters unchanged through Traditional Chinese dry run and execution', async () => {
    await i18n.changeLanguage('zh-TW')
    vi.mocked(dryRunOnlineDDL).mockResolvedValue({ success: true, stdout: 'tool output', output_truncated: false })
    renderPanel()

    chooseMode('語句 1 執行方式', 'gh-ost')
    expect(screen.getByRole('dialog', { name: '語句 1 · gh-ost' })).toBeInTheDocument()
    fireEvent.change(screen.getByRole('spinbutton', { name: '最大負載（Threads_running）' }), { target: { value: '13' } })
    fireEvent.click(screen.getByRole('button', { name: '模擬執行' }))

    const expectedParameters = {
      schema_version: 'v1',
      ghost: {
        max_load_threads_running: 13,
        critical_load_threads_running: 20,
        chunk_size: 1000,
        dml_batch_size: 50,
        nice_ratio: 0.2,
        max_lag_millis: 1500,
        cut_over_lock_timeout_seconds: 3,
      },
    }
    await waitFor(() => expect(dryRunOnlineDDL).toHaveBeenCalledWith('TK-3', 7, 'gh-ost', expectedParameters))
    expect(screen.getByText('模擬執行成功')).toBeInTheDocument()
    expect(screen.getByText('tool output')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: '關閉' }))
    fireEvent.click(screen.getByRole('button', { name: '執行' }))
    await waitFor(() => expect(callbacks.onExecute).toHaveBeenCalledWith('gh-ost', expectedParameters))
  })

  it('uses the latest OCC version for pause and exposes persisted progress', async () => {
    const run = { ...makeRun('running'), eta_display: '2+03:59:30' }
    vi.mocked(controlOnlineDDL).mockResolvedValue({ ...run, status: 'paused', version: 5 })
    renderPanel(run)
    fireEvent.click(screen.getByRole('button', { name: 'Manage statement 1 gh-ost' }))
    expect(screen.getByText('42.5%')).toBeInTheDocument()
    expect(screen.getByText('250 ms')).toBeInTheDocument()
    expect(screen.getByText('2+03:59:30')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /pause/i }))
    await waitFor(() => expect(controlOnlineDDL).toHaveBeenCalledWith('TK-3', 7, 'pause', 4))
  })

  // 筆電休眠時網路中斷，狀態輪詢會失敗：要顯示成「狀態更新失敗」而不是「操作失敗」，
  // 網路恢復後下一次輪詢成功要自動清掉，不能一直留著誤導使用者以為 gh-ost 出錯。
  it('shows a refresh warning while polling fails and clears it once polling recovers', async () => {
    vi.useFakeTimers()
    try {
      const run = makeRun('running')
      vi.mocked(getOnlineDDLRun)
        .mockRejectedValueOnce(new TypeError('Failed to fetch'))
        .mockResolvedValue({ ...run, progress_percent: 50 })
      renderPanel(run)
      fireEvent.click(screen.getByRole('button', { name: 'Manage statement 1 gh-ost' }))

      await vi.advanceTimersByTimeAsync(2000)
      expect(screen.getByRole('status')).toHaveTextContent('Could not refresh the status; retrying.')
      expect(screen.queryByRole('alert')).not.toBeInTheDocument()

      await vi.advanceTimersByTimeAsync(2000)
      expect(screen.queryByRole('status')).not.toBeInTheDocument()
      expect(callbacks.onRunChange).toHaveBeenCalledWith({ ...run, progress_percent: 50 })
    } finally {
      vi.useRealTimers()
    }
  })

  // 從休眠回來時不必等下一個 2 秒，頁面回到前景就立刻重新抓一次狀態。
  it('refreshes immediately when the page becomes visible again', async () => {
    const run = makeRun('running')
    vi.mocked(getOnlineDDLRun).mockResolvedValue(run)
    renderPanel(run)
    document.dispatchEvent(new Event('visibilitychange'))
    await waitFor(() => expect(getOnlineDDLRun).toHaveBeenCalledWith('TK-3', 7, expect.any(AbortSignal)))
  })

  it('falls back to legacy seconds for runs created before raw ETA storage', () => {
    const run = { ...makeRun('running'), eta_seconds: 90 }
    renderPanel(run)
    fireEvent.click(screen.getByRole('button', { name: 'Manage statement 1 gh-ost' }))
    expect(screen.getByText('90s')).toBeInTheDocument()
  })

  it('shows None when the tool did not provide a metric', () => {
	const run = { ...makeRun('completed'), progress_percent: null, replication_lag_ms: null }
	renderPanel(run)
	fireEvent.click(screen.getByRole('button', { name: 'Manage statement 1 gh-ost' }))
	expect(screen.getAllByText('None')).toHaveLength(6)
  })
})

function makeRun(status: string): OnlineDDLRun {
  return {
    id: 9, ticket_id: 3, execution_id: 7, executor_id: 2, mode: 'gh-ost', status, phase: 'copy', version: 4,
    initial_parameters: { schema_version: 'v1', ghost: { max_load_threads_running: 10, critical_load_threads_running: 20, chunk_size: 1000, dml_batch_size: 50, nice_ratio: 0.2, max_lag_millis: 1500, cut_over_lock_timeout_seconds: 3 } },
    effective_parameters: { schema_version: 'v1', ghost: { max_load_threads_running: 10, critical_load_threads_running: 20, chunk_size: 1000, dml_batch_size: 50, nice_ratio: 0.2, max_lag_millis: 1500, cut_over_lock_timeout_seconds: 3 } },
    progress_percent: 42.5, replication_lag_ms: 250, created_at: '2026-10-05T09:00:00Z', updated_at: '2026-10-05T09:01:00Z',
  }
}
