import { Suspense, lazy } from 'react'
import { BrowserRouter, Navigate, Route, Routes } from 'react-router-dom'
import { AppShell } from '@/app/layout/AppShell'
import { ProtectedRoute } from '@/app/router/ProtectedRoute'
import { pageLoaders } from '@/app/router/routeChunks'
import { RoleRoute } from '@/app/router/RoleRoute'
import { LoginPage } from '@/modules/auth/pages/LoginPage'
import { SetupWizard } from '@/pages/setup/SetupWizard'
import { defaultRouteForPermissions, TICKET_WORKSPACE_PERMISSIONS } from '@/shared/auth/permissions'
import { useAuth } from '@/shared/auth/AuthContext'
import { LoadingBlock } from '@/shared/ui/LoadingBlock'

const AuditLogsPage = lazy(() => pageLoaders.auditLogs().then((module) => ({ default: module.AuditLogsPage })))
const AccessScopesPage = lazy(() => pageLoaders.accessScopes().then((module) => ({ default: module.AccessScopesPage })))
const AccountSessionsPage = lazy(() => pageLoaders.accountSessions().then((module) => ({ default: module.SessionsPage })))
const DashboardPage = lazy(() => pageLoaders.dashboard().then((module) => ({ default: module.DashboardPage })))
const DBConnectionsPage = lazy(() => pageLoaders.dbConnections().then((module) => ({ default: module.DBConnectionsPage })))
const DBConnectionDetailPage = lazy(() => pageLoaders.dbConnectionDetail().then((module) => ({ default: module.DBConnectionDetailPage })))
const DBMetadataInventoryPage = lazy(() => pageLoaders.dbMetadataInventory().then((module) => ({ default: module.DBMetadataInventoryPage })))
const DBMetadataPartitionsPage = lazy(() => pageLoaders.dbMetadataPartitions().then((module) => ({ default: module.DBMetadataPartitionsPage })))
const DBMetadataObjectsPage = lazy(() => pageLoaders.dbMetadataObjects().then((module) => ({ default: module.DBMetadataObjectsPage })))
const MaskingDSLGuidePage = lazy(() => pageLoaders.maskingDslGuide().then((module) => ({ default: module.MaskingDSLGuidePage })))
const MaskingRulesPage = lazy(() => pageLoaders.maskingRules().then((module) => ({ default: module.MaskingRulesPage })))
const SettingsPage = lazy(() => pageLoaders.settings().then((module) => ({ default: module.SettingsPage })))
const SlowQuerySettingsPage = lazy(() => pageLoaders.slowQuerySettings().then((module) => ({ default: module.SlowQuerySettingsPage })))
const ScheduledSQLReportsPage = lazy(() => pageLoaders.scheduledSqlReports().then((module) => ({ default: module.ScheduledSQLReportsPage })))
const BinlogExportPage = lazy(() => pageLoaders.binlogExport().then((module) => ({ default: module.BinlogExportPage })))
const SessionManagementPage = lazy(() => pageLoaders.sessionManagement().then((module) => ({ default: module.SessionManagementPage })))
const TableSchemasPage = lazy(() => pageLoaders.tableSchemas().then((module) => ({ default: module.TableSchemasPage })))
const DataArchivePage = lazy(() => pageLoaders.dataArchive().then((module) => ({ default: module.DataArchivePage })))
const SlowQueriesPage = lazy(() => pageLoaders.slowQueries().then((module) => ({ default: module.SlowQueriesPage })))
const SQLEditorPage = lazy(() => pageLoaders.sqlEditor().then((module) => ({ default: module.SQLEditorPage })))
const SQLReviewRulesPage = lazy(() => pageLoaders.sqlReviewRules().then((module) => ({ default: module.SQLReviewRulesPage })))
const TicketDetailPage = lazy(() => pageLoaders.ticketDetail().then((module) => ({ default: module.TicketDetailPage })))
const NewTicketPage = lazy(() => pageLoaders.newTicket().then((module) => ({ default: module.NewTicketPage })))
const ChangePlanCreatePage = lazy(() => pageLoaders.changePlanCreate().then((module) => ({ default: module.ChangePlanCreatePage })))
const ChangePlanDetailPage = lazy(() => pageLoaders.changePlanDetail().then((module) => ({ default: module.ChangePlanDetailPage })))
const TicketsPage = lazy(() => pageLoaders.tickets().then((module) => ({ default: module.TicketsPage })))
const ChangePlansPage = lazy(() => pageLoaders.tickets().then((module) => ({ default: module.ChangePlansPage })))
const UsersPage = lazy(() => pageLoaders.users().then((module) => ({ default: module.UsersPage })))

function HomeRedirect() {
  const { user } = useAuth()
  if (user?.permissions?.length) {
    return <Navigate to="/dashboard" replace />
  }
  return <Navigate to={defaultRouteForPermissions(user?.permissions ?? [])} replace />
}

function RouteLoadingFallback() {
  return (
    <div className="p-3 sm:p-4">
      <LoadingBlock message="Loading page..." className="min-h-[320px] rounded-xl border-border bg-panel" />
    </div>
  )
}

