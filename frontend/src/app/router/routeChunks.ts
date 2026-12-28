import { matchPath } from 'react-router-dom'

// One loader per routed page. App.tsx wraps these in React.lazy; keeping them
// here lets the app start a page's download before the page is rendered.
export const pageLoaders = {
  auditLogs: () => import('@/modules/audit/pages/AuditLogsPage'),
  accessScopes: () => import('@/modules/account/pages/AccessScopesPage'),
  accountSessions: () => import('@/modules/account/pages/SessionsPage'),
  dashboard: () => import('@/modules/dashboard/pages/DashboardPage'),
  dbConnections: () => import('@/modules/db-connections/pages/DBConnectionsPage'),
  dbConnectionDetail: () => import('@/modules/db-connections/pages/DBConnectionDetailPage'),
  dbMetadataInventory: () => import('@/modules/db-metadata/pages/DBMetadataInventoryPage'),
  dbMetadataPartitions: () => import('@/modules/db-metadata/pages/DBMetadataPartitionsPage'),
  dbMetadataObjects: () => import('@/modules/db-metadata/pages/DBMetadataObjectsPage'),
  maskingDslGuide: () => import('@/modules/masking-rules/pages/MaskingDSLGuidePage'),
  maskingRules: () => import('@/modules/masking-rules/pages/MaskingRulesPage'),
  settings: () => import('@/modules/settings/pages/SettingsPage'),
  slowQuerySettings: () => import('@/modules/settings/pages/SlowQuerySettingsPage'),
  scheduledSqlReports: () => import('@/modules/scheduled-sql-reports/pages/ScheduledSQLReportsPage'),
  binlogExport: () => import('@/modules/binlog-export/pages/BinlogExportPage'),
  sessionManagement: () => import('@/modules/session-management/pages/SessionManagementPage'),
  tableSchemas: () => import('@/modules/table-schemas/pages/TableSchemasPage'),
  dataArchive: () => import('@/modules/data-archive/pages/DataArchivePage'),
  partitionPolicies: () => import('@/modules/partition-policies/pages/PartitionPoliciesPage'),
  slowQueries: () => import('@/modules/slow-queries/pages/SlowQueriesPage'),
  sqlEditor: () => import('@/modules/sql-editor/pages/SQLEditorPage'),
  sqlReviewRules: () => import('@/modules/sql-review-rules/pages/SQLReviewRulesPage'),
  ticketDetail: () => import('@/modules/tickets/pages/TicketDetailPage'),
  newTicket: () => import('@/modules/tickets/pages/NewTicketPage'),
  changePlanCreate: () => import('@/modules/tickets/pages/ChangePlanCreatePage'),
  changePlanDetail: () => import('@/modules/tickets/pages/ChangePlanDetailPage'),
  tickets: () => import('@/modules/tickets/pages/TicketsPage'),
  users: () => import('@/modules/users/pages/UsersPage'),
}

type PageLoader = () => Promise<unknown>

// First match wins, so literal paths come before the ":id" patterns they overlap.
const ROUTE_CHUNKS: Array<[string, PageLoader]> = [
  ['/', pageLoaders.dashboard],
  ['/dashboard', pageLoaders.dashboard],
  ['/account/access-scopes', pageLoaders.accessScopes],
  ['/account/sessions', pageLoaders.accountSessions],
  ['/tickets', pageLoaders.tickets],
  ['/tickets/new', pageLoaders.newTicket],
  ['/tickets/change-plans', pageLoaders.tickets],
  ['/tickets/change-plans/new', pageLoaders.changePlanCreate],
  ['/tickets/change-plans/:id', pageLoaders.changePlanDetail],
  ['/tickets/:id', pageLoaders.ticketDetail],
  ['/users/*', pageLoaders.users],
  ['/sql-editor', pageLoaders.sqlEditor],
  ['/scheduled-sql-reports', pageLoaders.scheduledSqlReports],
  ['/dba-tools/binlog-export', pageLoaders.binlogExport],
  ['/dba-tools/sessions-management', pageLoaders.sessionManagement],
  ['/dba-tools/table-schemas', pageLoaders.tableSchemas],
  ['/dba-tools/data-archive', pageLoaders.dataArchive],
  ['/dba-tools/partition-policies', pageLoaders.partitionPolicies],
  ['/dba-tools/slow-queries', pageLoaders.slowQueries],
  ['/db-connections', pageLoaders.dbConnections],
  ['/db-connections/:id/*', pageLoaders.dbConnectionDetail],
  ['/db-metadata/inventory', pageLoaders.dbMetadataInventory],
  ['/db-metadata/objects', pageLoaders.dbMetadataObjects],
  ['/db-metadata/partitions', pageLoaders.dbMetadataPartitions],
  ['/masking-rules', pageLoaders.maskingRules],
  ['/masking-rules/dsl-guide', pageLoaders.maskingDslGuide],
  ['/sql-review-rules/*', pageLoaders.sqlReviewRules],
  ['/audit-logs', pageLoaders.auditLogs],
  ['/settings/slow-query', pageLoaders.slowQuerySettings],
  ['/settings/*', pageLoaders.settings],
]

export function routeChunkLoader(pathname: string): PageLoader | null {
  const match = ROUTE_CHUNKS.find(([pattern]) => matchPath(pattern, pathname))
  return match ? match[1] : null
}

// Starts downloading the page for this path. On a page load this runs while
// the session is still being verified, instead of after. A path missing from
// the table only loses the head start; React.lazy still loads it on render.
export function preloadRouteChunk(pathname: string): void {
  void routeChunkLoader(pathname)?.().catch(() => undefined)
}
