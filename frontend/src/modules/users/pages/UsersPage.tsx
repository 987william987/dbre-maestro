import { useEffect, useMemo, useState } from 'react'
import type { FormEvent, ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import type { TFunction } from 'i18next'
import { Database, Info, KeyRound, Loader2, Plus, RefreshCw, Shield, Trash2, UserPlus, Users as UsersIcon, X } from 'lucide-react'
import { Link, useNavigate } from 'react-router-dom'
import { createAuthGroup, deleteAuthGroup, getAuthGroup, listAuthGroups, patchAuthGroup } from '@/modules/auth-groups/api'
import { getDBConnectionBindingsBatch } from '@/modules/db-connections/api'
import { listMetadata } from '@/modules/sql-editor/api'
import { createQueryAccessRule, createUser, deleteUser, getUser, listQueryAccessRules, listUserDBConnections, listUserSessions, listUsers, patchUser, resetUserMFA, revokeQueryAccessRule, revokeUserSession, revokeUserSessions, updateQueryAccessRule } from '@/modules/users/api'
import type { QueryAccessRule } from '@/modules/users/api'
import type { AccountSession } from '@/modules/account/api'
import { ApiError } from '@/shared/api/client'
import { useAuth } from '@/shared/auth/AuthContext'
import { i18n } from '@/shared/i18n/i18n'
import { formatDateTime } from '@/shared/lib/format'
import { useCachedQuery } from '@/shared/lib/useCachedQuery'
import type { AuthGroup, CurrentUser } from '@/shared/types/auth'
import type { AuthGroupDetail } from '@/shared/types/authGroup'
import type { DBConnection, DBConnectionBindings } from '@/shared/types/dbConnection'
import type { UserDetail, UserSummary } from '@/shared/types/user'
import type { QueryAccessEffect } from '@/shared/types/ticket'
import { ConfirmDialog } from '@/shared/ui/ConfirmDialog'
import { DropdownSelect } from '@/shared/ui/DropdownSelect'
import type { DropdownOptionGroup } from '@/shared/ui/DropdownSelect'
import { InlineAlert } from '@/shared/ui/InlineAlert'
import { LoadingBlock } from '@/shared/ui/LoadingBlock'
import { Pagination } from '@/shared/ui/Pagination'
import { PageTabs } from '@/shared/ui/PageTabs'
import { SearchInput } from '@/shared/ui/SearchInput'
import { useToast } from '@/shared/ui/ToastContext'
import {
  DataTable,
  DataTableBody,
  DataTableCell,
  DataTableHead,
  DataTableHeaderCell,
  DataTableRow,
  DataTableScroll,
  DataTableSurface,
  SortableDataTableHeaderCell,
} from '@/shared/ui/DataTable'
import type { DataTableSortDirection } from '@/shared/ui/DataTable'

type PermissionOption = {
  key: string
  module: string
  action: string
  label: string
  description: string
}

const PERMISSION_METADATA: PermissionOption[] = [
  { key: 'users.read', module: 'Users', action: 'Read', label: 'Users Read', description: 'View the Users and RBAC workspace.' },
  { key: 'users.write', module: 'Users', action: 'Write', label: 'Users Write', description: 'Manage users and auth groups.' },
  { key: 'audit_logs.read', module: 'Audit Logs', action: 'Read', label: 'Audit Logs Read', description: 'View the audit log page.' },
  { key: 'audit_logs.write', module: 'Audit Logs', action: 'Write', label: 'Audit Logs Write', description: 'Export audit log reports.' },
  { key: 'settings.read', module: 'Settings', action: 'Read', label: 'Settings Read', description: 'View the settings page.' },
  { key: 'settings.write', module: 'Settings', action: 'Write', label: 'Settings Write', description: 'Modify platform settings.' },
  { key: 'db_connections.read', module: 'DB Connections', action: 'Read', label: 'DB Connections Read', description: 'View the database connection list.' },
  { key: 'db_connections.write', module: 'DB Connections', action: 'Write', label: 'DB Connections Write', description: 'Create, update, and delete database connections.' },
  { key: 'db_connections.overview', module: 'DB Connections', action: 'Overview', label: 'DB Connection Overview', description: 'View connection endpoints, credentials, and test status.' },
  { key: 'db_connections.databases', module: 'DB Connections', action: 'Databases', label: 'DB Connection Databases', description: 'View database size and collation snapshots.' },
  { key: 'db_connections.accounts', module: 'DB Connections', action: 'Accounts', label: 'DB Connection Accounts', description: 'View database-native accounts, roles, and grants.' },
  { key: 'db_metadata.read', module: 'DB Metadata', action: 'Read', label: 'DB Metadata Read', description: 'View cloud inventory and database object snapshots.' },
  { key: 'masking_rules.read', module: 'Masking Rules', action: 'Read', label: 'Masking Rules Read', description: 'View masking rules and whitelist entries.' },
  { key: 'masking_rules.write', module: 'Masking Rules', action: 'Write', label: 'Masking Rules Write', description: 'Manage masking rules and whitelist entries.' },
  { key: 'sql_review.read', module: 'SQL Review', action: 'Read', label: 'SQL Review Read', description: 'View SQL review rules.' },
  { key: 'sql_review.write', module: 'SQL Review', action: 'Write', label: 'SQL Review Write', description: 'Manage SQL review rules.' },
  { key: 'tickets.read', module: 'Tickets', action: 'Read', label: 'Tickets Read', description: 'Enter the Tickets workspace and view tickets within the allowed visibility scope.' },
  { key: 'tickets.apply', module: 'Tickets', action: 'Apply', label: 'Tickets Apply', description: 'Create DDL, DML, Redis, and Query Access tickets.' },
  { key: 'tickets.review', module: 'Tickets', action: 'Review', label: 'Tickets Review', description: 'Review DDL, DML, Redis, and Query Access tickets when assigned by approval policy.' },
  { key: 'tickets.execute', module: 'Tickets', action: 'Execute', label: 'Tickets Execute', description: 'Execute approved DDL, DML, and Redis tickets.' },
  { key: 'sql_editor.read', module: 'SQL Editor', action: 'Read', label: 'SQL Editor Read', description: 'Enter the SQL Editor workspace.' },
  { key: 'sql_editor.query', module: 'SQL Editor', action: 'Query', label: 'SQL Editor Query', description: 'Run queries and browse database objects in SQL Editor.' },
  { key: 'sql_editor.admin', module: 'SQL Editor', action: 'Admin', label: 'SQL Editor Admin Mode', description: 'Execute direct commands with readwrite database credentials.' },
  { key: 'sql_editor.export', module: 'SQL Editor', action: 'Export', label: 'SQL Editor Export', description: 'Export the current query result.' },
  { key: 'sql_editor.export_review', module: 'SQL Editor', action: 'Export Review', label: 'Export Review', description: 'Review SQL export requests.' },
  { key: 'sql_editor.sensitive_apply', module: 'SQL Editor', action: 'Sensitive Apply', label: 'Sensitive Apply', description: 'Request temporary sensitive data access.' },
  { key: 'sql_editor.sensitive_review', module: 'SQL Editor', action: 'Sensitive Review', label: 'Sensitive Review', description: 'Review or revoke sensitive data access requests.' },
  { key: 'sql_editor.sensitive_execute', module: 'SQL Editor', action: 'Sensitive Execute', label: 'Sensitive Execute', description: 'Execute sensitive data access requests.' },
  { key: 'scheduled_sql_reports.read', module: 'Scheduled SQL Reports', action: 'Read', label: 'Scheduled Reports Read', description: 'Enter Scheduled SQL Reports and view report definitions and run history.' },
  { key: 'scheduled_sql_reports.write', module: 'Scheduled SQL Reports', action: 'Write', label: 'Scheduled Reports Write', description: 'Create, update, enable, disable, and delete scheduled SQL reports.' },
  { key: 'binlog_exports.read', module: 'Binlog Export', action: 'Read', label: 'Binlog Export Read', description: 'Enter Binlog Export and view export jobs.' },
  { key: 'binlog_exports.execute', module: 'Binlog Export', action: 'Execute', label: 'Binlog Export Execute', description: 'Create and cancel binlog export jobs.' },
  { key: 'db_sessions.read', module: 'Session Management', action: 'Read', label: 'Session Management Read', description: 'View live database sessions.' },
  { key: 'db_sessions.kill', module: 'Session Management', action: 'Kill', label: 'Session Kill', description: 'Kill or cancel database sessions.' },
  { key: 'db_sessions.loop_kill', module: 'Session Management', action: 'Loop Kill', label: 'Session Loop Kill', description: 'Run repeated kill jobs for matching sessions.' },
  { key: 'table_schemas.read', module: 'Table Schemas', action: 'Read', label: 'Table Schemas Read', description: 'View and compare table schemas.' },
  { key: 'table_schemas.sync', module: 'Table Schemas', action: 'Sync', label: 'Table Schemas Sync', description: 'Create missing tables on a target database.' },
  { key: 'data_archive.read', module: 'Data Archive', action: 'Read', label: 'Data Archive Read', description: 'View archive tasks and run history.' },
  { key: 'data_archive.execute', module: 'Data Archive', action: 'Execute', label: 'Data Archive Execute', description: 'Create, run, stop, and delete archive tasks.' },
  { key: 'slow_query.read', module: 'Slow Queries', action: 'Read', label: 'Slow Queries Read', description: 'View slow query patterns and trends.' },
  { key: 'slow_query.write', module: 'Slow Queries', action: 'Write', label: 'Slow Queries Write', description: 'Change slow query governance status, owner and ticket.' },
  { key: 'global.sensitive', module: 'Global', action: 'Sensitive', label: 'Global Sensitive', description: 'Bypass masking rules permanently to view sensitive data.' },
]
const PAGE_SIZE = 20
const SESSION_PAGE_SIZE = 5

const PERMISSION_INDEX = new Map(PERMISSION_METADATA.map((item) => [item.key, item] as const))
const PERMISSION_MODULE_KEYS: Record<string, string> = {
  Users: 'users', 'Audit Logs': 'auditLogs', Settings: 'settings', 'DB Connections': 'dbConnections',
  'DB Metadata': 'dbMetadata', 'Masking Rules': 'maskingRules', 'SQL Review': 'sqlReview', Tickets: 'tickets',
  'SQL Editor': 'sqlEditor', 'Scheduled SQL Reports': 'scheduledReports', 'Binlog Export': 'binlogExport',
  'Session Management': 'sessionManagement', 'Table Schemas': 'tableSchemas', 'Data Archive': 'dataArchive', 'Slow Queries': 'slowQueries', Global: 'global', Other: 'other',
}
const PERMISSION_ACTION_KEYS: Record<string, string> = {
  Read: 'read', Write: 'write', Overview: 'overview', Databases: 'databases', Accounts: 'accounts', Apply: 'apply',
  Review: 'review', Execute: 'execute', Query: 'query', Admin: 'admin', Export: 'export', 'Export Review': 'exportReview',
  'Sensitive Apply': 'sensitiveApply', 'Sensitive Review': 'sensitiveReview', 'Sensitive Execute': 'sensitiveExecute',
  Sensitive: 'sensitive', Kill: 'kill', 'Loop Kill': 'loopKill', Sync: 'sync', Custom: 'custom',
}

type ViewMode = 'users' | 'auth-groups' | 'resources' | 'query-access'
type UsersSortKey = 'username' | 'status' | 'online' | 'lastLogin' | 'created' | 'updated'
type AuthGroupsSortKey = 'authGroup' | 'created' | 'updated'
type ResourcesSortKey = 'resource' | 'type'
type QueryAccessSortKey = 'subject' | 'subjectType' | 'effect' | 'expires' | 'status'

type DrawerState =
  | { mode: 'create-user' }
  | { mode: 'edit-user'; userId: number }
  | { mode: 'create-auth-group' }
  | { mode: 'edit-auth-group'; authGroupKey: AuthGroup }
  | null

type UserDraft = {
  username: string
  email: string
  larkRecipient: string
  larkRecipientType: 'open_id' | 'union_id'
  larkUnionID: string
  password: string
  isActive: boolean
  authGroups: AuthGroup[]
  directPermissions: string[]
  directDBConnectionIDs: number[]
  pendingDelete: boolean
}

type AuthGroupDraft = {
  name: string
  description: string
  userIDs: number[]
  permissions: string[]
  dbConnectionIDs: number[]
  pendingDelete: boolean
}

type ConfirmState =
  | {
      kind: 'create-user' | 'update-user' | 'delete-user' | 'create-auth-group' | 'update-auth-group' | 'delete-auth-group'
      title: string
      lines: string[]
      confirmLabel: string
      tone?: 'default' | 'danger'
    }
  | null

const EMPTY_USER_DRAFT: UserDraft = {
  username: '',
  email: '',
  larkRecipient: '',
  larkRecipientType: 'open_id',
  larkUnionID: '',
  password: '',
  isActive: true,
  authGroups: [],
  directPermissions: [],
  directDBConnectionIDs: [],
  pendingDelete: false,
}

const EMPTY_AUTH_GROUP_DRAFT: AuthGroupDraft = {
  name: '',
  description: '',
  userIDs: [],
  permissions: [],
  dbConnectionIDs: [],
  pendingDelete: false,
}

const QUERY_ACCESS_DURATION_OPTIONS = [
  { value: String(24 * 60), label: '1 day' },
  { value: String(7 * 24 * 60), label: '1 week' },
  { value: String(30 * 24 * 60), label: '1 month' },
  { value: String(365 * 24 * 60), label: '1 year' },
  { value: String(3 * 365 * 24 * 60), label: '3 years' },
]

const LARK_RECIPIENT_TYPE_OPTIONS = [
  { value: 'open_id', label: 'Open ID' },
  { value: 'union_id', label: 'Union ID' },
]

type QueryAccessRuleDraft = {
  subjectType: 'user' | 'auth_group'
  subjectID: string
  effect: QueryAccessEffect
  connectionID: string
  databasePattern: string
  tablePattern: string
  durationMinutes: string
}

const EMPTY_QUERY_ACCESS_RULE_DRAFT: QueryAccessRuleDraft = {
  subjectType: 'user',
  subjectID: '',
  effect: 'allow',
  connectionID: '',
  databasePattern: '*',
  tablePattern: '*',
  durationMinutes: String(24 * 60),
}

function formatConnectionGroupLabel(dbType: string) {
  switch (dbType) {
    case 'mysql':
      return 'MySQL'
    case 'postgres':
      return 'PgSQL'
    case 'redis':
      return 'Redis'
    default:
      return dbType.toUpperCase()
  }
}

function getConnectionGroupOrder(dbType: string) {
  switch (dbType) {
    case 'mysql':
      return 1
    case 'postgres':
      return 2
    case 'redis':
      return 3
    default:
      return 99
  }
}

function groupConnectionOptions(connections: DBConnection[]): DropdownOptionGroup[] {
  const groups = new Map<string, DBConnection[]>()
  connections.forEach((connection) => {
    groups.set(connection.db_type, [...(groups.get(connection.db_type) ?? []), connection])
  })

  return Array.from(groups.entries())
    .sort(([leftType], [rightType]) => {
      const orderDiff = getConnectionGroupOrder(leftType) - getConnectionGroupOrder(rightType)
      return orderDiff || formatConnectionGroupLabel(leftType).localeCompare(formatConnectionGroupLabel(rightType))
    })
    .map(([dbType, groupConnections]) => ({
      label: formatConnectionGroupLabel(dbType),
      options: [...groupConnections]
        .sort((left, right) => left.name.localeCompare(right.name))
        .map((connection) => ({
          value: String(connection.id),
          label: getConnectionLabel(connection.id, connections),
        })),
    }))
}

function minutesUntil(value?: string | null) {
  if (!value) {
    return String(24 * 60)
  }
  const minutes = Math.ceil((new Date(value).getTime() - Date.now()) / 60000)
  return String(Math.max(1, minutes))
}

type UsersWorkspace = {
  users: UserSummary[]
  authGroups: AuthGroupDetail[]
  connections: DBConnection[]
  connectionBindings: Record<number, DBConnectionBindings>
  queryAccessRules: QueryAccessRule[]
}

const EMPTY_WORKSPACE: UsersWorkspace = { users: [], authGroups: [], connections: [], connectionBindings: {}, queryAccessRules: [] }

// None of these depends on another's result, so they go out together. The
// auth group list already carries each group's members.
async function loadUsersWorkspace(): Promise<UsersWorkspace> {
  const [usersResponse, connectionsResponse, authGroupsResponse, queryAccessRulesResponse, bindingsResponse] = await Promise.all([
    listUsers(),
    listUserDBConnections(),
    listAuthGroups(),
    listQueryAccessRules(),
    getDBConnectionBindingsBatch(),
  ])
  return {
    users: usersResponse.users,
    connections: connectionsResponse.connections,
    authGroups: authGroupsResponse.auth_groups.map((group) => ({ ...group, users: group.users ?? [] })),
    queryAccessRules: queryAccessRulesResponse.rules,
    connectionBindings: Object.fromEntries(bindingsResponse.bindings.map((bindings) => [bindings.db_connection_id, bindings])),
  }
}

export function UsersPage({ initialView = 'users' }: { initialView?: ViewMode }) {
  const { t } = useTranslation()
  const { user: currentUser } = useAuth()
  const canWrite = currentUser?.permissions.includes('users.write') ?? false
  const { pushToast } = useToast()
  const navigate = useNavigate()
  const [viewMode, setViewMode] = useState<ViewMode>(initialView)
  const [usersOffset, setUsersOffset] = useState(0)
  const [authGroupsOffset, setAuthGroupsOffset] = useState(0)
  const [resourcesOffset, setResourcesOffset] = useState(0)
  const [usersSortState, setUsersSortState] = useState<{ key: UsersSortKey; direction: DataTableSortDirection }>({ key: 'username', direction: 'asc' })
  const [authGroupsSortState, setAuthGroupsSortState] = useState<{ key: AuthGroupsSortKey; direction: DataTableSortDirection }>({ key: 'authGroup', direction: 'asc' })
  const [resourcesSortState, setResourcesSortState] = useState<{ key: ResourcesSortKey; direction: DataTableSortDirection }>({ key: 'resource', direction: 'asc' })
  const [queryAccessSortState, setQueryAccessSortState] = useState<{ key: QueryAccessSortKey; direction: DataTableSortDirection }>({ key: 'expires', direction: 'asc' })
  // Everything the page lists comes from one cached load: returning to the
  // page shows the previous content at once and refreshes it in the background.
  const workspace = useCachedQuery('users:workspace', loadUsersWorkspace)
  const users = workspace.data?.users ?? EMPTY_WORKSPACE.users
  const authGroups = workspace.data?.authGroups ?? EMPTY_WORKSPACE.authGroups
  const connections = workspace.data?.connections ?? EMPTY_WORKSPACE.connections
  const connectionBindings = workspace.data?.connectionBindings ?? EMPTY_WORKSPACE.connectionBindings
  const queryAccessRules = workspace.data?.queryAccessRules ?? EMPTY_WORKSPACE.queryAccessRules
  const loading = !workspace.loaded
  const loadErrorMessage = workspace.error
    ? (workspace.error instanceof ApiError ? workspace.error.message : i18n.t('usersPage.errors.loadWorkspace'))
    : ''
  // Every create, edit and delete on this page ends by reloading the workspace,
  // which also refreshes what is remembered for the next visit.
  const reloadAll = workspace.reload
  const [queryAccessOffset, setQueryAccessOffset] = useState(0)
  const [queryAccessRuleDraft, setQueryAccessRuleDraft] = useState<QueryAccessRuleDraft>(EMPTY_QUERY_ACCESS_RULE_DRAFT)
  const [editingQueryAccessRuleID, setEditingQueryAccessRuleID] = useState<number | null>(null)
  const [queryAccessDatabases, setQueryAccessDatabases] = useState<string[]>([])
  const [queryAccessTables, setQueryAccessTables] = useState<string[]>([])
  const [queryAccessMetadataLoading, setQueryAccessMetadataLoading] = useState(false)
  const [savingQueryAccessRule, setSavingQueryAccessRule] = useState(false)
  // Errors from actions; a failed load is reported through loadErrorMessage.
  const [error, setError] = useState('')
  const [drawerState, setDrawerState] = useState<DrawerState>(null)
  const [drawerLoading, setDrawerLoading] = useState(false)
  const [drawerError, setDrawerError] = useState('')
  const [saving, setSaving] = useState(false)
  const [selectedUser, setSelectedUser] = useState<UserDetail | null>(null)
  const [selectedUserSessions, setSelectedUserSessions] = useState<AccountSession[]>([])
  const [selectedUserSessionsOffset, setSelectedUserSessionsOffset] = useState(0)
  const [sessionsLoading, setSessionsLoading] = useState(false)
  const [sessionsActing, setSessionsActing] = useState<number | 'all' | null>(null)
  const [mfaResetting, setMFAResetting] = useState(false)
  const [selectedAuthGroup, setSelectedAuthGroup] = useState<AuthGroupDetail | null>(null)
  const [userDraft, setUserDraft] = useState<UserDraft>(EMPTY_USER_DRAFT)
  const [authGroupDraft, setAuthGroupDraft] = useState<AuthGroupDraft>(EMPTY_AUTH_GROUP_DRAFT)
  const [pendingUserAuthGroup, setPendingUserAuthGroup] = useState<AuthGroup>('')
  const [pendingAuthGroupUserID, setPendingAuthGroupUserID] = useState('')
  const [userPermissionSearch, setUserPermissionSearch] = useState('')
  const [userDBScopeSearch, setUserDBScopeSearch] = useState('')
  const [authGroupPermissionSearch, setAuthGroupPermissionSearch] = useState('')
  const [authGroupDBScopeSearch, setAuthGroupDBScopeSearch] = useState('')
  const [confirmState, setConfirmState] = useState<ConfirmState>(null)

  useEffect(() => {
    setViewMode(initialView)
  }, [initialView])

  useEffect(() => {
    const connectionID = Number(queryAccessRuleDraft.connectionID)
    if (!connectionID) {
      setQueryAccessDatabases([])
      setQueryAccessTables([])
      return
    }
    let active = true
    setQueryAccessMetadataLoading(true)
    listMetadata(connectionID)
      .then((response) => {
        if (!active) {
          return
        }
        const databases = response.items
          .filter((item) => item.kind === 'database' || item.kind === 'schema' || item.kind === 'redis_db')
          .map((item) => item.database || item.schema || item.name)
          .filter((name, index, values) => name.trim() !== '' && values.indexOf(name) === index)
        setQueryAccessDatabases(databases)
      })
      .catch(() => {
        if (active) {
          setQueryAccessDatabases([])
        }
      })
      .finally(() => {
        if (active) {
          setQueryAccessMetadataLoading(false)
        }
      })
    return () => {
      active = false
    }
  }, [queryAccessRuleDraft.connectionID])

  useEffect(() => {
    const connectionID = Number(queryAccessRuleDraft.connectionID)
    const database = queryAccessRuleDraft.databasePattern.trim()
    if (!connectionID || database === '' || database === '*') {
      setQueryAccessTables([])
      return
    }
    let active = true
    setQueryAccessMetadataLoading(true)
    listMetadata(connectionID, { database })
      .then((response) => {
        if (!active) {
          return
        }
        const tables = response.items
          .filter((item) => item.kind === 'table')
          .map((item) => item.name)
          .filter((name, index, values) => name.trim() !== '' && values.indexOf(name) === index)
        setQueryAccessTables(tables)
      })
      .catch(() => {
        if (active) {
          setQueryAccessTables([])
        }
      })
      .finally(() => {
        if (active) {
          setQueryAccessMetadataLoading(false)
        }
      })
    return () => {
      active = false
    }
  }, [queryAccessRuleDraft.connectionID, queryAccessRuleDraft.databasePattern])

  const authGroupLabelMap = useMemo(() => {
    return new Map(authGroups.map((group) => [group.name, group.label] as const))
  }, [authGroups])

  const selectedUserIsProtected = selectedUser?.protected === true
  const selectedAuthGroupIsProtected = selectedAuthGroup?.protected === true
  const currentUserCanManageProtectedAccess = canManageProtectedAccess(currentUser)
  const selectedUserSecurityLocked = selectedUserIsProtected && !currentUserCanManageProtectedAccess
  const selectedAuthGroupSecurityLocked = selectedAuthGroupIsProtected && !currentUserCanManageProtectedAccess
  const userDrawerReadOnly = !canWrite || selectedUserSecurityLocked
  const authGroupDrawerReadOnly = !canWrite || selectedAuthGroupSecurityLocked
  const protectedAuthGroupNames = useMemo(() => new Set(authGroups.filter((group) => group.protected === true).map((group) => group.name)), [authGroups])
  const authGroupOptions = authGroups.map((group) => group.name)

  const availableUserPermissions = useMemo(
    () => filterPermissionCatalog(userPermissionSearch, userDraft.directPermissions, t),
    [t, userPermissionSearch, userDraft.directPermissions],
  )
  const availableAuthGroupPermissions = useMemo(
    () => filterPermissionCatalog(authGroupPermissionSearch, authGroupDraft.permissions, t),
    [authGroupPermissionSearch, authGroupDraft.permissions, t],
  )
  const availableUserConnections = useMemo(
    () => filterConnections(connections, userDBScopeSearch, userDraft.directDBConnectionIDs),
    [connections, userDBScopeSearch, userDraft.directDBConnectionIDs],
  )
  const availableAuthGroupConnections = useMemo(
    () => filterConnections(connections, authGroupDBScopeSearch, authGroupDraft.dbConnectionIDs),
    [connections, authGroupDBScopeSearch, authGroupDraft.dbConnectionIDs],
  )

  function closeDrawer() {
    setDrawerState(null)
    setDrawerLoading(false)
    setDrawerError('')
    setSaving(false)
    setSelectedUser(null)
    setSelectedUserSessions([])
    setSelectedUserSessionsOffset(0)
    setSessionsLoading(false)
    setSessionsActing(null)
    setMFAResetting(false)
    setSelectedAuthGroup(null)
    setUserDraft(EMPTY_USER_DRAFT)
    setAuthGroupDraft(EMPTY_AUTH_GROUP_DRAFT)
    setPendingUserAuthGroup('')
    setPendingAuthGroupUserID('')
    setUserPermissionSearch('')
    setUserDBScopeSearch('')
    setAuthGroupPermissionSearch('')
    setAuthGroupDBScopeSearch('')
    setConfirmState(null)
  }

  function openCreateUserDrawer() {
    setDrawerState({ mode: 'create-user' })
    setDrawerError('')
    setSelectedUser(null)
    setSelectedUserSessions([])
    setSelectedUserSessionsOffset(0)
    setSelectedAuthGroup(null)
    setConfirmState(null)
    setUserDraft(EMPTY_USER_DRAFT)
    setPendingUserAuthGroup(authGroupOptions[0] ?? '')
  }

  async function openEditUserDrawer(userId: number) {
    setDrawerState({ mode: 'edit-user', userId })
    setDrawerLoading(true)
    setDrawerError('')
    setConfirmState(null)
    setSelectedUser(null)
    setSelectedUserSessions([])
    setSelectedAuthGroup(null)
    try {
      const [detail, sessionsResponse] = await Promise.all([getUser(userId), listUserSessions(userId)])
      setSelectedUser(detail)
      setSelectedUserSessions(sessionsResponse.sessions)
      setSelectedUserSessionsOffset(0)
      setUserDraft({
        username: detail.username,
        email: detail.email,
        larkRecipient: detail.lark_recipient,
        larkRecipientType: detail.lark_recipient_type === 'union_id' ? 'union_id' : 'open_id',
        larkUnionID: detail.lark_union_id ?? '',
        password: '',
        isActive: detail.is_active,
        authGroups: detail.memberships.map((membership) => membership.auth_group),
        directPermissions: detail.direct_permissions ?? [],
        directDBConnectionIDs: detail.direct_db_connection_ids ?? [],
        pendingDelete: false,
      })
      setPendingUserAuthGroup(authGroupOptions.find((group) => !detail.memberships.some((membership) => membership.auth_group === group)) ?? authGroupOptions[0] ?? '')
    } catch (loadError) {
      setDrawerError(loadError instanceof ApiError ? loadError.message : t('usersPage.errors.loadUser'))
    } finally {
      setDrawerLoading(false)
    }
  }

  async function refreshSelectedUserSessions(userId: number) {
    setSessionsLoading(true)
    setDrawerError('')
    try {
      const response = await listUserSessions(userId)
      setSelectedUserSessions(response.sessions)
      setSelectedUserSessionsOffset((current) => Math.min(current, Math.max(0, Math.floor(Math.max(response.sessions.length - 1, 0) / SESSION_PAGE_SIZE) * SESSION_PAGE_SIZE)))
    } catch (loadError) {
      setDrawerError(loadError instanceof ApiError ? loadError.message : t('usersPage.sessions.loadError'))
    } finally {
      setSessionsLoading(false)
    }
  }

  async function handleRevokeUserSession(sessionID: number) {
    if (drawerState?.mode !== 'edit-user') {
      return
    }
    setSessionsActing(sessionID)
    setDrawerError('')
    try {
      await revokeUserSession(drawerState.userId, sessionID)
      await refreshSelectedUserSessions(drawerState.userId)
      pushToast(t('usersPage.sessions.revokedMessage'), 'success')
    } catch (revokeError) {
      setDrawerError(revokeError instanceof ApiError ? revokeError.message : t('usersPage.sessions.revokeError'))
    } finally {
      setSessionsActing(null)
    }
  }

  async function handleRevokeUserSessions() {
    if (drawerState?.mode !== 'edit-user') {
      return
    }
    setSessionsActing('all')
    setDrawerError('')
    try {
      await revokeUserSessions(drawerState.userId)
      await refreshSelectedUserSessions(drawerState.userId)
      pushToast(t('usersPage.sessions.allRevoked'), 'success')
    } catch (revokeError) {
      setDrawerError(revokeError instanceof ApiError ? revokeError.message : t('usersPage.sessions.revokeAllError'))
    } finally {
      setSessionsActing(null)
    }
  }

  async function handleResetUserMFA() {
    if (drawerState?.mode !== 'edit-user') {
      return
    }
    setMFAResetting(true)
    setDrawerError('')
    try {
      await resetUserMFA(drawerState.userId)
      await refreshSelectedUserSessions(drawerState.userId)
      pushToast(t('usersPage.controls.resetMFASuccess'), 'success')
    } catch (resetError) {
      setDrawerError(resetError instanceof ApiError ? resetError.message : t('usersPage.controls.resetMFAError'))
    } finally {
      setMFAResetting(false)
    }
  }

  function openCreateAuthGroupDrawer() {
    setDrawerState({ mode: 'create-auth-group' })
    setDrawerError('')
    setSelectedUser(null)
    setSelectedAuthGroup(null)
    setConfirmState(null)
    setAuthGroupDraft(EMPTY_AUTH_GROUP_DRAFT)
    setPendingAuthGroupUserID('')
  }

  async function openEditAuthGroupDrawer(authGroupKey: AuthGroup) {
    setDrawerState({ mode: 'edit-auth-group', authGroupKey })
    setDrawerLoading(true)
    setDrawerError('')
    setConfirmState(null)
    setSelectedUser(null)
    setSelectedAuthGroup(null)
    try {
      const detail = await getAuthGroup(authGroupKey)
      setSelectedAuthGroup(detail)
      setAuthGroupDraft({
        name: detail.label,
        description: detail.description,
        userIDs: detail.users.map((user) => user.id),
        permissions: detail.permissions ?? [],
        dbConnectionIDs: detail.db_connection_ids ?? [],
        pendingDelete: false,
      })
      setPendingAuthGroupUserID('')
    } catch (loadError) {
      setDrawerError(loadError instanceof ApiError ? loadError.message : 'Failed to load auth group details.')
    } finally {
      setDrawerLoading(false)
    }
  }

  function handleSaveUser(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!drawerState || !canWrite) {
      return
    }

    if (drawerState.mode === 'create-user') {
      const createSummary = [
        t('usersPage.confirm.username', { value: userDraft.username }),
        t('usersPage.confirm.email', { value: userDraft.email }),
        t('usersPage.confirm.larkOpenID', { value: userDraft.larkRecipient || t('usersPage.notSet') }),
        t('usersPage.confirm.larkRecipientType', { value: formatLarkRecipientType(userDraft.larkRecipientType) }),
        t('usersPage.confirm.larkUnionID', { value: userDraft.larkUnionID || t('usersPage.notSet') }),
        t('usersPage.confirm.authGroups', { value: formatAuthGroupList(userDraft.authGroups, authGroupLabelMap) }),
        t('usersPage.confirm.directPermissions', { value: formatPermissionList(userDraft.directPermissions, t) }),
        t('usersPage.confirm.directDBScope', { value: formatConnectionIDs(userDraft.directDBConnectionIDs, connections) }),
      ]
      setConfirmState({
        kind: 'create-user',
        title: t('usersPage.confirm.createTitle'),
        lines: createSummary,
        confirmLabel: t('usersPage.actions.createUser'),
      })
      return
    }

    if (drawerState.mode !== 'edit-user' || !selectedUser) {
      return
    }

    const changeSummary = summarizeUserChanges(selectedUser, userDraft, authGroupLabelMap, connections, t)
    if (changeSummary.length === 0) {
      pushToast(t('usersPage.messages.noChanges'), 'success')
      return
    }
    setConfirmState({
      kind: userDraft.pendingDelete ? 'delete-user' : 'update-user',
      title: userDraft.pendingDelete ? t('usersPage.confirm.deleteTitle') : t('usersPage.confirm.saveTitle'),
      lines: changeSummary,
      confirmLabel: userDraft.pendingDelete ? t('usersPage.actions.deleteUser') : t('usersPage.actions.saveChanges'),
      tone: userDraft.pendingDelete ? 'danger' : 'default',
    })
  }

  function handleSaveAuthGroup(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!drawerState || !canWrite) {
      return
    }

    if (drawerState.mode === 'create-auth-group') {
      const createSummary = [
        `${t('usersPage.access.name')}: ${authGroupDraft.name}`,
        `${t('usersPage.access.description')}: ${authGroupDraft.description || t('usersPage.notSet')}`,
        `${t('usersPage.access.boundUsers')}: ${formatUserIDs(authGroupDraft.userIDs, users)}`,
        `${t('usersPage.access.permissions')}: ${formatPermissionList(authGroupDraft.permissions, t)}`,
        `${t('usersPage.access.dbScope')}: ${formatConnectionIDs(authGroupDraft.dbConnectionIDs, connections)}`,
      ]
      setConfirmState({
        kind: 'create-auth-group',
        title: t('usersPage.access.confirmCreate'),
        lines: createSummary,
        confirmLabel: t('usersPage.access.createAuthGroup'),
      })
      return
    }

    if (drawerState.mode !== 'edit-auth-group' || !selectedAuthGroup) {
      return
    }

    const changeSummary = summarizeAuthGroupChanges(selectedAuthGroup, authGroupDraft, users, connections, t)
    if (changeSummary.length === 0) {
      pushToast(t('usersPage.messages.noChanges'), 'success')
      return
    }
    setConfirmState({
      kind: authGroupDraft.pendingDelete ? 'delete-auth-group' : 'update-auth-group',
      title: authGroupDraft.pendingDelete ? t('usersPage.access.confirmDelete') : t('usersPage.access.confirmSave'),
      lines: changeSummary,
      confirmLabel: authGroupDraft.pendingDelete ? t('usersPage.access.deleteAuthGroup') : t('usersPage.actions.saveChanges'),
      tone: authGroupDraft.pendingDelete ? 'danger' : 'default',
    })
  }

  async function handleConfirmSubmit() {
    if (!confirmState || !drawerState || !canWrite) {
      return
    }

    setSaving(true)
    setDrawerError('')

    try {
      if (confirmState.kind === 'create-user') {
        const created = await createUser({
          username: userDraft.username,
          email: userDraft.email,
          lark_recipient: userDraft.larkRecipient.trim(),
          lark_recipient_type: userDraft.larkRecipientType,
          lark_union_id: userDraft.larkUnionID.trim(),
          password: userDraft.password,
        })
        if (userDraft.authGroups.length > 0 || userDraft.directPermissions.length > 0 || userDraft.directDBConnectionIDs.length > 0) {
          await patchUser(created.id, {
            auth_groups: userDraft.authGroups,
            direct_permissions: userDraft.directPermissions,
            direct_db_connection_ids: userDraft.directDBConnectionIDs,
          })
        }
        await reloadAll()
        pushToast(t('usersPage.messages.created'), 'success')
        setConfirmState(null)
        await openEditUserDrawer(created.id)
        return
      }

      if (confirmState.kind === 'update-user' || confirmState.kind === 'delete-user') {
        if (drawerState.mode !== 'edit-user' || !selectedUser) {
          return
        }
        if (confirmState.kind === 'delete-user') {
          await deleteUser(drawerState.userId)
          await reloadAll()
          pushToast(t('usersPage.messages.deleted'), 'success')
          setConfirmState(null)
          closeDrawer()
          return
        }

        const payload: {
          username?: string
          email?: string
          lark_recipient?: string
          lark_recipient_type?: 'open_id' | 'union_id'
          lark_union_id?: string
          password?: string
          is_active?: boolean
          auth_groups?: string[]
          direct_permissions?: string[]
          direct_db_connection_ids?: number[]
        } = {}

        if (selectedUserIsProtected) {
          if (userDraft.password.trim()) {
            payload.password = userDraft.password
          }
        } else {
          payload.username = userDraft.username
          payload.email = userDraft.email
          payload.lark_recipient = userDraft.larkRecipient.trim()
          payload.lark_recipient_type = userDraft.larkRecipientType
          payload.lark_union_id = userDraft.larkUnionID.trim()
          payload.is_active = userDraft.isActive
          payload.auth_groups = userDraft.authGroups
          payload.direct_permissions = userDraft.directPermissions
          payload.direct_db_connection_ids = userDraft.directDBConnectionIDs
          if (userDraft.password.trim()) {
            payload.password = userDraft.password
          }
        }

        await patchUser(drawerState.userId, payload)
        await reloadAll()
        pushToast(t('usersPage.messages.updated'), 'success')
        setConfirmState(null)
        await openEditUserDrawer(drawerState.userId)
        return
      }

      if (confirmState.kind === 'create-auth-group') {
        const created = await createAuthGroup({
          name: authGroupDraft.name,
          description: authGroupDraft.description,
          user_ids: authGroupDraft.userIDs,
          permissions: authGroupDraft.permissions,
          db_connection_ids: authGroupDraft.dbConnectionIDs,
        })
        await reloadAll()
        pushToast(t('usersPage.access.created'), 'success')
        setConfirmState(null)
        await openEditAuthGroupDrawer(created.name as AuthGroup)
        return
      }

      if (confirmState.kind === 'update-auth-group' || confirmState.kind === 'delete-auth-group') {
        if (drawerState.mode !== 'edit-auth-group' || !selectedAuthGroup) {
          return
        }
        if (confirmState.kind === 'delete-auth-group') {
          await deleteAuthGroup(drawerState.authGroupKey)
          await reloadAll()
          pushToast(t('usersPage.access.deleted'), 'success')
          setConfirmState(null)
          closeDrawer()
          return
        }

        await patchAuthGroup(drawerState.authGroupKey, {
          name: authGroupDraft.name,
          description: authGroupDraft.description,
          user_ids: authGroupDraft.userIDs,
          permissions: authGroupDraft.permissions,
          db_connection_ids: authGroupDraft.dbConnectionIDs,
        })
        await reloadAll()
        pushToast(t('usersPage.access.updated'), 'success')
        setConfirmState(null)
        await openEditAuthGroupDrawer(drawerState.authGroupKey)
      }
    } catch (saveError) {
      const message =
        saveError instanceof ApiError
          ? saveError.message
          : confirmState.kind === 'create-user'
            ? t('usersPage.errors.createUser')
            : confirmState.kind === 'update-user'
              ? t('usersPage.errors.updateUser')
              : confirmState.kind === 'delete-user'
                ? t('usersPage.errors.deleteUser')
                : confirmState.kind === 'create-auth-group'
                  ? t('usersPage.access.createError')
                  : confirmState.kind === 'update-auth-group'
                    ? t('usersPage.access.updateError')
                    : t('usersPage.access.deleteError')
      setConfirmState(null)
      setDrawerError(message)
      pushToast(message, 'error', { placement: 'center', durationMs: 4200 })
    } finally {
      setSaving(false)
    }
  }

  async function handleCreateQueryAccessRule(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!canWrite) {
      return
    }
    if (
      queryAccessRuleDraft.subjectID === '' ||
      queryAccessRuleDraft.connectionID === '' ||
      queryAccessRuleDraft.databasePattern.trim() === '' ||
      queryAccessRuleDraft.tablePattern.trim() === ''
    ) {
      setError(t('usersPage.queryAccess.required'))
      return
    }
    setSavingQueryAccessRule(true)
    setError('')
    try {
      const payload = {
        subject_type: queryAccessRuleDraft.subjectType,
        subject_id: Number(queryAccessRuleDraft.subjectID),
        effect: queryAccessRuleDraft.effect,
        connection_id: Number(queryAccessRuleDraft.connectionID),
        database_pattern: queryAccessRuleDraft.databasePattern.trim(),
        table_pattern: queryAccessRuleDraft.tablePattern.trim(),
        duration_minutes: Number(queryAccessRuleDraft.durationMinutes),
      }
      if (editingQueryAccessRuleID == null) {
        await createQueryAccessRule(payload)
      } else {
        await updateQueryAccessRule(editingQueryAccessRuleID, payload)
      }
      await reloadAll()
      setQueryAccessRuleDraft(EMPTY_QUERY_ACCESS_RULE_DRAFT)
      setEditingQueryAccessRuleID(null)
      pushToast(editingQueryAccessRuleID == null ? t('usersPage.queryAccess.created') : t('usersPage.queryAccess.updated'), 'success')
    } catch (createError) {
      setError(createError instanceof ApiError ? createError.message : t('usersPage.queryAccess.saveError'))
    } finally {
      setSavingQueryAccessRule(false)
    }
  }

  function handleEditQueryAccessRule(rule: QueryAccessRule) {
    if (!canWrite) {
      return
    }
    setEditingQueryAccessRuleID(rule.id)
    setQueryAccessRuleDraft({
      subjectType: rule.subject_type,
      subjectID: String(rule.subject_id),
      effect: rule.effect,
      connectionID: String(rule.connection_id),
      databasePattern: rule.database_pattern,
      tablePattern: rule.table_pattern,
      durationMinutes: minutesUntil(rule.expires_at),
    })
    setError('')
  }

  function handleCancelEditQueryAccessRule() {
    setEditingQueryAccessRuleID(null)
    setQueryAccessRuleDraft(EMPTY_QUERY_ACCESS_RULE_DRAFT)
  }

  async function handleRevokeQueryAccessRule(ruleID: number) {
    if (!canWrite) {
      return
    }
    setSavingQueryAccessRule(true)
    setError('')
    try {
      await revokeQueryAccessRule(ruleID)
      await reloadAll()
      pushToast(t('usersPage.queryAccess.revokedMessage'), 'success')
    } catch (revokeError) {
      setError(revokeError instanceof ApiError ? revokeError.message : t('usersPage.queryAccess.revokeError'))
    } finally {
      setSavingQueryAccessRule(false)
    }
  }

  const drawerTitle =
    drawerState?.mode === 'create-user'
      ? t('usersPage.actions.createUser')
      : drawerState?.mode === 'edit-user'
        ? selectedUser?.username ?? t('usersPage.user')
        : drawerState?.mode === 'create-auth-group'
          ? t('usersPage.access.createAuthGroup')
          : selectedAuthGroup?.label ?? t('usersPage.access.authGroup')
  const sortedUsers = useMemo(() => [...users].sort((left, right) => compareUsers(left, right, usersSortState)), [users, usersSortState])
  const sortedAuthGroups = useMemo(() => [...authGroups].sort((left, right) => compareAuthGroups(left, right, authGroupsSortState)), [authGroups, authGroupsSortState])
  const sortedResources = useMemo(() => [...connections].sort((left, right) => compareResources(left, right, resourcesSortState)), [connections, resourcesSortState])
  const sortedQueryAccessRules = useMemo(
    () => [...queryAccessRules].sort((left, right) => compareQueryAccessRules(left, right, queryAccessSortState, users, authGroups)),
    [authGroups, queryAccessRules, queryAccessSortState, users],
  )
  const pagedUsers = useMemo(() => sortedUsers.slice(usersOffset, usersOffset + PAGE_SIZE), [sortedUsers, usersOffset])
  const pagedAuthGroups = useMemo(
    () => sortedAuthGroups.slice(authGroupsOffset, authGroupsOffset + PAGE_SIZE),
    [authGroupsOffset, sortedAuthGroups],
  )
  const pagedResources = useMemo(
    () => sortedResources.slice(resourcesOffset, resourcesOffset + PAGE_SIZE),
    [resourcesOffset, sortedResources],
  )
  const pagedQueryAccessRules = useMemo(
    () => sortedQueryAccessRules.slice(queryAccessOffset, queryAccessOffset + PAGE_SIZE),
    [queryAccessOffset, sortedQueryAccessRules],
  )
  const queryAccessDurationOptions = QUERY_ACCESS_DURATION_OPTIONS.map((option, index) => ({
    ...option,
    label: t(`usersPage.queryAccess.durations.${['day', 'week', 'month', 'year', 'years'][index]}`),
  }))
  const databaseScopeOptions = [
    { value: '*', label: `${t('usersPage.queryAccess.allDatabases')} (*)` },
    ...(queryAccessRuleDraft.databasePattern && queryAccessRuleDraft.databasePattern !== '*' && !queryAccessDatabases.includes(queryAccessRuleDraft.databasePattern)
      ? [{ value: queryAccessRuleDraft.databasePattern, label: queryAccessRuleDraft.databasePattern }]
      : []),
    ...queryAccessDatabases.map((database) => ({ value: database, label: database })),
  ]
  const tableScopeOptions = [
    { value: '*', label: `${t('usersPage.queryAccess.allTables')} (*)` },
    ...(queryAccessRuleDraft.tablePattern && queryAccessRuleDraft.tablePattern !== '*' && !queryAccessTables.includes(queryAccessRuleDraft.tablePattern)
      ? [{ value: queryAccessRuleDraft.tablePattern, label: queryAccessRuleDraft.tablePattern }]
      : []),
    ...queryAccessTables.map((table) => ({ value: table, label: table })),
  ]
  const groupedQueryAccessConnectionOptions = useMemo(() => groupConnectionOptions(connections), [connections])
  const pagedSelectedUserSessions = useMemo(
    () => selectedUserSessions.slice(selectedUserSessionsOffset, selectedUserSessionsOffset + SESSION_PAGE_SIZE),
    [selectedUserSessions, selectedUserSessionsOffset],
  )
  const currentPageCount = viewMode === 'users'
    ? pagedUsers.length
    : viewMode === 'auth-groups'
      ? pagedAuthGroups.length
      : viewMode === 'resources'
        ? pagedResources.length
        : pagedQueryAccessRules.length
  const currentTotal = viewMode === 'users'
    ? users.length
    : viewMode === 'auth-groups'
      ? authGroups.length
      : viewMode === 'resources'
        ? connections.length
        : queryAccessRules.length
  const currentOffset = viewMode === 'users'
    ? usersOffset
    : viewMode === 'auth-groups'
      ? authGroupsOffset
      : viewMode === 'resources'
        ? resourcesOffset
        : queryAccessOffset
  const currentOffsetSetter = viewMode === 'users'
    ? setUsersOffset
    : viewMode === 'auth-groups'
      ? setAuthGroupsOffset
      : viewMode === 'resources'
        ? setResourcesOffset
        : setQueryAccessOffset

  function toggleUsersSort(key: UsersSortKey) {
    setUsersSortState((current) => toggleSortState(current, key))
    setUsersOffset(0)
  }

  function toggleAuthGroupsSort(key: AuthGroupsSortKey) {
    setAuthGroupsSortState((current) => toggleSortState(current, key))
    setAuthGroupsOffset(0)
  }

  function toggleResourcesSort(key: ResourcesSortKey) {
    setResourcesSortState((current) => toggleSortState(current, key))
    setResourcesOffset(0)
  }

  function toggleQueryAccessSort(key: QueryAccessSortKey) {
    setQueryAccessSortState((current) => toggleSortState(current, key))
    setQueryAccessOffset(0)
  }

  useEffect(() => {
    if (usersOffset > 0 && usersOffset >= users.length) {
      setUsersOffset(Math.max(0, Math.floor((Math.max(users.length - 1, 0)) / PAGE_SIZE) * PAGE_SIZE))
    }
  }, [users.length, usersOffset])

  useEffect(() => {
    if (authGroupsOffset > 0 && authGroupsOffset >= authGroups.length) {
      setAuthGroupsOffset(Math.max(0, Math.floor((Math.max(authGroups.length - 1, 0)) / PAGE_SIZE) * PAGE_SIZE))
    }
  }, [authGroups.length, authGroupsOffset])

  useEffect(() => {
    if (resourcesOffset > 0 && resourcesOffset >= connections.length) {
      setResourcesOffset(Math.max(0, Math.floor((Math.max(connections.length - 1, 0)) / PAGE_SIZE) * PAGE_SIZE))
    }
  }, [connections.length, resourcesOffset])

  useEffect(() => {
    if (queryAccessOffset > 0 && queryAccessOffset >= queryAccessRules.length) {
      setQueryAccessOffset(Math.max(0, Math.floor((Math.max(queryAccessRules.length - 1, 0)) / PAGE_SIZE) * PAGE_SIZE))
    }
  }, [queryAccessOffset, queryAccessRules.length])

  return (
    <>
      <div className="flex min-h-full flex-col gap-3 p-3 sm:p-4">
      <div className="flex flex-wrap items-end justify-between gap-3 border-b border-border px-1">
        <PageTabs
          className="min-w-0 flex-1 border-b-0 px-0"
          items={[
            {
              key: 'users',
              label: t('usersPage.tabs.users'),
              active: viewMode === 'users',
              onClick: () => {
                setViewMode('users')
                navigate('/users')
              },
            },
            {
              key: 'auth-groups',
              label: t('usersPage.tabs.authGroups'),
              active: viewMode === 'auth-groups',
              onClick: () => {
                setViewMode('auth-groups')
                navigate('/users/groups')
              },
            },
            {
              key: 'resources',
              label: t('usersPage.tabs.resources'),
              active: viewMode === 'resources',
              onClick: () => {
                setViewMode('resources')
                navigate('/users/resources')
              },
            },
            {
              key: 'query-access',
              label: t('usersPage.tabs.queryAccess'),
              active: viewMode === 'query-access',
              onClick: () => {
                setViewMode('query-access')
                navigate('/users/query-access')
              },
            },
          ]}
        />
        {canWrite ? (
          <div className="flex flex-wrap justify-end gap-2 pb-2">
            <button
              type="button"
              onClick={openCreateUserDrawer}
              className="inline-flex h-9 items-center justify-center gap-2 rounded-lg bg-brand px-3 text-[12px] font-bold text-white shadow-soft transition hover:bg-brand/90"
            >
              <UserPlus className="h-4 w-4" />
              {t('usersPage.actions.createUser')}
            </button>
            <button
              type="button"
              onClick={openCreateAuthGroupDrawer}
              className="inline-flex h-9 items-center justify-center gap-2 rounded-lg border border-border bg-panel px-3 text-[12px] font-semibold text-ink transition hover:bg-panel-soft"
            >
              <Shield className="h-4 w-4" />
              {t('usersPage.access.createAuthGroup')}
            </button>
          </div>
        ) : null}
      </div>

      {error || loadErrorMessage ? <InlineAlert>{error || loadErrorMessage}</InlineAlert> : null}

      {loading ? (
        <LoadingBlock message={t('usersPage.loading')} className="min-h-[320px] rounded-xl border-border bg-panel" />
      ) : viewMode === 'users' ? (
            <DataTableSurface>
              <DataTableScroll>
                <DataTable>
                  <DataTableHead>
                    <tr>
                      <SortableDataTableHeaderCell label={t('usersPage.columns.username')} sortKey="username" sortState={usersSortState} onSort={toggleUsersSort} />
                      <DataTableHeaderCell>{t('usersPage.columns.authGroups')}</DataTableHeaderCell>
                      <DataTableHeaderCell>{t('usersPage.columns.permissions')}</DataTableHeaderCell>
                      <DataTableHeaderCell>{t('usersPage.columns.dbScope')}</DataTableHeaderCell>
                      <SortableDataTableHeaderCell label={t('usersPage.columns.status')} sortKey="status" sortState={usersSortState} onSort={toggleUsersSort} />
                      <SortableDataTableHeaderCell label={t('usersPage.columns.online')} sortKey="online" sortState={usersSortState} onSort={toggleUsersSort} />
                      <SortableDataTableHeaderCell label={t('usersPage.columns.lastLogin')} sortKey="lastLogin" sortState={usersSortState} onSort={toggleUsersSort} />
                      <SortableDataTableHeaderCell label={t('usersPage.columns.created')} sortKey="created" sortState={usersSortState} onSort={toggleUsersSort} />
                      <SortableDataTableHeaderCell label={t('usersPage.columns.updated')} sortKey="updated" sortState={usersSortState} onSort={toggleUsersSort} />
                      <DataTableHeaderCell>{t('usersPage.columns.action')}</DataTableHeaderCell>
                    </tr>
                  </DataTableHead>
                  <DataTableBody>
                    {pagedUsers.map((user) => {
                      const userHasAllPermissions = hasAllPermissionsUser(user, authGroups)
                      return (
                      <DataTableRow key={user.id}>
                        <DataTableCell>
                          <div className="flex items-center gap-2">
                            <div>
                              <p>{user.username}</p>
                            </div>
                            {user.protected ? <Tag label={t('usersPage.status.protected')} tone="danger" /> : null}
                          </div>
                        </DataTableCell>
                        <DataTableCell>
                          <BindingTags items={user.auth_groups.map((group) => authGroupLabelMap.get(group) ?? group)} emptyLabel="—" />
                        </DataTableCell>
                        <DataTableCell>
                          <BindingTags
                            items={userHasAllPermissions ? [t('usersPage.allPermissions')] : (user.direct_permissions ?? []).map((permission) => localizePermissionMeta(getPermissionMeta(permission), t).label)}
                            emptyLabel="—"
                          />
                        </DataTableCell>
                        <DataTableCell>
                          <BindingTags
                            items={userHasAllPermissions ? [t('usersPage.allDBScope')] : (user.db_connection_ids ?? []).map((connectionId) => getConnectionLabel(connectionId, connections))}
                            emptyLabel="—"
                          />
                        </DataTableCell>
                        <DataTableCell>
                          <Tag label={user.is_active ? t('usersPage.status.active') : t('usersPage.status.disabled')} tone={user.is_active ? 'success' : 'danger'} />
                        </DataTableCell>
                        <DataTableCell>
                          <Tag label={user.online ? t('usersPage.status.online') : t('usersPage.status.offline')} tone={user.online ? 'success' : 'default'} />
                        </DataTableCell>
                        <DataTableCell className="whitespace-nowrap">{user.last_login_at ? formatDateTime(user.last_login_at) : '—'}</DataTableCell>
                        <DataTableCell>{formatDateTime(user.created_at)}</DataTableCell>
                        <DataTableCell>{formatDateTime(user.updated_at)}</DataTableCell>
                        <DataTableCell>
                          <button
                            type="button"
                            onClick={() => void openEditUserDrawer(user.id)}
                            className="inline-flex h-8 items-center justify-center whitespace-nowrap rounded-md border border-border bg-panel-soft px-3 text-[12px] font-semibold text-ink transition hover:bg-page"
                          >
                            {canWrite ? t('usersPage.actions.manage') : t('usersPage.actions.view')}
                          </button>
                        </DataTableCell>
                      </DataTableRow>
                      )
                    })}
                  </DataTableBody>
                </DataTable>
              </DataTableScroll>
            </DataTableSurface>
          ) : viewMode === 'auth-groups' ? (
            <DataTableSurface>
              <DataTableScroll>
                <DataTable>
                  <DataTableHead>
                    <tr>
                      <SortableDataTableHeaderCell label={t('usersPage.access.authGroup')} sortKey="authGroup" sortState={authGroupsSortState} onSort={toggleAuthGroupsSort} />
                      <DataTableHeaderCell>{t('usersPage.tabs.users')}</DataTableHeaderCell>
                      <DataTableHeaderCell>{t('usersPage.access.permissions')}</DataTableHeaderCell>
                      <DataTableHeaderCell>{t('usersPage.access.dbScope')}</DataTableHeaderCell>
                      <SortableDataTableHeaderCell label={t('usersPage.columns.created')} sortKey="created" sortState={authGroupsSortState} onSort={toggleAuthGroupsSort} />
                      <SortableDataTableHeaderCell label={t('usersPage.columns.updated')} sortKey="updated" sortState={authGroupsSortState} onSort={toggleAuthGroupsSort} />
                      <DataTableHeaderCell>{t('usersPage.columns.action')}</DataTableHeaderCell>
                    </tr>
                  </DataTableHead>
                  <DataTableBody>
                    {pagedAuthGroups.map((group) => (
                      <DataTableRow key={group.name}>
                        <DataTableCell>
                          <p>{group.label}</p>
                        </DataTableCell>
                        <DataTableCell>
                          <BindingTags items={group.users.map((user) => user.username)} emptyLabel="—" />
                        </DataTableCell>
                        <DataTableCell>
                          <BindingTags
                            items={group.all_permissions ? [t('usersPage.allPermissions')] : (group.permissions ?? []).map((permission) => localizePermissionMeta(getPermissionMeta(permission), t).label)}
                            emptyLabel="—"
                          />
                        </DataTableCell>
                        <DataTableCell>
                          <BindingTags
                            items={group.all_permissions ? [t('usersPage.allDBScope')] : (group.db_connection_ids ?? []).map((connectionId) => getConnectionLabel(connectionId, connections))}
                            emptyLabel="—"
                          />
                        </DataTableCell>
                        <DataTableCell>{formatDateTime(group.created_at ?? '')}</DataTableCell>
                        <DataTableCell>{formatDateTime(group.updated_at ?? '')}</DataTableCell>
                        <DataTableCell>
                          <button
                            type="button"
                            onClick={() => void openEditAuthGroupDrawer(group.name as AuthGroup)}
                            className="inline-flex h-8 items-center justify-center whitespace-nowrap rounded-md border border-border bg-panel-soft px-3 text-[12px] font-semibold text-ink transition hover:bg-page"
                          >
                            {canWrite ? t('usersPage.actions.manage') : t('usersPage.actions.view')}
                          </button>
                        </DataTableCell>
                      </DataTableRow>
                    ))}
                  </DataTableBody>
                </DataTable>
              </DataTableScroll>
            </DataTableSurface>
          ) : viewMode === 'resources' ? (
            <DataTableSurface>
              <DataTableScroll>
                <DataTable>
                  <DataTableHead>
                    <tr>
                      <SortableDataTableHeaderCell label={t('usersPage.access.resource')} sortKey="resource" sortState={resourcesSortState} onSort={toggleResourcesSort} />
                      <SortableDataTableHeaderCell label={t('usersPage.access.type')} sortKey="type" sortState={resourcesSortState} onSort={toggleResourcesSort} />
                      <DataTableHeaderCell>{t('usersPage.access.directUsers')}</DataTableHeaderCell>
                      <DataTableHeaderCell>{t('usersPage.tabs.authGroups')}</DataTableHeaderCell>
                      <DataTableHeaderCell>{t('usersPage.access.effectiveUsers')}</DataTableHeaderCell>
                    </tr>
                  </DataTableHead>
                  <DataTableBody>
                    {pagedResources.map((connection) => {
                      const bindings = connectionBindings[connection.id]
                      return (
                        <DataTableRow key={connection.id}>
                          <DataTableCell>
                            <p className="whitespace-nowrap">{connection.name}</p>
                          </DataTableCell>
                          <DataTableCell>{formatDBType(connection.db_type)}</DataTableCell>
                          <DataTableCell>
                            <BindingTags items={bindings?.direct_users.map((user) => user.username) ?? []} emptyLabel="—" maxVisible={5} />
                          </DataTableCell>
                          <DataTableCell>
                            <BindingTags items={bindings?.auth_groups.map((group) => group.name || group.group_key) ?? []} emptyLabel="—" maxVisible={5} />
                          </DataTableCell>
                          <DataTableCell>
                            <BindingTags items={bindings?.effective_users.map((user) => user.username) ?? []} emptyLabel="—" maxVisible={5} />
                          </DataTableCell>
                        </DataTableRow>
                      )
                    })}
                  </DataTableBody>
                </DataTable>
              </DataTableScroll>
            </DataTableSurface>
          ) : (
            <section className="grid gap-3">
              {canWrite ? (
              <form
                className="rounded-xl border border-border bg-panel p-4 shadow-soft"
                onSubmit={(event) => {
                  void handleCreateQueryAccessRule(event)
                }}
              >
                <div className="mb-4 flex items-center gap-2">
                  <KeyRound className="h-4 w-4 text-accent" />
                  <div>
                    <p className="text-[13px] font-semibold text-ink">{editingQueryAccessRuleID == null ? t('usersPage.queryAccess.manual') : t('usersPage.queryAccess.edit', { id: editingQueryAccessRuleID })}</p>
                    <p className="text-[12px] text-muted">{t('usersPage.queryAccess.help')}</p>
                  </div>
                </div>
                <div className="grid gap-3 xl:grid-cols-[120px_minmax(150px,220px)_100px_120px_minmax(220px,300px)_minmax(220px,1fr)_minmax(220px,1fr)_auto]">
                  <label className="grid min-w-0 gap-1.5 text-[11px] font-semibold uppercase tracking-wide text-faint">
                    {t('usersPage.queryAccess.subjectType')}
                    <DropdownSelect
                      ariaLabel={`${t('usersPage.tabs.queryAccess')} ${t('usersPage.queryAccess.subjectType')}`}
                      value={queryAccessRuleDraft.subjectType}
                      onChange={(value) => setQueryAccessRuleDraft((current) => ({ ...current, subjectType: value as 'user' | 'auth_group', subjectID: '' }))}
                      disabled={savingQueryAccessRule}
                      options={[
                        { value: 'user', label: t('usersPage.queryAccess.user') },
                        { value: 'auth_group', label: t('usersPage.queryAccess.authGroup') },
                      ]}
                    />
                  </label>
                  <label className="grid min-w-0 gap-1.5 text-[11px] font-semibold uppercase tracking-wide text-faint xl:max-w-[220px]">
                    {t('usersPage.queryAccess.subject')}
                    <DropdownSelect
                      ariaLabel={`${t('usersPage.tabs.queryAccess')} ${t('usersPage.queryAccess.subject')}`}
                      value={queryAccessRuleDraft.subjectID}
                      onChange={(value) => setQueryAccessRuleDraft((current) => ({ ...current, subjectID: value }))}
                      disabled={savingQueryAccessRule}
                      options={[
                        { value: '', label: t('usersPage.queryAccess.notSelected') },
                        ...(queryAccessRuleDraft.subjectType === 'user'
                          ? users.map((user) => ({ value: String(user.id), label: user.username }))
                          : authGroups.map((group) => ({ value: String(group.id ?? ''), label: group.label })).filter((item) => item.value !== '')),
                      ]}
                    />
                  </label>
                  <label className="grid min-w-0 gap-1.5 text-[11px] font-semibold uppercase tracking-wide text-faint">
                    {t('usersPage.queryAccess.effect')}
                    <DropdownSelect
                      ariaLabel={`${t('usersPage.tabs.queryAccess')} ${t('usersPage.queryAccess.effect')}`}
                      value={queryAccessRuleDraft.effect}
                      onChange={(value) => setQueryAccessRuleDraft((current) => ({ ...current, effect: value as QueryAccessEffect }))}
                      disabled={savingQueryAccessRule}
                      options={[
                        { value: 'allow', label: t('usersPage.queryAccess.allow') },
                        { value: 'deny', label: t('usersPage.queryAccess.deny') },
                      ]}
                    />
                  </label>
                  <label className="grid min-w-0 gap-1.5 text-[11px] font-semibold uppercase tracking-wide text-faint">
                    {t('usersPage.queryAccess.duration')}
                    <DropdownSelect
                      ariaLabel={`${t('usersPage.tabs.queryAccess')} ${t('usersPage.queryAccess.duration')}`}
                      value={queryAccessRuleDraft.durationMinutes}
                      onChange={(value) => setQueryAccessRuleDraft((current) => ({ ...current, durationMinutes: value }))}
                      disabled={savingQueryAccessRule}
                      options={queryAccessDurationOptions}
                    />
                  </label>
                  <label className="grid min-w-0 gap-1.5 text-[11px] font-semibold uppercase tracking-wide text-faint">
                    {t('usersPage.queryAccess.connection')}
                    <DropdownSelect
                      ariaLabel={`${t('usersPage.tabs.queryAccess')} ${t('usersPage.queryAccess.connection')}`}
                      value={queryAccessRuleDraft.connectionID}
                      onChange={(value) => setQueryAccessRuleDraft((current) => ({ ...current, connectionID: value, databasePattern: '*', tablePattern: '*' }))}
                      disabled={savingQueryAccessRule}
                      options={[
                        { value: '', label: t('usersPage.queryAccess.notSelected') },
                        ...groupedQueryAccessConnectionOptions,
                      ]}
                      menuClassName="max-h-[360px] overflow-y-auto"
                    />
                  </label>
                  <label className="grid min-w-0 gap-1.5 text-[11px] font-semibold uppercase tracking-wide text-faint">
                    {t('usersPage.queryAccess.database')}
                    <DropdownSelect
                      ariaLabel={`${t('usersPage.tabs.queryAccess')} ${t('usersPage.queryAccess.database')}`}
                      value={queryAccessRuleDraft.databasePattern}
                      onChange={(value) => setQueryAccessRuleDraft((current) => ({
                        ...current,
                        databasePattern: value,
                        tablePattern: '*',
                      }))}
                      disabled={savingQueryAccessRule || queryAccessRuleDraft.connectionID === ''}
                      options={databaseScopeOptions}
                      menuClassName="max-h-[320px] overflow-y-auto"
                    />
                  </label>
                  <label className="grid min-w-0 gap-1.5 text-[11px] font-semibold uppercase tracking-wide text-faint">
                    {t('usersPage.queryAccess.table')}
                    <DropdownSelect
                      ariaLabel={`${t('usersPage.tabs.queryAccess')} ${t('usersPage.queryAccess.table')}`}
                      value={queryAccessRuleDraft.tablePattern}
                      onChange={(value) => setQueryAccessRuleDraft((current) => ({ ...current, tablePattern: value }))}
                      disabled={savingQueryAccessRule || queryAccessRuleDraft.connectionID === '' || queryAccessRuleDraft.databasePattern.trim() === ''}
                      options={tableScopeOptions}
                      menuClassName="max-h-[320px] overflow-y-auto"
                    />
                  </label>
                  <div className="flex items-end gap-2 xl:justify-self-start">
                    {editingQueryAccessRuleID != null ? (
                      <button
                        type="button"
                        onClick={handleCancelEditQueryAccessRule}
                        disabled={savingQueryAccessRule}
                        className="inline-flex h-9 items-center justify-center rounded-lg border border-border bg-panel px-3 text-[12px] font-bold text-ink shadow-soft transition hover:bg-panel-soft disabled:cursor-not-allowed disabled:opacity-60"
                      >
                        {t('common.actions.cancel')}
                      </button>
                    ) : null}
                    <button
                      type="submit"
                      disabled={savingQueryAccessRule}
                      className="inline-flex h-9 items-center justify-center gap-2 rounded-lg bg-brand px-3 text-[12px] font-bold text-white shadow-soft transition hover:bg-brand/90 disabled:cursor-not-allowed disabled:opacity-60"
                    >
                      <Plus className="h-4 w-4" />
                      {editingQueryAccessRuleID == null ? t('usersPage.queryAccess.add') : t('usersPage.queryAccess.save')}
                    </button>
                  </div>
                </div>
                {queryAccessMetadataLoading ? <p className="mt-3 text-[11px] text-muted">{t('usersPage.queryAccess.loading')}</p> : null}
              </form>
              ) : null}

              <DataTableSurface>
                <DataTableScroll>
                  <DataTable>
                    <DataTableHead>
                      <tr>
                        <SortableDataTableHeaderCell label={t('usersPage.queryAccess.subject')} sortKey="subject" sortState={queryAccessSortState} onSort={toggleQueryAccessSort} />
                        <SortableDataTableHeaderCell label={t('usersPage.queryAccess.subjectType')} sortKey="subjectType" sortState={queryAccessSortState} onSort={toggleQueryAccessSort} />
                        <SortableDataTableHeaderCell label={t('usersPage.queryAccess.effect')} sortKey="effect" sortState={queryAccessSortState} onSort={toggleQueryAccessSort} />
                        <DataTableHeaderCell>{t('usersPage.access.dbScope')}</DataTableHeaderCell>
                        <DataTableHeaderCell>{t('usersPage.queryAccess.source')}</DataTableHeaderCell>
                        <SortableDataTableHeaderCell label={t('usersPage.queryAccess.expires')} sortKey="expires" sortState={queryAccessSortState} onSort={toggleQueryAccessSort} />
                        <SortableDataTableHeaderCell label={t('usersPage.columns.status')} sortKey="status" sortState={queryAccessSortState} onSort={toggleQueryAccessSort} />
                        {canWrite ? <DataTableHeaderCell>{t('usersPage.columns.action')}</DataTableHeaderCell> : null}
                      </tr>
                    </DataTableHead>
                    <DataTableBody>
                      {pagedQueryAccessRules.map((rule) => {
                        const active = !rule.revoked_at && (!rule.expires_at || new Date(rule.expires_at).getTime() > Date.now())
                        return (
                          <DataTableRow key={rule.id}>
                            <DataTableCell>
                              {formatQueryAccessSubject(rule, users, authGroups)}
                            </DataTableCell>
                            <DataTableCell>
                              {t(`usersPage.queryAccess.${rule.subject_type === 'auth_group' ? 'authGroup' : 'user'}`)}
                            </DataTableCell>
                            <DataTableCell>
                              <Tag label={t(`usersPage.queryAccess.${rule.effect}`)} tone={rule.effect === 'deny' ? 'danger' : 'success'} />
                            </DataTableCell>
                            <DataTableCell>
                              {getConnectionLabel(rule.connection_id, connections)} / {rule.database_pattern === '*' ? t('usersPage.queryAccess.allDatabases') : rule.database_pattern} / {rule.table_pattern === '*' ? t('usersPage.queryAccess.allTables') : rule.table_pattern}
                            </DataTableCell>
                            <DataTableCell>{formatQueryAccessSource(rule, t)}</DataTableCell>
                            <DataTableCell>{rule.expires_at ? formatDateTime(rule.expires_at) : t('usersPage.queryAccess.never')}</DataTableCell>
                            <DataTableCell>
                              <Tag label={t(`usersPage.queryAccess.${active ? 'active' : rule.revoked_at ? 'revoked' : 'expired'}`)} tone={active ? 'success' : 'default'} />
                            </DataTableCell>
                            {canWrite ? (
                            <DataTableCell>
                              <div className="flex flex-wrap items-center gap-2">
                                <button
                                  type="button"
                                  onClick={() => handleEditQueryAccessRule(rule)}
                                  disabled={!active || savingQueryAccessRule}
                                  className="inline-flex h-8 items-center justify-center whitespace-nowrap rounded-md border border-border bg-panel px-3 text-[12px] font-semibold text-ink transition hover:bg-panel-soft disabled:cursor-not-allowed disabled:opacity-50"
                                >
                                  {t('usersPage.queryAccess.editAction')}
                                </button>
                              <button
                                type="button"
                                onClick={() => void handleRevokeQueryAccessRule(rule.id)}
                                disabled={!active || savingQueryAccessRule}
                                className="inline-flex h-8 items-center justify-center whitespace-nowrap rounded-md border border-border bg-panel-soft px-3 text-[12px] font-semibold text-ink transition hover:bg-page disabled:cursor-not-allowed disabled:opacity-50"
                              >
                                {t('usersPage.queryAccess.revoke')}
                              </button>
                              </div>
                            </DataTableCell>
                            ) : null}
                          </DataTableRow>
                        )
                      })}
                    </DataTableBody>
                  </DataTable>
                </DataTableScroll>
              </DataTableSurface>
            </section>
          )}

      <Pagination
        offset={currentOffset}
        pageSize={PAGE_SIZE}
        count={currentPageCount}
        total={currentTotal}
        onChange={currentOffsetSetter}
      />


      {drawerState ? (
        <div className="fixed inset-0 z-40 flex justify-end bg-slate-950/28 px-3 py-3 sm:px-4 sm:py-4">
          <div
            role="dialog"
            aria-modal="true"
            aria-labelledby="users-drawer-title"
            className="flex h-full w-full max-w-[720px] flex-col overflow-hidden rounded-xl border border-border bg-panel shadow-[0_22px_60px_rgba(15,23,42,0.18)]"
          >
            <div className="flex items-start justify-between border-b border-border/80 px-5 py-4">
              <div>
                <p className="text-[10px] font-bold uppercase tracking-[0.16em] text-faint">{drawerState.mode === 'create-auth-group' || drawerState.mode === 'edit-auth-group' ? t('usersPage.access.detail') : t('usersPage.accountDetail')}</p>
                <h3 id="users-drawer-title" className="mt-1 text-[22px] font-bold tracking-[-0.03em] text-ink">
                  {drawerTitle}
                </h3>
              </div>
              <button
                type="button"
                onClick={closeDrawer}
                className="inline-flex h-9 w-9 items-center justify-center rounded-lg border border-border bg-panel-soft text-muted transition hover:bg-page hover:text-ink"
                aria-label={t('usersPage.actions.close')}
              >
                <X className="h-4 w-4" />
              </button>
            </div>

            <div className="min-h-0 flex-1 overflow-y-auto px-5 py-4">
              {drawerLoading ? (
                <LoadingBlock message={t('usersPage.loadingDetails')} className="min-h-[240px] rounded-xl border-border bg-panel" />
              ) : drawerState.mode === 'create-user' || drawerState.mode === 'edit-user' ? (
                <form className="grid gap-4" onSubmit={handleSaveUser}>
                  <CardSection title={t('usersPage.profile.title')} icon={<UsersIcon className="h-4 w-4 text-accent" />}>
                    <div className="grid gap-3">
                      <label className="grid gap-1.5 text-[12px] font-medium text-muted">
                        {t('usersPage.profile.username')}
                        <input
                          aria-label={t('usersPage.profile.username')}
                          value={userDraft.username}
                          onChange={(event) => setUserDraft((current) => ({ ...current, username: event.target.value }))}
                          disabled={saving || userDrawerReadOnly}
                          className="h-10 rounded-lg border border-border bg-panel-soft px-3 text-[13px] text-ink outline-none transition focus:border-accent focus:ring-2 focus:ring-accent/20 disabled:opacity-60"
                        />
                      </label>
                      <label className="grid gap-1.5 text-[12px] font-medium text-muted">
                        {t('usersPage.profile.email')}
                        <input
                          aria-label={t('usersPage.profile.email')}
                          value={userDraft.email}
                          onChange={(event) => setUserDraft((current) => ({ ...current, email: event.target.value }))}
                          disabled={saving || userDrawerReadOnly}
                          className="h-10 rounded-lg border border-border bg-panel-soft px-3 text-[13px] text-ink outline-none transition focus:border-accent focus:ring-2 focus:ring-accent/20 disabled:opacity-60"
                        />
                      </label>
                      <label className="grid gap-1.5 text-[12px] font-medium text-muted">
                        <span className="flex items-center gap-1.5">
                          <span>{t('usersPage.profile.larkOpenID')}</span>
                          <span className="group relative inline-flex">
                            <span
                              className="inline-flex h-4 w-4 items-center justify-center rounded-full text-faint transition hover:text-muted"
                              aria-label={t('usersPage.profile.larkOpenIDHelp')}
                              tabIndex={0}
                            >
                              <Info className="h-3.5 w-3.5" />
                            </span>
                            <span className="pointer-events-none absolute left-0 top-[calc(100%+8px)] z-20 hidden w-64 rounded-md border border-border bg-panel px-3 py-2 text-[11px] font-medium normal-case tracking-normal text-muted shadow-soft group-hover:block group-focus-within:block">
                              {t('usersPage.profile.larkOpenIDDescription')}
                            </span>
                          </span>
                        </span>
                        <input
                          aria-label={t('usersPage.profile.larkOpenID')}
                          value={userDraft.larkRecipient}
                          onChange={(event) => setUserDraft((current) => ({ ...current, larkRecipient: event.target.value }))}
                          disabled={saving || userDrawerReadOnly}
                          placeholder={t('usersPage.profile.larkOpenIDPlaceholder')}
                          className="h-10 rounded-lg border border-border bg-panel-soft px-3 text-[13px] text-ink outline-none transition focus:border-accent focus:ring-2 focus:ring-accent/20 disabled:opacity-60"
                        />
                      </label>
                      <div className="grid gap-3 sm:grid-cols-[160px_minmax(0,1fr)]">
                        <div className="grid gap-1.5 text-[12px] font-medium text-muted">
                          <span>{t('usersPage.profile.recipientType')}</span>
                          <DropdownSelect
                            ariaLabel={t('usersPage.profile.recipientType')}
                            value={userDraft.larkRecipientType}
                            onChange={(value) => setUserDraft((current) => ({ ...current, larkRecipientType: value === 'union_id' ? 'union_id' : 'open_id' }))}
                            options={LARK_RECIPIENT_TYPE_OPTIONS}
                            disabled={saving || userDrawerReadOnly}
                            searchable={false}
                            triggerClassName="h-10 bg-panel-soft text-[13px] focus:border-accent focus:ring-2 focus:ring-accent/20"
                          />
                        </div>
                        <label className="grid gap-1.5 text-[12px] font-medium text-muted">
                          {t('usersPage.profile.larkUnionID')}
                          <input
                            aria-label={t('usersPage.profile.larkUnionID')}
                            value={userDraft.larkUnionID}
                            onChange={(event) => setUserDraft((current) => ({ ...current, larkUnionID: event.target.value }))}
                            disabled={saving || userDrawerReadOnly}
                            placeholder={t('usersPage.profile.larkUnionIDPlaceholder')}
                            className="h-10 rounded-lg border border-border bg-panel-soft px-3 text-[13px] text-ink outline-none transition focus:border-accent focus:ring-2 focus:ring-accent/20 disabled:opacity-60"
                          />
                        </label>
                      </div>
                      <label className="grid gap-1.5 text-[12px] font-medium text-muted">
                        {t('usersPage.profile.password')}
                        <input
                          aria-label={t('usersPage.profile.password')}
                          type="password"
                          value={userDraft.password}
                          onChange={(event) => setUserDraft((current) => ({ ...current, password: event.target.value }))}
                          disabled={saving || userDrawerReadOnly}
                          className="h-10 rounded-lg border border-border bg-panel-soft px-3 text-[13px] text-ink outline-none transition focus:border-accent focus:ring-2 focus:ring-accent/20"
                        />
                      </label>

                      {drawerState.mode === 'edit-user' && selectedUser ? (
                        <div className="grid gap-3 sm:grid-cols-2">
                          <InfoBox label={t('usersPage.columns.created')} value={formatDateTime(selectedUser.created_at)} />
                          <InfoBox label={t('usersPage.columns.updated')} value={formatDateTime(selectedUser.updated_at)} />
                        </div>
                      ) : null}

                      {selectedUserIsProtected ? (
                        <div className="rounded-lg border border-danger/20 bg-red-50 px-3 py-3 text-[12px] text-danger dark:bg-red-950/40">
                          {currentUserCanManageProtectedAccess
                            ? t('usersPage.profile.protectedManage')
                            : t('usersPage.profile.protectedReadOnly')}
                        </div>
                      ) : null}

                    </div>
                  </CardSection>

                  <CardSection title={t('usersPage.tabs.authGroups')} icon={<Shield className="h-4 w-4 text-accent" />}>
                    <div className="grid gap-3">
                      <div className="flex flex-wrap gap-2">
                        {userDraft.authGroups.length > 0
                          ? userDraft.authGroups.map((group) => (
                              <ActionTag
                                key={group}
                                label={authGroupLabelMap.get(group) ?? group}
                                disabled={saving || userDrawerReadOnly || (!currentUserCanManageProtectedAccess && protectedAuthGroupNames.has(group))}
                                onRemove={() => setUserDraft((current) => ({
                                  ...current,
                                  authGroups: current.authGroups.filter((item) => item !== group),
                                  pendingDelete: false,
                                }))}
                              />
                            ))
                          : <span className="text-[12px] text-muted">{t('usersPage.access.noUsers')}</span>}
                      </div>
                      <div className="grid gap-3 sm:grid-cols-[1fr_auto]">
                        <DropdownSelect
                          ariaLabel={t('usersPage.membershipSelection')}
                          value={pendingUserAuthGroup}
                          onChange={setPendingUserAuthGroup}
                          disabled={saving || userDrawerReadOnly}
                          options={[
                            { value: '', label: t('usersPage.selectAuthGroup') },
                            ...authGroupOptions
                              .filter((group) => !userDraft.authGroups.includes(group))
                              .filter((group) => currentUserCanManageProtectedAccess || !protectedAuthGroupNames.has(group))
                              .map((group) => ({
                                value: group,
                                label: authGroupLabelMap.get(group) ?? group,
                              })),
                          ]}
                        />
                        <button
                          type="button"
                          onClick={() => {
                            if (!pendingUserAuthGroup || userDraft.authGroups.includes(pendingUserAuthGroup)) {
                              return
                            }
                            setUserDraft((current) => ({
                              ...current,
                              authGroups: [...current.authGroups, pendingUserAuthGroup],
                              pendingDelete: false,
                            }))
                            setPendingUserAuthGroup('')
                          }}
                          disabled={saving || userDrawerReadOnly || !pendingUserAuthGroup}
                          className="inline-flex h-10 items-center justify-center rounded-lg border border-border bg-panel-soft px-4 text-[13px] font-semibold text-ink transition hover:bg-page disabled:opacity-50"
                        >
                          {t('usersPage.addToGroup')}
                        </button>
                      </div>
                    </div>
                  </CardSection>

                  {drawerState.mode === 'edit-user' ? (
                    <CardSection title={t('usersPage.access.directPermissions')} icon={<Shield className="h-4 w-4 text-accent" />}>
                      <PermissionGroupBoard
                        title={t('usersPage.access.currentPermissions')}
                        description={t('usersPage.access.directPermissions')}
                        groupedPermissions={groupPermissions(userDraft.directPermissions, t)}
                        emptyMessage={t('usersPage.access.noPermissions')}
                        removable
                        disabled={saving || userDrawerReadOnly}
                        onRemove={(permissionKey) => setUserDraft((current) => ({
                          ...current,
                          directPermissions: current.directPermissions.filter((item) => item !== permissionKey),
                          pendingDelete: false,
                        }))}
                      />
                      <PermissionSearchPanel
                        title={t('usersPage.access.addPermission')}
                        description={t('usersPage.access.directPermissions')}
                        search={userPermissionSearch}
                        onSearchChange={setUserPermissionSearch}
                        permissions={availableUserPermissions}
                        disabled={saving || userDrawerReadOnly}
                        emptyMessage={t('usersPage.access.noMatches')}
                        onAdd={(permissionKey) => setUserDraft((current) => ({
                          ...current,
                          directPermissions: [...current.directPermissions, permissionKey],
                          pendingDelete: false,
                        }))}
                      />
                    </CardSection>
                  ) : null}

                  {drawerState.mode === 'edit-user' ? (
                    <CardSection title={t('usersPage.access.directDBScope')} icon={<Database className="h-4 w-4 text-accent" />}>
                      <DBScopeBoard
                        title={t('usersPage.access.currentDBScope')}
                        description={t('usersPage.access.directDBScope')}
                        connectionIDs={userDraft.directDBConnectionIDs}
                        resolveConnection={(connectionId) => connections.find((item) => item.id === connectionId)}
                        emptyMessage={t('usersPage.access.noDBScope')}
                        removable
                        disabled={saving || userDrawerReadOnly}
                        onRemove={(connectionId) => setUserDraft((current) => ({
                          ...current,
                          directDBConnectionIDs: current.directDBConnectionIDs.filter((item) => item !== connectionId),
                          pendingDelete: false,
                        }))}
                      />
                      <DBScopePanel
                        title={t('usersPage.access.addDBScope')}
                        description={t('usersPage.access.directDBScope')}
                        search={userDBScopeSearch}
                        onSearchChange={setUserDBScopeSearch}
                        connections={availableUserConnections}
                        emptyMessage={t('usersPage.access.noMatches')}
                        disabled={saving || userDrawerReadOnly}
                        onAdd={(connectionId) => setUserDraft((current) => ({
                          ...current,
                          directDBConnectionIDs: [...current.directDBConnectionIDs, connectionId],
                          pendingDelete: false,
                        }))}
                      />
                    </CardSection>
                  ) : null}

                  {drawerState.mode === 'edit-user' && selectedUser ? (
                    <CardSection title={t('usersPage.access.effectiveAccess')} icon={<Database className="h-4 w-4 text-accent" />}>
                      <InfoList
                        title={t('usersPage.access.effectivePermissions')}
                        items={(selectedUser.permissions ?? []).map((permissionKey) => localizePermissionMeta(getPermissionMeta(permissionKey), t).label)}
                        emptyMessage={t('usersPage.access.noPermissions')}
                      />
                      <InfoList
                        title={t('usersPage.access.effectiveDBScope')}
                        items={(selectedUser.db_connection_ids ?? []).map((connectionId) => getConnectionLabel(connectionId, connections))}
                        emptyMessage={t('usersPage.access.noDBScope')}
                      />
                    </CardSection>
                  ) : null}

                  {drawerState.mode === 'edit-user' && selectedUser ? (
                    <CardSection title={t('usersPage.sessions.title')} icon={<Shield className="h-4 w-4 text-accent" />}>
                      <div className="flex flex-wrap items-center justify-between gap-3">
                        <div>
                          <p className="text-[12px] font-semibold text-ink">{t('usersPage.sessions.management')}</p>
                          <p className="mt-1 text-[11px] text-muted">{t('usersPage.sessions.help')}</p>
                        </div>
                        <div className="flex items-center gap-2">
                          <button
                            type="button"
                            onClick={() => void refreshSelectedUserSessions(drawerState.userId)}
                            disabled={!canWrite || sessionsLoading || sessionsActing !== null}
                            className="inline-flex h-9 items-center gap-2 rounded-md border border-border bg-panel px-3 text-[12px] font-semibold text-ink transition hover:bg-panel-soft disabled:opacity-50"
                          >
                            <RefreshCw className={`h-3.5 w-3.5 ${sessionsLoading ? 'animate-spin' : ''}`} />
                            {t('usersPage.sessions.refresh')}
                          </button>
                          <button
                            type="button"
                            onClick={() => void handleRevokeUserSessions()}
                            disabled={!canWrite || sessionsLoading || sessionsActing !== null || selectedUserSessions.every((session) => session.revoked_at != null)}
                            className="inline-flex h-9 items-center gap-2 rounded-md border border-danger/20 bg-red-50 px-3 text-[12px] font-semibold text-danger transition hover:bg-red-100 disabled:opacity-50 dark:bg-red-950/40 dark:hover:bg-red-950/60"
                          >
                            <Trash2 className="h-3.5 w-3.5" />
                            {t('usersPage.sessions.revokeAll')}
                          </button>
                        </div>
                      </div>

                      {sessionsLoading ? (
                        <LoadingBlock message={t('usersPage.sessions.loading')} className="min-h-[120px] rounded-lg border-border bg-panel-soft" />
                      ) : selectedUserSessions.length === 0 ? (
                        <div className="rounded-lg border border-border bg-panel-soft px-3 py-3 text-[12px] text-muted">{t('usersPage.sessions.empty')}</div>
                      ) : (
                        <div className="grid gap-3">
                          <div className="overflow-x-auto rounded-lg border border-border">
                            <DataTable>
                              <DataTableHead>
                                <tr>
                                  <DataTableHeaderCell>{t('usersPage.sessions.session')}</DataTableHeaderCell>
                                  <DataTableHeaderCell>{t('usersPage.sessions.ip')}</DataTableHeaderCell>
                                  <DataTableHeaderCell>{t('usersPage.sessions.created')}</DataTableHeaderCell>
                                  <DataTableHeaderCell>{t('usersPage.sessions.expires')}</DataTableHeaderCell>
                                  <DataTableHeaderCell>{t('usersPage.sessions.status')}</DataTableHeaderCell>
                                  <DataTableHeaderCell className="text-right">{t('usersPage.sessions.actions')}</DataTableHeaderCell>
                                </tr>
                              </DataTableHead>
                              <DataTableBody>
                                {pagedSelectedUserSessions.map((session) => {
                                  const revoked = session.revoked_at != null
                                  return (
                                    <DataTableRow key={session.id} className="align-top">
                                      <DataTableCell className="max-w-[260px]">
                                        <p>{t('usersPage.sessions.sessionNumber', { id: session.id })}</p>
                                        <p className="mt-1 truncate text-[11px] text-muted" title={session.user_agent ?? ''}>
                                          {session.user_agent || t('usersPage.sessions.unknownAgent')}
                                        </p>
                                      </DataTableCell>
                                      <DataTableCell className="whitespace-nowrap text-muted">{session.ip_address || '-'}</DataTableCell>
                                      <DataTableCell className="whitespace-nowrap text-muted">{formatDateTime(session.created_at)}</DataTableCell>
                                      <DataTableCell className="whitespace-nowrap text-muted">{formatDateTime(session.expires_at)}</DataTableCell>
                                      <DataTableCell className="whitespace-nowrap">
                                        <Tag label={revoked ? t('usersPage.sessions.revoked') : t('usersPage.sessions.active')} tone={revoked ? 'default' : 'success'} />
                                      </DataTableCell>
                                      <DataTableCell className="whitespace-nowrap text-right">
                                        <button
                                          type="button"
                                          onClick={() => void handleRevokeUserSession(session.id)}
                                          disabled={!canWrite || sessionsActing !== null || revoked}
                                          className="inline-flex h-8 items-center gap-2 rounded-md border border-border bg-panel px-2.5 text-[12px] font-semibold text-ink transition hover:bg-panel-soft disabled:opacity-50"
                                        >
                                          <Trash2 className="h-3.5 w-3.5" />
                                          {t('usersPage.sessions.revoke')}
                                        </button>
                                      </DataTableCell>
                                    </DataTableRow>
                                  )
                                })}
                              </DataTableBody>
                            </DataTable>
                          </div>
                          <Pagination
                            total={selectedUserSessions.length}
                            pageSize={SESSION_PAGE_SIZE}
                            offset={selectedUserSessionsOffset}
                            count={pagedSelectedUserSessions.length}
                            onChange={setSelectedUserSessionsOffset}
                          />
                        </div>
                      )}
                    </CardSection>
                  ) : null}

                  {drawerState.mode === 'edit-user' && canWrite && !selectedUserSecurityLocked ? (
                    <CardSection title={t('usersPage.accountControls')} icon={<Shield className="h-4 w-4 text-accent" />}>
                      <div className="grid gap-3">
                        <div className="flex items-center justify-between gap-3 rounded-lg border border-border bg-panel-soft px-3 py-3">
                          <div>
                            <p className="text-[12px] font-semibold text-ink">{t('usersPage.controls.resetMFA')}</p>
                            <p className="mt-1 text-[11px] text-muted">{t('usersPage.controls.resetMFAHelp')}</p>
                          </div>
                          <button
                            type="button"
                            onClick={() => void handleResetUserMFA()}
                            disabled={saving || !canWrite || mfaResetting}
                            className="inline-flex h-10 items-center justify-center rounded-lg border border-border bg-panel px-4 text-[13px] font-semibold text-ink transition hover:bg-page disabled:opacity-50"
                          >
                            {mfaResetting ? <Loader2 className="mr-2 h-4 w-4 animate-spin" /> : null}
                            {t('usersPage.controls.resetMFA')}
                          </button>
                        </div>
                        <div className="flex items-center justify-between gap-3 rounded-lg border border-amber-200 bg-amber-50 px-3 py-3 dark:border-amber-800 dark:bg-amber-950/40">
                          <div>
                            <p className="text-[12px] font-semibold text-amber-800 dark:text-amber-300">{t('usersPage.controls.signInStatus')}</p>
                            <p className="mt-1 text-[11px] text-amber-700/90 dark:text-amber-300/90">{t('usersPage.controls.signInHelp')}</p>
                          </div>
                          <button
                            type="button"
                            onClick={() => setUserDraft((current) => ({ ...current, isActive: !current.isActive, pendingDelete: false }))}
                            disabled={saving || !canWrite}
                            className={`inline-flex h-10 items-center justify-center rounded-lg px-4 text-[13px] font-semibold transition disabled:opacity-50 ${
                              userDraft.isActive
                                ? 'border border-amber-300 bg-amber-100 text-amber-800 hover:bg-amber-200 dark:border-amber-700 dark:bg-amber-900/60 dark:text-amber-200 dark:hover:bg-amber-900/80'
                                : 'border border-amber-200 bg-panel text-amber-800 hover:bg-amber-50 dark:border-amber-800 dark:text-amber-300 dark:hover:bg-amber-950/40'
                            }`}
                          >
                            {userDraft.isActive ? t('usersPage.controls.markDisabled') : t('usersPage.controls.markEnabled')}
                          </button>
                        </div>
                        <div className="flex items-center justify-between gap-3 rounded-lg border border-danger/20 bg-red-50 px-3 py-3 dark:bg-red-950/40">
                          <div>
                            <p className="text-[12px] font-semibold text-danger">{t('usersPage.controls.deleteUser')}</p>
                            <p className="mt-1 text-[11px] text-danger/80">{t('usersPage.controls.deleteHelp')}</p>
                          </div>
                          <button
                            type="button"
                            onClick={() => setUserDraft((current) => ({ ...current, pendingDelete: !current.pendingDelete }))}
                            disabled={saving || !canWrite}
                            className={`inline-flex h-10 items-center justify-center rounded-lg px-4 text-[13px] font-semibold transition ${
                              userDraft.pendingDelete
                                ? 'border border-border bg-panel text-ink hover:bg-page'
                                : 'border border-danger/20 bg-red-100 text-danger hover:bg-red-200 dark:bg-red-950/60 dark:hover:bg-red-950/80'
                            }`}
                          >
                            {userDraft.pendingDelete ? t('usersPage.controls.cancelDelete') : t('usersPage.controls.markDelete')}
                          </button>
                        </div>
                      </div>
                    </CardSection>
                  ) : null}

                  {canWrite ? (
                  <div className="flex justify-end">
                    <button
                      type="submit"
                      disabled={
                        saving ||
                        selectedUserSecurityLocked ||
                        !userDraft.username.trim() ||
                        !userDraft.email.trim() ||
                        (drawerState.mode === 'create-user' && !userDraft.password.trim())
                      }
                      className="inline-flex h-10 min-w-[180px] items-center justify-center gap-2 rounded-lg bg-brand px-4 text-[13px] font-bold text-white shadow-soft transition hover:bg-brand/90 disabled:opacity-50"
                    >
                      {saving ? <Loader2 className="h-4 w-4 animate-spin" /> : null}
                      {drawerState.mode === 'create-user' ? t('usersPage.actions.confirmCreate') : userDraft.pendingDelete ? t('usersPage.actions.confirmDelete') : t('usersPage.actions.saveChanges')}
                    </button>
                  </div>
                  ) : null}

                  {drawerError ? <InlineAlert>{drawerError}</InlineAlert> : null}
                </form>
              ) : drawerState.mode === 'create-auth-group' || drawerState.mode === 'edit-auth-group' ? (
                <form className="grid gap-4" onSubmit={handleSaveAuthGroup}>
                  <CardSection title={t('usersPage.access.authGroupProfile')} icon={<Shield className="h-4 w-4 text-accent" />}>
                    <div className="grid gap-3">
                      <label className="grid gap-1.5 text-[12px] font-medium text-muted">
                        {t('usersPage.access.name')}
                        <input
                          aria-label={t('usersPage.access.name')}
                          value={authGroupDraft.name}
                          onChange={(event) => setAuthGroupDraft((current) => ({ ...current, name: event.target.value }))}
                          disabled={saving || authGroupDrawerReadOnly}
                          className="h-10 rounded-lg border border-border bg-panel-soft px-3 text-[13px] text-ink outline-none transition focus:border-accent focus:ring-2 focus:ring-accent/20 disabled:opacity-60"
                        />
                      </label>
                      <label className="grid gap-1.5 text-[12px] font-medium text-muted">
                        {t('usersPage.access.description')}
                        <input
                          aria-label={t('usersPage.access.description')}
                          value={authGroupDraft.description}
                          onChange={(event) => setAuthGroupDraft((current) => ({ ...current, description: event.target.value }))}
                          disabled={saving || authGroupDrawerReadOnly}
                          className="h-10 rounded-lg border border-border bg-panel-soft px-3 text-[13px] text-ink outline-none transition focus:border-accent focus:ring-2 focus:ring-accent/20 disabled:opacity-60"
                        />
                      </label>
                      {selectedAuthGroup ? (
                        <div className="grid gap-3 sm:grid-cols-2">
                          <InfoBox label={t('usersPage.columns.created')} value={formatDateTime(selectedAuthGroup.created_at ?? '')} />
                          <InfoBox label={t('usersPage.columns.updated')} value={formatDateTime(selectedAuthGroup.updated_at ?? '')} />
                        </div>
                      ) : null}
                    </div>
                  </CardSection>

                  <CardSection title={t('usersPage.access.boundUsers')} icon={<UsersIcon className="h-4 w-4 text-accent" />}>
                    <div className="flex flex-wrap gap-2">
                      {authGroupDraft.userIDs.length > 0
                        ? authGroupDraft.userIDs.map((userID) => {
                            const user = users.find((item) => item.id === userID) ?? selectedAuthGroup?.users.find((item) => item.id === userID)
                            return (
                              <ActionTag
                                key={userID}
                                label={user?.username ?? `User #${userID}`}
                                disabled={saving || authGroupDrawerReadOnly || (user?.protected === true && !currentUserCanManageProtectedAccess)}
                                onRemove={() => setAuthGroupDraft((current) => ({
                                  ...current,
                                  userIDs: current.userIDs.filter((id) => id !== userID),
                                  pendingDelete: false,
                                }))}
                              />
                            )
                          })
                        : <span className="text-[12px] text-muted">{t('usersPage.access.noUsers')}</span>}
                    </div>
                    <div className="grid gap-3 sm:grid-cols-[1fr_auto]">
                      <DropdownSelect
                        ariaLabel={t('usersPage.access.userSelection')}
                        value={pendingAuthGroupUserID}
                        onChange={setPendingAuthGroupUserID}
                        disabled={saving || authGroupDrawerReadOnly}
                        options={[
                          { value: '', label: t('usersPage.access.selectUser') },
                          ...users
                            .filter((user) => !authGroupDraft.userIDs.includes(user.id))
                            .filter((user) => currentUserCanManageProtectedAccess || user.protected !== true)
                            .map((user) => ({
                              value: String(user.id),
                              label: user.username,
                            })),
                        ]}
                      />
                      <button
                        type="button"
                        onClick={() => {
                          const userID = Number(pendingAuthGroupUserID)
                          if (!userID || authGroupDraft.userIDs.includes(userID)) {
                            return
                          }
                          setAuthGroupDraft((current) => ({
                            ...current,
                            userIDs: [...current.userIDs, userID],
                            pendingDelete: false,
                          }))
                          setPendingAuthGroupUserID('')
                        }}
                        disabled={saving || authGroupDrawerReadOnly || !pendingAuthGroupUserID}
                        className="inline-flex h-10 items-center justify-center rounded-lg border border-border bg-panel-soft px-4 text-[13px] font-semibold text-ink transition hover:bg-page disabled:opacity-50"
                      >
                        {t('usersPage.access.addUser')}
                      </button>
                    </div>
                  </CardSection>

                  <CardSection title={t('usersPage.access.permissions')} icon={<Shield className="h-4 w-4 text-accent" />}>
                    <PermissionGroupBoard
                      title={t('usersPage.access.currentPermissions')}
                      description={t('usersPage.access.permissions')}
                      groupedPermissions={groupPermissions(authGroupDraft.permissions, t)}
                      emptyMessage={t('usersPage.access.noPermissions')}
                      removable
                      disabled={saving || authGroupDrawerReadOnly}
                      onRemove={(permissionKey) => setAuthGroupDraft((current) => ({
                        ...current,
                        permissions: current.permissions.filter((item) => item !== permissionKey),
                        pendingDelete: false,
                      }))}
                    />
                    <PermissionSearchPanel
                      title={t('usersPage.access.addPermission')}
                      description={t('usersPage.access.addPermission')}
                      search={authGroupPermissionSearch}
                      onSearchChange={setAuthGroupPermissionSearch}
                      permissions={availableAuthGroupPermissions}
                      disabled={saving || authGroupDrawerReadOnly}
                      emptyMessage={t('usersPage.access.noMatches')}
                      onAdd={(permissionKey) => setAuthGroupDraft((current) => ({
                        ...current,
                        permissions: [...current.permissions, permissionKey],
                        pendingDelete: false,
                      }))}
                    />
                  </CardSection>

                  <CardSection title={t('usersPage.access.dbScope')} icon={<Database className="h-4 w-4 text-accent" />}>
                    <DBScopeBoard
                      title={t('usersPage.access.currentDBScope')}
                      description={t('usersPage.access.dbScope')}
                      connectionIDs={authGroupDraft.dbConnectionIDs}
                      resolveConnection={(connectionId) => connections.find((item) => item.id === connectionId)}
                      emptyMessage={t('usersPage.access.noDBScope')}
                      removable
                      disabled={saving || authGroupDrawerReadOnly}
                      onRemove={(connectionId) => setAuthGroupDraft((current) => ({
                        ...current,
                        dbConnectionIDs: current.dbConnectionIDs.filter((item) => item !== connectionId),
                        pendingDelete: false,
                      }))}
                    />
                    <DBScopePanel
                      title={t('usersPage.access.addDBScope')}
                      description={t('usersPage.access.addDBScope')}
                      search={authGroupDBScopeSearch}
                      onSearchChange={setAuthGroupDBScopeSearch}
                      connections={availableAuthGroupConnections}
                      emptyMessage={t('usersPage.access.noMatches')}
                      disabled={saving || authGroupDrawerReadOnly}
                      onAdd={(connectionId) => setAuthGroupDraft((current) => ({
                        ...current,
                        dbConnectionIDs: [...current.dbConnectionIDs, connectionId],
                        pendingDelete: false,
                      }))}
                    />
                  </CardSection>

                  {/* The DBA group cannot be deleted (ticket execution and workflow rules depend on it). */}
                  {drawerState.mode === 'edit-auth-group' && canWrite && !selectedAuthGroupIsProtected && drawerState.authGroupKey !== 'dba' ? (
                    <CardSection title={t('usersPage.accountControls')} icon={<Shield className="h-4 w-4 text-accent" />}>
                      <div className="grid gap-3">
                        <div className="flex items-center justify-between gap-3 rounded-lg border border-danger/20 bg-red-50 px-3 py-3 dark:bg-red-950/40">
                          <div>
                            <p className="text-[12px] font-semibold text-danger">{t('usersPage.access.confirmDelete')}</p>
                          </div>
                          <button
                            type="button"
                            onClick={() => setAuthGroupDraft((current) => ({ ...current, pendingDelete: !current.pendingDelete }))}
                            disabled={saving || !canWrite}
                            className={`inline-flex h-10 items-center justify-center rounded-lg px-4 text-[13px] font-semibold transition ${
                              authGroupDraft.pendingDelete
                                ? 'border border-border bg-panel text-ink hover:bg-page'
                                : 'border border-danger/20 bg-red-100 text-danger hover:bg-red-200 dark:bg-red-950/60 dark:hover:bg-red-950/80'
                            }`}
                          >
                            {authGroupDraft.pendingDelete ? t('common.actions.cancel') : t('usersPage.actions.confirmDelete')}
                          </button>
                        </div>
                      </div>
                    </CardSection>
                  ) : null}

                  {canWrite ? (
                  <div className="flex justify-end">
                    <button
                      type="submit"
                      disabled={saving || authGroupDrawerReadOnly || !authGroupDraft.name.trim()}
                      className="inline-flex h-10 min-w-[180px] items-center justify-center gap-2 rounded-lg bg-brand px-4 text-[13px] font-bold text-white shadow-soft transition hover:bg-brand/90 disabled:opacity-50"
                    >
                      {saving ? <Loader2 className="h-4 w-4 animate-spin" /> : null}
                      {drawerState.mode === 'create-auth-group' ? t('usersPage.access.createAuthGroup') : authGroupDraft.pendingDelete ? t('usersPage.actions.confirmDelete') : t('usersPage.access.saveAuthGroup')}
                    </button>
                  </div>
                  ) : null}

                  {drawerError ? <InlineAlert>{drawerError}</InlineAlert> : null}
                </form>
              ) : null}
            </div>
          </div>
        </div>
      ) : null}
      </div>
      <ConfirmDialog
        open={confirmState !== null}
        title={confirmState?.title ?? t('usersPage.confirm.changes')}
        description={confirmState ? <ConfirmSummary lines={confirmState.lines} /> : null}
        confirmLabel={confirmState?.confirmLabel ?? t('common.actions.confirm')}
        cancelLabel={t('common.actions.cancel')}
        tone={confirmState?.tone ?? 'default'}
        loading={saving}
        panelClassName="max-w-2xl"
        onCancel={() => {
          if (!saving) {
            setConfirmState(null)
          }
        }}
        onConfirm={() => {
          void handleConfirmSubmit()
        }}
      />
    </>
  )
}

