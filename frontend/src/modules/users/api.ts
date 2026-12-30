import { apiClient } from '@/shared/api/client'
import type { AccountSession } from '@/modules/account/api'
import type { DBConnection } from '@/shared/types/dbConnection'
import type { QueryAccessEffect } from '@/shared/types/ticket'
import type { UserDetail, UserSummary } from '@/shared/types/user'

type ListUsersResponse = {
  users: UserSummary[]
}

type CreateUserPayload = {
  username: string
  email: string
  lark_recipient?: string
  lark_recipient_type?: 'open_id' | 'union_id'
  lark_union_id?: string
  password: string
}

type CreateUserResponse = {
  id: number
  username: string
  email: string
  lark_recipient?: string
  lark_recipient_type?: 'open_id' | 'union_id'
  lark_union_id?: string
}

type PatchUserPayload = {
  username?: string
  email?: string
  lark_recipient?: string
  lark_recipient_type?: 'open_id' | 'union_id'
  lark_union_id?: string
  password?: string
  is_active?: boolean
  account_type?: 'user' | 'agent'
  agent_requester_mode?: 'observe' | 'enforce'
  auth_groups?: string[]
  direct_permissions?: string[]
  direct_db_connection_ids?: number[]
}

type UserDBConnectionsResponse = {
  connections: DBConnection[]
}

export type QueryAccessRule = {
  id: number
  subject_type: 'user' | 'auth_group'
  subject_id: number
  effect: QueryAccessEffect
  connection_id: number
  database_pattern: string
  table_pattern: string
  granted_via: string
  source_ticket_id?: number | null
  source_ticket_no?: string | null
  expires_at?: string | null
  revoked_at?: string | null
  revoked_by?: number | null
  created_by?: number | null
  updated_by?: number | null
  created_at: string
  updated_at: string
}

type QueryAccessRulesResponse = {
  rules: QueryAccessRule[]
}

export type CreateQueryAccessRulePayload = {
  subject_type: 'user' | 'auth_group'
  subject_id: number
  effect: QueryAccessEffect
  connection_id: number
  database_pattern: string
  table_pattern: string
  duration_minutes: number
}

export function listUsers() {
  return apiClient.get<ListUsersResponse>('/users').then((response): ListUsersResponse => ({
    ...response,
    users: Array.isArray(response.users)
      ? response.users.map((user) => ({
          ...user,
          lark_recipient: typeof user.lark_recipient === 'string' ? user.lark_recipient : '',
          lark_recipient_type: user.lark_recipient_type === 'union_id' ? 'union_id' : 'open_id',
          lark_union_id: typeof user.lark_union_id === 'string' ? user.lark_union_id : '',
          auth_groups: Array.isArray(user.auth_groups) ? user.auth_groups : [],
          permissions: Array.isArray(user.permissions) ? user.permissions : [],
          direct_permissions: Array.isArray(user.direct_permissions) ? user.direct_permissions : [],
          db_connection_ids: Array.isArray(user.db_connection_ids) ? user.db_connection_ids : [],
          online: user.online === true,
          last_login_at: typeof user.last_login_at === 'string' ? user.last_login_at : null,
        }))
      : [],
  }))
}

export function getUser(id: number) {
  return apiClient.get<UserDetail>(`/users/${id}`).then((user): UserDetail => ({
    ...user,
    lark_recipient: typeof user.lark_recipient === 'string' ? user.lark_recipient : '',
    lark_recipient_type: user.lark_recipient_type === 'union_id' ? 'union_id' : 'open_id',
    lark_union_id: typeof user.lark_union_id === 'string' ? user.lark_union_id : '',
    memberships: Array.isArray(user.memberships) ? user.memberships : [],
    permissions: Array.isArray(user.permissions) ? user.permissions : [],
    db_connection_ids: Array.isArray(user.db_connection_ids) ? user.db_connection_ids : [],
    direct_permissions: Array.isArray(user.direct_permissions) ? user.direct_permissions : [],
    direct_db_connection_ids: Array.isArray(user.direct_db_connection_ids) ? user.direct_db_connection_ids : [],
  }))
}

export function createUser(payload: CreateUserPayload) {
  return apiClient.post<CreateUserResponse>('/users', payload)
}

export function patchUser(id: number, payload: PatchUserPayload) {
  return apiClient.patch<CreateUserResponse>(`/users/${id}`, payload)
}

export function deleteUser(id: number) {
  return apiClient.delete<void>(`/users/${id}`)
}

export function listUserDBConnections() {
  return apiClient.get<UserDBConnectionsResponse>('/users/db-connections').then((response) => ({
    ...response,
    connections: Array.isArray(response.connections) ? response.connections : [],
  }))
}

export function listQueryAccessRules() {
  return apiClient.get<QueryAccessRulesResponse>('/users/query-access-rules').then((response) => ({
    ...response,
    rules: Array.isArray(response.rules) ? response.rules : [],
  }))
}

export function createQueryAccessRule(payload: CreateQueryAccessRulePayload) {
  return apiClient.post<QueryAccessRule>('/users/query-access-rules', payload)
}

export type QueryAccessBatchPayload = {
  subject_type: 'user' | 'auth_group'
  subject_ids: number[]
  effect: QueryAccessEffect
  duration_minutes: number
  /** One scope is a connection and database with the tables granted in it; no tables means all of them. */
  scopes: Array<{ connection_id: number; database_pattern: string; table_patterns: string[] }>
}

/** The same grant for several subjects and scopes at once: all rules or none. Rules already held are skipped. */
export function createQueryAccessRulesBatch(payload: QueryAccessBatchPayload) {
  return apiClient.post<{ created: QueryAccessRule[]; skipped: QueryAccessRule[] }>('/users/query-access-rules/batch', payload).then((response) => ({
    created: Array.isArray(response.created) ? response.created : [],
    skipped: Array.isArray(response.skipped) ? response.skipped : [],
  }))
}

export function updateQueryAccessRule(id: number, payload: CreateQueryAccessRulePayload) {
  return apiClient.put<QueryAccessRule>(`/users/query-access-rules/${id}`, payload)
}

export function revokeQueryAccessRule(id: number) {
  return apiClient.post<{ ok: boolean }>(`/users/query-access-rules/${id}/revoke`)
}

export function listUserSessions(id: number) {
  return apiClient.get<{ sessions: AccountSession[] }>(`/users/${id}/sessions`).then((response) => ({
    sessions: Array.isArray(response.sessions) ? response.sessions : [],
  }))
}

export function revokeUserSession(userId: number, sessionId: number) {
  return apiClient.delete<void>(`/users/${userId}/sessions/${sessionId}`)
}

export function revokeUserSessions(userId: number) {
  return apiClient.delete<void>(`/users/${userId}/sessions`)
}

export function resetUserMFA(userId: number) {
  return apiClient.post<void>(`/users/${userId}/mfa/reset`)
}
