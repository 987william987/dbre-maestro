export type AuditLog = {
  id: number
  actor_id?: number | null
  actor_name: string
  action_type: string
  resource_type?: string | null
  resource_id?: number | null
  details?: unknown
  ip_address?: string | null
  created_at: string
  // Set when the connection this entry is about has been deleted; its name may be in use again.
  connection_deleted_at?: string | null
}
