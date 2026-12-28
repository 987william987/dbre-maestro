import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { DBMetadataInventoryPage } from '@/modules/db-metadata/pages/DBMetadataInventoryPage'
import { DBMetadataObjectsPage } from '@/modules/db-metadata/pages/DBMetadataObjectsPage'
import { DBMetadataPartitionsPage } from '@/modules/db-metadata/pages/DBMetadataPartitionsPage'
import type { DBObjectSnapshot, DBPartitionSnapshot } from '@/shared/types/dbMetadata'
import { DEFAULT_LOCALE, i18n } from '@/shared/i18n/i18n'

vi.mock('@/modules/db-metadata/api', () => ({
  listInventorySnapshots: vi.fn(),
  listDBObjectSnapshots: vi.fn(),
  listDBPartitionSnapshots: vi.fn(),
}))

const authMock = vi.hoisted(() => ({ permissions: [] as string[] }))
vi.mock('@/shared/auth/AuthContext', () => ({ useAuth: () => ({ user: { permissions: authMock.permissions } }) }))
vi.mock('@/modules/partition-policies/api', () => ({ listPartitionPolicies: vi.fn() }))

import { listDBObjectSnapshots, listDBPartitionSnapshots, listInventorySnapshots } from '@/modules/db-metadata/api'
import { listPartitionPolicies } from '@/modules/partition-policies/api'

const mockedListInventorySnapshots = vi.mocked(listInventorySnapshots)
const mockedListDBObjectSnapshots = vi.mocked(listDBObjectSnapshots)
const mockedListDBPartitionSnapshots = vi.mocked(listDBPartitionSnapshots)

