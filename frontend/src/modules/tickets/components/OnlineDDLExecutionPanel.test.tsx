import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { OnlineDDLExecutionPanel } from './OnlineDDLExecutionPanel'
import { DEFAULT_LOCALE, i18n } from '@/shared/i18n/i18n'
import type { ExecutionPlanItem, OnlineDDLRun, TicketExecution } from '@/shared/types/ticket'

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

  // pt-osc passes its dry-run on a database that refuses triggers and then fails seconds into the real run,
  // leaving its new table behind. The option must not be selectable there, and must say why.
  it('shows a tool the target database cannot run as unavailable, with the reason', () => {
    render(<OnlineDDLExecutionPanel ticketRef="TK-3" execution={execution} modes={{ 'gh-ost': { enabled: true }, 'pt-osc': { enabled: true, unavailable: true } }} canExecute canStop busy={false} {...callbacks} />)

    fireEvent.click(screen.getByRole('button', { name: 'Statement 1 execution mode' }))
    expect(screen.getByRole('option', { name: 'pt-osc (this database refuses triggers)' })).toHaveAttribute('aria-disabled', 'true')
    expect(screen.getByRole('option', { name: 'gh-ost' })).not.toHaveAttribute('aria-disabled', 'true')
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

  describe('with an execution plan', () => {
    const bothModes = { 'gh-ost': { enabled: true }, 'pt-osc': { enabled: true } }
    const plan = (overrides: Partial<ExecutionPlanItem>): ExecutionPlanItem => ({
      id: 1, ticket_id: 3, execution_id: 7, mode: 'native', preset: '', category: 5, reasons: { reason: 'instant' }, status: 'confirmed', source: 'suggested', version: 4, ...overrides,
    })

    // The whole point of the plan: the executor starts from what the platform suggested, not from Native.
    it('starts from the suggested mode and shows why it was suggested', () => {
      render(<OnlineDDLExecutionPanel ticketRef="TK-3" execution={execution} modes={bothModes} canExecute canStop busy={false} {...callbacks}
        plan={plan({ mode: 'gh-ost', status: 'needs_confirm', category: 6, reasons: { reason: 'add_index', rows: 9000000, threshold: 5000000 } })} onPlanSave={vi.fn(async () => undefined)} />)

      const dropdown = screen.getByRole('button', { name: 'Statement 1 execution mode' })
      expect(dropdown).toHaveTextContent('gh-ost')
      expect(dropdown.closest('[title]')).toHaveAttribute('title', expect.stringContaining('Adds an index without rebuilding the table'))
    })

    // A choice made in the row must reach the plan, otherwise whole-ticket execution would ignore it.
    // An external tool is saved only when the executor says so, after seeing its parameters.
    it('saves an external tool into the plan only after "Save to plan"', async () => {
      const onPlanSave = vi.fn(async () => undefined)
      render(<OnlineDDLExecutionPanel ticketRef="TK-3" execution={execution} modes={bothModes} canExecute canStop busy={false} {...callbacks} plan={plan({})} onPlanSave={onPlanSave} />)

      chooseMode('Statement 1 execution mode', 'pt-osc')
      expect(await screen.findByRole('dialog')).toHaveTextContent('only after you press "Save to plan"')
      expect(onPlanSave).not.toHaveBeenCalled()

      fireEvent.click(screen.getByRole('button', { name: 'Save to plan' }))
      await waitFor(() => expect(onPlanSave).toHaveBeenCalledWith('pt-osc', expect.objectContaining({ ptosc: expect.objectContaining({ chunk_size: 1000 }) }), 'standard'))
      await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    })

    // Closing the dialog must not leave the row looking as if the tool had been chosen: the row would
    // then execute with a mode the plan does not hold.
    it('goes back to the planned mode when the settings dialog is closed without saving', async () => {
      const onPlanSave = vi.fn(async () => undefined)
      render(<OnlineDDLExecutionPanel ticketRef="TK-3" execution={execution} modes={bothModes} canExecute canStop busy={false} {...callbacks} plan={plan({})} onPlanSave={onPlanSave} />)

      chooseMode('Statement 1 execution mode', 'gh-ost')
      await screen.findByRole('dialog')
      fireEvent.click(screen.getByRole('button', { name: 'Close' }))

      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
      expect(screen.getByRole('button', { name: 'Statement 1 execution mode' })).toHaveTextContent('Native')
      expect(onPlanSave).not.toHaveBeenCalled()
    })

    // A failed dry-run sent nothing to the database, so another mode can still be chosen and saved; the
    // statement is then retried from the row, not executed again from this panel. Any other failure may
    // have changed the table and must stay locked.
    it('lets a statement whose dry-run failed switch mode, but offers no Execute', async () => {
      const onPlanSave = vi.fn(async () => undefined)
      render(<OnlineDDLExecutionPanel ticketRef="TK-3" execution={{ ...execution, status: 'failed', interruption_reason: 'dry_run_failed' }} modes={bothModes} canExecute canStop busy={false} {...callbacks}
        plan={plan({ mode: 'gh-ost', status: 'needs_manual' })} onPlanSave={onPlanSave} />)

      expect(screen.queryByRole('button', { name: 'Execute' })).not.toBeInTheDocument()
      chooseMode('Statement 1 execution mode', 'pt-osc')
      fireEvent.click(await screen.findByRole('button', { name: 'Save to plan' }))
      await waitFor(() => expect(onPlanSave).toHaveBeenCalledWith('pt-osc', expect.anything(), 'standard'))
    })

    it('keeps a statement that failed for another reason locked', () => {
      render(<OnlineDDLExecutionPanel ticketRef="TK-3" execution={{ ...execution, status: 'failed', interruption_reason: 'lock_wait_timeout' }} modes={bothModes} canExecute canStop busy={false} {...callbacks}
        plan={plan({ mode: 'native' })} onPlanSave={vi.fn(async () => undefined)} />)

      expect(screen.getByRole('button', { name: 'Statement 1 execution mode' })).toBeDisabled()
    })

    // The dialog must describe what really happens: the dry-run is not run on save any more.
    it('tells the executor that the dry-run runs when the statement\'s turn comes', async () => {
      render(<OnlineDDLExecutionPanel ticketRef="TK-3" execution={execution} modes={bothModes} canExecute canStop busy={false} {...callbacks} plan={plan({})} onPlanSave={vi.fn(async () => undefined)} />)

      chooseMode('Statement 1 execution mode', 'gh-ost')
      expect(await screen.findByRole('dialog')).toHaveTextContent('dry-run when this statement\'s turn comes')
    })

    it('saves Native at once because it has nothing to configure', async () => {
      const onPlanSave = vi.fn(async () => undefined)
      render(<OnlineDDLExecutionPanel ticketRef="TK-3" execution={execution} modes={bothModes} canExecute canStop busy={false} {...callbacks}
        plan={plan({ mode: 'gh-ost', status: 'needs_confirm' })} onPlanSave={onPlanSave} />)

      chooseMode('Statement 1 execution mode', 'Native')

      await waitFor(() => expect(onPlanSave).toHaveBeenCalledWith('native'))
    })

    // For statements the platform refuses to decide, the executor must see what each mode risks first.
    it('shows the risk of every mode before saving a choice for a statement that needs a decision', async () => {
      const onPlanSave = vi.fn(async () => undefined)
      render(<OnlineDDLExecutionPanel ticketRef="TK-3" execution={execution} modes={bothModes} canExecute canStop busy={false} {...callbacks}
        plan={plan({ mode: '', status: 'needs_manual', category: 3, reasons: { reason: 'unique_key_change', detail: 'over_threshold', rows: 9000000, threshold: 5000000 } })} onPlanSave={onPlanSave} />)

      expect(screen.getByRole('button', { name: 'Execute' })).toBeDisabled()
      chooseMode('Statement 1 execution mode', 'gh-ost')

      const dialog = await screen.findByRole('dialog')
      expect(dialog).toHaveTextContent('duplicate rows are skipped without an error')
      expect(dialog).toHaveTextContent('Fails and leaves the data untouched')
      expect(dialog).toHaveTextContent('By default it refuses to add a unique key')
      expect(onPlanSave).not.toHaveBeenCalled()

      fireEvent.click(screen.getByRole('button', { name: 'Choose gh-ost' }))
      expect(onPlanSave).not.toHaveBeenCalled()
      fireEvent.click(await screen.findByRole('button', { name: 'Save to plan' }))
      await waitFor(() => expect(onPlanSave).toHaveBeenCalledWith('gh-ost', expect.anything(), 'standard'))
    })

    it('does not save anything when the risk dialog is cancelled', async () => {
      const onPlanSave = vi.fn(async () => undefined)
      render(<OnlineDDLExecutionPanel ticketRef="TK-3" execution={execution} modes={bothModes} canExecute canStop busy={false} {...callbacks}
        plan={plan({ mode: '', status: 'needs_manual', category: 4, reasons: { reason: 'narrowing_change', detail: 'over_threshold' } })} onPlanSave={onPlanSave} />)

      chooseMode('Statement 1 execution mode', 'pt-osc')
      fireEvent.click(await screen.findByRole('button', { name: 'Cancel' }))

      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
      expect(onPlanSave).not.toHaveBeenCalled()
    })

    // Running a statement from its row must not bypass the plan: one that still waits for a person is
    // blocked with the reason, one the platform confirmed on its own runs right away.
    it('blocks the row Execute until a statement that needs confirmation is confirmed', () => {
      const { rerender } = render(<OnlineDDLExecutionPanel ticketRef="TK-3" execution={execution} modes={bothModes} canExecute canStop busy={false} {...callbacks}
        plan={plan({ status: 'needs_confirm', category: 4, reasons: { reason: 'narrowing_change' } })} onPlanSave={vi.fn(async () => undefined)} />)

      const blocked = screen.getByRole('button', { name: 'Execute' })
      expect(blocked).toBeDisabled()
      expect(blocked).toHaveAttribute('title', expect.stringContaining('Press "Confirm plan" below'))

      rerender(<OnlineDDLExecutionPanel ticketRef="TK-3" execution={execution} modes={bothModes} canExecute canStop busy={false} {...callbacks}
        plan={plan({ status: 'confirmed', version: 5 })} onPlanSave={vi.fn(async () => undefined)} />)
      expect(screen.getByRole('button', { name: 'Execute' })).toBeEnabled()
    })

    // "Needs a decision" alone does not say what went wrong. With the probe rule off, the fix is on another
    // page and by another role, so the disabled button must say so.
    it('says why the platform could not choose when the probe rule is off', () => {
      render(<OnlineDDLExecutionPanel ticketRef="TK-3" execution={execution} modes={bothModes} canExecute canStop busy={false} {...callbacks}
        plan={plan({ mode: '', status: 'needs_manual', category: 2, reasons: { reason: 'not_probed', detail: 'rule_disabled' } })} onPlanSave={vi.fn(async () => undefined)} />)

      const blocked = screen.getByRole('button', { name: 'Execute' })
      expect(blocked).toBeDisabled()
      expect(blocked).toHaveAttribute('title', expect.stringContaining('The SQL review rule ddl_table_rebuild is off'))
      expect(blocked).toHaveAttribute('title', expect.stringContaining('ask an administrator to enable the rule'))
    })

    // When the dry-run of the chosen tool failed, the executor needs to know the mode is unusable and
    // where to read why, not just that "a decision is needed".
    it('explains a failed dry-run on the disabled Execute button', () => {
      render(<OnlineDDLExecutionPanel ticketRef="TK-3" execution={execution} modes={bothModes} canExecute canStop busy={false} {...callbacks}
        plan={plan({ mode: 'gh-ost', status: 'needs_manual', source: 'manual', dry_run_result: { attempts: [{ mode: 'gh-ost', success: false, error_code: 'tool_process_failed', output: 'FATAL' }] } })} onPlanSave={vi.fn(async () => undefined)} />)

      const blocked = screen.getByRole('button', { name: 'Execute' })
      expect(blocked).toBeDisabled()
      expect(blocked).toHaveAttribute('title', expect.stringContaining('The dry-run failed'))
    })

    // While the ticket runs by its plan a statement must not be started on its own, but a DBA who may
    // stop the run must still be able to resume a paused tool even without the execute capability.
    it('locks the row during a plan-driven run and lets whoever can stop it resume a paused tool', async () => {
      const paused = { id: 5, ticket_id: 3, execution_id: 7, connection_id: 1, executor_id: 9, mode: 'gh-ost', status: 'paused', version: 6, initial_parameters: { schema_version: 'v1' }, effective_parameters: { schema_version: 'v1' } } as unknown as OnlineDDLRun
      vi.mocked(getOnlineDDLRun).mockResolvedValue(paused)
      vi.mocked(controlOnlineDDL).mockResolvedValue({ ...paused, status: 'running' })
      render(<OnlineDDLExecutionPanel ticketRef="TK-3" execution={{ ...execution, status: 'running' }} run={paused} modes={bothModes} canExecute={false} canStop busy={false} {...callbacks} plan={plan({ mode: 'gh-ost' })} planLocked />)

      expect(screen.queryByRole('button', { name: 'Execute' })).not.toBeInTheDocument()
      fireEvent.click(screen.getByRole('button', { name: /Manage/ }))
      fireEvent.click(await screen.findByRole('button', { name: 'Resume' }))

      await waitFor(() => expect(controlOnlineDDL).toHaveBeenCalledWith('TK-3', 7, 'resume', 6))
    })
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
