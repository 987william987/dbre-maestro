import { describe, expect, it } from 'vitest'
import type { QueryAccessRule } from '@/modules/users/api'
import { activeFilterCount, filterAuthGroups, filterQueryAccessRules, filterResources, filterUsers, readFilter } from '@/modules/users/lib/filters'
import type { AuthGroupDetail } from '@/shared/types/authGroup'
import type { DBConnection, DBConnectionBindings } from '@/shared/types/dbConnection'
import type { UserSummary } from '@/shared/types/user'

const NO_USERS_FILTER = { q: '', status: '', group: '', connection: '', online: '' }

function user(overrides: Partial<UserSummary>): UserSummary {
  return { id: 1, username: 'u', email: 'u@example.com', lark_recipient: '', auth_groups: [], protected: false, is_active: true, created_at: '', updated_at: '', ...overrides } as UserSummary
}

function group(overrides: Partial<AuthGroupDetail>): AuthGroupDetail {
  return { name: 'g', label: 'G', description: '', system_defined: false, users: [], ...overrides } as AuthGroupDetail
}

describe('users page filters', () => {
  const groups = [group({ name: 'admin', label: 'Admin', all_permissions: true }), group({ name: 'developer', label: 'Developer', permissions: ['tickets.apply'], db_connection_ids: [7] })]
  const users = [
    user({ id: 1, username: 'alice', email: 'alice@corp.test', auth_groups: ['developer'] as UserSummary['auth_groups'], db_connection_ids: [7], online: true }),
    user({ id: 2, username: 'bob', email: 'bob@corp.test', auth_groups: ['developer'] as UserSummary['auth_groups'], db_connection_ids: [8], is_active: false }),
    user({ id: 3, username: 'root', email: 'root@corp.test', auth_groups: ['admin'] as UserSummary['auth_groups'] }),
  ]
  const names = (items: UserSummary[]) => items.map((item) => item.username)

  // An admin looking for "who is disabled" or "who can reach this database" must get exactly those people.
  it('finds users by name or email, status, group and online state', () => {
    expect(names(filterUsers(users, { ...NO_USERS_FILTER, q: 'ALI' }, groups))).toEqual(['alice'])
    expect(names(filterUsers(users, { ...NO_USERS_FILTER, q: 'bob@corp' }, groups))).toEqual(['bob'])
    expect(names(filterUsers(users, { ...NO_USERS_FILTER, status: 'disabled' }, groups))).toEqual(['bob'])
    expect(names(filterUsers(users, { ...NO_USERS_FILTER, group: 'admin' }, groups))).toEqual(['root'])
    expect(names(filterUsers(users, { ...NO_USERS_FILTER, online: 'online' }, groups))).toEqual(['alice'])
    expect(names(filterUsers(users, { ...NO_USERS_FILTER, status: 'active', group: 'developer' }, groups))).toEqual(['alice'])
    expect(filterUsers(users, NO_USERS_FILTER, groups)).toHaveLength(3)
  })

  // Leaving the all-permissions admin out of "who can reach connection 8" would hide the widest access there is.
  it('counts users with every permission as able to reach any connection', () => {
    expect(names(filterUsers(users, { ...NO_USERS_FILTER, connection: '8' }, groups))).toEqual(['bob', 'root'])
  })

  it('finds auth groups by name, a permission or a connection, including the all-permissions group', () => {
    const labels = (filter: Parameters<typeof filterAuthGroups>[1]) => filterAuthGroups(groups, filter).map((item) => item.label)
    expect(labels({ q: 'dev', permission: '', connection: '' })).toEqual(['Developer'])
    expect(labels({ q: '', permission: 'tickets.apply', connection: '' })).toEqual(['Admin', 'Developer'])
    expect(labels({ q: '', permission: 'users.write', connection: '' })).toEqual(['Admin'])
    expect(labels({ q: '', permission: '', connection: '9' })).toEqual(['Admin'])
  })

  it('finds resources by name, engine and whether a user holds them directly', () => {
    const connections = [{ id: 1, name: 'orders-mysql', db_type: 'mysql' }, { id: 2, name: 'events-pg', db_type: 'postgresql' }] as DBConnection[]
    const bindings = { 1: { db_connection_id: 1, direct_users: [{ id: 5, username: 'alice' }], effective_users: [], auth_groups: [] } } as unknown as Record<number, DBConnectionBindings>
    const found = (filter: Parameters<typeof filterResources>[1]) => filterResources(connections, filter, bindings).map((item) => item.name)
    expect(found({ q: 'orders', type: '', direct: '' })).toEqual(['orders-mysql'])
    expect(found({ q: '', type: 'postgres', direct: '' })).toEqual(['events-pg'])
    expect(found({ q: '', type: '', direct: 'held' })).toEqual(['orders-mysql'])
    expect(found({ q: '', type: '', direct: 'none' })).toEqual(['events-pg'])
  })

  it('finds query access rules by subject, effect, source, connection and whether they are still in force', () => {
    const now = new Date('2026-12-27T00:00:00Z').getTime()
    const rule = (overrides: Partial<QueryAccessRule>): QueryAccessRule => ({ id: 1, subject_type: 'user', subject_id: 1, effect: 'allow', connection_id: 7, database_pattern: '*', table_pattern: '*', granted_via: 'manual', created_at: '', updated_at: '', ...overrides }) as QueryAccessRule
    const rules = [
      rule({ id: 1, subject_id: 1 }),
      rule({ id: 2, subject_id: 2, effect: 'deny', granted_via: 'ticket', source_ticket_no: 'TK-1', expires_at: '2026-12-01T00:00:00Z' }),
      rule({ id: 3, subject_type: 'auth_group', subject_id: 9, connection_id: 8, revoked_at: '2026-12-20T00:00:00Z' }),
    ]
    const subject = (item: QueryAccessRule) => ({ 1: 'alice', 2: 'bob', 9: 'Developer' })[item.subject_id] ?? ''
    const none = { q: '', subjectType: '', effect: '', status: '', source: '', connection: '' }
    const ids = (filter: typeof none) => filterQueryAccessRules(rules, filter, subject, now).map((item) => item.id)
    expect(ids({ ...none, q: 'bob' })).toEqual([2])
    expect(ids({ ...none, q: 'tk-1' })).toEqual([2])
    expect(ids({ ...none, subjectType: 'auth_group' })).toEqual([3])
    expect(ids({ ...none, effect: 'deny' })).toEqual([2])
    expect(ids({ ...none, status: 'active' })).toEqual([1])
    expect(ids({ ...none, status: 'expired' })).toEqual([2])
    expect(ids({ ...none, status: 'revoked' })).toEqual([3])
    expect(ids({ ...none, source: 'ticket' })).toEqual([2])
    expect(ids({ ...none, connection: '8' })).toEqual([3])
  })

  it('reads a filter from the URL and counts how many conditions are set', () => {
    const filter = readFilter(new URLSearchParams('q=ali&status=disabled&other=1'), NO_USERS_FILTER)
    expect(filter).toEqual({ ...NO_USERS_FILTER, q: 'ali', status: 'disabled' })
    expect(activeFilterCount(filter)).toBe(2)
    expect(activeFilterCount(NO_USERS_FILTER)).toBe(0)
  })
})