describe('DBMetadata pages', () => {
  beforeEach(async () => {
    await i18n.changeLanguage(DEFAULT_LOCALE)
    mockedListInventorySnapshots.mockReset()
    mockedListDBObjectSnapshots.mockReset()
    authMock.permissions = []
    vi.mocked(listPartitionPolicies).mockReset()
  })

  it('inventory page shows the empty state', async () => {
    mockedListInventorySnapshots.mockResolvedValue({ items: [], total: 0 })

    render(
      <MemoryRouter>
        <DBMetadataInventoryPage />
      </MemoryRouter>,
    )

    await waitFor(() => expect(screen.getByText('No inventory snapshots match the current filters.')).toBeInTheDocument())
    expect(screen.getByRole('link', { name: 'Inventory' })).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Objects' })).toBeInTheDocument()
    expect(screen.getByLabelText('Engine')).toBeInTheDocument()
    expect(screen.getByLabelText('Inventory endpoint search')).toBeInTheDocument()
    expect(screen.getByLabelText('Version Search')).toBeInTheDocument()
    expect(screen.getByLabelText('Size Search')).toBeInTheDocument()
    expect(screen.getByLabelText('Tags Search')).toBeInTheDocument()
    expect(screen.getByLabelText('Role')).toBeInTheDocument()
    expect(screen.getByLabelText('Mapping')).toBeInTheDocument()
    expect(screen.getByText('No inventory snapshots match the current filters.')).toBeInTheDocument()
  })

  it('inventory page supports inventory filters and column filters', async () => {
    mockedListInventorySnapshots.mockResolvedValue({
      items: [
        {
          id: 1,
          snapshot_at: '2026-06-12T10:00:00Z',
          provider: 'aws',
          engine: 'mysql',
          engine_version: '8.0',
          region: 'ap-northeast-1',
          az: 'ap-northeast-1a',
          role: 'writer',
          instance_class: 'db.r6g.large',
          db_identifier: 'orders-primary-instance',
          cluster_identifier: 'orders-cluster',
          instance_identifier: 'orders-primary-instance',
          instance_endpoint: 'orders-primary.cluster.local',
          cluster_reader_endpoint: 'orders-reader.cluster.local',
          cluster_endpoint: null,
          tags: { env: 'prod' },
          mapping_status: 'mapped',
          mapping_connections: ['orders-prod'],
        },
        {
          id: 2,
          snapshot_at: '2026-06-12T10:05:00Z',
          provider: 'aws',
          engine: 'postgres',
          engine_version: '16',
          region: 'ap-northeast-1',
          az: 'ap-northeast-1c',
          role: 'reader',
          instance_class: 'db.r6g.xlarge',
          db_identifier: 'ledger-replica-instance',
          cluster_identifier: 'ledger-cluster',
          instance_identifier: 'ledger-replica-instance',
          instance_endpoint: 'ledger-replica.cluster.local',
          cluster_reader_endpoint: 'ledger-reader.cluster.local',
          cluster_endpoint: null,
          tags: { env: 'stage' },
          mapping_status: 'unmapped',
          mapping_connections: [],
        },
      ],
      total: 2,
    })

    render(
      <MemoryRouter>
        <DBMetadataInventoryPage />
      </MemoryRouter>,
    )

    await waitFor(() => expect(screen.getByText('orders-cluster')).toBeInTheDocument())
    expect(screen.getByText('orders-primary-instance')).toBeInTheDocument()
    expect(screen.getByText('ledger-cluster')).toBeInTheDocument()
    expect(screen.getByText('ledger-replica-instance')).toBeInTheDocument()

    fireEvent.change(screen.getByLabelText('Inventory endpoint search'), { target: { value: 'ledger-reader' } })

    expect(screen.queryByText('orders-cluster')).not.toBeInTheDocument()
    expect(screen.getByText('ledger-cluster')).toBeInTheDocument()

    fireEvent.change(screen.getByLabelText('Version Search'), { target: { value: '16' } })
    fireEvent.change(screen.getByLabelText('Size Search'), { target: { value: 'xlarge' } })
    fireEvent.change(screen.getByLabelText('Tags Search'), { target: { value: 'stage' } })

    expect(screen.getByText('ledger-cluster')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Visible Columns' }))
    fireEvent.click(screen.getByRole('menuitemcheckbox', { name: 'Last Synced' }))

    expect(screen.queryByRole('columnheader', { name: 'Last Synced' })).not.toBeInTheDocument()
  })

  it('objects page shows the empty state', async () => {
    mockedListDBObjectSnapshots.mockResolvedValue({ items: [], total: 0, connection_options: [] })

    render(
      <MemoryRouter>
        <DBMetadataObjectsPage />
      </MemoryRouter>,
    )

    await waitFor(() => expect(screen.getByText('No object snapshots yet.')).toBeInTheDocument())
    expect(screen.getByRole('link', { name: 'Inventory' })).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Objects' })).toBeInTheDocument()
    expect(screen.getByText('No object snapshots yet.')).toBeInTheDocument()
  })

  it('objects page supports connection and column filters', async () => {
    mockedListDBObjectSnapshots.mockResolvedValue({
      items: [
        {
          id: 1,
          snapshot_at: '2026-06-12T10:00:00Z',
          db_connection_id: 12,
          connection_name: 'analytics-mysql-ro',
          engine: 'mysql',
          cluster_name: 'aurora-cluster-a',
          node_name: 'aurora-node-a',
          database_name: 'analytics',
          schema_name: 'analytics',
          table_name: 'orders',
          row_count: 120,
          data_size_bytes: 1024,
          index_size_bytes: 512,
        },
        {
          id: 2,
          snapshot_at: '2026-06-12T10:05:00Z',
          db_connection_id: 18,
          connection_name: 'analytics-pg-ro',
          engine: 'postgres',
          cluster_name: 'aurora-cluster-b',
          node_name: 'aurora-node-b',
          database_name: 'warehouse',
          schema_name: 'public',
          table_name: 'customers',
          row_count: 240,
          data_size_bytes: 2048,
          index_size_bytes: 256,
        },
      ],
      total: 2,
      connection_options: [
        { id: 12, name: 'analytics-mysql-ro', db_type: 'mysql' },
        { id: 18, name: 'analytics-pg-ro', db_type: 'postgres' },
      ],
    })

    render(
      <MemoryRouter>
        <DBMetadataObjectsPage />
      </MemoryRouter>,
    )

    await waitFor(() => expect(screen.getByText('analytics-mysql-ro')).toBeInTheDocument())
    expect(screen.getByText('analytics-pg-ro')).toBeInTheDocument()
    expect(screen.getByText('customers').compareDocumentPosition(screen.getByText('orders')) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()

    fireEvent.change(screen.getByLabelText('Connection Search'), { target: { value: 'mysql' } })
    expect(screen.getByText('orders')).toBeInTheDocument()
    expect(screen.queryByText('customers')).not.toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('Connection Search'), { target: { value: '' } })

    fireEvent.change(screen.getByLabelText('Database Schema Search'), { target: { value: 'public' } })
    expect(screen.getByText('customers')).toBeInTheDocument()
    expect(screen.queryByText('orders')).not.toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('Database Schema Search'), { target: { value: '' } })

    fireEvent.change(screen.getByLabelText('Table Search'), { target: { value: 'orders' } })
    expect(screen.getByText('orders')).toBeInTheDocument()
    expect(screen.queryByText('customers')).not.toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('Table Search'), { target: { value: '' } })

    fireEvent.click(screen.getByRole('button', { name: 'Data Size' }))
    expect(screen.getByText('customers').compareDocumentPosition(screen.getByText('orders')) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: /Data Size DESC/i }))
    expect(screen.getByText('orders').compareDocumentPosition(screen.getByText('customers')) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: 'Engine' }))
    expect(screen.getByRole('listbox', { name: 'Engine options' }).closest('.overflow-x-auto')).toBeNull()
    fireEvent.click(screen.getByRole('option', { name: 'postgres' }))

    expect(screen.queryByText('analytics-mysql-ro')).not.toBeInTheDocument()
    expect(screen.getAllByText('analytics-pg-ro').length).toBeGreaterThan(0)
    expect(screen.queryByRole('button', { name: 'Connection' })).not.toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Visible Columns' }))
    expect(screen.getByRole('menu', { name: 'Visible columns menu' }).closest('.overflow-x-auto')).toBeNull()
    fireEvent.click(screen.getByRole('menuitemcheckbox', { name: 'Index Size' }))

    expect(screen.queryByRole('columnheader', { name: 'Index Size' })).not.toBeInTheDocument()
  })

  it('inventory page 顯示 API 載入失敗', async () => {
    mockedListInventorySnapshots.mockRejectedValue(new Error('offline'))
    render(<MemoryRouter><DBMetadataInventoryPage /></MemoryRouter>)
    expect(await screen.findByText('Failed to load inventory snapshots.')).toBeInTheDocument()
  })

  it('objects page 顯示 API 載入失敗', async () => {
    mockedListDBObjectSnapshots.mockRejectedValue(new Error('offline'))
    render(<MemoryRouter><DBMetadataObjectsPage /></MemoryRouter>)
    expect(await screen.findByText('Failed to load database object snapshots.')).toBeInTheDocument()
  })

  it('繁中 inventory 保留 engine、identifier 與 filter code', async () => {
    await i18n.changeLanguage('zh-TW')
    mockedListInventorySnapshots.mockResolvedValue({
      items: [{
        id: 1,
        snapshot_at: '2026-06-12T10:00:00Z',
        provider: 'aws',
        engine: 'mysql',
        engine_version: '8.0',
        region: 'ap-northeast-1',
        az: 'ap-northeast-1a',
        role: 'writer',
        instance_class: 'db.r6g.large',
        db_identifier: 'orders-primary-instance',
        cluster_identifier: 'orders-cluster',
        instance_identifier: 'orders-primary-instance',
        instance_endpoint: 'orders-primary.cluster.local',
        cluster_reader_endpoint: 'orders-reader.cluster.local',
        cluster_endpoint: null,
        tags: { env: 'prod' },
        mapping_status: 'mapped',
        mapping_connections: ['orders-prod'],
      }],
      total: 1,
    })

    render(<MemoryRouter><DBMetadataInventoryPage /></MemoryRouter>)

    expect(await screen.findByText('orders-cluster')).toBeInTheDocument()
    expect(screen.getByText('mysql')).toBeInTheDocument()
    expect(screen.getByText('主節點')).toBeInTheDocument()
    expect(screen.getByText('已映射')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: '資源清單' })).toBeInTheDocument()
    expect(mockedListInventorySnapshots).toHaveBeenCalledTimes(1)
  })

  it('繁中 objects 搜尋與排序不改寫 snapshot 原始值', async () => {
    await i18n.changeLanguage('zh-TW')
    mockedListDBObjectSnapshots.mockResolvedValue({
      items: [{
        id: 1,
        snapshot_at: '2026-06-12T10:00:00Z',
        db_connection_id: 12,
        connection_name: 'analytics-mysql-ro',
        engine: 'mysql',
        cluster_name: 'aurora-cluster-a',
        node_name: 'aurora-node-a',
        database_name: 'analytics',
        schema_name: 'analytics',
        table_name: 'orders_raw',
        row_count: 120,
        data_size_bytes: 1024,
        index_size_bytes: 512,
      }],
      total: 1,
      connection_options: [],
    })

    render(<MemoryRouter><DBMetadataObjectsPage /></MemoryRouter>)

    expect(await screen.findByText('orders_raw')).toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('資料表搜尋'), { target: { value: 'orders_raw' } })
    expect(screen.getByText('analytics-mysql-ro')).toBeInTheDocument()
    expect(screen.getByText('mysql')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /資料大小/ })).toBeInTheDocument()
    expect(mockedListDBObjectSnapshots).toHaveBeenCalledTimes(1)
  })

  // A table near the 64 INSTANT row version limit silently turns the next ADD COLUMN into a table rebuild;
  // the objects list must make it visible (red from 58) and filterable.
  it('objects page flags tables near the INSTANT row version limit', async () => {
    const base: DBObjectSnapshot = {
      id: 1, snapshot_at: '2026-11-04T00:00:00Z', db_connection_id: 3, connection_name: 'prod-mysql', engine: 'mysql',
      database_name: 'app', schema_name: 'app', table_name: 't_order', row_count: 1, data_size_bytes: 1, index_size_bytes: 1,
    }
    mockedListDBObjectSnapshots.mockResolvedValue({
      items: [
        { ...base, id: 1, table_name: 't_near_limit', instant_row_versions: 60 },
        { ...base, id: 2, table_name: 't_fresh', instant_row_versions: 3 },
        { ...base, id: 3, table_name: 't_pg', engine: 'postgres', instant_row_versions: null },
      ],
      total: 3,
      connection_options: [],
    })

    render(<MemoryRouter><DBMetadataObjectsPage /></MemoryRouter>)

    const nearLimit = await screen.findByText('60/64')
    expect(nearLimit.className).toContain('rose')
    expect(screen.getByText('3/64').className).not.toContain('rose')
    expect(screen.getByTitle(/no INSTANT version limit/)).toBeInTheDocument()

    fireEvent.click(screen.getByLabelText('Instant version filter'))
    fireEvent.click(await screen.findByRole('option', { name: 'Instant versions ≥ 58 (red)' }))
    expect(screen.getByText('t_near_limit')).toBeInTheDocument()
    expect(screen.queryByText('t_fresh')).not.toBeInTheDocument()
  })

  // The fragmentation colours tell a DBA which tables are worth an OPTIMIZE / pg_repack. A high ratio on a
  // small table is noise, so the colour needs both the ratio and at least 1 GiB to win back.
  it('objects page colours fragmentation only when the reclaimable space is large', async () => {
    const GiB = 1024 * 1024 * 1024
    const base: DBObjectSnapshot = {
      id: 1, snapshot_at: '2026-12-16T00:00:00Z', db_connection_id: 3, connection_name: 'demo-mysql', engine: 'mysql',
      database_name: 'app', schema_name: 'app', table_name: 't', row_count: 1, data_size_bytes: 4 * GiB, index_size_bytes: GiB,
    }
    mockedListDBObjectSnapshots.mockResolvedValue({
      items: [
        { ...base, id: 1, table_name: 't_red', fragmentation_bytes: 6 * GiB, fragmentation_ratio: 0.545 },
        { ...base, id: 2, table_name: 't_yellow', fragmentation_bytes: 2 * GiB, fragmentation_ratio: 0.31 },
        { ...base, id: 3, table_name: 't_small', fragmentation_bytes: 30 * 1024 * 1024, fragmentation_ratio: 0.62 },
        { ...base, id: 4, table_name: 't_healthy', fragmentation_bytes: 2 * GiB, fragmentation_ratio: 0.12 },
        { ...base, id: 5, table_name: 't_pg', engine: 'postgres', fragmentation_bytes: 3 * GiB, index_fragmentation_bytes: GiB, fragmentation_ratio: 0.6, table_fragmentation_ratio: 0.5, index_fragmentation_ratio: 0.9 },
        { ...base, id: 6, table_name: 't_unmeasured', fragmentation_bytes: null, fragmentation_ratio: null },
      ],
      total: 6,
      connection_options: [],
    })

    render(<MemoryRouter><DBMetadataObjectsPage /></MemoryRouter>)

    expect((await screen.findByText('54.5%')).className).toContain('rose')
    expect(screen.getByText('31%').className).toContain('amber')
    const small = screen.getByText('62%')
    expect(small.className).not.toContain('rose')
    expect(small.className).not.toContain('amber')
    expect(screen.getByText('12%').className).not.toContain('amber')
    // PostgreSQL shows the table and index parts of the estimate; an unmeasured table shows no number.
    const pg = screen.getByText('60%')
    expect(pg.className).toContain('rose')
    expect(pg.getAttribute('title')).toMatch(/Table 50%, indexes 90%/)
    expect(screen.getByTitle(/Not measured/)).toHaveTextContent('—')
    expect(screen.getByText('6.00 GB')).toBeInTheDocument()
  })

  // Tables that will run out of partitions must stand out and the detail must hand the DBA the fix SQL.
  it('partitions page lists tables needing action first with the fix SQL in the detail', async () => {
    const snapshot = (overrides: Partial<DBPartitionSnapshot>): DBPartitionSnapshot => ({
      id: 1, snapshot_at: '2026-11-04T00:00:00Z', db_connection_id: 3, connection_name: 'prod-mysql', database_name: 'app', table_name: 't',
      partition_method: 'RANGE', partition_expression: 'to_days(`created_at`)', partition_count: 2, key_column_auto_increment: false, partitions: [],
      assessment: { level: 'ok', kind: 'time', reasons: [], has_maxvalue: false, maxvalue_rows: 0, fix_notes: [] },
      ...overrides,
    })
    mockedListDBPartitionSnapshots.mockResolvedValue({
      items: [
        snapshot({
          id: 1,
          table_name: 't_order',
          partitions: [{ name: 'p202611', ordinal: 1, description: '740316', rows: 10 }],
          assessment: {
            level: 'critical', kind: 'time', reasons: ['bound_soon'], has_maxvalue: false, maxvalue_rows: 0,
            last_bound: '740316', last_bound_at: '2026-12-01T00:00:00Z', remaining_days: 26,
            fix_sql: "ALTER TABLE `app`.`t_order` ADD PARTITION (\n  PARTITION `p202612` VALUES LESS THAN (TO_DAYS('2027-01-01'))\n);",
            fix_notes: ['rename_to_convention', 'use_ddl_ticket'],
          },
        }),
        snapshot({ id: 2, table_name: 't_hash', partition_method: 'HASH', partition_expression: '`id`', assessment: { level: 'info', kind: 'not_range', reasons: [], has_maxvalue: false, maxvalue_rows: 0, fix_notes: [] } }),
      ],
      total: 2,
      alert_days: 30,
      suggest_count: 3,
    })

    render(<MemoryRouter><DBMetadataPartitionsPage /></MemoryRouter>)

    const criticalRow = (await screen.findByText('app.t_order')).closest('tr')!
    expect(criticalRow.className).toContain('rose')
    expect(screen.getByText(/1 partitioned table\(s\) need action/)).toBeInTheDocument()
    expect(screen.getByText('2026-12-01 (26 days left)')).toBeInTheDocument()

    fireEvent.click(criticalRow)
    expect(screen.getByText('The last partition has only 26 days left.')).toBeInTheDocument()
    expect(screen.getByText(/PARTITION `p202612` VALUES LESS THAN \(TO_DAYS\('2027-01-01'\)\)/)).toBeInTheDocument()
    // REORGANIZE goes to gh-ost / pt-osc by default; the hint must not say the tools cannot do it.
    expect(screen.getByText(/the platform hands it to gh-ost\/pt-osc by default/)).toBeInTheDocument()
  })

  // The inspection page is where a DBA sees a table running out; it has to say whether the platform already
  // looks after that table, and offer to set that up where it can.
  it('partitions page marks tables that have a policy and offers to set one up for the rest', async () => {
    authMock.permissions = ['partition_policies.read', 'partition_policies.manage']
    const snapshot = (id: number, table: string, kind: DBPartitionSnapshot['assessment']['kind']): DBPartitionSnapshot => ({
      id, snapshot_at: '2026-11-04T00:00:00Z', db_connection_id: 3, connection_name: 'prod-mysql', database_name: 'app', table_name: table,
      partition_method: 'RANGE', partition_expression: '`created_at`', partition_count: 2, key_column_auto_increment: false, partitions: [],
      assessment: { level: 'ok', kind, reasons: [], has_maxvalue: false, maxvalue_rows: 0, fix_notes: [] },
    })
    mockedListDBPartitionSnapshots.mockResolvedValue({ items: [snapshot(1, 'managed', 'time'), snapshot(2, 'unmanaged', 'time'), snapshot(3, 'by_region', 'not_range')], total: 3, connection_options: [], alert_days: 30, suggest_count: 3 } as never)
    vi.mocked(listPartitionPolicies).mockResolvedValue([{ id: 9, db_connection_id: 3, database_name: 'app', table_name: 'managed', enabled: true }] as never)

    render(<MemoryRouter><DBMetadataPartitionsPage /></MemoryRouter>)

    expect(await screen.findByRole('link', { name: 'Auto-maintained' })).toHaveAttribute('href', '/dba-tools/partition-policies?table=3%7Capp%7Cmanaged')
    const links = screen.getAllByRole('link', { name: 'Set up auto-maintenance' })
    // Not offered for the LIST table: the platform cannot maintain it.
    expect(links).toHaveLength(1)
    expect(links[0]).toHaveAttribute('href', '/dba-tools/partition-policies?table=3%7Capp%7Cunmanaged')
  })
})