function summarizeUserChanges(
  original: UserDetail,
  draft: UserDraft,
  labelMap: Map<string, string>,
  connections: DBConnection[],
  t: TFunction,
) {
  if (draft.pendingDelete) {
    return [t('usersPage.confirm.deleteUser', { value: original.username })]
  }

  const lines: string[] = []
  const originalGroups = original.memberships.map((membership) => membership.auth_group)
  const originalDirectPermissions = original.direct_permissions ?? []
  const originalDirectConnectionIDs = original.direct_db_connection_ids ?? []

  if (draft.username !== original.username) {
    lines.push(t('usersPage.confirm.changed', { field: t('usersPage.profile.username'), from: original.username, to: draft.username }))
  }
  if (draft.email !== original.email) {
    lines.push(t('usersPage.confirm.changed', { field: t('usersPage.profile.email'), from: original.email, to: draft.email }))
  }
  if (draft.larkRecipient !== original.lark_recipient) {
    lines.push(t('usersPage.confirm.changed', { field: t('usersPage.profile.larkOpenID'), from: original.lark_recipient || t('usersPage.notSet'), to: draft.larkRecipient || t('usersPage.notSet') }))
  }
  const originalLarkRecipientType = original.lark_recipient_type === 'union_id' ? 'union_id' : 'open_id'
  if (draft.larkRecipientType !== originalLarkRecipientType) {
    lines.push(t('usersPage.confirm.changed', { field: t('usersPage.profile.recipientType'), from: formatLarkRecipientType(original.lark_recipient_type), to: formatLarkRecipientType(draft.larkRecipientType) }))
  }
  if (draft.larkUnionID !== (original.lark_union_id ?? '')) {
    lines.push(t('usersPage.confirm.changed', { field: t('usersPage.profile.larkUnionID'), from: original.lark_union_id || t('usersPage.notSet'), to: draft.larkUnionID || t('usersPage.notSet') }))
  }
  if (draft.password.trim()) {
    lines.push(t('usersPage.confirm.passwordUpdated'))
  }
  if (draft.isActive !== original.is_active) {
    lines.push(t('usersPage.confirm.changed', { field: t('usersPage.columns.status'), from: original.is_active ? t('usersPage.status.active') : t('usersPage.status.disabled'), to: draft.isActive ? t('usersPage.status.active') : t('usersPage.status.disabled') }))
  }
  if (!equalStringArrays(originalGroups, draft.authGroups)) {
    lines.push(t('usersPage.confirm.authGroups', { value: formatAuthGroupList(draft.authGroups, labelMap) }))
  }
  if (!equalStringArrays(originalDirectPermissions, draft.directPermissions)) {
    lines.push(t('usersPage.confirm.directPermissions', { value: formatPermissionList(draft.directPermissions, t) }))
  }
  if (!equalNumberArrays(originalDirectConnectionIDs, draft.directDBConnectionIDs)) {
    lines.push(t('usersPage.confirm.directDBScope', { value: formatConnectionIDs(draft.directDBConnectionIDs, connections) }))
  }

  return lines
}