export default function App() {
  return (
    <BrowserRouter future={{ v7_startTransition: true, v7_relativeSplatPath: true }}>
      <Suspense fallback={<RouteLoadingFallback />}>
        <Routes>
          <Route path="/login" element={<LoginPage />} />
          <Route path="/setup" element={<SetupWizard />} />
          <Route element={<ProtectedRoute />}>
            <Route element={<AppShell />}>
              <Route path="/" element={<HomeRedirect />} />
              <Route path="/dashboard" element={<DashboardPage />} />
              <Route path="/account/access-scopes" element={<AccessScopesPage />} />
              <Route path="/account/sessions" element={<AccountSessionsPage />} />
              <Route element={<RoleRoute allowedPermissions={[...TICKET_WORKSPACE_PERMISSIONS]} />}>
                <Route path="/tickets" element={<TicketsPage />} />
                <Route path="/tickets/:id" element={<TicketDetailPage />} />
              </Route>
              <Route element={<RoleRoute allowedPermissions={['tickets.apply']} />}>
                <Route path="/tickets/new" element={<NewTicketPage />} />
                <Route path="/tickets/change-plans" element={<ChangePlansPage />} />
                <Route path="/tickets/change-plans/new" element={<ChangePlanCreatePage />} />
                <Route path="/tickets/change-plans/:id" element={<ChangePlanDetailPage />} />
              </Route>
              <Route element={<RoleRoute allowedPermissions={['users.read', 'users.write']} />}>
                <Route path="/users" element={<UsersPage />} />
                <Route path="/users/groups" element={<UsersPage initialView="auth-groups" />} />
                <Route path="/users/resources" element={<UsersPage initialView="resources" />} />
                <Route path="/users/query-access" element={<UsersPage initialView="query-access" />} />
              </Route>
              <Route element={<RoleRoute allowedPermissions={['sql_editor.read']} />}>
                <Route path="/sql-editor" element={<SQLEditorPage />} />
              </Route>
              <Route element={<RoleRoute allowedPermissions={['scheduled_sql_reports.read', 'scheduled_sql_reports.write']} />}>
                <Route path="/scheduled-sql-reports" element={<ScheduledSQLReportsPage />} />
              </Route>
              <Route element={<RoleRoute allowedPermissions={['binlog_exports.read']} />}>
                <Route path="/dba-tools/binlog-export" element={<BinlogExportPage />} />
              </Route>
              <Route element={<RoleRoute allowedPermissions={['db_sessions.read']} />}>
                <Route path="/dba-tools/sessions-management" element={<SessionManagementPage />} />
              </Route>
              <Route element={<RoleRoute allowedPermissions={['table_schemas.read']} />}>
                <Route path="/dba-tools/table-schemas" element={<TableSchemasPage />} />
              </Route>
              <Route element={<RoleRoute allowedPermissions={['data_archive.read']} />}>
                <Route path="/dba-tools/data-archive" element={<DataArchivePage />} />
              </Route>
              <Route element={<RoleRoute allowedPermissions={['slow_query.read']} />}>
                <Route path="/dba-tools/slow-queries" element={<SlowQueriesPage />} />
              </Route>
              <Route element={<RoleRoute allowedPermissions={['db_connections.read', 'db_connections.write', 'db_connections.overview', 'db_connections.databases', 'db_connections.accounts']} />}>
                <Route path="/db-connections" element={<DBConnectionsPage />} />
              </Route>
              <Route element={<RoleRoute allowedPermissions={['db_connections.overview']} />}><Route path="/db-connections/:id/overview" element={<DBConnectionDetailPage view="overview" />} /></Route>
              <Route element={<RoleRoute allowedPermissions={['db_connections.databases']} />}><Route path="/db-connections/:id/databases" element={<DBConnectionDetailPage view="databases" />} /></Route>
              <Route element={<RoleRoute allowedPermissions={['db_connections.accounts']} />}><Route path="/db-connections/:id/accounts" element={<DBConnectionDetailPage view="accounts" />} /></Route>
              <Route element={<RoleRoute allowedPermissions={['db_metadata.read']} />}>
                <Route path="/db-metadata/inventory" element={<DBMetadataInventoryPage />} />
                <Route path="/db-metadata/objects" element={<DBMetadataObjectsPage />} />
                <Route path="/db-metadata/partitions" element={<DBMetadataPartitionsPage />} />
              </Route>
              <Route element={<RoleRoute allowedPermissions={['masking_rules.read', 'masking_rules.write']} />}>
                <Route path="/masking-rules" element={<MaskingRulesPage />} />
                <Route path="/masking-rules/dsl-guide" element={<MaskingDSLGuidePage />} />
              </Route>
              <Route element={<RoleRoute allowedPermissions={['sql_review.read', 'sql_review.write']} />}>
                <Route path="/sql-review-rules" element={<Navigate to="/sql-review-rules/mysql" replace />} />
                <Route path="/sql-review-rules/:engine" element={<SQLReviewRulesPage />} />
              </Route>
              <Route element={<RoleRoute allowedPermissions={['audit_logs.read', 'audit_logs.write']} />}>
                <Route path="/audit-logs" element={<AuditLogsPage />} />
              </Route>
              <Route element={<RoleRoute allowedPermissions={['settings.read', 'settings.write']} />}>
                <Route path="/settings" element={<Navigate to="/settings/workflow" replace />} />
                <Route path="/settings/workflow" element={<SettingsPage section="workflow" />} />
                <Route path="/settings/scans" element={<SettingsPage section="scans" />} />
                <Route path="/settings/query-execution" element={<SettingsPage section="query-execution" />} />
                <Route path="/settings/integrations" element={<SettingsPage section="integrations" />} />
                <Route path="/settings/slow-query" element={<SlowQuerySettingsPage />} />
              </Route>
            </Route>
          </Route>
          <Route path="*" element={<Navigate to="/" replace />} />
        </Routes>
      </Suspense>
    </BrowserRouter>
  )
}
