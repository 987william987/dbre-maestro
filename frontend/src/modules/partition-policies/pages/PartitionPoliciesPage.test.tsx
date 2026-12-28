import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { PartitionPoliciesPage } from '@/modules/partition-policies/pages/PartitionPoliciesPage'
import type { PartitionPolicy, PartitionPolicyPreview } from '@/modules/partition-policies/api'
import { DEFAULT_LOCALE, i18n } from '@/shared/i18n/i18n'
import { clearPageCache } from '@/shared/lib/pageCache'
import { ToastProvider } from '@/shared/ui/ToastContext'

const authMock = vi.hoisted(() => ({ permissions: [] as string[] }))
vi.mock('@/shared/auth/AuthContext', () => ({ useAuth: () => ({ user: { permissions: authMock.permissions } }) }))
vi.mock('@/modules/db-metadata/api', () => ({ listDBPartitionSnapshots: vi.fn() }))
vi.mock('@/modules/partition-policies/api', () => ({
  listPartitionPolicies: vi.fn(), previewPartitionPolicy: vi.fn(), createPartitionPolicy: vi.fn(), updatePartitionPolicy: vi.fn(),
  deletePartitionPolicy: vi.fn(), runPartitionPolicy: vi.fn(), listPartitionPolicyRuns: vi.fn(), dropExpiredPartitions: vi.fn(),
}))

import { listDBPartitionSnapshots } from '@/modules/db-metadata/api'
import { createPartitionPolicy, dropExpiredPartitions, listPartitionPolicies, listPartitionPolicyRuns, previewPartitionPolicy, runPartitionPolicy, updatePartitionPolicy } from '@/modules/partition-policies/api'

const policy = (overrides: Partial<PartitionPolicy> = {}): PartitionPolicy => ({
  id: 7, db_connection_id: 3, connection_name: 'orders-prod', database_name: 'app', table_name: 'events', enabled: true, key_kind: 'time', lead_value: 30, create_count: 3, run_hour: 3,
  retention_mode: 'none', retention_value: 0, retention_unit: 'days', retention_auto: false, archive_database: '', updated_by_name: 'dba', created_at: '2026-12-01T00:00:00Z', updated_at: '2026-12-01T00:00:00Z', ...overrides,
})

const createPreview: PartitionPolicyPreview = {
  can_save: true,
  decision: {
    action: 'create', kind: 'time', statement: 'add', interval: '1mo', last_bound_at: '2027-01-01T00:00:00Z', remaining_days: 4, has_maxvalue: false, name_inferred: true,
    sql: 'ALTER TABLE `app`.`events` ADD PARTITION (PARTITION `p202701` VALUES LESS THAN (\'2027-02-01\'))', partitions: [{ name: 'p202701', bound: "'2027-02-01'" }],
  },
}

function renderPage(path = '/dba-tools/partition-policies') {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <ToastProvider>
        <PartitionPoliciesPage />
      </ToastProvider>
    </MemoryRouter>,
  )
}