function formatLarkRecipientType(value: 'open_id' | 'union_id' | undefined) {
  return value === 'union_id' ? 'Union ID' : 'Open ID'
}

function canManageProtectedAccess(user: CurrentUser | null) {
  if (!user) {
    return false
  }
  if (user.protected || user.authGroupDetails.some((group) => group.is_protected)) {
    return true
  }
  const permissions = new Set(user.permissions)
  return PERMISSION_METADATA.every((permission) => permissions.has(permission.key))
}

function summarizeAuthGroupChanges(
  original: AuthGroupDetail,
  draft: AuthGroupDraft,
  users: UserSummary[],
  connections: DBConnection[],
  t: TFunction,
) {
  if (draft.pendingDelete) {
    return [`${t('usersPage.access.confirmDelete')}: ${original.label}`]
  }

  const lines: string[] = []
  const originalUserIDs = original.users.map((user) => user.id)
  const originalPermissions = original.permissions ?? []
  const originalConnectionIDs = original.db_connection_ids ?? []

  if (draft.name !== original.label) {
    lines.push(`${t('usersPage.access.name')}: ${original.label} -> ${draft.name}`)
  }
  if (draft.description !== original.description) {
    lines.push(`${t('usersPage.access.description')}: ${t('usersPage.status.updated', { defaultValue: 'updated' })}`)
  }
  if (!equalNumberArrays(originalUserIDs, draft.userIDs)) {
    lines.push(`${t('usersPage.access.boundUsers')}: ${formatUserIDs(draft.userIDs, users)}`)
  }
  if (!equalStringArrays(originalPermissions, draft.permissions)) {
    lines.push(`${t('usersPage.access.permissions')}: ${formatPermissionList(draft.permissions, t)}`)
  }
  if (!equalNumberArrays(originalConnectionIDs, draft.dbConnectionIDs)) {
    lines.push(`${t('usersPage.access.dbScope')}: ${formatConnectionIDs(draft.dbConnectionIDs, connections)}`)
  }

  return lines
}

