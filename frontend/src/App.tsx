import { Suspense, lazy } from 'react'
import { BrowserRouter, Navigate, Route, Routes } from 'react-router-dom'
import { AppShell } from '@/app/layout/AppShell'
import { ProtectedRoute } from '@/app/router/ProtectedRoute'
import { RoleRoute } from '@/app/router/RoleRoute'
import { LoginPage } from '@/modules/auth/pages/LoginPage'
import { SetupWizard } from '@/pages/setup/SetupWizard'
import { defaultRouteForPermissions, TICKET_WORKSPACE_PERMISSIONS } from '@/shared/auth/permissions'
import { useAuth } from '@/shared/auth/AuthContext'
import { LoadingBlock } from '@/shared/ui/LoadingBlock'

const AuditLogsPage = lazy(() => import('@/modules/audit/pages/AuditLogsPage').then((module) => ({ default: module.AuditLogsPage })))
const AccessScopesPage = lazy(() => import('@/modules/account/pages/AccessScopesPage').then((module) => ({ default: module.AccessScopesPage })))
const AccountSessionsPage = lazy(() => import('@/modules/account/pages/SessionsPage').then((module) => ({ default: module.SessionsPage })))
const DashboardPage = lazy(() => import('@/modules/dashboard/pages/DashboardPage').then((module) => ({ default: module.DashboardPage })))
const DBConnectionsPage = lazy(() => import('@/modules/db-connections/pages/DBConnectionsPage').then((module) => ({ default: module.DBConnectionsPage })))
const DBConnectionDetailPage = lazy(() => import('@/modules/db-connections/pages/DBConnectionDetailPage').then((module) => ({ default: module.DBConnectionDetailPage })))
const DBMetadataInventoryPage = lazy(() => import('@/modules/db-metadata/pages/DBMetadataInventoryPage').then((module) => ({ default: module.DBMetadataInventoryPage })))
const DBMetadataPartitionsPage = lazy(() => import('@/modules/db-metadata/pages/DBMetadataPartitionsPage').then((module) => ({ default: module.DBMetadataPartitionsPage })))
const DBMetadataObjectsPage = lazy(() => import('@/modules/db-metadata/pages/DBMetadataObjectsPage').then((module) => ({ default: module.DBMetadataObjectsPage })))
const MaskingDSLGuidePage = lazy(() => import('@/modules/masking-rules/pages/MaskingDSLGuidePage').then((module) => ({ default: module.MaskingDSLGuidePage })))
const MaskingRulesPage = lazy(() => import('@/modules/masking-rules/pages/MaskingRulesPage').then((module) => ({ default: module.MaskingRulesPage })))
const SettingsPage = lazy(() => import('@/modules/settings/pages/SettingsPage').then((module) => ({ default: module.SettingsPage })))
const SlowQuerySettingsPage = lazy(() => import('@/modules/settings/pages/SlowQuerySettingsPage').then((module) => ({ default: module.SlowQuerySettingsPage })))
const ScheduledSQLReportsPage = lazy(() => import('@/modules/scheduled-sql-reports/pages/ScheduledSQLReportsPage').then((module) => ({ default: module.ScheduledSQLReportsPage })))
const BinlogExportPage = lazy(() => import('@/modules/binlog-export/pages/BinlogExportPage').then((module) => ({ default: module.BinlogExportPage })))
const SessionManagementPage = lazy(() => import('@/modules/session-management/pages/SessionManagementPage').then((module) => ({ default: module.SessionManagementPage })))
const TableSchemasPage = lazy(() => import('@/modules/table-schemas/pages/TableSchemasPage').then((module) => ({ default: module.TableSchemasPage })))
const DataArchivePage = lazy(() => import('@/modules/data-archive/pages/DataArchivePage').then((module) => ({ default: module.DataArchivePage })))
const SlowQueriesPage = lazy(() => import('@/modules/slow-queries/pages/SlowQueriesPage').then((module) => ({ default: module.SlowQueriesPage })))
const SQLEditorPage = lazy(() => import('@/modules/sql-editor/pages/SQLEditorPage').then((module) => ({ default: module.SQLEditorPage })))
const SQLReviewRulesPage = lazy(() => import('@/modules/sql-review-rules/pages/SQLReviewRulesPage').then((module) => ({ default: module.SQLReviewRulesPage })))
const TicketDetailPage = lazy(() => import('@/modules/tickets/pages/TicketDetailPage').then((module) => ({ default: module.TicketDetailPage })))
const NewTicketPage = lazy(() => import('@/modules/tickets/pages/NewTicketPage').then((module) => ({ default: module.NewTicketPage })))
const ChangePlanCreatePage = lazy(() => import('@/modules/tickets/pages/ChangePlanCreatePage').then((module) => ({ default: module.ChangePlanCreatePage })))
const ChangePlanDetailPage = lazy(() => import('@/modules/tickets/pages/ChangePlanDetailPage').then((module) => ({ default: module.ChangePlanDetailPage })))
const TicketsPage = lazy(() => import('@/modules/tickets/pages/TicketsPage').then((module) => ({ default: module.TicketsPage })))
const ChangePlansPage = lazy(() => import('@/modules/tickets/pages/TicketsPage').then((module) => ({ default: module.ChangePlansPage })))
const UsersPage = lazy(() => import('@/modules/users/pages/UsersPage').then((module) => ({ default: module.UsersPage })))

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
