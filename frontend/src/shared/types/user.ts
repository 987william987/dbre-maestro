import type { AuthGroup } from '@/shared/types/auth'

export type UserSummary = {
  id: number
  username: string
  email: string
  lark_recipient: string
  lark_recipient_type?: 'open_id' | 'union_id'
  lark_union_id?: string
  auth_groups: AuthGroup[]
  permissions?: string[]
  direct_permissions?: string[]
  db_connection_ids?: number[]
  protected: boolean
  is_active: boolean
  account_type?: AccountType
  agent_requester_mode?: AgentRequesterMode
  online?: boolean
  last_login_at?: string | null
  created_at: string
  updated_at: string
}

export type UserMembership = {
  id: number
  user_id: number
  auth_group: AuthGroup
  granted_by: number | null
  expires_at: string | null
  created_at: string
}

export type UserDetail = {
  id: number
  username: string
  email: string
  lark_recipient: string
  lark_recipient_type?: 'open_id' | 'union_id'
  lark_union_id?: string
  protected: boolean
  is_active: boolean
  account_type?: AccountType
  agent_requester_mode?: AgentRequesterMode
  created_at: string
  updated_at: string
  memberships: UserMembership[]
  permissions?: string[]
  db_connection_ids?: number[]
  direct_permissions?: string[]
  direct_db_connection_ids?: number[]
}

// An agent answers questions for other people; what it may read also depends on who asked.
export type AccountType = 'user' | 'agent'
// What an agent account does when the asker lacks access: report it next to the data, or refuse.
export type AgentRequesterMode = 'observe' | 'enforce'