function formatAuthGroupList(groups: string[], labelMap: Map<string, string>) {
  return groups.length > 0 ? groups.map((group) => labelMap.get(group) ?? group).join(', ') : 'None'
}

function formatUserIDs(userIDs: number[], users: UserSummary[]) {
  return userIDs.length > 0 ? userIDs.map((userID) => users.find((user) => user.id === userID)?.username ?? `User #${userID}`).join(', ') : 'None'
}

function formatConnectionIDs(connectionIDs: number[], connections: DBConnection[]) {
  return connectionIDs.length > 0 ? connectionIDs.map((id) => getConnectionLabel(id, connections)).join(', ') : 'None'
}

function toggleSortState<TSortKey extends string>(current: { key: TSortKey; direction: DataTableSortDirection }, key: TSortKey) {
  return {
    key,
    direction: current.key === key && current.direction === 'asc' ? 'desc' : 'asc',
  } satisfies { key: TSortKey; direction: DataTableSortDirection }
}

function compareUsers(left: UserSummary, right: UserSummary, sortState: { key: UsersSortKey; direction: DataTableSortDirection }) {
  const direction = sortDirection(sortState.direction)
  let result = 0
  switch (sortState.key) {
    case 'username':
      result = compareText(left.username, right.username)
      break
    case 'status':
      result = compareText(left.is_active ? 'active' : 'disabled', right.is_active ? 'active' : 'disabled')
      break
    case 'online':
      result = compareBoolean(left.online === true, right.online === true)
      break
    case 'lastLogin':
      result = compareDate(left.last_login_at ?? '', right.last_login_at ?? '')
      break
    case 'created':
      result = compareDate(left.created_at, right.created_at)
      break
    case 'updated':
      result = compareDate(left.updated_at, right.updated_at)
      break
  }
  return result !== 0 ? result * direction : compareText(left.username, right.username)
}

