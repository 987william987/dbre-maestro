import type { QueryAccessRule } from '@/modules/users/api'
import type { AuthGroupDetail } from '@/shared/types/authGroup'
import type { DBConnection, DBConnectionBindings } from '@/shared/types/dbConnection'
import type { UserSummary } from '@/shared/types/user'

// Filters of the four Users tabs. Each lives in the URL query (so a filtered view can be reloaded or shared)
// and is applied in the browser: the page already holds every row.

export type UsersFilter = { q: string; status: string; group: string; connection: string; online: string }
export type AuthGroupsFilter = { q: string; permission: string; connection: string }
export type ResourcesFilter = { q: string; type: string; direct: string }
export type QueryAccessFilter = { q: string; subjectType: string; effect: string; status: string; source: string; connection: string }

function matchesText(keyword: string, ...values: Array<string | undefined | null>) {
  const needle = keyword.trim().toLowerCase()
  return needle === '' || values.some((value) => (value ?? '').toLowerCase().includes(needle))
}

function hasAllAccess(user: UserSummary, authGroups: AuthGroupDetail[]) {
  return user.protected || user.auth_groups.some((name) => authGroups.some((group) => group.name === name && group.all_permissions))
}

export function filterUsers(users: UserSummary[], filter: UsersFilter, authGroups: AuthGroupDetail[]) {
  return users.filter((user) => {
    if (!matchesText(filter.q, user.username, user.email)) return false
    if (filter.status && (filter.status === 'active') !== user.is_active) return false
    if (filter.online && (filter.online === 'online') !== Boolean(user.online)) return false
    if (filter.group && !user.auth_groups.includes(filter.group as UserSummary['auth_groups'][number])) return false
    // A user with every permission reaches every connection, the same way the table shows "All DB Scope".
    if (filter.connection && !hasAllAccess(user, authGroups) && !(user.db_connection_ids ?? []).includes(Number(filter.connection))) return false
    return true
  })
}

export function filterAuthGroups(groups: AuthGroupDetail[], filter: AuthGroupsFilter) {
  return groups.filter((group) => {
    if (!matchesText(filter.q, group.label, group.name, group.description)) return false
    if (filter.permission && !group.all_permissions && !(group.permissions ?? []).includes(filter.permission)) return false
    if (filter.connection && !group.all_permissions && !(group.db_connection_ids ?? []).includes(Number(filter.connection))) return false
    return true
  })
}

export function normalizeDBType(dbType: string) {
  const value = dbType.trim().toLowerCase()
  return value === 'postgresql' ? 'postgres' : value
}

export function filterResources(connections: DBConnection[], filter: ResourcesFilter, bindings: Record<number, DBConnectionBindings>) {
  return connections.filter((connection) => {
    if (!matchesText(filter.q, connection.name)) return false
    if (filter.type && normalizeDBType(connection.db_type) !== filter.type) return false
    if (filter.direct) {
      const held = (bindings[connection.id]?.direct_users.length ?? 0) > 0
      if ((filter.direct === 'held') !== held) return false
    }
    return true
  })
}

export function queryAccessStatus(rule: QueryAccessRule, now = Date.now()) {
  if (rule.revoked_at) return 'revoked'
  if (rule.expires_at && new Date(rule.expires_at).getTime() <= now) return 'expired'
  return 'active'
}

export function filterQueryAccessRules(rules: QueryAccessRule[], filter: QueryAccessFilter, subjectName: (rule: QueryAccessRule) => string, now = Date.now()) {
  return rules.filter((rule) => {
    if (!matchesText(filter.q, subjectName(rule), rule.database_pattern, rule.table_pattern, rule.source_ticket_no)) return false
    if (filter.subjectType && rule.subject_type !== filter.subjectType) return false
    if (filter.effect && rule.effect !== filter.effect) return false
    if (filter.status && queryAccessStatus(rule, now) !== filter.status) return false
    if (filter.source && rule.granted_via !== filter.source) return false
    if (filter.connection && rule.connection_id !== Number(filter.connection)) return false
    return true
  })
}

/** Reads the filter keys from the URL query; a key that is absent is an empty (inactive) filter. */
export function readFilter<T extends Record<string, string>>(params: URLSearchParams, empty: T): T {
  const result = { ...empty }
  for (const key of Object.keys(empty) as Array<keyof T & string>) {
    result[key] = (params.get(key) ?? '') as T[keyof T & string]
  }
  return result
}

export function activeFilterCount(filter: Record<string, string>) {
  return Object.values(filter).filter((value) => value.trim() !== '').length
}
