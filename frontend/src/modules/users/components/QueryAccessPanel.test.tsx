import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { QueryAccessPanel } from '@/modules/users/components/QueryAccessPanel'
import type { QueryAccessRule } from '@/modules/users/api'
import { DEFAULT_LOCALE, i18n } from '@/shared/i18n/i18n'

vi.mock('@/modules/sql-editor/api', () => ({ listMetadata: vi.fn() }))
vi.mock('@/modules/users/api', () => ({ createQueryAccessRulesBatch: vi.fn(), updateQueryAccessRule: vi.fn() }))

import { listMetadata } from '@/modules/sql-editor/api'
import { createQueryAccessRulesBatch, updateQueryAccessRule } from '@/modules/users/api'

const users = Array.from({ length: 70 }, (_, index) => ({ id: String(index + 1), label: `user${index + 1}` }))
const durations = [{ value: '1440', label: '1 day' }, { value: '10080', label: '1 week' }]
const connections = [{ label: 'MySQL', options: [{ value: '3', label: 'orders-prod' }, { value: '4', label: 'billing-prod' }] }]

function renderPanel(rule: QueryAccessRule | null = null, onSaved = vi.fn(), onClose = vi.fn()) {
  render(<QueryAccessPanel rule={rule} users={users} authGroups={[{ id: '9', label: 'DBA' }]} connectionOptions={connections} durationOptions={durations} initialDuration="1440" onClose={onClose} onSaved={onSaved} />)
  return { onSaved, onClose }
}

function pick(button: string, option: string) {
  fireEvent.click(screen.getByRole('button', { name: button }))
  fireEvent.click(screen.getByRole('option', { name: option }))
}

/** For options that are loaded from the connection first. */
async function pickLoaded(button: string, option: string) {
  await waitFor(() => expect(screen.getByRole('button', { name: button })).toBeEnabled())
  fireEvent.click(screen.getByRole('button', { name: button }))
  fireEvent.click(await screen.findByRole('option', { name: option }))
}

describe('QueryAccessPanel', () => {
  beforeEach(async () => {
    await i18n.changeLanguage(DEFAULT_LOCALE)
    vi.clearAllMocks()
    vi.mocked(listMetadata).mockImplementation((_connection, filter) => Promise.resolve({
      db_type: 'mysql', level: filter ? 'table' : 'database',
      items: filter ? ['orders', 'users', 'payments'].map((name) => ({ kind: 'table', name })) : [{ kind: 'database', name: 'app', database: 'app' }],
    } as never))
  })

  // Giving one person access to ten tables used to mean filling the form ten times. One save now makes a
  // rule for every subject, scope and table, and says how many before it does.
  it('creates one rule per subject, scope and table from a single save, and reports rules that already existed', async () => {
    vi.mocked(createQueryAccessRulesBatch).mockResolvedValue({ created: [{}, {}, {}, {}, {}] as never, skipped: [{}] as never })
    const { onSaved } = renderPanel()
    fireEvent.click(screen.getByRole('checkbox', { name: 'user1' }))
    fireEvent.click(screen.getByRole('checkbox', { name: 'user2' }))
    expect(screen.getByText('Pick at least one subject, and a connection for every scope.')).toBeInTheDocument()

    pick('Scope 1 DB Connection', 'orders-prod')
    await pickLoaded('Scope 1 Database', 'app')
    fireEvent.click(screen.getByRole('switch', { name: 'Scope 1 All tables' }))
    fireEvent.click(await screen.findByRole('checkbox', { name: 'orders' }))
    fireEvent.click(screen.getByRole('checkbox', { name: 'users' }))
    fireEvent.click(screen.getByRole('button', { name: 'Add another scope' }))
    pick('Scope 2 DB Connection', 'billing-prod')

    // 2 subjects x (2 tables + all of billing-prod) = 6.
    expect(screen.getByText('Saving creates 6 rules.')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Add Query Access' }))
    await waitFor(() => expect(createQueryAccessRulesBatch).toHaveBeenCalledWith({
      subject_type: 'user', subject_ids: [1, 2], effect: 'allow', duration_minutes: 1440,
      scopes: [{ connection_id: 3, database_pattern: 'app', table_patterns: ['orders', 'users'] }, { connection_id: 4, database_pattern: '*', table_patterns: ['*'] }],
    }))
    await waitFor(() => expect(onSaved).toHaveBeenCalledWith('5 rules created; 1 already existed and were left as they are'))
  })

  it('does not let a scope with named tables be saved with no table chosen', async () => {
    renderPanel()
    fireEvent.click(screen.getByRole('checkbox', { name: 'user1' }))
    pick('Scope 1 DB Connection', 'orders-prod')
    await pickLoaded('Scope 1 Database', 'app')
    expect(screen.getByRole('button', { name: 'Add Query Access' })).toBeEnabled()
    fireEvent.click(screen.getByRole('switch', { name: 'Scope 1 All tables' }))
    await screen.findByRole('checkbox', { name: 'orders' })
    expect(screen.getByRole('button', { name: 'Add Query Access' })).toBeDisabled()
  })

  // Subjects times scopes multiplies fast. Past the limit the panel says how many and what to do instead of
  // sending a request the server would refuse.
  it('stops at 200 rules per save and says how to get under it', () => {
    renderPanel()
    for (let index = 1; index <= 67; index += 1) fireEvent.click(screen.getByRole('checkbox', { name: `user${index}` }))
    pick('Scope 1 DB Connection', 'orders-prod')
    fireEvent.click(screen.getByRole('button', { name: 'Add another scope' }))
    pick('Scope 2 DB Connection', 'billing-prod')
    expect(screen.getByText('Saving creates 134 rules.')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Add another scope' }))
    pick('Scope 3 DB Connection', 'orders-prod')
    expect(screen.getByText(/This would create 201 rules; one save can create at most 200/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Add Query Access' })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: 'Remove scope 3' }))
    expect(screen.getByRole('button', { name: 'Add Query Access' })).toBeEnabled()
  })

  it('edits the one rule it was opened for', async () => {
    const rule = { id: 31, subject_type: 'user', subject_id: 2, effect: 'allow', connection_id: 3, database_pattern: 'app', table_pattern: 'orders', granted_via: 'manual' } as QueryAccessRule
    vi.mocked(updateQueryAccessRule).mockResolvedValue(rule)
    const { onSaved } = renderPanel(rule)
    expect(screen.getByRole('heading', { name: 'Edit Query Access Rule #31' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Add another scope' })).not.toBeInTheDocument()
    // Nothing changed yet.
    expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled()

    pick('Effect', 'Deny')
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(updateQueryAccessRule).toHaveBeenCalledWith(31, { subject_type: 'user', subject_id: 2, effect: 'deny', connection_id: 3, database_pattern: 'app', table_pattern: 'orders', duration_minutes: 1440 }))
    await waitFor(() => expect(onSaved).toHaveBeenCalledWith('Query access rule updated'))
    expect(createQueryAccessRulesBatch).not.toHaveBeenCalled()
  })
})