function compareAuthGroups(left: AuthGroupDetail, right: AuthGroupDetail, sortState: { key: AuthGroupsSortKey; direction: DataTableSortDirection }) {
  const direction = sortDirection(sortState.direction)
  let result = 0
  switch (sortState.key) {
    case 'authGroup':
      result = compareText(left.label || left.name, right.label || right.name)
      break
    case 'created':
      result = compareDate(left.created_at ?? '', right.created_at ?? '')
      break
    case 'updated':
      result = compareDate(left.updated_at ?? '', right.updated_at ?? '')
      break
  }
  return result !== 0 ? result * direction : compareText(left.label || left.name, right.label || right.name)
}

function compareResources(left: DBConnection, right: DBConnection, sortState: { key: ResourcesSortKey; direction: DataTableSortDirection }) {
  const direction = sortDirection(sortState.direction)
  const result = sortState.key === 'type'
    ? compareText(formatDBType(left.db_type), formatDBType(right.db_type))
    : compareText(left.name, right.name)
  return result !== 0 ? result * direction : compareText(left.name, right.name)
}

function compareQueryAccessRules(
  left: QueryAccessRule,
  right: QueryAccessRule,
  sortState: { key: QueryAccessSortKey; direction: DataTableSortDirection },
  users: UserSummary[],
  authGroups: AuthGroupDetail[],
) {
  const direction = sortDirection(sortState.direction)
  let result = 0
  switch (sortState.key) {
    case 'subject':
      result = compareText(formatQueryAccessSubjectText(left, users, authGroups), formatQueryAccessSubjectText(right, users, authGroups))
      break
    case 'subjectType':
      result = compareText(formatQueryAccessSubjectType(left.subject_type), formatQueryAccessSubjectType(right.subject_type))
      break
    case 'effect':
      result = compareText(left.effect, right.effect)
      break
    case 'expires':
      result = compareDate(left.expires_at ?? '', right.expires_at ?? '')
      break
    case 'status':
      result = compareText(getQueryAccessStatus(left), getQueryAccessStatus(right))
      break
  }
  return result !== 0 ? result * direction : left.id - right.id
}

