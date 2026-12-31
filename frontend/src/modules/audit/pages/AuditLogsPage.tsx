import { useMemo, useState } from 'react'
import { createPortal } from 'react-dom'
import type { TFunction } from 'i18next'
import { Download, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { STALE_ROWS_CLASS, useCachedQuery } from '@/shared/lib/useCachedQuery'
import { ApiError } from '@/shared/api/client'
import { useAuth } from '@/shared/auth/AuthContext'
import { i18n } from '@/shared/i18n/i18n'
import { formatDateTime } from '@/shared/lib/format'
import { useDebouncedValue } from '@/shared/lib/useDebouncedValue'
import type { AuditLog } from '@/shared/types/audit'
import { DateTimeField, FROM_DATE_PRESETS, TO_DATE_PRESETS, toRFC3339 } from '@/shared/ui/DateTimeField'
import { EmptyBlock } from '@/shared/ui/EmptyBlock'
import { Pagination } from '@/shared/ui/Pagination'
import { DropdownSelect } from '@/shared/ui/DropdownSelect'
import { InlineAlert } from '@/shared/ui/InlineAlert'
import { LoadingBlock } from '@/shared/ui/LoadingBlock'
import { exportAuditLogs, listAuditLogs } from '@/modules/audit/api'
import { useToast } from '@/shared/ui/ToastContext'
import { SearchInput } from '@/shared/ui/SearchInput'
import { connectionLabel } from '@/shared/lib/connectionLabel'
import {
  DataTable,
  DataTableBody,
  DataTableCell,
  DataTableHead,
  DataTableHeaderCell,
  DataTableRow,
  DataTableScroll,
  DataTableSurface,
} from '@/shared/ui/DataTable'

const PAGE_SIZE = 20

const ACTION_OPTIONS = [
  { value: '', label: 'All Actions' },
  { value: 'login', label: 'Login' },
  { value: 'login_failed', label: 'Login Failed' },
  { value: 'logout', label: 'Logout' },
  { value: 'mfa_enable', label: 'Enable MFA' },
  { value: 'mfa_failed', label: 'MFA Failed' },
  { value: 'refresh_token_reuse_detected', label: 'Refresh Token Reuse Detected' },
  { value: 'session_revoke', label: 'Revoke Session' },
  { value: 'session_revoke_all', label: 'Revoke All Sessions' },
  { value: 'auth_rate_limited', label: 'Auth Rate Limited' },
  { value: 'setup_admin_create', label: 'Setup Admin Create' },
  { value: 'setup_admin_create_failed', label: 'Setup Admin Create Failed' },
  { value: 'auth_group_security_denied', label: 'Auth Group Security Denied' },
  { value: 'user_security_denied', label: 'User Security Denied' },
  { value: 'auth_group_permission_add', label: 'Add Auth Group Permission' },
  { value: 'auth_group_permission_remove', label: 'Remove Auth Group Permission' },
  { value: 'auth_group_db_connection_add', label: 'Add Auth Group DB Connection' },
  { value: 'auth_group_db_connection_remove', label: 'Remove Auth Group DB Connection' },
  { value: 'user_create', label: 'Create User' },
  { value: 'user_update', label: 'Update User' },
  { value: 'user_delete', label: 'Delete User' },
  { value: 'user_session_revoke', label: 'Revoke User Session' },
  { value: 'user_session_revoke_all', label: 'Revoke All User Sessions' },
  { value: 'user_mfa_reset', label: 'Reset User MFA' },
  { value: 'user_mfa_reset_break_glass', label: 'Break Glass MFA Reset' },
  { value: 'user_membership_add', label: 'Add Group Membership' },
  { value: 'user_membership_remove', label: 'Remove Group Membership' },
  { value: 'user_permission_add', label: 'Add User Permission' },
  { value: 'user_permission_remove', label: 'Remove User Permission' },
  { value: 'user_db_connection_add', label: 'Add User DB Connection' },
  { value: 'user_db_connection_remove', label: 'Remove User DB Connection' },
  { value: 'db_connection_test', label: 'Test DB Connection' },
  { value: 'saved_query_create', label: 'Create Saved Query' },
  { value: 'saved_query_delete', label: 'Delete Saved Query' },
  { value: 'setting_change', label: 'Setting Change' },
  { value: 'settings_update', label: 'Update Settings' },
  { value: 'workflow_rules_update', label: 'Update Workflow Rules' },
  { value: 'ticket_submit', label: 'Submit Ticket' },
  { value: 'ticket_approve', label: 'Approve Ticket' },
  { value: 'ticket_auto_approve', label: 'Auto Approve Ticket' },
  { value: 'ticket_reject', label: 'Reject Ticket' },
  { value: 'ticket_withdraw', label: 'Withdraw Ticket' },
  { value: 'ticket_execute_start', label: 'Start Execution' },
  { value: 'ticket_execute_complete', label: 'Execution Complete' },
  { value: 'ticket_execute_failed', label: 'Execution Failed' },
  { value: 'ticket_schedule', label: 'Schedule Execution' },
  { value: 'ticket_stop', label: 'Stop Ticket' },
  { value: 'ticket_revoke', label: 'Revoke Ticket Access' },
  { value: 'ticket_forbidden_access', label: 'Forbidden Ticket Access' },
  { value: 'workflow_resolution_failed', label: 'Workflow Resolution Failed' },
  { value: 'workflow_resolution_retry', label: 'Retry Workflow Resolution' },
  { value: 'workflow_resolution_retry_failed', label: 'Workflow Resolution Retry Failed' },
  { value: 'workflow_auto_execute_start', label: 'Workflow Auto Execute Start' },
  { value: 'workflow_auto_execute_complete', label: 'Workflow Auto Execute Complete' },
  { value: 'workflow_auto_execute_failed', label: 'Workflow Auto Execute Failed' },
  { value: 'query_execute', label: 'Execute Query' },
  { value: 'query_blocked', label: 'Query Blocked' },
  { value: 'export_create', label: 'Create Export' },
  { value: 'export_approve', label: 'Approve Export' },
  { value: 'export_reject', label: 'Reject Export' },
  { value: 'export_download', label: 'Download Export' },
  { value: 'export_download_failed', label: 'Download Export Failed' },
  { value: 'audit_export', label: 'Export Audit Log' },
  { value: 'notification_delivery', label: 'Notification Delivery' },
  { value: 'notification_failure', label: 'Notification Failure' },
  { value: 'query_access_rule_create', label: 'Create Query Access Rule' },
  { value: 'query_access_rule_update', label: 'Update Query Access Rule' },
  { value: 'query_access_rule_revoke', label: 'Revoke Query Access Rule' },
  { value: 'scheduled_sql_report_create', label: 'Create Scheduled SQL Report' },
  { value: 'scheduled_sql_report_update', label: 'Update Scheduled SQL Report' },
  { value: 'scheduled_sql_report_delete', label: 'Delete Scheduled SQL Report' },
  { value: 'scheduled_sql_report_run', label: 'Run Scheduled SQL Report' },
  { value: 'scheduled_sql_report_run_failed', label: 'Scheduled SQL Report Run Failed' },
  { value: 'scheduled_sql_report_delivery_failed', label: 'Scheduled SQL Report Delivery Failed' },
] as const

const RESOURCE_OPTIONS = [
  { value: '', label: 'All Resources' },
  { value: 'db_connection', label: 'DB Connection' },
  { value: 'ticket', label: 'Ticket' },
  { value: 'user', label: 'User' },
  { value: 'export', label: 'Export' },
  { value: 'audit_log', label: 'Audit Log' },
  { value: 'query_access_rule', label: 'Query Access Rule' },
  { value: 'auth_group', label: 'Auth Group' },
  { value: 'saved_query', label: 'Saved Query' },
  { value: 'scheduled_sql_report', label: 'Scheduled SQL Report' },
  { value: 'auth', label: 'Auth' },
] as const

const EMPTY_LOGS: AuditLog[] = []

export function AuditLogsPage() {
  const { t } = useTranslation()
  const { user } = useAuth()
  const { pushToast } = useToast()
  const [filters, setFilters] = useState({
    actionType: '',
    actorKeyword: '',
    resourceType: '',
    resourceKeyword: '',
    from: '',
    to: '',
  })
  const [offset, setOffset] = useState(0)
  const [selectedLog, setSelectedLog] = useState<AuditLog | null>(null)
  const canExport = user?.permissions.includes('audit_logs.write') ?? false
  const query = useMemo(() => ({ filters, offset }), [filters, offset])
  const debouncedQuery = useDebouncedValue(query, 300)
  const actionOptions = useMemo(
    () => ACTION_OPTIONS.map((option) => ({ ...option, label: t(`auditLogsPage.actions.${option.value || 'all'}`, { defaultValue: option.label }) })),
    [t],
  )
  const resourceOptions = useMemo(
    () => RESOURCE_OPTIONS.map((option) => ({ ...option, label: t(`auditLogsPage.resources.${option.value || 'all'}`, { defaultValue: option.label }) })),
    [t],
  )

  const logsQuery = useCachedQuery(`audit-logs:${JSON.stringify(debouncedQuery)}`, () => {
    const resourceFilter = resolveResourceFilter(debouncedQuery.filters.resourceType, debouncedQuery.filters.resourceKeyword)
    return listAuditLogs({
      actionType: debouncedQuery.filters.actionType,
      actorName: debouncedQuery.filters.actorKeyword.trim(),
      resourceType: resourceFilter.resourceType,
      resourceName: resourceFilter.resourceName,
      from: toRFC3339(debouncedQuery.filters.from),
      to: toRFC3339(debouncedQuery.filters.to),
      offset: debouncedQuery.offset,
      limit: PAGE_SIZE,
    })
  })
  const logs = logsQuery.data?.logs ?? EMPTY_LOGS
  const total = logsQuery.data?.total ?? 0
  const loading = !logsQuery.loaded
  const error = logsQuery.error
    ? (logsQuery.error instanceof ApiError ? logsQuery.error.message : i18n.t('auditLogsPage.errors.load'))
    : ''

  function updateFilters(patch: Partial<typeof filters>) {
    setFilters((current) => ({ ...current, ...patch }))
    setOffset(0)
  }

  async function handleExport() {
    const resourceFilter = resolveResourceFilter(filters.resourceType, filters.resourceKeyword)
    try {
      const response = await exportAuditLogs({
        actionType: filters.actionType,
        actorName: filters.actorKeyword.trim(),
        resourceType: resourceFilter.resourceType,
        resourceName: resourceFilter.resourceName,
        from: toRFC3339(filters.from),
        to: toRFC3339(filters.to),
      })
      const blob = await response.blob()
      const url = window.URL.createObjectURL(blob)
      const anchor = document.createElement('a')
      anchor.href = url
      anchor.download = getDownloadFilename(response.headers.get('content-disposition')) ?? 'audit-logs.csv'
      document.body.appendChild(anchor)
      anchor.click()
      document.body.removeChild(anchor)
      window.URL.revokeObjectURL(url)
      pushToast(t('auditLogsPage.exportStarted'), 'success', { placement: 'center' })
    } catch (exportError) {
      pushToast(exportError instanceof ApiError ? exportError.message : t('auditLogsPage.errors.export'), 'error', { placement: 'center', durationMs: 3600 })
    }
  }

  return (
    <div className="flex min-h-full flex-col gap-3 p-3 sm:p-4">
      <section>
        <div className="py-1">
          <div className="flex flex-wrap items-end gap-2.5">
            <FilterHint
              hint={t('auditLogsPage.hints.action')}
              className="min-w-[180px] flex-1 xl:max-w-[210px]"
            >
              <SelectField
                value={filters.actionType}
                onChange={(value) => updateFilters({ actionType: value })}
                options={actionOptions}
              />
            </FilterHint>
            <FilterHint
              hint={t('auditLogsPage.hints.resourceType')}
              className="min-w-[180px] flex-1 xl:max-w-[210px]"
            >
              <SelectField
                value={filters.resourceType}
                onChange={(value) => updateFilters({ resourceType: value })}
                options={resourceOptions}
              />
            </FilterHint>
            <FilterHint
              hint={t('auditLogsPage.hints.actor')}
              className="min-w-[160px] flex-1 xl:max-w-[180px]"
            >
              <SearchInput
                value={filters.actorKeyword}
                onChange={(event) => updateFilters({ actorKeyword: event.target.value })}
                placeholder={t('auditLogsPage.actor')}
              />
            </FilterHint>
            <FilterHint
              hint={t('auditLogsPage.hints.resource')}
              className="min-w-[170px] flex-1 xl:max-w-[190px]"
            >
              <SearchInput
                value={filters.resourceKeyword}
                onChange={(event) => updateFilters({ resourceKeyword: event.target.value })}
                placeholder={t('auditLogsPage.resource')}
              />
            </FilterHint>
            <FilterHint
              hint={t('auditLogsPage.hints.from')}
              className="min-w-[210px] flex-1 xl:max-w-[250px]"
            >
              <DateTimeField
                value={filters.from}
                onChange={(value) => updateFilters({ from: value })}
                placeholder={t('auditLogsPage.startDateTime')}
                presets={FROM_DATE_PRESETS}
              />
            </FilterHint>
            <FilterHint
              hint={t('auditLogsPage.hints.to')}
              className="min-w-[210px] flex-1 xl:max-w-[250px]"
            >
              <DateTimeField
                value={filters.to}
                onChange={(value) => updateFilters({ to: value })}
                placeholder={t('auditLogsPage.endDateTime')}
                presets={TO_DATE_PRESETS}
              />
            </FilterHint>

            {canExport ? (
              <button
                type="button"
                onClick={() => {
                  void handleExport()
                }}
                className="inline-flex h-9 shrink-0 items-center justify-center gap-2 rounded-lg border border-border bg-panel px-4 text-[13px] font-semibold text-ink transition hover:bg-page xl:ml-auto"
              >
                <Download className="h-4 w-4" />
                {t('auditLogsPage.export')}
              </button>
            ) : null}
          </div>
        </div>
      </section>

      {error ? <InlineAlert>{error}</InlineAlert> : null}

      <DataTableSurface>
        {loading ? (
          <LoadingBlock message={t('auditLogsPage.loading')} className="h-60 rounded-none border-0" />
        ) : error && logs.length === 0 ? (
          <EmptyBlock>{t('common.loadFailed')}</EmptyBlock>
        ) : logs.length === 0 ? (
          <EmptyBlock>{t('auditLogsPage.empty')}</EmptyBlock>
        ) : (
          <DataTableScroll aria-busy={logsQuery.stale} className={logsQuery.stale ? STALE_ROWS_CLASS : undefined}>
            <DataTable>
              <DataTableHead>
                <tr>
                  <DataTableHeaderCell>{t('auditLogsPage.created')}</DataTableHeaderCell>
                  <DataTableHeaderCell>{t('auditLogsPage.actor')}</DataTableHeaderCell>
                  <DataTableHeaderCell>{t('auditLogsPage.action')}</DataTableHeaderCell>
                  <DataTableHeaderCell>{t('auditLogsPage.resource')}</DataTableHeaderCell>
                  <DataTableHeaderCell>IP</DataTableHeaderCell>
                  <DataTableHeaderCell>{t('auditLogsPage.details')}</DataTableHeaderCell>
                </tr>
              </DataTableHead>
              <DataTableBody>
                {logs.map((log) => (
                  <DataTableRow key={log.id}>
                    <DataTableCell className="whitespace-nowrap">{formatAuditDateTime(log.created_at, true)}</DataTableCell>
                    <DataTableCell className="whitespace-nowrap">
                      {formatActor(log, t)}
                      {formatOnBehalfOf(log, t) ? <span className="ml-1.5 text-muted">{formatOnBehalfOf(log, t)}</span> : null}
                      {formatViaAgent(log, t) ? <span className="ml-1.5 text-muted">{formatViaAgent(log, t)}</span> : null}
                    </DataTableCell>
                    <DataTableCell className="whitespace-nowrap">{formatActionType(log.action_type, t)}</DataTableCell>
                    <DataTableCell className="max-w-[360px]">
                      <div className="truncate" title={formatResource(log, t)}>
                        {formatResource(log, t)}
                      </div>
                    </DataTableCell>
                    <DataTableCell className="whitespace-nowrap">{formatIPAddress(log.ip_address, t)}</DataTableCell>
                    <DataTableCell>
                      <button
                        type="button"
                        onClick={() => setSelectedLog(log)}
                        className="inline-flex h-8 items-center justify-center rounded-lg border border-border bg-panel-soft px-3 text-[12px] font-medium text-muted transition hover:bg-page hover:text-ink"
                      >
                        {t('auditLogsPage.view')}
                      </button>
                    </DataTableCell>
                  </DataTableRow>
                ))}
              </DataTableBody>
            </DataTable>
          </DataTableScroll>
        )}
      </DataTableSurface>

      <Pagination offset={offset} pageSize={PAGE_SIZE} count={logs.length} total={total} onChange={setOffset} />

      {selectedLog ? createPortal(
        <div className="motion-overlay fixed inset-0 z-[120] flex items-center justify-center bg-slate-950/28 px-3 py-3 sm:px-4 sm:py-4">
          <div
            role="dialog"
            aria-modal="true"
            aria-labelledby="audit-log-detail-title"
            className="flex max-h-[min(720px,calc(100vh-2rem))] w-full max-w-[760px] flex-col overflow-hidden rounded-xl border border-border bg-panel shadow-[0_22px_60px_rgba(15,23,42,0.18)]"
          >
            <div className="flex items-start justify-between border-b border-border/80 px-5 py-4">
              <div>
                <h3 id="audit-log-detail-title" className="text-[22px] font-bold tracking-[-0.03em] text-ink">
                  {formatActionType(selectedLog.action_type, t)}
                </h3>
              </div>
              <button
                type="button"
                onClick={() => setSelectedLog(null)}
                className="inline-flex h-9 w-9 items-center justify-center rounded-lg border border-border bg-panel-soft text-muted transition hover:bg-page hover:text-ink"
                aria-label={t('auditLogsPage.close')}
              >
                <X className="h-4 w-4" />
              </button>
            </div>

            <div className="grid gap-4 overflow-y-auto px-5 py-4">
              <section className="grid gap-3 sm:grid-cols-2">
                <InfoBox label={t('auditLogsPage.timestamp')} value={formatAuditDateTime(selectedLog.created_at, true)} />
                <InfoBox label={t('auditLogsPage.actor')} value={formatActor(selectedLog, t)} />
                <InfoBox label={t('auditLogsPage.resource')} value={formatResource(selectedLog, t)} />
                <InfoBox label={t('auditLogsPage.sourceIP')} value={formatIPAddress(selectedLog.ip_address, t)} />
              </section>

              <section className="rounded-xl border border-border bg-panel shadow-soft">
                <div className="border-b border-border/80 px-4 py-3">
                  <p className="text-[13px] font-medium text-ink">{t('auditLogsPage.summary')}</p>
                </div>
                <div className="grid gap-2 px-4 py-4 sm:grid-cols-2">
                  {buildDetailSummary(selectedLog, t).map((item) => (
                    <InfoBox key={item.label} label={item.label} value={item.value} />
                  ))}
                </div>
              </section>

              <section className="rounded-xl border border-border bg-panel shadow-soft">
                <div className="border-b border-border/80 px-4 py-3">
                  <p className="text-[13px] font-medium text-ink">{t('auditLogsPage.rawDetails')}</p>
                </div>
                <div className="px-4 py-4">
                  <pre className="overflow-x-auto rounded-lg bg-panel-soft px-3 py-3 text-[12px] text-muted">
                    {selectedLog.details ? JSON.stringify(selectedLog.details, null, 2) : '—'}
                  </pre>
                </div>
              </section>
            </div>
          </div>
        </div>,
        document.body,
      ) : null}
    </div>
  )
}

function SelectField({
  value,
  onChange,
  options,
}: {
  value: string
  onChange: (value: string) => void
  options: ReadonlyArray<{ value: string; label: string }>
}) {
  return (
    <DropdownSelect
      ariaLabel={options[0]?.label ?? 'Audit filter select'}
      value={value}
      onChange={onChange}
      options={options}
    />
  )
}

function FilterHint({
  hint,
  className,
  children,
}: {
  hint: string
  className?: string
  children: React.ReactNode
}) {
  return (
    <div className={`group relative ${className ?? ''}`}>
      {children}
      <div className="pointer-events-none absolute left-0 top-[calc(100%+8px)] z-20 hidden w-64 rounded-lg border border-border bg-panel px-3 py-2 text-[11px] font-medium text-muted shadow-soft group-hover:block">
        {hint}
      </div>
    </div>
  )
}

function InfoBox({ label, value }: { label: string; value: string }) {
  return (
    <div className="rounded-lg border border-border bg-panel-soft px-3 py-3">
      <p className="text-[11px] font-medium text-muted">{label}</p>
      <p className="mt-1 whitespace-pre-wrap break-words text-[13px] text-ink">{value || '—'}</p>
    </div>
  )
}

// An agent account acts for whoever asked it. The entry is recorded under the agent; details.agent says for whom.
function auditAgentDetails(log: AuditLog) {
  const agent = parseAuditDetails(log.details)?.agent
  return isRecord(agent) ? agent : null
}

function formatOnBehalfOf(log: AuditLog, t: TFunction) {
  const agent = auditAgentDetails(log)
  if (!agent) {
    return ''
  }
  const name = typeof agent.requester_name === 'string' ? agent.requester_name.trim() : ''
  return name ? t('auditLogsPage.onBehalfOf', { name }) : t('auditLogsPage.noRequester')
}

// The other direction: something an agent did in a person's name is recorded under the person, with the agent
// in details.via_agent.
function formatViaAgent(log: AuditLog, t: TFunction) {
  const via = parseAuditDetails(log.details)?.via_agent
  if (!isRecord(via)) {
    return ''
  }
  const name = typeof via.agent_name === 'string' ? via.agent_name.trim() : ''
  return name ? t('auditLogsPage.viaAgent', { name }) : ''
}

function formatViaAgentDetails(details: Record<string, unknown>, t: TFunction) {
  const via = details.via_agent
  if (!isRecord(via)) {
    return ''
  }
  const text = (key: string) => (typeof via[key] === 'string' ? (via[key] as string).trim() : '')
  const chatType = text('chat_type')
  const chat = [chatType ? t(`auditLogsPage.agentRequest.chatTypes.${chatType}`, { defaultValue: chatType }) : '', text('chat_id'), text('message_id')].filter(Boolean).join(' · ')
  return [
    t('auditLogsPage.agentRequest.agent', { value: text('agent_name') || String(via.agent_id ?? '') }),
    chat ? t('auditLogsPage.agentRequest.chat', { value: chat }) : '',
  ].filter(Boolean).join('\n')
}

function formatAgentRequest(details: Record<string, unknown>, t: TFunction) {
  const agent = details.agent
  if (!isRecord(agent)) {
    return ''
  }
  const text = (key: string) => (typeof agent[key] === 'string' ? (agent[key] as string).trim() : '')
  const line = (key: string, value: string) => t(`auditLogsPage.agentRequest.${key}`, { value })
  const askerName = text('requester_name')
  const asker = askerName || t(agent.requester_given ? 'auditLogsPage.agentRequest.notMatched' : 'auditLogsPage.agentRequest.notGiven')
  const chatType = text('chat_type')
  const chat = [chatType ? t(`auditLogsPage.agentRequest.chatTypes.${chatType}`, { defaultValue: chatType }) : '', text('chat_id'), text('message_id')].filter(Boolean).join(' · ')
  // What the asker has or lacks only means something when there is an asker.
  const access = !askerName || typeof agent.requester_access !== 'boolean' ? '' : t(agent.requester_access ? 'auditLogsPage.agentRequest.yes' : 'auditLogsPage.agentRequest.no')
  const missing = askerName && Array.isArray(agent.requester_missing) ? agent.requester_missing.map(String).join(', ') : ''
  const mode = text('mode')
  return [
    line('asker', asker),
    chat ? line('chat', chat) : '',
    access ? line('ownAccess', access) : '',
    missing ? line('lacks', missing) : '',
    typeof agent.masked_sensitive_columns === 'number' ? line('masked', String(agent.masked_sensitive_columns)) : '',
    mode ? line('mode', t(`auditLogsPage.agentRequest.modes.${mode}`, { defaultValue: mode })) : '',
  ].filter(Boolean).join('\n')
}

function formatActor(log: AuditLog, t: TFunction) {
  if (log.actor_name?.trim()) {
    return log.actor_name
  }
  if (log.actor_id) {
    return t('auditLogsPage.userNumber', { id: log.actor_id })
  }
  return t('auditLogsPage.system')
}

function formatActionType(actionType: string, t: TFunction) {
  const option = ACTION_OPTIONS.find((item) => item.value === actionType)
  if (option) {
    return t(`auditLogsPage.actions.${actionType}`, { defaultValue: option.label })
  }
  // Actions outside the filter list are still translated when a label exists for them.
  return t(`auditLogsPage.actions.${actionType}`, {
    defaultValue: actionType
      .split('_')
      .filter(Boolean)
      .map((part) => part.charAt(0).toUpperCase() + part.slice(1))
      .join(' '),
  })
}

function formatResourceType(resourceType: string | null | undefined, t: TFunction) {
  if (!resourceType) {
    return t('auditLogsPage.unspecifiedResource')
  }
  const option = RESOURCE_OPTIONS.find((item) => item.value === resourceType)
  return option ? t(`auditLogsPage.resources.${resourceType}`, { defaultValue: option.label }) : resourceType
}

function normalizeResourceSearchValue(value: string) {
  return value.trim().toLowerCase().replace(/[\s_-]+/g, ' ')
}

function resolveResourceFilter(
  selectedResourceType: string,
  resourceKeyword: string,
) {
  const normalizedKeyword = normalizeResourceSearchValue(resourceKeyword)
  const matchedType = RESOURCE_OPTIONS
    .find((option) => option.value && normalizeResourceSearchValue(option.label) === normalizedKeyword)?.value ?? ''

  if (matchedType) {
    return {
      resourceType: selectedResourceType || matchedType,
      resourceName: '',
    }
  }

  return {
    resourceType: selectedResourceType,
    resourceName: resourceKeyword.trim(),
  }
}

function formatResource(log: AuditLog, t: TFunction) {
  const label = formatResourceType(log.resource_type, t)
  const detailsRecord = parseAuditDetails(log.details)
  const detailName = typeof detailsRecord?.name === 'string' && detailsRecord.name.trim() ? detailsRecord.name.trim() : ''
  const ticketNo = stringDetail(detailsRecord, 'ticket_no') || stringDetail(detailsRecord, 'resource_ref')
  const connectionName = stringDetail(detailsRecord, 'connection_name')
  const exportID = stringDetail(detailsRecord, 'export_id')

  if (detailName) {
    // Connection events carry the connection's name as details.name.
    return `${label} · ${log.resource_type === 'db_connection' ? connectionLabel(detailName, log.connection_deleted_at) : detailName}`
  }
  if (ticketNo) {
    return `${label} · ${ticketNo}`
  }
  if (exportID) {
    return `${label} · ${t('auditLogsPage.exportNumber', { id: exportID })}`
  }
  if (connectionName) {
    return `${label} · ${connectionLabel(connectionName, log.connection_deleted_at)}`
  }
  if (!log.resource_type && log.resource_id) {
    return `${label} · ${log.resource_id}`
  }
  return label
}

function formatIPAddress(ipAddress: string | null | undefined, t: TFunction) {
  return ipAddress?.trim() ? ipAddress : t('auditLogsPage.systemEvent')
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function parseAuditDetails(value: unknown): Record<string, unknown> | null {
  if (isRecord(value)) {
    return value
  }
  if (typeof value !== 'string') {
    return null
  }
  const trimmed = value.trim()
  if (!trimmed.startsWith('{') || !trimmed.endsWith('}')) {
    return null
  }
  try {
    const parsed = JSON.parse(trimmed)
    return isRecord(parsed) ? parsed : null
  } catch {
    return null
  }
}

function buildDetailSummary(log: AuditLog, t: TFunction) {
  const parsed = parseAuditDetails(log.details) ?? {}
  // A deleted connection is shown with its deletion date wherever its name appears.
  const details = log.connection_deleted_at && typeof parsed.connection_name === 'string'
    ? { ...parsed, connection_name: connectionLabel(parsed.connection_name, log.connection_deleted_at) }
    : parsed
  const usedKeys = new Set<string>()
  const items = [
    { label: t('auditLogsPage.action'), value: formatActionType(log.action_type, t) },
    { label: t('auditLogsPage.resource'), value: formatResource(log, t) },
    ...buildStandardDetailSummary(details, usedKeys, t),
    ...buildGenericDetailSummary(details, usedKeys),
  ].filter((item) => item.value)
  if (items.length > 0) {
    return items
  }
  return [{ label: t('auditLogsPage.details'), value: formatUnknownDetail(log.details) }]
}

function buildStandardDetailSummary(details: Record<string, unknown>, usedKeys: Set<string>, t: TFunction) {
  const definitions: Array<{ label: string; keys: string[]; format?: (details: Record<string, unknown>, t: TFunction) => string }> = [
    { label: 'Export', keys: ['export_id', 'status'], format: formatExport },
    { label: 'Ticket', keys: ['ticket_no', 'resource_ref', 'ticket_id'] },
    { label: 'Title', keys: ['ticket_title', 'title', 'name'] },
    { label: 'Type', keys: ['ticket_type', 'type', 'notification_type'] },
    { label: 'Connection', keys: ['connection_name', 'connection_id', 'db_connection_id'] },
    { label: 'DB Type', keys: ['db_type'] },
    { label: 'Database', keys: ['database_name', 'default_database_name', 'database_pattern'] },
    { label: 'Schema', keys: ['schema_name'] },
    { label: 'Table', keys: ['table_name', 'table_pattern'] },
    { label: 'Column', keys: ['column_name', 'column_pattern'] },
    { label: 'Redis DB', keys: ['redis_db_index'] },
    { label: 'Actor ID', keys: ['actor_id'] },
    { label: 'Submitter', keys: ['submitter_name', 'submitter_id'] },
    { label: 'Requester', keys: ['requester_name', 'requester_id'] },
    { label: 'Agent Request', keys: ['agent'], format: formatAgentRequest },
    { label: 'Via Agent', keys: ['via_agent'], format: formatViaAgentDetails },
    { label: 'Approver', keys: ['approver_name', 'approver_id'] },
    { label: 'Reviewer', keys: ['reviewer_name', 'reviewer_id'] },
    { label: 'Executor', keys: ['executor_name', 'executor_id'] },
    { label: 'Target User', keys: ['target_username', 'target_user_id', 'user_id', 'username'] },
    { label: 'Auth Group', keys: ['auth_group', 'auth_group_name', 'group_key', 'group_name'] },
    { label: 'Permission', keys: ['permission', 'permission_key'] },
    { label: 'Subject', keys: ['subject_name', 'subject_type', 'subject_id'], format: formatSubject },
    { label: 'Recipients', keys: ['delivered_recipients_names', 'delivered_recipients_ids', 'intended_recipients_names', 'intended_recipients_ids'], format: formatRecipients },
    { label: 'Workflow Rule', keys: ['workflow_rule_name', 'workflow_rule_id'] },
    { label: 'Execution Mode', keys: ['execution_mode'] },
    { label: 'Status', keys: ['status', 'lark_status'] },
    { label: 'Reason', keys: ['reason', 'export_reason', 'error_code', 'error_message'] },
    { label: 'Error', keys: ['error', 'err', 'lark_error'] },
    { label: 'Sensitive', keys: ['contains_sensitive'] },
    { label: 'Rows', keys: ['rows', 'row_count', 'rows_affected'] },
    { label: 'Duration', keys: ['duration_ms'], format: formatDuration },
    { label: 'Attempts', keys: ['attempts', 'lark_attempts'] },
    { label: 'Channel', keys: ['channel', 'notification_channel'] },
    { label: 'SQL', keys: ['sql', 'sql_content', 'sql_stmt'] },
  ]

  return definitions
    .map((definition) => {
      const value = definition.format ? definition.format(details, t) : firstStringDetail(details, definition.keys)
      if (value) {
        definition.keys.forEach((key) => usedKeys.add(key))
      }
      return { label: t(`auditLogsPage.detailLabels.${definition.label}`, { defaultValue: definition.label }), value }
    })
    .filter((item) => item.value)
}

function formatSubject(details: Record<string, unknown>) {
  const name = stringDetail(details, 'subject_name')
  const type = stringDetail(details, 'subject_type')
  const id = stringDetail(details, 'subject_id')
  if (name && type) {
    return `${name} (${type})`
  }
  return name || id
}

function formatExport(details: Record<string, unknown>, t: TFunction) {
  const id = stringDetail(details, 'export_id')
  if (!id) {
    return ''
  }
  const status = stringDetail(details, 'status')
  const label = t('auditLogsPage.exportNumber', { id })
  return status ? `${label} (${status})` : label
}

function formatRecipients(details: Record<string, unknown>) {
  const names = stringArrayDetail(details, 'delivered_recipients_names')
  if (names.length > 0) {
    return names.join(', ')
  }
  const ids = stringArrayDetail(details, 'delivered_recipients_ids')
  if (ids.length > 0) {
    return ids.join(', ')
  }
  return ''
}

function formatDuration(details: Record<string, unknown>) {
  const value = details.duration_ms
  if (typeof value === 'number') {
    return `${value} ms`
  }
  if (typeof value === 'string' && value.trim()) {
    return `${value.trim()} ms`
  }
  return ''
}

function firstStringDetail(details: Record<string, unknown>, keys: string[]) {
  for (const key of keys) {
    const value = stringDetail(details, key)
    if (value) {
      return value
    }
  }
  return ''
}

function stringDetail(details: Record<string, unknown> | null, key: string) {
  if (!details) {
    return ''
  }
  const value = details[key]
  if (value === null || value === undefined) {
    return ''
  }
  if (typeof value === 'string') {
    return value.trim()
  }
  if (typeof value === 'number' || typeof value === 'boolean') {
    return String(value)
  }
  return ''
}

function stringArrayDetail(details: Record<string, unknown>, key: string) {
  const value = details[key]
  if (!Array.isArray(value)) {
    return []
  }
  return value.map((item) => String(item)).filter(Boolean)
}

function buildGenericDetailSummary(details: Record<string, unknown>, usedKeys: Set<string>) {
  return Object.entries(details)
    .filter(([key, value]) => !usedKeys.has(key) && value !== null && value !== undefined && value !== '')
    .slice(0, 24)
    .map(([key, value]) => ({
      label: formatDetailKey(key),
      value: formatDetailValue(value),
    }))
}

function formatDetailKey(key: string) {
  return key
    .split('_')
    .filter(Boolean)
    .map((part) => part.charAt(0).toUpperCase() + part.slice(1))
    .join(' ')
}

function formatDetailValue(value: unknown): string {
  if (Array.isArray(value)) {
    return value.map((item) => formatDetailValue(item)).join(', ')
  }
  if (isRecord(value)) {
    return JSON.stringify(value, null, 2)
  }
  return String(value)
}

function formatUnknownDetail(value: unknown) {
  if (value === null || value === undefined || value === '') {
    return '—'
  }
  if (typeof value === 'string') {
    return value
  }
  return JSON.stringify(value, null, 2)
}


function getDownloadFilename(contentDisposition: string | null) {
  if (!contentDisposition) {
    return null
  }
  const matched = contentDisposition.match(/filename="([^"]+)"/)
  return matched?.[1] ?? null
}




function formatAuditDateTime(value?: string | null, withSeconds = false) {
  return formatDateTime(value, withSeconds)
}