describe('PartitionPoliciesPage', () => {
  beforeEach(async () => {
    await i18n.changeLanguage(DEFAULT_LOCALE)
    vi.clearAllMocks()
    clearPageCache()
    authMock.permissions = ['partition_policies.read', 'partition_policies.manage', 'db_metadata.read']
    vi.mocked(listPartitionPolicies).mockResolvedValue([])
    vi.mocked(listPartitionPolicyRuns).mockResolvedValue([])
    vi.mocked(listDBPartitionSnapshots).mockResolvedValue({
      items: [{ id: 1, db_connection_id: 3, connection_name: 'orders-prod', database_name: 'app', table_name: 'events', assessment: { kind: 'time' } }], total: 1, connection_options: [], alert_days: 30, suggest_count: 3,
    } as never)
    vi.mocked(previewPartitionPolicy).mockResolvedValue(createPreview)
  })

  // The list is where a DBA sees, per table, what the platform will do and whether the last check went wrong.
  it('lists each policy with its rule in words and the result of its last check', async () => {
    vi.mocked(listPartitionPolicies).mockResolvedValue([
      policy({ last_run: { id: 1, policy_id: 7, trigger_kind: 'schedule', outcome: 'executed', reason_code: 'add', message: 'p202701, p202702', started_at: '2026-12-27T19:00:00Z', finished_at: '2026-12-27T19:00:01Z' } }),
      policy({ id: 8, table_name: 'ids', key_kind: 'auto_increment', lead_value: 2, create_count: 1, last_run: { id: 2, policy_id: 8, trigger_kind: 'schedule', outcome: 'blocked', reason_code: 'maxvalue_has_rows', started_at: '2026-12-27T19:00:00Z', finished_at: '2026-12-27T19:00:01Z' } }),
    ])
    renderPage()

    expect(await screen.findByText('Under 30 days to the last bound: create 3')).toBeInTheDocument()
    expect(screen.getByText('Under 2 partitions of ids left: create 1')).toBeInTheDocument()
    expect(screen.getByText('Created p202701, p202702')).toBeInTheDocument()
    expect(screen.getByText(/The MAXVALUE partition already holds rows/)).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Filter by state' }))
    fireEvent.click(screen.getByRole('option', { name: 'Last check blocked or failed' }))
    expect(screen.queryByText('app.events')).not.toBeInTheDocument()
    expect(screen.getByText('app.ids')).toBeInTheDocument()
  })

  // The platform will run this SQL on its own, so the DBA has to see the exact statement before saving.
  it('shows the statement the platform would run before a new policy is saved, then saves it', async () => {
    vi.mocked(createPartitionPolicy).mockResolvedValue(policy())
    renderPage()
    fireEvent.click(await screen.findByRole('button', { name: 'New policy' }))
    const panel = screen.getByRole('dialog')
    expect(within(panel).getByRole('button', { name: 'New policy' })).toBeDisabled()

    fireEvent.click(within(panel).getByRole('button', { name: 'Table' }))
    fireEvent.click(await screen.findByRole('option', { name: 'orders-prod / app.events' }))
    fireEvent.change(within(panel).getByLabelText('Lead'), { target: { value: '45' } })

    await waitFor(() => expect(previewPartitionPolicy).toHaveBeenLastCalledWith({ db_connection_id: 3, database_name: 'app', table_name: 'events', lead_value: 45, create_count: 3, retention_mode: 'none', retention_value: 0, retention_unit: 'days', retention_auto: false, archive_database: '' }), { timeout: 2000 })
    expect(await within(panel).findByText(/ADD PARTITION \(PARTITION `p202701`/)).toBeInTheDocument()
    expect(within(panel).getByText('Each partition holds 1 mo; last bound 2027-01-01; 4 days left.')).toBeInTheDocument()

    fireEvent.click(within(panel).getByRole('button', { name: 'New policy' }))
    await waitFor(() => expect(createPartitionPolicy).toHaveBeenCalledWith({ db_connection_id: 3, database_name: 'app', table_name: 'events', enabled: true, lead_value: 45, create_count: 3, run_hour: 3, retention_mode: 'none', retention_value: 0, retention_unit: 'days', retention_auto: false, archive_database: '' }))
  })

  // A table the platform cannot maintain must not get a policy that would only ever report "not handled".
  it('refuses to save a policy for a table the platform cannot maintain, and says why', async () => {
    vi.mocked(previewPartitionPolicy).mockResolvedValue({ can_save: false, blocked_message: '', decision: { action: 'blocked', kind: 'not_range', reason_code: 'not_range', partitions: [], has_maxvalue: false, name_inferred: false } })
    renderPage('/dba-tools/partition-policies?table=3%7Capp%7Cby_region')

    const panel = await screen.findByRole('dialog')
    expect(await within(panel).findByText(/Only RANGE \/ RANGE COLUMNS partitioning can be maintained automatically/, undefined, { timeout: 2000 })).toBeInTheDocument()
    expect(within(panel).getByRole('button', { name: 'New policy' })).toBeDisabled()
  })

  // "Check now" can run an ALTER TABLE on a production table: it must ask first and say so.
  it('asks before checking now, because that can run the ALTER TABLE at once', async () => {
    vi.mocked(listPartitionPolicies).mockResolvedValue([policy()])
    vi.mocked(runPartitionPolicy).mockResolvedValue({ id: 5, policy_id: 7, trigger_kind: 'manual', outcome: 'executed', reason_code: 'add', message: 'p202701', started_at: '', finished_at: '' })
    renderPage()
    fireEvent.click(await screen.findByRole('button', { name: 'Check now' }))
    const confirm = await screen.findByRole('alertdialog')
    expect(within(confirm).getByText(/runs the ALTER TABLE at once, with no ticket/)).toBeInTheDocument()
    expect(runPartitionPolicy).not.toHaveBeenCalled()

    fireEvent.click(within(confirm).getByRole('button', { name: 'Check now' }))
    await waitFor(() => expect(runPartitionPolicy).toHaveBeenCalledWith(7))
  })

  it('saves a changed lead on an existing policy and shows its run history with the SQL that ran', async () => {
    vi.mocked(listPartitionPolicies).mockResolvedValue([policy()])
    vi.mocked(listPartitionPolicyRuns).mockResolvedValue([{ id: 1, policy_id: 7, trigger_kind: 'schedule', outcome: 'executed', reason_code: 'add', message: 'p202701', sql_text: 'ALTER TABLE `app`.`events` ADD PARTITION (PARTITION `p202701` VALUES LESS THAN (1))', started_at: '2026-12-27T19:00:00Z', finished_at: '2026-12-27T19:00:01Z' }])
    vi.mocked(updatePartitionPolicy).mockResolvedValue(policy())
    renderPage()
    fireEvent.click(await screen.findByRole('button', { name: 'Manage' }))
    const panel = screen.getByRole('dialog')
    // Nothing changed yet: nothing to save.
    expect(within(panel).getByRole('button', { name: 'Save changes' })).toBeDisabled()

    fireEvent.click(within(panel).getByRole('tab', { name: 'Run history' }))
    expect(await within(panel).findByText('Created p202701')).toBeInTheDocument()
    expect(within(panel).getByText(/ADD PARTITION \(PARTITION `p202701`/)).toBeInTheDocument()

    fireEvent.click(within(panel).getByRole('tab', { name: 'Settings' }))
    fireEvent.change(within(panel).getByLabelText('Lead'), { target: { value: '60' } })
    await waitFor(() => expect(within(panel).getByRole('button', { name: 'Save changes' })).toBeEnabled(), { timeout: 2000 })
    fireEvent.click(within(panel).getByRole('button', { name: 'Save changes' }))
    await waitFor(() => expect(updatePartitionPolicy).toHaveBeenCalledWith(7, { enabled: true, lead_value: 60, create_count: 3, run_hour: 3, retention_mode: 'none', retention_value: 0, retention_unit: 'days', retention_auto: false, archive_database: '' }))
  })

  // Dropping partitions deletes data. The DBA must see exactly which partitions go, confirm them by name, and
  // the platform must be told those same names so it can refuse if the table has changed since.
  it('lists the partitions past the retention and drops them only after the DBA confirms that list', async () => {
    const keeping = policy({ retention_mode: 'drop', retention_value: 90, retention_unit: 'days', last_drop_run: { id: 9, policy_id: 7, action: 'drop', trigger_kind: 'schedule', outcome: 'awaiting_confirmation', message: 'p202607, p202608', started_at: '2026-12-27T19:00:00Z', finished_at: '2026-12-27T19:00:01Z' } })
    vi.mocked(listPartitionPolicies).mockResolvedValue([keeping])
    vi.mocked(previewPartitionPolicy).mockResolvedValue({
      can_save: true, decision: { action: 'none', kind: 'time', partitions: [], has_maxvalue: false, name_inferred: true },
      retention: { action: 'drop', closed: 5, kept: 3, next: { name: 'p202609', bound: "'2026-10-01'", at: '2026-12-30T00:00:00Z' }, sql: 'ALTER TABLE `app`.`events` DROP PARTITION `p202607`, `p202608`', partitions: [{ name: 'p202607', bound: "'2026-08-01'", rows: 1200 }, { name: 'p202608', bound: "'2026-09-01'", rows: 3400 }] },
    })
    vi.mocked(dropExpiredPartitions).mockResolvedValue({ id: 10, policy_id: 7, action: 'drop', trigger_kind: 'manual', outcome: 'executed', reason_code: 'drop', message: 'p202607, p202608', started_at: '', finished_at: '' })
    renderPage()

    // The list says a drop is waiting, and the rule says how much the policy keeps.
    expect(await screen.findByText('Past the retention, awaiting confirmation: p202607, p202608')).toBeInTheDocument()
    expect(screen.getByText('Keeps 90 days · drop needs confirmation')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Filter by state' }))
    fireEvent.click(screen.getByRole('option', { name: 'Partitions awaiting confirmation' }))
    expect(screen.getByText('app.events')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Manage' }))
    const panel = screen.getByRole('dialog')
    expect(await within(panel).findByText(/2 partitions are past the retention \(3 closed partitions stay\)/, undefined, { timeout: 2000 })).toBeInTheDocument()
    expect(within(panel).getByText("bound '2026-08-01' · about 1,200 rows")).toBeInTheDocument()
    // The DBA is told which partition goes next and when, so the rule is not a surprise.
    expect(within(panel).getByText("Next to pass the retention: p202609 (bound '2026-10-01'), on 2026-12-30; the first check after that lists it.")).toBeInTheDocument()
    await waitFor(() => expect(previewPartitionPolicy).toHaveBeenLastCalledWith(expect.objectContaining({ retention_mode: 'drop', retention_value: 90, retention_unit: 'days', retention_auto: false })))

    fireEvent.click(within(panel).getByRole('button', { name: 'Drop these 2 partitions' }))
    const confirm = await screen.findByRole('alertdialog')
    expect(within(confirm).getByText(/dropping: p202607, p202608\. The data in these partitions is deleted and cannot be recovered/)).toBeInTheDocument()
    expect(dropExpiredPartitions).not.toHaveBeenCalled()
    fireEvent.click(within(confirm).getByRole('button', { name: 'Drop these 2 partitions' }))
    await waitFor(() => expect(dropExpiredPartitions).toHaveBeenCalledWith(7, ['p202607', 'p202608']))
  })

  // Turning retention on is a change like any other: nothing can be dropped from an unsaved setting, and
  // "drop automatically" has to be an explicit choice that is saved as such.
  it('saves a retention with automatic drop only when the DBA switches it on, and offers no drop before saving', async () => {
    vi.mocked(listPartitionPolicies).mockResolvedValue([policy()])
    vi.mocked(updatePartitionPolicy).mockResolvedValue(policy())
    vi.mocked(previewPartitionPolicy).mockResolvedValue({
      can_save: true, decision: { action: 'none', kind: 'time', partitions: [], has_maxvalue: false, name_inferred: true },
      retention: { action: 'drop', closed: 5, kept: 4, sql: 'ALTER TABLE `app`.`events` DROP PARTITION `p202607`', partitions: [{ name: 'p202607', bound: "'2026-08-01'", rows: 10 }] },
    })
    renderPage()
    fireEvent.click(await screen.findByRole('button', { name: 'Manage' }))
    const panel = screen.getByRole('dialog')
    fireEvent.click(within(panel).getByRole('button', { name: 'Old partitions' }))
    fireEvent.click(await screen.findByRole('option', { name: 'Drop partitions past the retention' }))
    fireEvent.change(within(panel).getByLabelText('Keep'), { target: { value: '120' } })

    expect(await within(panel).findByText('Save the settings first, then confirm the drop.', undefined, { timeout: 2000 })).toBeInTheDocument()
    expect(within(panel).queryByRole('button', { name: /Drop these/ })).not.toBeInTheDocument()

    fireEvent.click(within(panel).getByRole('switch', { name: 'Drop automatically, without confirmation' }))
    expect(within(panel).getByText('The daily check runs DROP PARTITION itself. The data cannot be recovered.')).toBeInTheDocument()
    await waitFor(() => expect(within(panel).getByRole('button', { name: 'Save changes' })).toBeEnabled(), { timeout: 2000 })
    fireEvent.click(within(panel).getByRole('button', { name: 'Save changes' }))
    await waitFor(() => expect(updatePartitionPolicy).toHaveBeenCalledWith(7, { enabled: true, lead_value: 30, create_count: 3, run_hour: 3, retention_mode: 'drop', retention_value: 120, retention_unit: 'days', retention_auto: true, archive_database: '' }))
  })

  // Exchanging keeps the data, in tables the DBA has to know the names of before agreeing: each partition is
  // shown with the table it becomes, and the chosen archive database is what gets saved.
  it('shows the table each partition is exchanged into and saves the chosen archive database', async () => {
    vi.mocked(listPartitionPolicies).mockResolvedValue([policy({ retention_mode: 'exchange', retention_value: 90, retention_unit: 'days', archive_database: 'archive' })])
    vi.mocked(updatePartitionPolicy).mockResolvedValue(policy())
    vi.mocked(dropExpiredPartitions).mockResolvedValue({ id: 10, policy_id: 7, action: 'drop', trigger_kind: 'manual', outcome: 'executed', reason_code: 'exchange', message: 'p202607', started_at: '', finished_at: '' })
    vi.mocked(previewPartitionPolicy).mockResolvedValue({
      can_save: true, decision: { action: 'none', kind: 'time', partitions: [], has_maxvalue: false, name_inferred: true },
      retention: { action: 'drop', mode: 'exchange', archive_database: 'archive', closed: 5, kept: 4, sql: 'CREATE TABLE `archive`.`events_p202607` LIKE `app`.`events`', partitions: [{ name: 'p202607', bound: "'2026-08-01'", rows: 10, archive_table: 'events_p202607' }] },
    })
    renderPage()
    expect(await screen.findByText('Keeps 90 days · exchange needs confirmation')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Manage' }))
    const panel = screen.getByRole('dialog')
    expect(await within(panel).findByText('→ archive.events_p202607', undefined, { timeout: 2000 })).toBeInTheDocument()
    await waitFor(() => expect(previewPartitionPolicy).toHaveBeenLastCalledWith(expect.objectContaining({ retention_mode: 'exchange', archive_database: 'archive' })))

    fireEvent.click(within(panel).getByRole('button', { name: 'Exchange out these 1 partitions' }))
    const confirm = await screen.findByRole('alertdialog')
    expect(within(confirm).getByText(/The data stays in those tables but can no longer be read from app\.events/)).toBeInTheDocument()
    fireEvent.click(within(confirm).getByRole('button', { name: 'Exchange out these 1 partitions' }))
    await waitFor(() => expect(dropExpiredPartitions).toHaveBeenCalledWith(7, ['p202607']))
    expect(await screen.findByText('Exchanged p202607 out into their own tables')).toBeInTheDocument()

    fireEvent.change(within(panel).getByLabelText('Archive database (optional)'), { target: { value: ' cold ' } })
    await waitFor(() => expect(within(panel).getByRole('button', { name: 'Save changes' })).toBeEnabled(), { timeout: 2000 })
    fireEvent.click(within(panel).getByRole('button', { name: 'Save changes' }))
    await waitFor(() => expect(updatePartitionPolicy).toHaveBeenCalledWith(7, { enabled: true, lead_value: 30, create_count: 3, run_hour: 3, retention_mode: 'exchange', retention_value: 90, retention_unit: 'days', retention_auto: false, archive_database: 'cold' }))
  })

  it('offers no way to change anything to someone who may only read policies', async () => {
    authMock.permissions = ['partition_policies.read']
    vi.mocked(listPartitionPolicies).mockResolvedValue([policy()])
    renderPage()
    expect(await screen.findByRole('button', { name: 'View' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'New policy' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Check now' })).not.toBeInTheDocument()
    expect(screen.getByRole('switch')).toBeDisabled()
  })
})