function sortDirection(direction: DataTableSortDirection) {
  return direction === 'asc' ? 1 : -1
}

function compareText(left: string, right: string) {
  return left.localeCompare(right, undefined, { numeric: true, sensitivity: 'base' })
}

function compareDate(left: string, right: string) {
  return dateSortValue(left) - dateSortValue(right)
}

function compareBoolean(left: boolean, right: boolean) {
  if (left === right) {
    return 0
  }
  return left ? 1 : -1
}

function dateSortValue(value: string) {
  if (!value) {
    return Number.POSITIVE_INFINITY
  }
  const time = new Date(value).getTime()
  return Number.isFinite(time) ? time : Number.POSITIVE_INFINITY
}

function formatPermissionList(permissionKeys: string[], t: TFunction) {
  return permissionKeys.length > 0
    ? permissionKeys.map((permissionKey) => localizePermissionMeta(getPermissionMeta(permissionKey), t).label).join(', ')
    : t('usersPage.notSet')
}

function getConnectionLabel(connectionId: number, connections: DBConnection[]) {
  const connection = connections.find((item) => item.id === connectionId)
  return connection ? connection.name : `Connection #${connectionId}`
}

function formatDBType(dbType: string) {
  switch (dbType) {
    case 'postgres':
      return 'PostgreSQL'
    case 'redis':
      return 'Redis'
    default:
      return 'MySQL'
  }
}

function formatQueryAccessSubject(rule: QueryAccessRule, users: UserSummary[], authGroups: AuthGroupDetail[]) {
  return formatQueryAccessSubjectText(rule, users, authGroups)
}

function formatQueryAccessSubjectText(rule: QueryAccessRule, users: UserSummary[], authGroups: AuthGroupDetail[]) {
  if (rule.subject_type === 'user') {
    return users.find((user) => user.id === rule.subject_id)?.username ?? `User #${rule.subject_id}`
  }
  const group = authGroups.find((item) => item.id === rule.subject_id)
  return group?.label ?? group?.name ?? `Auth Group #${rule.subject_id}`
}

function formatQueryAccessSubjectType(subjectType: QueryAccessRule['subject_type']) {
  return subjectType === 'auth_group' ? 'Auth Group' : 'User'
}

function formatQueryAccessSource(rule: QueryAccessRule, t: TFunction) {
  if (rule.granted_via === 'ticket') {
    if (rule.source_ticket_no) {
      return (
        <Link
          to={`/tickets/${rule.source_ticket_no}`}
          className="font-mono text-[12px] text-accent underline-offset-2 transition hover:underline"
          title={rule.source_ticket_no}
        >
          {rule.source_ticket_no}
        </Link>
      )
    }
    return rule.source_ticket_id ? t('usersPage.queryAccess.ticketGrantID', { id: rule.source_ticket_id }) : t('usersPage.queryAccess.ticketGrant')
  }
  if (rule.granted_via === 'manual') {
    return t('usersPage.queryAccess.manualRule')
  }
  return rule.granted_via
}

function getQueryAccessStatus(rule: QueryAccessRule) {
  if (rule.revoked_at) {
    return 'revoked'
  }
  if (rule.expires_at && new Date(rule.expires_at).getTime() <= Date.now()) {
    return 'expired'
  }
  return 'active'
}

function hasAllPermissionsUser(user: UserSummary, authGroups: AuthGroupDetail[]) {
  return user.protected || user.auth_groups.some((groupName) => authGroups.some((group) => group.name === groupName && group.all_permissions))
}

function BindingTags({ items, emptyLabel, maxVisible = 2 }: { items: string[]; emptyLabel: string; maxVisible?: number }) {
  const { t } = useTranslation()
  const [expanded, setExpanded] = useState(false)

  if (items.length === 0) {
    return <span className="text-[12px] text-muted">{emptyLabel}</span>
  }

  const visibleItems = expanded ? items : items.slice(0, maxVisible)
  const hiddenCount = Math.max(0, items.length - visibleItems.length)

  return (
    <div className="flex flex-wrap gap-1.5">
      {visibleItems.map((item) => (
        <Tag key={item} label={item} title={item} />
      ))}
      {hiddenCount > 0 ? (
        <button
          type="button"
          onClick={() => setExpanded(true)}
          className="inline-flex items-center rounded-full border border-border bg-panel px-2 py-0.5 text-[10px] font-semibold text-muted transition hover:bg-panel-soft hover:text-ink"
          title={items.slice(maxVisible).join(', ')}
        >
          +{hiddenCount}
        </button>
      ) : expanded && items.length > maxVisible ? (
        <button
          type="button"
          onClick={() => setExpanded(false)}
          className="inline-flex items-center rounded-full border border-border bg-panel px-2 py-0.5 text-[10px] font-semibold text-muted transition hover:bg-panel-soft hover:text-ink"
        >
          {t('usersPage.less')}
        </button>
      ) : null}
    </div>
  )
}

function equalStringArrays(left: string[], right: string[]) {
  return JSON.stringify([...left].sort()) === JSON.stringify([...right].sort())
}

function equalNumberArrays(left: number[], right: number[]) {
  return JSON.stringify([...left].sort((a, b) => a - b)) === JSON.stringify([...right].sort((a, b) => a - b))
}

function getPermissionMeta(permissionKey: string): PermissionOption {
  return PERMISSION_INDEX.get(permissionKey) ?? {
    key: permissionKey,
    module: 'Other',
    action: 'Custom',
    label: permissionKey,
    description: 'Custom permission without a predefined description.',
  }
}

function localizePermissionMeta(permission: PermissionOption, t: TFunction): PermissionOption {
  const moduleKey = PERMISSION_MODULE_KEYS[permission.module] ?? 'other'
  const actionKey = PERMISSION_ACTION_KEYS[permission.action] ?? 'custom'
  const module = t(`usersPage.permissionCatalog.modules.${moduleKey}`)
  const action = t(`usersPage.permissionCatalog.actions.${actionKey}`)
  return {
    ...permission,
    module,
    action,
    label: `${module} · ${action}`,
    description: t('usersPage.permissionCatalog.description', { module, action }),
  }
}

function groupPermissions(permissionKeys: string[], t: TFunction) {
  const groups = new Map<string, PermissionOption[]>()
  permissionKeys.forEach((permissionKey) => {
    const meta = localizePermissionMeta(getPermissionMeta(permissionKey), t)
    const current = groups.get(meta.module) ?? []
    current.push(meta)
    groups.set(meta.module, current)
  })
  return Array.from(groups.entries()).map(([module, permissions]) => ({
    module,
    permissions: permissions.sort((left, right) => left.key.localeCompare(right.key)),
  }))
}

function filterPermissionCatalog(search: string, excluded: string[], t: TFunction) {
  const keyword = search.trim().toLowerCase()
  return PERMISSION_METADATA.filter((permission) => {
    if (excluded.includes(permission.key)) {
      return false
    }
    if (!keyword) {
      return true
    }
    const localized = localizePermissionMeta(permission, t)
    const haystack = [permission.key, permission.label, permission.module, permission.action, permission.description, localized.label, localized.module, localized.action, localized.description].join(' ').toLowerCase()
    return haystack.includes(keyword)
  })
}

function filterConnections(connections: DBConnection[], search: string, excludedIDs: number[]) {
  const keyword = search.trim().toLowerCase()
  return connections.filter((connection) => {
    if (excludedIDs.includes(connection.id)) {
      return false
    }
    if (!keyword) {
      return true
    }
    const haystack = [
      connection.name,
      connection.db_type,
      connection.host,
      connection.database_name ?? '',
      connection.username,
    ].join(' ').toLowerCase()
    return haystack.includes(keyword)
  })
}

function CardSection({ title, icon, children }: { title: string; icon: ReactNode; children: ReactNode }) {
  return (
    <section className="rounded-xl border border-border bg-panel shadow-soft">
      <div className="border-b border-border/80 px-4 py-3">
        <div className="flex items-center gap-2">
          {icon}
          <p className="text-[13px] font-semibold text-ink">{title}</p>
        </div>
      </div>
      <div className="grid gap-4 px-4 py-4">{children}</div>
    </section>
  )
}

function InfoBox({ label, value }: { label: string; value: string }) {
  return (
    <div className="rounded-lg border border-border bg-panel-soft px-3 py-3">
      <p className="text-[10px] font-bold uppercase tracking-[0.16em] text-faint">{label}</p>
      <p className="mt-1 text-[13px] text-ink">{value || '—'}</p>
    </div>
  )
}

function InfoList({ title, items, emptyMessage }: { title: string; items: string[]; emptyMessage: string }) {
  return (
    <div className="grid gap-2 rounded-lg border border-border bg-panel-soft px-3 py-3">
      <p className="text-[12px] font-semibold text-ink">{title}</p>
      <div className="flex flex-wrap gap-2">
        {items.length > 0 ? items.map((item) => <Tag key={item} label={item} />) : <span className="text-[12px] text-muted">{emptyMessage}</span>}
      </div>
    </div>
  )
}

function Tag({ label, tone = 'default', title }: { label: string; tone?: 'default' | 'danger' | 'success'; title?: string }) {
  return (
    <span
      title={title}
      className={`inline-flex items-center rounded-full border px-2 py-0.5 text-[10px] font-semibold ${
        tone === 'danger'
          ? 'border-danger/20 bg-red-50 text-danger dark:bg-red-950/40'
          : tone === 'success'
            ? 'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-800 dark:bg-emerald-950/40 dark:text-emerald-300'
            : 'border-border bg-panel-soft text-ink'
      }`}
    >
      {label}
    </span>
  )
}

function ActionTag({
  label,
  meta,
  disabled,
  onRemove,
}: {
  label: string
  meta?: string
  disabled?: boolean
  onRemove: () => void
}) {
  const { t } = useTranslation()
  return (
    <div className="inline-flex items-center gap-2 rounded-lg border border-border bg-panel px-3 py-2">
      <div>
        <p className="text-[12px] font-semibold text-ink">{label}</p>
        {meta ? <p className="text-[10px] text-muted">{meta}</p> : null}
      </div>
      <button
        type="button"
        onClick={onRemove}
        disabled={disabled}
        className="inline-flex h-7 w-7 items-center justify-center rounded-md border border-border bg-panel-soft text-muted transition hover:bg-page hover:text-ink disabled:opacity-40"
        aria-label={t('usersPage.remove', { label })}
      >
        <X className="h-3.5 w-3.5" />
      </button>
    </div>
  )
}

function PermissionGroupBoard({
  title,
  description,
  groupedPermissions,
  emptyMessage,
  removable = false,
  disabled = false,
  onRemove,
}: {
  title: string
  description: string
  groupedPermissions: Array<{ module: string; permissions: PermissionOption[] }>
  emptyMessage: string
  removable?: boolean
  disabled?: boolean
  onRemove?: (permissionKey: string) => void
}) {
  return (
    <div className="grid gap-3 rounded-xl border border-border bg-panel-soft/80 px-3 py-3">
      <div>
        <p className="text-[12px] font-semibold text-ink">{title}</p>
        <p className="mt-1 text-[11px] text-muted">{description}</p>
      </div>
      {groupedPermissions.length > 0 ? (
        groupedPermissions.map((group) => (
          <div key={group.module} className="grid gap-2 rounded-lg border border-border/80 bg-panel px-3 py-3">
            <p className="text-[11px] font-bold uppercase tracking-[0.14em] text-faint">{group.module}</p>
            <div className="flex flex-wrap gap-2">
              {group.permissions.map((permission) => (
                removable && onRemove ? (
                  <ActionTag
                    key={permission.key}
                    label={permission.label}
                    disabled={disabled}
                    onRemove={() => onRemove(permission.key)}
                  />
                ) : (
                  <Tag key={permission.key} label={permission.label} />
                )
              ))}
            </div>
          </div>
        ))
      ) : (
        <span className="text-[12px] text-muted">{emptyMessage}</span>
      )}
    </div>
  )
}

function PermissionSearchPanel({
  title,
  description,
  search,
  onSearchChange,
  permissions,
  disabled,
  emptyMessage,
  onAdd,
}: {
  title: string
  description: string
  search: string
  onSearchChange: (value: string) => void
  permissions: PermissionOption[]
  disabled: boolean
  emptyMessage: string
  onAdd: (permissionKey: string) => void
}) {
  const { t } = useTranslation()
  const localizedPermissions = permissions.map((permission) => localizePermissionMeta(permission, t))
  const grouped = localizedPermissions.reduce<Record<string, PermissionOption[]>>((accumulator, permission) => {
    accumulator[permission.module] = [...(accumulator[permission.module] ?? []), permission]
    return accumulator
  }, {})

  return (
    <div className="grid gap-3 rounded-xl border border-border bg-panel-soft/80 px-3 py-3">
      <div>
        <p className="text-[12px] font-semibold text-ink">{title}</p>
        <p className="mt-1 text-[11px] text-muted">{description}</p>
      </div>
      <SearchInput
        value={search}
        onChange={(event) => onSearchChange(event.target.value)}
        placeholder={t('usersPage.access.permissionSearch')}
        disabled={disabled}
      />
      <div className="grid gap-3">
        {Object.entries(grouped).length > 0 ? (
          Object.entries(grouped).map(([module, modulePermissions]) => (
            <div key={module} className="grid gap-2 rounded-lg border border-border/80 bg-panel px-3 py-3">
              <p className="text-[11px] font-bold uppercase tracking-[0.14em] text-faint">{module}</p>
              {modulePermissions.map((permission) => (
                <div key={permission.key} className="flex items-start justify-between gap-3 rounded-lg border border-border bg-panel-soft px-3 py-2.5">
                  <div>
                    <p className="text-[12px] font-semibold text-ink">{permission.label}</p>
                    <p className="mt-1 text-[11px] text-muted">{permission.description}</p>
                  </div>
                  <button
                    type="button"
                    onClick={() => onAdd(permission.key)}
                    disabled={disabled}
                    className="inline-flex h-8 items-center justify-center rounded-md border border-border bg-panel px-3 text-[12px] font-semibold text-ink transition hover:bg-page disabled:opacity-50"
                  >
                    {t('usersPage.access.add')}
                  </button>
                </div>
              ))}
            </div>
          ))
        ) : (
          <span className="text-[12px] text-muted">{emptyMessage}</span>
        )}
      </div>
    </div>
  )
}

function DBScopeBoard({
  title,
  description,
  connectionIDs,
  resolveConnection,
  emptyMessage,
  removable = false,
  disabled = false,
  onRemove,
}: {
  title: string
  description: string
  connectionIDs: number[]
  resolveConnection: (connectionId: number) => DBConnection | undefined
  emptyMessage: string
  removable?: boolean
  disabled?: boolean
  onRemove?: (connectionId: number) => void
}) {
  const { t } = useTranslation()
  return (
    <div className="grid gap-3 rounded-xl border border-border bg-panel-soft/80 px-3 py-3">
      <div>
        <p className="text-[12px] font-semibold text-ink">{title}</p>
        <p className="mt-1 text-[11px] text-muted">{description}</p>
      </div>
      <div className="flex flex-wrap gap-2">
        {connectionIDs.length > 0 ? connectionIDs.map((connectionId) => {
          const connection = resolveConnection(connectionId)
          const label = connection?.name ?? t('usersPage.connectionNumber', { id: connectionId })
          const meta = connection?.db_type
          return removable && onRemove ? (
            <ActionTag key={connectionId} label={label} meta={meta} disabled={disabled} onRemove={() => onRemove(connectionId)} />
          ) : (
            <Tag key={connectionId} label={label} />
          )
        }) : <span className="text-[12px] text-muted">{emptyMessage}</span>}
      </div>
    </div>
  )
}

function DBScopePanel({
  title,
  description,
  search,
  onSearchChange,
  connections,
  emptyMessage,
  disabled,
  onAdd,
}: {
  title: string
  description: string
  search: string
  onSearchChange: (value: string) => void
  connections: DBConnection[]
  emptyMessage: string
  disabled: boolean
  onAdd: (connectionId: number) => void
}) {
  const { t } = useTranslation()
  return (
    <div className="grid gap-3 rounded-xl border border-border bg-panel-soft/80 px-3 py-3">
      <div>
        <p className="text-[12px] font-semibold text-ink">{title}</p>
        <p className="mt-1 text-[11px] text-muted">{description}</p>
      </div>
      <SearchInput
        value={search}
        onChange={(event) => onSearchChange(event.target.value)}
        placeholder={t('usersPage.access.connectionSearch')}
        disabled={disabled}
      />
      <div className="grid gap-2">
        {connections.length > 0 ? connections.map((connection) => (
          <div key={connection.id} className="flex items-start justify-between gap-3 rounded-lg border border-border bg-panel px-3 py-2.5">
            <div>
              <p className="text-[12px] font-semibold text-ink">{connection.name}</p>
              <p className="mt-1 text-[11px] text-muted">{connection.db_type}</p>
            </div>
            <button
              type="button"
              onClick={() => onAdd(connection.id)}
              disabled={disabled}
              className="inline-flex h-8 items-center justify-center rounded-md border border-border bg-panel-soft px-3 text-[12px] font-semibold text-ink transition hover:bg-page disabled:opacity-50"
            >
              {t('usersPage.access.add')}
            </button>
          </div>
        )) : <span className="text-[12px] text-muted">{emptyMessage}</span>}
      </div>
    </div>
  )
}

function ConfirmSummary({ lines }: { lines: string[] }) {
  const { t } = useTranslation()
  return (
    <div className="space-y-3">
      <div className="rounded-xl border border-border bg-panel-soft/80 p-4">
        <p className="text-[11px] font-semibold uppercase tracking-[0.12em] text-faint">{t('usersPage.access.changeSummary')}</p>
        <div className="mt-3 grid gap-2">
          {lines.length > 0 ? (
            lines.map((line) => (
              <div key={line} className="rounded-lg border border-border/80 bg-panel px-3 py-2 text-[13px] text-ink">
                {line}
              </div>
            ))
          ) : (
            <div className="rounded-lg border border-border/80 bg-panel px-3 py-2 text-[13px] text-muted">{t('usersPage.access.noChanges')}</div>
          )}
        </div>
      </div>
      <p className="text-[12px] text-muted">{t('usersPage.access.confirmSummary')}</p>
    </div>
  )
}
