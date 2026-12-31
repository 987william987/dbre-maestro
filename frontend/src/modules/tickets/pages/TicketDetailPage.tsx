import { Fragment, startTransition, useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { Check, ChevronDown, Download, Loader2, MessageSquareText, Minus, Play, Plus, RotateCcw, ShieldCheck, ShieldX, Square, X } from 'lucide-react'
import { useNavigate, useParams } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { format as formatSQL } from 'sql-formatter'
import { cn } from '@/lib/utils'
import { useAuth } from '@/shared/auth/AuthContext'
import { ApiError } from '@/shared/api/client'
import { i18n } from '@/shared/i18n/i18n'
import { formatDateTime, formatElapsed, formatNumber, formatShortDateTime } from '@/shared/lib/format'
import { MAESTRO_REALTIME_EVENT } from '@/shared/realtime/events'
import type { DMLExecutionMode, OnlineDDLMode, OnlineDDLParameters, OnlineDDLRun, QueryAccessTicketItem, Ticket, TicketDetail, TicketScope, TicketWorkflowParticipants, TicketWorkflowResolution, TicketWorkflowTrace, DDLPrecheckResult, DDLStatsWarmupResult } from '@/shared/types/ticket'
import type { TicketStatus } from '@/shared/types/ticket'
import type { CurrentUser } from '@/shared/types/auth'
import type { AuditLog } from '@/shared/types/audit'
import { ConfirmDialog } from '@/shared/ui/ConfirmDialog'
import { DDLPrecheckSummary } from '@/modules/tickets/components/DDLPrecheckSummary'
import { DDLStatsWarmupPanel } from '@/modules/tickets/components/DDLStatsWarmupPanel'
import { ExecutionWarmupInfo } from '@/modules/tickets/components/ExecutionWarmupInfo'
import { CARD_TABLE_CLASS, DataTable, DataTableBody, DataTableCell, DataTableHead, DataTableHeaderCell, DataTableRow } from '@/shared/ui/DataTable'
import { ExpandableSql, isExpandableSql } from '@/shared/ui/ExpandableSql'
import { ReviewMessages } from '@/shared/ui/ReviewMessages'
import { reviewIssuesOf, type ReviewIssue } from '@/shared/review/reviewIssues'
import { InlineAlert } from '@/shared/ui/InlineAlert'
import { LoadingBlock } from '@/shared/ui/LoadingBlock'
import { StatusBadge } from '@/shared/ui/StatusBadge'
import { useToast } from '@/shared/ui/ToastContext'
import { connectionLabel } from '@/shared/lib/connectionLabel'
import { approveTicket, confirmExecutionPlan, createRollbackTicket, downloadTicketExport, executeTicket, executeTicketStatement, getOnlineDDLReadiness, getRollbackSQL, getTicket, getTicketProgress, precheckTicketDDL, previewRollbackTicket, rejectTicket, retryTicketStatement, retryTicketStatementLockWait, retryWorkflowResolution, revokeTicket, stopTicketStatement, updateExecutionPlanItem, withdrawTicket } from '@/modules/tickets/api'
import { apiErrorText } from '@/modules/tickets/executionPlanErrors'
import { OnlineDDLExecutionPanel } from '@/modules/tickets/components/OnlineDDLExecutionPanel'
import type { RollbackPreviewItem, RollbackSQLPreview } from '@/modules/tickets/api'

/** One block of the ticket page: a card with its title, so a table inside can use the card as its frame. */
// One line by default, with a control to show the rest: a long title or description wrapped over many lines
// and stretched the overview row.
function ClampedText({ text, label, className }: { text: string; label: string; className?: string }) {
  const { t } = useTranslation()
  const textRef = useRef<HTMLSpanElement>(null)
  const [expanded, setExpanded] = useState(false)
  const [overflowing, setOverflowing] = useState(false)

  useLayoutEffect(() => {
    const element = textRef.current
    if (!element || expanded) {
      return
    }
    const measure = () => setOverflowing(element.scrollWidth > element.clientWidth)
    measure()
    if (typeof ResizeObserver === 'undefined') {
      return
    }
    const observer = new ResizeObserver(measure)
    observer.observe(element)
    return () => observer.disconnect()
  }, [text, expanded])

  return (
    <div className={cn('flex min-w-0 gap-1', expanded ? 'items-start' : 'items-center', className)}>
      <span ref={textRef} className={cn('min-w-0', expanded ? 'whitespace-pre-line break-words' : 'truncate')}>{text}</span>
      {overflowing || expanded ? (
        <button
          type="button"
          onClick={() => setExpanded((current) => !current)}
          className="inline-flex h-4 w-4 shrink-0 items-center justify-center rounded text-muted transition hover:text-ink focus:outline-none focus:ring-2 focus:ring-primary/20"
          aria-expanded={expanded}
          aria-label={t(expanded ? 'tickets.detail.fields.collapse' : 'tickets.detail.fields.showFull', { field: label })}
        >
          <ChevronDown className={`h-3.5 w-3.5 transition-transform ${expanded ? 'rotate-180' : ''}`} />
        </button>
      ) : null}
    </div>
  )
}

function DetailCard({ title, footer, children }: { title: string; footer?: React.ReactNode; children: React.ReactNode }) {
  return (
    // min-w-0: the card is a grid item, and without it a wide table would widen the card (and the page)
    // instead of scrolling inside it.
    <section className="min-w-0 rounded-xl border border-border bg-panel shadow-soft">
      <div className="flex min-h-11 items-center border-b border-border px-4 py-2.5">
        <h2 className="text-[13px] font-semibold text-ink">{title}</h2>
      </div>
      {/* The body is clipped to the card's rounded corners only when it is the last thing in the card; a footer
          below it must not be clipped, since it can hold menus that open past the card's edge. */}
      <div className={footer ? undefined : 'overflow-hidden rounded-b-xl'}>{children}</div>
      {footer}
    </section>
  )
}

function DetailTable({
  headers,
  rows,
  flush = false,
  className,
}: {
  headers: string[]
  rows: Array<Array<React.ReactNode>>
  /** Directly inside a card: no frame of its own, edge to edge. */
  flush?: boolean
  className?: string
}) {
  return (
    <div className={cn(flush ? CARD_TABLE_CLASS : 'mt-3 overflow-x-auto rounded-xl border border-border', className)}>
      <DataTable>
        <DataTableHead>
          <tr>
            {headers.map((header) => (
              <DataTableHeaderCell key={header}>
                {header}
              </DataTableHeaderCell>
            ))}
          </tr>
        </DataTableHead>
        <DataTableBody>
          {rows.map((row, rowIndex) => (
            <DataTableRow key={rowIndex}>
              {row.map((cell, cellIndex) => (
                <DataTableCell key={`${rowIndex}-${cellIndex}`} className="align-middle">
                  {cell}
                </DataTableCell>
              ))}
            </DataTableRow>
          ))}
        </DataTableBody>
      </DataTable>
    </div>
  )
}

function formatTicketActor(name: string | null | undefined, id: number | null | undefined) {
  if (name && name.trim()) {
    return name
  }
  if (id === 0) {
    return i18n.t('tickets.detail.system')
  }
  if (id != null) {
    return String(id)
  }
  return '—'
}

function ticketUsesExecutor(ticket: Ticket) {
  return ticket.ticket_type === 'ddl' || ticket.ticket_type === 'dml' || ticket.ticket_type === 'redis_command'
}

function formatTicketDatabaseScope(ticket: Ticket, fallback: string) {
  if (ticket.ticket_type === 'query_access') {
    return fallback
  }
  const database = ticket.database_name || '—'
  if (!ticket.schema_name) {
    return database
  }
  return `${database} / ${ticket.schema_name}`
}

function isAdminUser(user: CurrentUser) {
  return user.username === 'admin' || user.protected || user.authGroups.includes('admin') || user.authGroupDetails.some((group) => group.group_key === 'admin')
}

function formatResolvedUsers(ids: number[], names: string[]) {
  const visibleNames = names.map((name) => name.trim()).filter(Boolean)
  if (visibleNames.length > 0) {
    const suffix = ids.length > visibleNames.length ? ` (${i18n.t('tickets.detail.users', { count: ids.length })})` : ''
    return `${visibleNames.join(', ')}${suffix}`
  }
  if (ids.length > 0) {
    return i18n.t(ids.length > 1 ? 'tickets.detail.users' : 'tickets.detail.user', { count: ids.length })
  }
  return '—'
}

function formatTraceUsers(users: Array<{ id: number; username: string }> | undefined, ids: number[], fallbackNames: string[]) {
  if (users && users.length > 0) {
    return users.map((item) => `${item.username} (#${item.id})`).join(', ')
  }
  return formatResolvedUsers(ids, fallbackNames)
}

function formatTraceGroups(groups: Array<{ group_key: string; name: string }> | undefined, fallbackKeys: string[]) {
  if (groups && groups.length > 0) {
    return groups.map((group) => `${group.name} (${group.group_key})`).join(', ')
  }
  return fallbackKeys.length > 0 ? fallbackKeys.join(', ') : '—'
}

function getTraceStringArray(trace: unknown, key: string) {
  if (!trace || typeof trace !== 'object' || Array.isArray(trace)) {
    return []
  }
  const value = (trace as Record<string, unknown>)[key]
  if (!Array.isArray(value)) {
    return []
  }
  return value.filter((item): item is string => typeof item === 'string' && item.trim() !== '')
}

function formatMissingGroups(trace: TicketWorkflowTrace) {
  const approvalGroups = getTraceStringArray(trace.resolution_trace, 'missing_approval_groups')
  const executorGroups = getTraceStringArray(trace.resolution_trace, 'missing_executor_groups')
  const parts = [
    approvalGroups.length > 0 || (trace.missing_approval_groups?.length ?? 0) > 0
      ? `${i18n.t('tickets.detail.trace.approval')}: ${formatTraceGroups(trace.missing_approval_groups, approvalGroups)}`
      : '',
    executorGroups.length > 0 || (trace.missing_executor_groups?.length ?? 0) > 0
      ? `${i18n.t('tickets.detail.trace.execution')}: ${formatTraceGroups(trace.missing_executor_groups, executorGroups)}`
      : '',
  ].filter(Boolean)
  return parts.length > 0 ? parts.join(' | ') : '—'
}

function annotateIDList(ids: number[], users?: Array<{ id: number; username: string }>) {
  const byID = new Map((users ?? []).map((user) => [user.id, user.username] as const))
  return ids.map((id) => {
    const username = byID.get(id)
    return username ? `${id} (${username})` : id
  })
}

function annotateGroupList(keys: string[], groups?: Array<{ group_key: string; name: string }>) {
  const byKey = new Map((groups ?? []).map((group) => [group.group_key, group.name] as const))
  return keys.map((key) => {
    const name = byKey.get(key)
    return name && name !== key ? `${key} (${name})` : key
  })
}

function buildReadableResolutionTrace(trace: TicketWorkflowTrace, ticket: Ticket) {
  const raw = trace.resolution_trace && typeof trace.resolution_trace === 'object' && !Array.isArray(trace.resolution_trace)
    ? { ...(trace.resolution_trace as Record<string, unknown>) }
    : {}
  return {
    ...raw,
    rule_id: trace.workflow_rule_id ?? raw.rule_id,
    rule_name: trace.workflow_rule_name || raw.rule_name,
    db_connection_id: ticket.db_connection_id != null && ticket.db_connection_name
      ? `${ticket.db_connection_id} (${connectionLabel(ticket.db_connection_name, ticket.db_connection_deleted_at)})`
      : raw.db_connection_id ?? ticket.db_connection_id ?? null,
    approval_user_ids: annotateIDList(trace.approval_user_ids, trace.approval_users),
    executor_user_ids: annotateIDList(trace.executor_user_ids, trace.executor_users),
    admin_user_ids: annotateIDList(trace.admin_user_ids, trace.admin_users),
    missing_approval_groups: annotateGroupList(getTraceStringArray(trace.resolution_trace, 'missing_approval_groups'), trace.missing_approval_groups),
    missing_executor_groups: annotateGroupList(getTraceStringArray(trace.resolution_trace, 'missing_executor_groups'), trace.missing_executor_groups),
  }
}

function DebugWorkflowResolutionTrace({
  trace,
  participants,
  ticket,
}: {
  trace: TicketWorkflowTrace
  participants: TicketWorkflowParticipants
  ticket: Ticket
}) {
  const readableTrace = buildReadableResolutionTrace(trace, ticket)
  return (
    <div className="mt-3">
      <DetailTable
        headers={[
          i18n.t('tickets.detail.trace.rule'),
          i18n.t('tickets.detail.trace.approvalRequired'),
          i18n.t('tickets.detail.trace.reviewers'),
          i18n.t('tickets.detail.trace.executors'),
          i18n.t('tickets.detail.trace.adminEscalation'),
          i18n.t('tickets.detail.trace.missingGroups'),
          i18n.t('tickets.detail.trace.error'),
          i18n.t('tickets.detail.trace.resolvedAt'),
        ]}
        rows={[[
          trace.workflow_rule_name || trace.workflow_rule_id || '—',
          trace.approval_enabled ? i18n.t('tickets.detail.trace.yes') : i18n.t('tickets.detail.trace.no'),
          formatTraceUsers(trace.approval_users, trace.approval_user_ids, participants.reviewers),
          formatTraceUsers(trace.executor_users, trace.executor_user_ids, participants.executors),
          formatTraceUsers(trace.admin_users, trace.admin_user_ids, []),
          formatMissingGroups(trace),
          trace.error_message || trace.error_code || '—',
          formatDateTime(trace.resolved_at, true),
        ]]}
      />
      {trace.resolution_trace ? (
        <details className="mt-3 rounded-xl border border-border bg-panel-soft px-4 py-3">
          <summary className="cursor-pointer text-[12px] font-medium text-muted">{i18n.t('tickets.detail.rawTrace')}</summary>
          <pre className="mt-3 max-h-64 overflow-auto font-mono text-[12px] leading-6 text-ink">
            {JSON.stringify(readableTrace, null, 2)}
          </pre>
        </details>
      ) : null}
    </div>
  )
}

function formatExecutionDuration(startedAt?: string | null, completedAt?: string | null) {
  if (!startedAt || !completedAt) {
    return '—'
  }
  const start = new Date(startedAt).getTime()
  const end = new Date(completedAt).getTime()
  if (Number.isNaN(start) || Number.isNaN(end) || end < start) {
    return '—'
  }
  return `${((end - start) / 1000).toFixed(3)}s`
}

function statementStatusToTicketStatus(status: string): TicketStatus | null {
  switch (status) {
    case 'pending':
      return 'pending_execution'
    case 'running':
      return 'executing'
    case 'completed':
      return 'completed'
    case 'failed':
      return 'failed'
    case 'stopped':
      return 'stopped'
    default:
      return null
  }
}

function StatementExecutionBadge({ status }: { status: string | null }) {
  if (!status) {
    return <span className="text-muted">—</span>
  }
  const badgeStatus = statementStatusToTicketStatus(status)
  if (!badgeStatus) {
    return <span className="text-muted">{status}</span>
  }
  return <StatusBadge status={badgeStatus} className="px-2 py-0.5 text-[10px] leading-4 tracking-normal" />
}

function RollbackStatusCell({
  rollback,
}: {
  rollback: TicketDetail['execution_rollbacks'][number] | null
}) {
  if (!rollback) {
    return <span className="text-muted">—</span>
  }
  const label = formatRollbackStatus(rollback.status)
  const title = [
    rollback.generator ? `${i18n.t('tickets.detailRollback.generator')}: ${rollback.generator}` : '',
    rollback.unsupported_reason ? `${i18n.t('tickets.detailRollback.reason')}: ${rollback.unsupported_reason}` : '',
    rollback.failure_message ? `${i18n.t('tickets.detailRollback.failure')}: ${rollback.failure_message}` : '',
    rollback.warning_message ? `${i18n.t('tickets.detailRollback.warning')}: ${rollback.warning_message}` : '',
  ].filter(Boolean).join('\n') || label
  if (rollback.status === 'generated') {
    return <span className="text-[12px] font-medium text-emerald-700 dark:text-emerald-300" title={title}>{label}</span>
  }
  if (rollback.status === 'submitted') {
    return <span className="text-[12px] font-medium text-primary" title={title}>{label}</span>
  }
  return <span className="text-[12px] font-medium text-muted" title={title}>{label}</span>
}

function formatByteSize(bytes: number) {
  if (bytes >= 1048576) return `${(bytes / 1048576).toFixed(1)} MB`
  if (bytes >= 1024) return `${Math.round(bytes / 1024)} KB`
  return `${bytes} B`
}

function formatRollbackStatus(status: string) {
  switch (status) {
    case 'unsupported':
      return i18n.t('tickets.detailRollback.unavailable')
    case 'generating':
      return i18n.t('tickets.detailRollback.generating')
    case 'generated':
      return i18n.t('tickets.detailRollback.generated')
    case 'failed':
      return i18n.t('tickets.detailRollback.failed')
    case 'submitted':
      return i18n.t('tickets.detailRollback.ticketCreated')
    case 'no_changes':
      return i18n.t('tickets.detailRollback.noChanges')
    default:
      return status || '—'
  }
}

function formatTicketTypeLabel(ticketType: string) {
  switch (ticketType) {
    case 'ddl':
      return i18n.t('tickets.types.ddl')
    case 'dml':
      return i18n.t('tickets.types.dml')
    case 'redis_command':
      return i18n.t('tickets.types.redis')
    case 'query_access':
      return i18n.t('tickets.types.queryAccess')
    case 'sql_export':
      return i18n.t('tickets.types.sqlExport')
    case 'sensitive_query_access':
      return i18n.t('tickets.types.sensitiveQueryAccess')
    default:
      return ticketType
  }
}

// Formatting is only for reading, so it must never change what the SQL means.
function formatTicketSQLForDisplay(sql: string, ticketType: Ticket['ticket_type'], dbType?: string | null) {
  if (ticketType === 'redis_command' || sql.trim() === '') {
    return sql
  }
  try {
    // The generic dialect treats NOW as a keyword and printed NOW() as NOW (), which MySQL reads as a stored
    // function call; copies of it then failed. Use the target's dialect.
    const language = dbType === 'postgres' ? 'postgresql' : dbType === 'mysql' ? 'mysql' : 'sql'
    const formatted = formatSQL(sql, { language, keywordCase: 'upper' }).trimEnd()
    return formattingKeepsSQL(sql, formatted) ? formatted : sql
  } catch {
    return sql
  }
}

// The statement table's SQL column is at most 590px wide: about 80 characters of its 12px monospace font.
const STATEMENT_ONE_LINE_MAX_WIDTH = 80

// A statement written on one line that fits the column is shown on one line. The formatter would break it into
// several short lines, which made it "expandable" although nothing was hidden, and expanding it only left the
// column half empty.
function formatStatementSQLForDisplay(sql: string, ticketType: Ticket['ticket_type'], dbType?: string | null) {
  const formatted = formatTicketSQLForDisplay(sql, ticketType, dbType)
  if (ticketType === 'redis_command' || sql.trim().includes('\n')) {
    return formatted
  }
  // The original has no line break, so every one in the formatted text was added between tokens.
  const oneLine = formatted.replace(/\s*\n\s*/g, ' ').trim()
  // East Asian characters take two columns of the monospace font.
  const width = Array.from(oneLine).reduce((total, char) => total + ((char.codePointAt(0) ?? 0) > 0x2e7f ? 2 : 1), 0)
  if (width > STATEMENT_ONE_LINE_MAX_WIDTH) {
    return formatted
  }
  return formattingKeepsSQL(sql, oneLine) ? oneLine : sql.trim()
}

// formattingKeepsSQL accepts only whitespace and letter-case changes, and no new space between a name and "(".
function formattingKeepsSQL(original: string, formatted: string) {
  const compact = (value: string) => value.replace(/\s+/g, '').toUpperCase()
  const calls = (value: string) => (value.match(/[A-Za-z0-9_]\(/g) ?? []).length
  return compact(original) === compact(formatted) && calls(formatted) >= calls(original)
}

function formatQueryAccessDuration(minutes?: number | null) {
  switch (minutes) {
    case 1440:
      return i18n.t('tickets.create.durations.day')
    case 10080:
      return i18n.t('tickets.create.durations.week')
    case 43200:
      return i18n.t('tickets.create.durations.month')
    case 525600:
      return i18n.t('tickets.create.durations.year')
    case 1576800:
      return i18n.t('tickets.create.durations.threeYears')
    default:
      return minutes != null ? i18n.t('tickets.detail.queryAccess.minutes', { count: minutes }) : '—'
  }
}

function formatQueryAccessPattern(value?: string | null, allLabel = 'All') {
  if (!value || value === '*') {
    return allLabel
  }
  return value
}

function formatQueryAccessConnection(item: QueryAccessTicketItem) {
  return connectionLabel(item.db_connection_name, item.db_connection_deleted_at) || `${i18n.t('tickets.detail.queryAccess.connection')} #${item.connection_id}`
}

function formatQueryAccessRuleSummary(item: QueryAccessTicketItem) {
  const action = item.effect === 'deny' ? i18n.t('tickets.detail.queryAccess.exclude') : i18n.t('tickets.detail.queryAccess.grant')
  const database = formatQueryAccessPattern(item.database_pattern || item.database_name, i18n.t('tickets.detail.queryAccess.allDatabases'))
  const table = formatQueryAccessPattern(item.table_pattern || item.table_name, i18n.t('tickets.detail.queryAccess.allTables'))
  return `${action} ${formatQueryAccessConnection(item)} / ${database} / ${table}`
}

function summarizeQueryAccessConnections(items: QueryAccessTicketItem[]) {
  const names = Array.from(new Set(items.map(formatQueryAccessConnection)))
  if (names.length === 0) {
    return '—'
  }
  if (names.length === 1) {
    return names[0]
  }
  return `${names[0]} + ${i18n.t('tickets.detail.queryAccess.more', { count: names.length - 1 })}`
}

function summarizeQueryAccessScope(items: QueryAccessTicketItem[]) {
  if (items.length === 0) {
    return '—'
  }
  const allowInstanceCount = items.filter((item) => item.effect !== 'deny' && (item.database_pattern || item.database_name) === '*' && (item.table_pattern || item.table_name || '*') === '*').length
  const denyCount = items.filter((item) => item.effect === 'deny').length
  const parts = [i18n.t(items.length > 1 ? 'tickets.detailCounts.rules' : 'tickets.detailCounts.rule', { count: items.length })]
  if (allowInstanceCount > 0) {
    parts.push(i18n.t(allowInstanceCount > 1 ? 'tickets.detailCounts.instanceGrants' : 'tickets.detailCounts.instanceGrant', { count: allowInstanceCount }))
  }
  if (denyCount > 0) {
    parts.push(i18n.t(denyCount > 1 ? 'tickets.detailCounts.exclusions' : 'tickets.detailCounts.exclusion', { count: denyCount }))
  }
  return parts.join(', ')
}

function formatActivityAction(actionType: string) {
  switch (actionType) {
    case 'ticket_submit':
      return i18n.t('tickets.detailActivity.submitted')
    case 'ticket_approve':
      return i18n.t('tickets.detailActivity.approved')
    case 'ticket_reject':
      return i18n.t('tickets.detailActivity.rejected')
    case 'ticket_withdraw':
      return i18n.t('tickets.detailActivity.withdrawn')
    case 'ticket_execute_start':
      return i18n.t('tickets.detailActivity.executionStarted')
    case 'ticket_execute_complete':
      return i18n.t('tickets.detailActivity.executionCompleted')
    case 'ticket_execute_failed':
      return i18n.t('tickets.detailActivity.executionFailed')
    case 'ticket_revoke':
      return i18n.t('tickets.detailActivity.accessRevoked')
    case 'ticket_schedule':
      return i18n.t('tickets.detailActivity.executionScheduled')
    case 'ticket_execution_recovered':
      return i18n.t('tickets.detailActivity.executionRecovered')
    default:
      return actionType
    }
}

function parseAuditDetails(details: unknown) {
  if (!details || typeof details !== 'object' || Array.isArray(details)) {
    return null
  }
  return details as Record<string, unknown>
}

type StageCommentKind = 'withdrawn' | 'reviewApproved' | 'reviewRejected' | 'executionNote' | 'executionRejected'

type StageComment = {
  key: string
  kind: StageCommentKind
  comment: string
  actor?: string
  at?: string
}

const STAGE_COMMENT_TONES: Record<StageCommentKind, string> = {
  withdrawn: 'border-slate-200 bg-slate-50 text-slate-700 dark:border-slate-700 dark:bg-slate-800/60 dark:text-slate-300',
  reviewApproved: 'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-800 dark:bg-emerald-950/40 dark:text-emerald-300',
  reviewRejected: 'border-rose-200 bg-rose-50 text-rose-700 dark:border-rose-800 dark:bg-rose-950/40 dark:text-rose-300',
  executionNote: 'border-sky-200 bg-sky-50 text-sky-700 dark:border-sky-800 dark:bg-sky-950/40 dark:text-sky-300',
  executionRejected: 'border-rose-200 bg-rose-50 text-rose-700 dark:border-rose-800 dark:bg-rose-950/40 dark:text-rose-300',
}

function auditText(details: Record<string, unknown> | null, key: string) {
  const value = details?.[key]
  return typeof value === 'string' && value.trim() ? value.trim() : ''
}

// A rejection ends the ticket once, either at review or at execution. Prefer the stage
// timestamps; older tickets fall back to "an approval or executor exists before the reject".
function ticketRejectedAtExecution(ticket: Ticket, activityLogs: AuditLog[]) {
  if (!ticketUsesExecutor(ticket)) {
    return false
  }
  if (ticket.execution_rejected_at) {
    return true
  }
  if (ticket.review_rejected_at) {
    return false
  }
  return ticket.executor_id != null || Boolean(ticket.executor_name) || activityLogs.some((log) => log.action_type === 'ticket_approve')
}

// Collects the reviewer/executor comments typed in the Actions box so they are visible
// in the overview without opening the activity log. Only one rejection can end a ticket,
// so its stage comes from which rejected_at timestamp the ticket carries; older tickets
// without those timestamps use the same inference as the Approval Flow timeline.
function buildStageComments(ticket: Ticket, activityLogs: AuditLog[] = []): StageComment[] {
  const rejectKind: StageCommentKind = ticketRejectedAtExecution(ticket, activityLogs) ? 'executionRejected' : 'reviewRejected'
  const entries = [...activityLogs]
    .sort((left, right) => left.created_at.localeCompare(right.created_at) || left.id - right.id)
    .flatMap<StageComment>((log) => {
      const details = parseAuditDetails(log.details)
      const base = { key: String(log.id), actor: log.actor_name, at: log.created_at }
      switch (log.action_type) {
        case 'ticket_approve': {
          const comment = auditText(details, 'comment')
          return comment ? [{ ...base, kind: 'reviewApproved', comment }] : []
        }
        case 'ticket_withdraw': {
          const comment = auditText(details, 'reason')
          return comment ? [{ ...base, kind: 'withdrawn', comment }] : []
        }
        case 'ticket_reject': {
          const comment = auditText(details, 'reason')
          return comment ? [{ ...base, kind: rejectKind, comment }] : []
        }
        case 'ticket_execute_start':
        case 'ticket_schedule': {
          const comment = auditText(details, 'comment')
          return comment ? [{ ...base, kind: 'executionNote', comment }] : []
        }
        default:
          return []
      }
    })
  // Fall back to the ticket columns only when there is no audit history at all. System
  // rejections (e.g. a failed Change Plan) overwrite review_comment with the rejection
  // reason, so review_comment is not trusted as an approval note when it matches it.
  if (activityLogs.length > 0) {
    return entries
  }
  if (ticket.status !== 'withdrawn' && ticket.review_comment?.trim() && ticket.review_comment.trim() !== ticket.rejection_reason?.trim()) {
    entries.unshift({ key: 'review_comment', kind: 'reviewApproved', comment: ticket.review_comment.trim(), actor: ticket.reviewer_name ?? undefined })
  }
  if (ticket.status === 'withdrawn' && ticket.rejection_reason?.trim()) {
    entries.push({ key: 'withdraw_reason', kind: 'withdrawn', comment: ticket.rejection_reason.trim(), actor: ticket.submitter_name ?? undefined })
  }
  if (ticket.status === 'rejected' && ticket.rejection_reason?.trim()) {
    entries.push({ key: 'rejection_reason', kind: rejectKind, comment: ticket.rejection_reason.trim(), at: ticket.execution_rejected_at ?? ticket.review_rejected_at ?? undefined })
  }
  return entries
}

function isRejectionComment(entry: StageComment) {
  return entry.kind === 'reviewRejected' || entry.kind === 'executionRejected'
}

// The node already names the stage, so labels only say "comment" or "rejection reason".
function stageCommentLabel(entry: StageComment) {
  if (entry.kind === 'withdrawn') {
    return i18n.t('tickets.detail.stageComments.withdrawn')
  }
  return i18n.t(isRejectionComment(entry) ? 'tickets.detail.stageComments.rejected' : 'tickets.detail.stageComments.comment')
}

// Compact toggle that sits beside the node title so it reuses the empty space there
// instead of adding a row; hovering shows the latest comment.
function WorkflowStepCommentToggle({ stepTitle, comments, open, onToggle }: { stepTitle: string; comments: StageComment[]; open: boolean; onToggle: () => void }) {
  const latest = comments[comments.length - 1]
  const label = stageCommentLabel(latest)
  return (
    <button
      type="button"
      aria-expanded={open}
      aria-label={`${stepTitle} · ${label}${comments.length > 1 ? ` (${comments.length})` : ''}`}
      title={latest.comment}
      onClick={onToggle}
      className={cn(
        'inline-flex h-6 shrink-0 items-center gap-1 rounded-md border px-1.5 text-[11px] font-medium transition',
        isRejectionComment(latest)
          ? 'border-rose-200 bg-rose-50 text-rose-700 hover:bg-rose-100 dark:border-rose-800 dark:bg-rose-950/40 dark:text-rose-300'
          : 'border-border bg-panel-soft text-muted hover:text-ink',
      )}
    >
      <MessageSquareText className="h-3.5 w-3.5" />
      {label}
      {comments.length > 1 ? <span className="font-medium opacity-70">{comments.length}</span> : null}
      <ChevronDown className={cn('h-3 w-3 transition-transform', open && 'rotate-180')} />
    </button>
  )
}

// Expanded in place (not a popover) because the timeline scrolls horizontally and would clip overlays.
function WorkflowStepCommentList({ comments }: { comments: StageComment[] }) {
  return (
    <ul className="mt-2 grid max-w-[320px] gap-2 rounded-lg border border-border bg-panel px-2.5 py-2">
      {comments.map((entry) => (
        <li key={entry.key} className="grid gap-0.5">
          <div className="flex min-w-0 items-center gap-1.5 text-[11px]">
            <span className={cn('shrink-0 rounded-full border px-1.5 py-px font-semibold', STAGE_COMMENT_TONES[entry.kind])}>{stageCommentLabel(entry)}</span>
            <span className="truncate text-faint">{[entry.actor, entry.at ? formatDateTime(entry.at, true) : ''].filter(Boolean).join(' · ')}</span>
          </div>
          <p className="whitespace-pre-wrap break-words text-[12px] leading-5 text-ink">{entry.comment}</p>
        </li>
      ))}
    </ul>
  )
}

function WorkflowStepDetails({ step }: { step: WorkflowStep }) {
  const [open, setOpen] = useState(false)
  const comments = step.comments ?? []
  return (
    <div className="mt-3">
      <div className="flex min-h-6 min-w-0 items-center gap-2">
        <p className="text-[13px] font-medium text-ink">{step.title}</p>
        {comments.length > 0 ? <WorkflowStepCommentToggle stepTitle={step.title} comments={comments} open={open} onToggle={() => setOpen((current) => !current)} /> : null}
      </div>
      <p className="mt-1 text-[12px] font-medium text-ink">{step.actor}</p>
      {/* Two columns, so the labels of a step with several moments ("Started", "Failed") line up. */}
      {step.times && step.times.length > 0 ? (
        <div className="mt-0.5 grid w-fit grid-cols-[auto_auto] gap-x-1.5 gap-y-0.5 text-[12px] text-muted">
          {step.times.map((time) => (
            <Fragment key={`${time.label ?? ''}${time.at}`}>
              {time.label ? <span>{time.label}</span> : null}
              <span className={time.label ? undefined : 'col-span-2'} title={formatDateTime(time.at, true)}>
                {formatShortDateTime(time.at)}{time.duration ? ` · ${time.duration}` : ''}
              </span>
            </Fragment>
          ))}
        </div>
      ) : null}
      {step.note ? <p className="mt-0.5 text-[12px] text-muted">{step.note}</p> : null}
      {open && comments.length > 0 ? <WorkflowStepCommentList comments={comments} /> : null}
    </div>
  )
}

function formatActivityDetail(log: AuditLog) {
  const details = parseAuditDetails(log.details)
  switch (log.action_type) {
    case 'ticket_submit':
      return i18n.t('tickets.detailActivity.waitingReview')
    case 'ticket_approve':
      return typeof details?.comment === 'string' && details.comment.trim()
        ? i18n.t('tickets.detailActivity.reviewComment', { comment: details.comment.trim() })
        : i18n.t('tickets.detailActivity.ticketApproved')
    case 'ticket_reject':
      return typeof details?.reason === 'string' && details.reason.trim()
        ? i18n.t('tickets.detailActivity.rejectReason', { reason: details.reason.trim() })
        : i18n.t('tickets.detailActivity.ticketRejected')
    case 'ticket_withdraw':
      return typeof details?.reason === 'string' && details.reason.trim()
        ? i18n.t('tickets.detailActivity.withdrawReason', { reason: details.reason.trim() })
        : i18n.t('tickets.detailActivity.ticketWithdrawn')
    case 'ticket_execute_start':
      return typeof details?.comment === 'string' && details.comment.trim()
        ? i18n.t('tickets.detailActivity.executionComment', { comment: details.comment.trim() })
        : i18n.t('tickets.detailActivity.ticketExecutionStarted')
    case 'ticket_execute_complete':
      return i18n.t('tickets.detailActivity.completedSuccessfully')
    case 'ticket_execute_failed':
      return i18n.t('tickets.detailActivity.resultFailed')
    case 'ticket_revoke':
      return i18n.t('tickets.detailActivity.revokedEarly')
    case 'ticket_schedule':
      return i18n.t('tickets.detailActivity.scheduled')
    case 'ticket_execution_recovered': {
      const reason = typeof details?.reason === 'string' && details.reason.trim()
        ? details.reason.trim()
        : i18n.t('tickets.detailActivity.restarted')
      const failedIDs = Array.isArray(details?.failed_execution_ids)
        ? details.failed_execution_ids.filter((id) => typeof id === 'number' || typeof id === 'string')
        : []
      if (failedIDs.length > 0) {
        return i18n.t('tickets.detailActivity.affectedIDs', { reason, ids: failedIDs.join(', ') })
      }
      return reason
    }
    default:
      return details ? JSON.stringify(details) : '—'
  }
}

function extractRealtimeTicketID(detail: unknown): string | null {
  if (!detail || typeof detail !== 'object') {
    return null
  }

  const eventDetail = detail as {
    event?: string
    data?: {
      ticket_id?: number
      notification?: {
        resource_type?: string | null
        resource_id?: number | null
        resource_ref?: string | null
      } | null
    } | null
  }

  if (eventDetail.event === 'ticket.updated') {
    const ticketID = eventDetail.data?.ticket_id
    return ticketID == null ? null : String(ticketID)
  }

  if (eventDetail.event === 'notification.created') {
    const notification = eventDetail.data?.notification
    if (notification?.resource_type === 'ticket' && notification.resource_ref) {
      return notification.resource_ref
    }
    if (notification?.resource_type === 'ticket' && notification.resource_id != null) {
      return String(notification.resource_id)
    }
  }

  return null
}

type StatementResultRow = {
  executionID: number | null
  seq: number
  sql: string
  tables: ReviewStatementTable[]
  scanRows: number | null
  reviewStatus: string | null
  reviewMessage: string | null
  reviewIssues: ReviewIssue[]
  rowsAffected: number | null
  executionStatus: string | null
  duration: string | null
  // ANALYZE warm-up before an ADD/DROP COLUMN; not part of the statement's own duration.
  warmup: DDLStatsWarmupResult | null
  durationMs: number | null
  errorMessage: string | null
  sentToDBAt: string | null
  dbProcessType: string | null
  dbProcessID: number | null
  interruptionReason: string | null
  outcomeConfidence: string | null
  rollback: TicketDetail['execution_rollbacks'][number] | null
}

type ReviewStatementTable = {
  key: string
  label: string
  rowCount: number | null
  dataSizeBytes: number | null
}

function statementResultKey(row: StatementResultRow) {
  return `${row.seq}:${row.sql}`
}

function reviewTableLabel(table: { database_name?: string | null; schema_name?: string | null; table_name: string }) {
  const databaseName = table.database_name?.trim() ?? ''
  const schemaName = table.schema_name?.trim() ?? ''
  const tableName = table.table_name.trim()
  if (schemaName && databaseName && schemaName !== databaseName) {
    return `${schemaName}.${tableName}`
  }
  return tableName
}

function mergeReviewTables(
  current: ReviewStatementTable[] | undefined,
  tables: Array<{ database_name?: string | null; schema_name?: string | null; table_name: string; row_count?: number | null; data_size_bytes?: number | null }> | undefined,
) {
  const next = [...(current ?? [])]
  if (!Array.isArray(tables)) {
    return next
  }
  tables.forEach((table) => {
    const key = `${table.database_name ?? ''}:${table.schema_name ?? ''}:${table.table_name}`
    if (next.some((item) => item.key === key)) {
      return
    }
    next.push({
      key,
      label: reviewTableLabel(table),
      rowCount: typeof table.row_count === 'number' ? table.row_count : null,
      dataSizeBytes: typeof table.data_size_bytes === 'number' ? table.data_size_bytes : null,
    })
  })
  return next
}

function formatReviewRows(rows: number | null) {
  if (rows == null || !Number.isFinite(rows)) {
    return '—'
  }
  return formatNumber(Math.round(rows))
}

function formatReviewBytes(bytes: number | null) {
  if (bytes == null || !Number.isFinite(bytes)) {
    return '—'
  }
  if (bytes <= 0) {
    return '0.00 GB'
  }
  const gb = bytes / 1024 / 1024 / 1024
  return `${formatNumber(gb, {
    minimumFractionDigits: gb < 10 ? 2 : 1,
    maximumFractionDigits: gb < 10 ? 2 : 1,
  })} GB`
}

function formatReviewTableRows(tables: ReviewStatementTable[]) {
  if (tables.length === 0) {
    return '—'
  }
  if (tables.length === 1) {
    return formatReviewRows(tables[0].rowCount)
  }
  return tables.map((table) => `${table.label}: ${formatReviewRows(table.rowCount)}`).join('\n')
}

function formatReviewTableSizes(tables: ReviewStatementTable[]) {
  if (tables.length === 0) {
    return '—'
  }
  if (tables.length === 1) {
    return formatReviewBytes(tables[0].dataSizeBytes)
  }
  return tables.map((table) => `${table.label}: ${formatReviewBytes(table.dataSizeBytes)}`).join('\n')
}

function isFullTicketExecutionRunMode(mode?: string | null) {
  return mode === 'batch' || mode === 'workflow_auto' || mode === 'whole_ticket' || mode === 'plan_batch'
}

function isWholeTicketDMLExecutionMode(mode?: string | null) {
  return mode === 'whole_ticket'
}

function mergeReviewStatus(current?: string | null, next?: string | null) {
  if (current === 'error' || next === 'error') {
    return 'error'
  }
  if (current === 'warn' || next === 'warn') {
    return 'warn'
  }
  return next ?? current ?? 'pass'
}

function reviewStatusClass(status: string) {
  if (status === 'pass') {
    return 'bg-emerald-50 text-emerald-700 dark:bg-emerald-950/50 dark:text-emerald-300'
  }
  if (status === 'warn') {
    return 'bg-amber-50 text-amber-700 dark:bg-amber-950/50 dark:text-amber-300'
  }
  return 'bg-red-50 text-danger dark:bg-red-950/50 dark:text-red-300'
}

function buildStatementResults(detail: TicketDetail) {
  const rows = new Map<number, StatementResultRow>()
  const hidePendingExecutionStatus = detail.ticket.status === 'rejected' || detail.ticket.status === 'withdrawn'

  detail.review_results.forEach((result) => {
    if (result.phase && result.phase !== 'validation') {
      return
    }
    const existing = rows.get(result.seq)
    const nextMessage = [existing?.reviewMessage, result.message]
      .filter((item): item is string => Boolean(item && item.trim()))
      .join(' | ')
    rows.set(result.seq, {
      executionID: existing?.executionID ?? null,
      seq: result.seq,
      sql: result.sql_stmt,
      tables: mergeReviewTables(existing?.tables, result.tables),
      scanRows: Math.max(existing?.scanRows ?? 0, result.scan_rows),
      reviewStatus: mergeReviewStatus(existing?.reviewStatus, result.status),
      reviewMessage: nextMessage || null,
      reviewIssues: [...(existing?.reviewIssues ?? []), ...reviewIssuesOf(result)],
      rowsAffected: existing?.rowsAffected ?? null,
      executionStatus: existing?.executionStatus ?? null,
      duration: existing?.duration ?? null,
      warmup: existing?.warmup ?? null,
      durationMs: existing?.durationMs ?? null,
      errorMessage: existing?.errorMessage ?? null,
      sentToDBAt: existing?.sentToDBAt ?? null,
      dbProcessType: existing?.dbProcessType ?? null,
      dbProcessID: existing?.dbProcessID ?? null,
      interruptionReason: existing?.interruptionReason ?? null,
      outcomeConfidence: existing?.outcomeConfidence ?? null,
      rollback: existing?.rollback ?? null,
    })
  })

  const rollbacksByExecutionID = new Map(detail.execution_rollbacks.map((item) => [item.execution_id, item]))
  detail.executions.forEach((execution) => {
    const existing = rows.get(execution.seq)
    rows.set(execution.seq, {
      executionID: execution.id,
      seq: execution.seq,
      sql: execution.sql_stmt || existing?.sql || '',
      tables: existing?.tables ?? [],
      scanRows: existing?.scanRows ?? null,
      reviewStatus: existing?.reviewStatus ?? null,
      reviewMessage: existing?.reviewMessage ?? null,
      reviewIssues: existing?.reviewIssues ?? [],
      rowsAffected: execution.rows_affected ?? 0,
      executionStatus: hidePendingExecutionStatus && execution.status === 'pending' ? null : execution.status,
      // A lock wait timeout duration tells the executor whether the DDL failed before doing any work
      // (about lock_wait_timeout) or after an INPLACE/COPY rebuild was rolled back (much longer).
      duration: execution.status === 'stopped' || (Boolean(execution.interruption_reason) && execution.interruption_reason !== 'lock_wait_timeout')
        ? null
        : typeof execution.duration_ms === 'number'
          ? `${(execution.duration_ms / 1000).toFixed(3)}s`
          : formatExecutionDuration(execution.started_at, execution.completed_at),
      warmup: execution.stats_warmup ?? null,
      durationMs: execution.duration_ms ?? null,
      errorMessage: execution.interruption_reason === 'lock_wait_timeout'
        ? formatLockWaitTimeoutMessage(execution.duration_ms, detail.capabilities?.lock_wait_timeout_seconds)
        : formatExecutionOutcomeMessage(execution.outcome_confidence, execution.interruption_reason, execution.error_msg),
      sentToDBAt: execution.sent_to_db_at ?? null,
      dbProcessType: execution.db_process_type ?? null,
      dbProcessID: execution.db_process_id ?? null,
      interruptionReason: execution.interruption_reason ?? null,
      outcomeConfidence: execution.outcome_confidence ?? null,
      rollback: rollbacksByExecutionID.get(execution.id) ?? existing?.rollback ?? null,
    })
  })

  return Array.from(rows.values()).sort((a, b) => a.seq - b.seq)
}

// The raw MySQL 1205 text adds nothing to the explanation (it stays in the activity log). Only a duration
// well past lock_wait_timeout means the DDL did work first: an INPLACE/COPY rebuild timed out on its final
// lock and was rolled back, so a retry reruns the whole rebuild.
function formatLockWaitTimeoutMessage(durationMs?: number | null, timeoutSeconds?: number) {
  if (typeof durationMs === 'number' && timeoutSeconds && durationMs > (timeoutSeconds + 2) * 1000) {
    return i18n.t('tickets.detailOutcome.lockWaitTimeoutAfterRebuild')
  }
  return i18n.t('tickets.detailOutcome.lockWaitTimeout')
}

function formatExecutionOutcomeMessage(outcome?: string | null, reason?: string | null, errorMessage?: string | null) {
  if (outcome === 'not_sent') {
    return errorMessage
      ? i18n.t('tickets.detailOutcome.notSentError', { error: errorMessage })
      : i18n.t('tickets.detailOutcome.notSent')
  }
  // What interrupted the statement comes before the outcome. The platform sets these reasons for every ticket
  // type and also marks the outcome unknown, and the "outcome unknown" wording below is about an online DDL
  // tool: a DML statement cut off by a restart was reported as "Online DDL failed".
  if (reason === 'service_restart') {
    return errorMessage
      ? i18n.t('tickets.detailOutcome.restartError', { error: errorMessage })
      : i18n.t('tickets.detailOutcome.restart')
  }
  if (reason === 'execution_panic') {
    return errorMessage
      ? i18n.t('tickets.detailOutcome.panicError', { error: errorMessage })
      : i18n.t('tickets.detailOutcome.panic')
  }
  if (reason === 'connection_interrupted') {
    return errorMessage
      ? i18n.t('tickets.detailOutcome.connectionLostError', { error: errorMessage })
      : i18n.t('tickets.detailOutcome.connectionLost')
  }
  if (outcome === 'service_shutdown' || reason === 'service_shutdown') {
    return errorMessage
      ? i18n.t('tickets.detailOutcome.shutdownError', { error: errorMessage })
      : i18n.t('tickets.detailOutcome.shutdown')
  }
  // Left for the online DDL tools (gh-ost, pt-osc), which report their own reason codes.
  if (outcome === 'outcome_unknown') {
    return errorMessage
      ? i18n.t('tickets.detailOutcome.unknownError', { error: errorMessage })
      : i18n.t('tickets.detailOutcome.unknown')
  }
  if (outcome === 'manually_stopped' || reason === 'manually_stopped') {
    return i18n.t('tickets.detailOutcome.stopped')
  }
  return errorMessage ?? null
}

function formatExecutionRuntimeProcess(row: StatementResultRow) {
  if (!row.dbProcessType || row.dbProcessID == null) {
    return '—'
  }
  return `${row.dbProcessType}: ${row.dbProcessID}`
}

type WorkflowStepTone = 'done' | 'current' | 'upcoming' | 'failed'

// When a step happened. A step that ended badly has a second, labelled moment (for example "Failed").
type WorkflowStepTime = {
  at: string
  label?: string
  duration?: string
}

type WorkflowStep = {
  key: string
  title: string
  actor: string
  tone: WorkflowStepTone
  running?: boolean
  comments?: StageComment[]
  times?: WorkflowStepTime[]
  // A line under the step, for something a reviewer should know about how it happened.
  note?: string
}

function joinParticipantNames(names: string[], fallback: string) {
  const normalized = names.map((item) => item.trim()).filter(Boolean)
  if (normalized.length === 0) {
    return fallback
  }
  return normalized.join(', ')
}

function buildWorkflowSteps(
  ticket: Ticket,
  workflowParticipants: TicketWorkflowParticipants,
  workflowResolution?: TicketWorkflowResolution | null,
  activityLogs: AuditLog[] = [],
): WorkflowStep[] {
  const submitter = formatTicketActor(ticket.submitter_name, ticket.submitter_id)
  const usesExecutor = ticketUsesExecutor(ticket)
  const rejectedAfterReview = ticket.status === 'rejected' && ticketRejectedAtExecution(ticket, activityLogs)
  // The flow ended before this stage started, so listing candidates would read as "still waiting on them".
  const endedBeforeReview = ticket.status === 'withdrawn'
  const endedBeforeExecution = endedBeforeReview || (ticket.status === 'rejected' && !rejectedAfterReview)
  const reviewer = workflowResolution && !workflowResolution.approval_enabled
    ? i18n.t('tickets.detail.system')
    : (ticket.reviewer_id != null || ticket.reviewer_name)
      ? formatTicketActor(ticket.reviewer_name, ticket.reviewer_id ?? null)
      : endedBeforeReview ? '—'
      : joinParticipantNames(workflowParticipants.reviewers, i18n.t('tickets.detail.workflow.pendingReviewer'))
  const executor = usesExecutor && workflowResolution?.execution_mode === 'auto_after_approval'
    ? i18n.t('tickets.detail.system')
    : (ticket.executor_id != null || ticket.executor_name)
      ? formatTicketActor(ticket.executor_name, ticket.executor_id ?? null)
      : endedBeforeExecution ? '—'
      : joinParticipantNames(workflowParticipants.executors, i18n.t('tickets.detail.workflow.pendingExecutor'))
  const comments = buildStageComments(ticket, activityLogs)
  const submitterComments = comments.filter((entry) => entry.kind === 'withdrawn')
  const reviewComments = comments.filter((entry) => entry.kind !== 'withdrawn' && (!usesExecutor || entry.kind === 'reviewApproved' || entry.kind === 'reviewRejected'))
  const executionComments = usesExecutor ? comments.filter((entry) => entry.kind === 'executionNote' || entry.kind === 'executionRejected') : []

  // Only the node where the flow stopped is marked; stages it never reached stay gray.
  // A withdrawal is the submitter's own choice, not a failure, so nothing turns red.
  const reviewerTone: WorkflowStepTone =
    ticket.status === 'pending_review' ? 'current'
      : ticket.status === 'withdrawn' ? 'upcoming'
      : ticket.status === 'rejected' ? rejectedAfterReview ? 'done' : 'failed'
      : 'done'
  const executorTone: WorkflowStepTone = !usesExecutor
    ? 'upcoming'
    : rejectedAfterReview ? 'failed'
      : ticket.status === 'rejected' || ticket.status === 'withdrawn' ? 'upcoming'
      : ticket.status === 'approved' || ticket.status === 'pending_execution' || ticket.status === 'executing' ? 'current'
        : ticket.status === 'completed' ? 'done'
          : ticket.status === 'failed' || ticket.status === 'stopped' || ticket.status === 'interrupted' ? 'failed'
            : 'upcoming'
  // With an Execution node, failures are shown there; Complete only means "finished normally".
  // Without one, Complete is the approval outcome itself and still reports post-approval failures.
  const completionTone: WorkflowStepTone = usesExecutor
    ? ticket.status === 'completed' ? 'done' : 'upcoming'
    : ticket.status === 'approved' || ticket.status === 'completed' ? 'done'
      : ticket.status === 'failed' || ticket.status === 'stopped' || ticket.status === 'interrupted' ? 'failed'
        : 'upcoming'
  // Every time is a column of the ticket itself, so a step shows one only once it has happened.
  const moments = (...entries: Array<WorkflowStepTime | null | undefined | false>) =>
    entries.filter((entry): entry is WorkflowStepTime => Boolean(entry && entry.at))
  const executionEnded = ticket.status === 'completed' || ticket.status === 'failed' || ticket.status === 'stopped' || ticket.status === 'interrupted'
  const endedBadly = ticket.status === 'failed' || ticket.status === 'stopped' || ticket.status === 'interrupted'
  const executionMs = ticket.started_at && ticket.completed_at && executionEnded
    ? new Date(ticket.completed_at).getTime() - new Date(ticket.started_at).getTime()
    : Number.NaN
  const submitterTimes = moments(
    { at: ticket.created_at },
    ticket.status === 'withdrawn' && ticket.withdrawn_at ? { at: ticket.withdrawn_at, label: i18n.t('common.ticketStatus.withdrawn') } : null,
  )
  const reviewerTimes = moments(
    ticket.approved_at ? { at: ticket.approved_at } : null,
    ticket.status === 'rejected' && !rejectedAfterReview && ticket.review_rejected_at ? { at: ticket.review_rejected_at } : null,
  )
  const executorTimes = moments(
    rejectedAfterReview && ticket.execution_rejected_at ? { at: ticket.execution_rejected_at } : null,
    ticket.started_at ? { at: ticket.started_at, label: i18n.t('tickets.detail.workflow.started'), duration: executionMs >= 0 ? formatElapsed(executionMs) : undefined } : null,
    endedBadly && ticket.completed_at ? { at: ticket.completed_at, label: i18n.t(ticket.status === 'stopped' ? 'common.ticketStatus.stopped' : 'common.ticketStatus.failed') } : null,
  )
  const completionTimes = usesExecutor
    ? moments(ticket.status === 'completed' && ticket.completed_at ? { at: ticket.completed_at } : null)
    : moments(
      completionTone === 'done' ? { at: ticket.completed_at ?? ticket.approved_at ?? '' } : null,
      completionTone === 'failed' && ticket.completed_at ? { at: ticket.completed_at } : null,
    )
  const steps: WorkflowStep[] = [
    {
      key: 'submitter',
      title: i18n.t('tickets.detail.workflow.submitted'),
      actor: submitter,
      tone: 'done',
      comments: submitterComments,
      times: submitterTimes,
      // An agent filed it in the submitter's name: the person did not do this on the platform themselves.
      note: ticket.submitted_via_agent_id
        ? i18n.t('tickets.detail.viaAgent', { agent: ticket.submitted_via_agent_name?.trim() || i18n.t('tickets.detail.viaAgentUnknown') })
        : undefined,
    },
    {
      key: 'reviewer',
      title: i18n.t('tickets.detail.workflow.review'),
      actor: reviewer,
      tone: reviewerTone,
      comments: reviewComments,
      times: reviewerTimes,
    },
  ]

  if (usesExecutor) {
    steps.push({
      key: 'executor',
      title: i18n.t('tickets.detail.workflow.execution'),
      actor: executor,
      tone: executorTone,
      running: ticket.status === 'executing',
      comments: executionComments,
      times: executorTimes,
    })
  }

  steps.push({
    key: 'complete',
    title: i18n.t('tickets.detail.workflow.complete'),
    actor: usesExecutor ? i18n.t('tickets.detail.workflow.statusUpdate') : i18n.t('tickets.detail.workflow.approvalOutcome'),
    tone: completionTone,
    times: completionTimes,
  })

  return steps
}

function WorkflowStepIcon({ tone, running, label }: { tone: WorkflowStepTone; running?: boolean; label: string }) {
  if (running) {
    return (
      <span className="inline-flex h-9 w-9 items-center justify-center rounded-full border border-slate-200 bg-slate-100 text-slate-700 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-200" aria-label={`${label}: ${i18n.t('tickets.detail.workflow.executing')}`}>
        <Loader2 className="h-5 w-5 animate-spin" />
      </span>
    )
  }
  if (tone === 'done') {
    return (
      <span className="inline-flex h-9 w-9 items-center justify-center rounded-full bg-emerald-500 text-white dark:bg-emerald-600" aria-label={`${label}: ${i18n.t('tickets.detail.workflow.completed')}`}>
        <Check className="h-5 w-5" />
      </span>
    )
  }
  if (tone === 'current') {
    return (
      <span className="inline-flex h-9 w-9 items-center justify-center rounded-full border-[6px] border-accent bg-panel text-accent" aria-label={`${label}: ${i18n.t('tickets.detail.workflow.current')}`} />
    )
  }
  if (tone === 'failed') {
    return (
      <span className="inline-flex h-9 w-9 items-center justify-center rounded-full bg-rose-500 text-white" aria-label={`${label}: ${i18n.t('tickets.detail.workflow.failed')}`}>
        <X className="h-5 w-5" />
      </span>
    )
  }
  return (
    <span className="inline-flex h-9 w-9 items-center justify-center rounded-full bg-slate-300 text-white text-sm font-semibold dark:bg-slate-700 dark:text-slate-200" aria-label={`${label}: ${i18n.t('tickets.detail.workflow.upcoming')}`}>
      •
    </span>
  )
}

function WorkflowTimeline({
  ticket,
  workflowParticipants,
  workflowResolution,
  activityLogs,
  highlight,
}: {
  ticket: Ticket
  workflowParticipants: TicketWorkflowParticipants
  workflowResolution?: TicketWorkflowResolution | null
  activityLogs?: AuditLog[]
  highlight?: boolean
}) {
  const steps = buildWorkflowSteps(ticket, workflowParticipants, workflowResolution, activityLogs)

  return (
    <section
      className={cn(
        'rounded-xl border border-border bg-panel shadow-soft transition-all duration-300',
        highlight ? 'border-accent/30 shadow-[0_0_0_3px_rgba(59,130,246,0.10)]' : '',
      )}
    >
      <div className="border-b border-border/80 px-4 py-3">
        <div className="flex items-center justify-between gap-3">
          <p className="text-[13px] font-medium text-ink">{i18n.t('tickets.detail.approvalFlow')}</p>
        </div>
      </div>

      <div className="overflow-x-auto px-4 py-4">
        <div className="grid min-w-[720px] gap-4" style={{ gridTemplateColumns: `repeat(${steps.length}, minmax(0, 1fr))` }}>
          {steps.map((step, index) => (
            <div key={step.key} className="relative pr-4 last:pr-0">
              {/* The line to the next step is green once the flow has reached that step, so the lines show how far
                  the ticket got; a step it stopped at, or never reached, keeps the grey line after it. */}
              {index < steps.length - 1 ? (
                <span
                  className={cn(
                    'absolute left-[44px] right-0 top-[17px] h-0.5 rounded-full',
                    step.tone === 'done' && steps[index + 1].tone !== 'upcoming' ? 'bg-emerald-500 dark:bg-emerald-600' : 'bg-border',
                  )}
                  aria-hidden="true"
                />
              ) : null}
              <div className="relative">
                {/* A fixed-height row: the empty ring of the current step sat on the text baseline and pushed
                    that step's title lower than its neighbours'. */}
                <div className="flex h-9 items-center">
                  <WorkflowStepIcon tone={step.tone} running={step.running} label={step.title} />
                </div>
                <WorkflowStepDetails step={step} />
              </div>
            </div>
          ))}
        </div>
      </div>
    </section>
  )
}

export function TicketDetailPage() {
  const { t } = useTranslation()
  const { id } = useParams<{ id: string }>()
  const navigate = useNavigate()
  const { user } = useAuth()
  const { pushToast } = useToast()
  const [detail, setDetail] = useState<TicketDetail | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [comment, setComment] = useState('')
  const [reason, setReason] = useState('')
  const [acting, setActing] = useState<'approve' | 'reject' | 'withdraw' | 'execute' | 'revoke' | 'retry_workflow' | null>(null)
  const [confirmingPlan, setConfirmingPlan] = useState(false)
  const [actingExecutionID, setActingExecutionID] = useState<number | null>(null)
  const [rollbackPreviewOpen, setRollbackPreviewOpen] = useState(false)
  const [rollbackPreviewItems, setRollbackPreviewItems] = useState<RollbackPreviewItem[]>([])
  const [selectedRollbackIDs, setSelectedRollbackIDs] = useState<Set<number>>(() => new Set())
  // One statement's rollback SQL can be megabytes: it is fetched only when the DBA opens that statement.
  const [rollbackSQLByID, setRollbackSQLByID] = useState<Record<number, { loading: boolean; error?: string; data?: RollbackSQLPreview }>>({})
  const [rollbackTicketMaxBytes, setRollbackTicketMaxBytes] = useState(0)
  const [rollbackPreviewLoading, setRollbackPreviewLoading] = useState(false)
  const [rollbackCreateLoading, setRollbackCreateLoading] = useState(false)
  const [confirmAction, setConfirmAction] = useState<'withdraw' | 'execute' | 'revoke' | null>(null)
  // Native DDL pre-flight check (advisory): shown in the full-execute dialog, or in its own dialog
  // before a single statement runs when something was found or the check could not run.
  const [executePrecheck, setExecutePrecheck] = useState<{ loading: boolean; result: DDLPrecheckResult | null; error: string }>({ loading: false, result: null, error: '' })
  const [statementPrecheck, setStatementPrecheck] = useState<{ executionID: number; action: () => Promise<Ticket | void>; result: DDLPrecheckResult | null; error: string } | null>(null)
  const executePrecheckRequest = useRef(0)
  const [downloadingExport, setDownloadingExport] = useState(false)
  const [otherDetailsOpen, setOtherDetailsOpen] = useState(false)
  const [debugTraceOpen, setDebugTraceOpen] = useState(false)
  const [statusTransitioning, setStatusTransitioning] = useState(false)
  const [ghostBinlogReady, setGhostBinlogReady] = useState<boolean | null>(null)
  // false when the target refuses the triggers pt-osc needs (binary logging on without log_bin_trust_function_creators).
  const [ptoscTriggerReady, setPTOSCTriggerReady] = useState<boolean | null>(null)
  const [expandedStatementSQLs, setExpandedStatementSQLs] = useState<Set<string>>(() => new Set())
  const [executeMode, setExecuteMode] = useState<DMLExecutionMode>('per_statement')
  const previousStatusRef = useRef<string | null>(null)

  useEffect(() => {
    let active = true

    async function loadTicket() {
      if (!id) {
        setError(i18n.t('tickets.detailActions.errors.missingTicket'))
        setLoading(false)
        return
      }

      setLoading(true)
      setError('')

      try {
        const nextDetail = await getTicket(id)
        if (active) {
          startTransition(() => {
            setDetail(nextDetail)
          })
          if (id !== nextDetail.ticket.ticket_no) {
            navigate(`/tickets/${nextDetail.ticket.ticket_no}`, { replace: true })
          }
        }
      } catch (loadError) {
        if (active) {
          setError(loadError instanceof ApiError ? loadError.message : i18n.t('tickets.detailActions.errors.load'))
        }
      } finally {
        if (active) {
          setLoading(false)
        }
      }
    }

    void loadTicket()

    return () => {
      active = false
    }
  }, [id, navigate])

  const reloadTicket = useCallback(async (_options?: { background?: boolean }) => {
    if (!id) {
      return
    }
    const nextDetail = await getTicket(id)
    startTransition(() => {
      setDetail(nextDetail)
    })
  }, [id])

  // A realtime update arrives for every statement that finishes. Two things keep that from hammering the
  // server on a ticket with hundreds of statements: refreshes never overlap (one in flight, at most one
  // queued behind it), and while a DML ticket executes only its progress is fetched, not the whole detail
  // with every statement's SQL and review results again.
  const detailRef = useRef<TicketDetail | null>(null)
  useEffect(() => {
    detailRef.current = detail
  }, [detail])
  const realtimeRefresh = useRef({ running: false, queued: false })
  const refreshFromRealtime = useCallback(async () => {
    const state = realtimeRefresh.current
    if (state.running) {
      state.queued = true
      return
    }
    state.running = true
    try {
      do {
        state.queued = false
        const current = detailRef.current
        if (!id || !current || current.ticket.status !== 'executing' || current.ticket.ticket_type !== 'dml') {
          await reloadTicket({ background: true })
          continue
        }
        const progress = await getTicketProgress(id)
        const known = new Map(current.executions.map((execution) => [execution.id, execution]))
        // The ticket left "executing", or the rows are not the ones on screen: take the full detail once.
        if (progress.status !== 'executing' || progress.executions.length !== current.executions.length || progress.executions.some((execution) => !known.has(execution.id))) {
          await reloadTicket({ background: true })
          continue
        }
        startTransition(() => {
          setDetail((latest) => latest && latest.ticket.id === current.ticket.id ? {
            ...latest,
            executions: progress.executions.map((execution) => ({ ...execution, sql_stmt: known.get(execution.id)?.sql_stmt ?? execution.sql_stmt })),
            execution_rollbacks: progress.execution_rollbacks,
          } : latest)
        })
      } while (state.queued)
    } catch {
      // A background refresh: the next update tries again.
    } finally {
      state.running = false
    }
  }, [id, reloadTicket])

  const updateOnlineDDLRun = useCallback((run: OnlineDDLRun) => {
    setDetail((current) => current ? {
      ...current,
      online_ddl_runs: [...(current.online_ddl_runs ?? []).filter((item) => item.execution_id !== run.execution_id), run],
    } : current)
  }, [])

  useEffect(() => {
    if (!id) {
      return
    }

    const handleRealtime = (event: Event) => {
      const realtimeEvent = event as CustomEvent<unknown>
      const realtimeTicketRef = extractRealtimeTicketID(realtimeEvent.detail)
      const currentTicket = detail?.ticket
      const matchesTicket = realtimeTicketRef === id ||
        (currentTicket != null && (realtimeTicketRef === String(currentTicket.id) || realtimeTicketRef === currentTicket.ticket_no))
      if (!matchesTicket) {
        return
      }
      void refreshFromRealtime()
    }

    window.addEventListener(MAESTRO_REALTIME_EVENT, handleRealtime)
    return () => {
      window.removeEventListener(MAESTRO_REALTIME_EVENT, handleRealtime)
    }
  }, [detail?.ticket, id, refreshFromRealtime])

  useEffect(() => {
    const nextStatus = detail?.ticket.status ?? null
    const previousStatus = previousStatusRef.current
    previousStatusRef.current = nextStatus

    if (!nextStatus || !previousStatus || nextStatus === previousStatus) {
      return
    }

    setStatusTransitioning(true)
    const timer = window.setTimeout(() => {
      setStatusTransitioning(false)
    }, 900)
    return () => {
      window.clearTimeout(timer)
    }
  }, [detail?.ticket.status])

  useEffect(() => {
    setExpandedStatementSQLs(new Set())
  }, [detail?.ticket.id])

  // A dry-run started by "confirm plan" finishes in the background; keep the plan status fresh even if
  // the realtime notification is missed.
  const planConfirming = Boolean(detail?.execution_plan?.some((item) => item.status === 'confirming'))
  useEffect(() => {
    if (!planConfirming) return
    const timer = window.setInterval(() => { void reloadTicket({ background: true }) }, 5000)
    return () => window.clearInterval(timer)
  }, [planConfirming, reloadTicket])

  useEffect(() => {
    if (confirmAction === 'execute') {
      setExecuteMode('per_statement')
    }
  }, [confirmAction, detail?.ticket?.id])

  // Only probe the cluster when an executor could actually pick gh-ost for a statement.
  const probeGhostReadiness = Boolean(
    detail?.ticket.ticket_type === 'ddl' && detail.ticket.status === 'pending_execution' && detail.capabilities?.can_execute &&
    detail.online_ddl_modes?.['gh-ost']?.enabled && (detail.online_ddl_eligible_execution_ids?.length ?? 0) > 0,
  )
  const probeTicketNo = probeGhostReadiness ? detail?.ticket.ticket_no : undefined
  useEffect(() => {
    if (!probeTicketNo) {
      return
    }
    let active = true
    // An unreadable state (null) keeps gh-ost selectable; gh-ost's own preflight then reports the problem.
    getOnlineDDLReadiness(probeTicketNo)
      .then((result) => {
        if (!active) return
        setGhostBinlogReady(result.checked ? result.ghost_binlog_ready : null)
        setPTOSCTriggerReady(result.checked && typeof result.ptosc_trigger_ready === 'boolean' ? result.ptosc_trigger_ready : null)
      })
      .catch(() => { if (active) { setGhostBinlogReady(null); setPTOSCTriggerReady(null) } })
    return () => { active = false }
  }, [probeTicketNo])

  if (!user) {
    return null
  }

  const ticket = detail?.ticket ?? null
  const canReview = detail?.capabilities?.can_review ?? false
  const canReject = detail?.capabilities?.can_reject ?? false
  const canWithdraw = detail?.capabilities?.can_withdraw ?? false
  const canExecute = detail?.capabilities?.can_execute ?? false
  const canStop = detail?.capabilities?.can_stop ?? false
  const canRetryLockWait = detail?.capabilities?.can_retry_lock_wait ?? false
  const canRetryStatement = detail?.capabilities?.can_retry_statement ?? false
  const lockWaitMaxRetries = detail?.capabilities?.lock_wait_max_retries ?? 0
  const baseOnlineDDLModes = detail?.online_ddl_modes ?? { 'gh-ost': { enabled: false }, 'pt-osc': { enabled: false } }
  // A tool the target database cannot run is shown but cannot be chosen; the option says why.
  const onlineDDLModes = {
    ...baseOnlineDDLModes,
    ...(probeTicketNo && ghostBinlogReady === false && baseOnlineDDLModes['gh-ost'] ? { 'gh-ost': { ...baseOnlineDDLModes['gh-ost'], unavailable: true } } : {}),
    ...(probeTicketNo && ptoscTriggerReady === false && baseOnlineDDLModes['pt-osc'] ? { 'pt-osc': { ...baseOnlineDDLModes['pt-osc'], unavailable: true } } : {}),
  }
  const canRevoke = detail?.capabilities?.can_revoke ?? false
  const canRetryWorkflow = detail?.capabilities?.can_retry_workflow_resolution ?? false
  const exportDownloadURL = detail?.export_request?.download_url ?? null
  const statementResults = detail ? buildStatementResults(detail) : []
  const executionPlan = detail?.execution_plan ?? []
  const planCounts = {
    needsManual: executionPlan.filter((item) => item.status === 'needs_manual').length,
    needsConfirm: executionPlan.filter((item) => item.status === 'needs_confirm').length,
    confirming: executionPlan.filter((item) => item.status === 'confirming').length,
  }
  // Whole-ticket execution follows the plan, so it stays unavailable until every item is confirmed.
  const planBlocksExecution = planCounts.needsManual + planCounts.needsConfirm + planCounts.confirming > 0
  const planBatchRunning = ticket?.execution_run_mode === 'plan_batch'
  // Shown on the disabled Execute button: what is still open on this ticket. The general rule lives in the page help.
  const planBlockedSummary = [
    planCounts.needsManual ? t('executionPlan.summary.needsManual', { count: planCounts.needsManual }) : '',
    planCounts.needsConfirm ? t('executionPlan.summary.needsConfirm', { count: planCounts.needsConfirm }) : '',
    planCounts.confirming ? t('executionPlan.summary.confirming', { count: planCounts.confirming }) : '',
  ].filter(Boolean).join(' ')
  const displaySQLContent = ticket ? formatTicketSQLForDisplay(ticket.sql_content, ticket.ticket_type, ticket.db_connection_type) : ''
  const displayStatementResults = statementResults.map((row) => ({
    ...row,
    sql: formatStatementSQLForDisplay(row.sql, ticket?.ticket_type ?? 'dml', ticket?.db_connection_type),
  }))
  const showReviewMessageColumn = displayStatementResults.some((row) => Boolean(row.reviewMessage?.trim()))
  const showErrorMessageColumn = displayStatementResults.some((row) => Boolean(row.errorMessage?.trim()))
  const showStatementTableMetadata = ticket?.ticket_type === 'ddl' || ticket?.ticket_type === 'dml'
  const showStatementScanRows = ticket?.ticket_type === 'dml'
  const showStatementRowsAffected = ticket?.ticket_type !== 'ddl'
  const showStatementRollback = displayStatementResults.some((row) => row.rollback != null)
  const executionRuntimeRows = displayStatementResults.filter((row) => (
    row.executionID != null ||
    row.sentToDBAt ||
    row.outcomeConfidence ||
    row.interruptionReason ||
    row.dbProcessType ||
    row.dbProcessID != null
  ))
  const expandableStatementKeys = displayStatementResults
    .filter((row) => isExpandableSql(row.sql))
    .map(statementResultKey)
  const allStatementSQLsExpanded = expandableStatementKeys.length > 0 &&
    expandableStatementKeys.every((key) => expandedStatementSQLs.has(key))
  const queryAccessItems = detail?.query_access_items ?? []
  const queryAccessConnections = summarizeQueryAccessConnections(queryAccessItems)
  const queryAccessScopeSummary = summarizeQueryAccessScope(queryAccessItems)
  const hasActionPanel = canReview || canWithdraw || canExecute || canReject || canRevoke || canRetryWorkflow || (ticket?.ticket_type === 'sql_export' && detail?.capabilities.can_download_export && exportDownloadURL)
  const shouldShowActionPanel = hasActionPanel && !['completed', 'failed', 'rejected', 'withdrawn', 'stopped', 'interrupted'].includes(ticket?.status ?? '')
  const showExecutionActions = (ticket?.status === 'approved' && canReject) ||
    (ticket?.status === 'pending_execution' && (canExecute || canReject)) ||
    ((ticket?.ticket_type === 'sensitive_query_access' || ticket?.ticket_type === 'query_access') && ticket?.status === 'approved' && canRevoke)
  const canViewWorkflowTrace = isAdminUser(user) && ticket?.status === 'needs_admin_attention'
  const canReapplyTicket = Boolean(
    ticket &&
    ['completed', 'failed', 'interrupted', 'rejected', 'withdrawn'].includes(ticket.status) &&
    (ticket.ticket_type === 'ddl' || ticket.ticket_type === 'dml' || ticket.ticket_type === 'redis_command') &&
    user.permissions.includes('tickets.apply'),
  )
  const generatedRollbacks = detail?.execution_rollbacks.filter((item) => item.status === 'generated') ?? []
  const canCreateRollbackTicket = Boolean(ticket && generatedRollbacks.length > 0 && user.permissions.includes('tickets.apply'))
  // Rollback and resubmit are offered on finished tickets, when nothing else in the action panel is.
  const showActionsSection = shouldShowActionPanel || canCreateRollbackTicket || canReapplyTicket
  const showWholeTicketRollbackNotice = Boolean(
    ticket &&
    ticket.ticket_type === 'dml' &&
    isWholeTicketDMLExecutionMode(ticket.dml_execution_mode) &&
    ticket.status === 'failed',
  )

  function setStatementSQLExpanded(key: string, expanded: boolean) {
    setExpandedStatementSQLs((current) => {
      const next = new Set(current)
      if (expanded) {
        next.add(key)
      } else {
        next.delete(key)
      }
      return next
    })
  }

  function toggleAllStatementSQLs() {
    setExpandedStatementSQLs((current) => {
      if (allStatementSQLsExpanded) {
        return new Set()
      }
      const next = new Set(current)
      expandableStatementKeys.forEach((key) => next.add(key))
      return next
    })
  }

  async function runAction(
    type: 'approve' | 'reject' | 'withdraw' | 'execute' | 'revoke' | 'retry_workflow',
    action: () => Promise<Ticket | void>,
  ) {
    setActing(type)
    setError('')
    try {
      await action()
      await reloadTicket({ background: true })
      setComment('')
      setReason('')
      pushToast(t('tickets.detailActions.ticketUpdated'), 'success')
    } catch (actionError) {
      setError(apiErrorText(actionError, t('tickets.detailActions.errors.action')))
    } finally {
      setActing(null)
    }
  }

  async function confirmPlan() {
    if (!ticket) return
    setConfirmingPlan(true)
    setError('')
    try {
      const result = await confirmExecutionPlan(ticket.ticket_no)
      await reloadTicket({ background: true })
      if (result.skipped_execution_ids?.length) {
        pushToast(t('executionPlan.confirmSkipped', { count: result.skipped_execution_ids.length }), 'info')
      }
    } catch (actionError) {
      setError(apiErrorText(actionError, t('executionPlan.errors.confirmFailed')))
    } finally {
      setConfirmingPlan(false)
    }
  }

  // Saves the mode an executor picked on a statement row into the plan. Errors go to the row's panel.
  async function savePlanItem(executionID: number, version: number, mode: 'native' | OnlineDDLMode, parameters?: OnlineDDLParameters, preset?: string) {
    if (!ticket) return
    await updateExecutionPlanItem(ticket.ticket_no, executionID, { mode, parameters, preset, version })
    await reloadTicket({ background: true })
  }

  function openExecuteConfirm() {
    if (!ticket) return
    if (ticket.ticket_type === 'dml') {
      setExecuteMode('per_statement')
    }
    setConfirmAction('execute')
    if (ticket.ticket_type !== 'ddl') {
      setExecutePrecheck({ loading: false, result: null, error: '' })
      return
    }
    const requestID = ++executePrecheckRequest.current
    setExecutePrecheck({ loading: true, result: null, error: '' })
    precheckTicketDDL(ticket.ticket_no)
      .then((result) => {
        if (executePrecheckRequest.current === requestID) setExecutePrecheck({ loading: false, result, error: '' })
      })
      .catch((precheckError: unknown) => {
        if (executePrecheckRequest.current === requestID) {
          setExecutePrecheck({ loading: false, result: null, error: precheckError instanceof ApiError ? precheckError.message : t('tickets.ddlPrecheck.requestFailed') })
        }
      })
  }

  // Runs a native DDL statement after the pre-flight check. The executor always confirms, so an ADD/DROP
  // COLUMN can be warmed up and its blocking time estimated first; warnings use the danger styling.
  async function runNativeDDLWithPrecheck(executionID: number, action: () => Promise<Ticket | void>) {
    if (!ticket) return
    setActingExecutionID(executionID)
    let result: DDLPrecheckResult | null = null
    let precheckError = ''
    try {
      result = await precheckTicketDDL(ticket.ticket_no, executionID)
    } catch (requestError) {
      precheckError = requestError instanceof ApiError ? requestError.message : t('tickets.ddlPrecheck.requestFailed')
    }
    setActingExecutionID(null)
    setStatementPrecheck({ executionID, action, result, error: precheckError })
  }

  async function runStatementAction(executionID: number, action: () => Promise<Ticket | void>) {
    setActingExecutionID(executionID)
    setError('')
    try {
      await action()
      await reloadTicket({ background: true })
    } catch (actionError) {
      setError(apiErrorText(actionError, t('tickets.detailActions.errors.statementAction')))
    } finally {
      setActingExecutionID(null)
    }
  }

  const rollbackSelectedBytes = rollbackPreviewItems.reduce((sum, item) => sum + (selectedRollbackIDs.has(item.rollback.id) ? item.rollback.rollback_sql_bytes ?? 0 : 0), 0)
  const rollbackSelectionTooLarge = rollbackTicketMaxBytes > 0 && rollbackSelectedBytes > rollbackTicketMaxBytes

  async function loadRollbackSQL(rollbackID: number) {
    if (!ticket) {
      return
    }
    setRollbackSQLByID((current) => ({ ...current, [rollbackID]: { loading: true } }))
    try {
      const data = await getRollbackSQL(ticket.ticket_no, rollbackID)
      setRollbackSQLByID((current) => ({ ...current, [rollbackID]: { loading: false, data } }))
    } catch (loadError) {
      setRollbackSQLByID((current) => ({ ...current, [rollbackID]: { loading: false, error: loadError instanceof ApiError ? loadError.message : t('tickets.detailActions.rollbackDialog.loadFailed') } }))
    }
  }

  async function openRollbackPreview() {
    if (!ticket) {
      return
    }
    setRollbackPreviewLoading(true)
    setError('')
    try {
      const response = await previewRollbackTicket(ticket.ticket_no)
      setRollbackPreviewItems(response.items)
      setRollbackSQLByID({})
      setRollbackTicketMaxBytes(response.max_ticket_sql_bytes)
      // Everything is preselected unless that would not fit in one ticket; then the DBA picks.
      const totalBytes = response.items.reduce((sum, item) => sum + (item.rollback.rollback_sql_bytes ?? 0), 0)
      setSelectedRollbackIDs(new Set(response.max_ticket_sql_bytes > 0 && totalBytes > response.max_ticket_sql_bytes ? [] : response.items.map((item) => item.rollback.id)))
      setRollbackPreviewOpen(true)
    } catch (actionError) {
      setError(actionError instanceof ApiError ? actionError.message : t('tickets.detailActions.errors.rollbackPreview'))
    } finally {
      setRollbackPreviewLoading(false)
    }
  }

  async function runRollbackAction() {
    if (!ticket || selectedRollbackIDs.size === 0) {
      return
    }
    setRollbackCreateLoading(true)
    setError('')
    try {
      const response = await createRollbackTicket(ticket.ticket_no, Array.from(selectedRollbackIDs))
      await reloadTicket({ background: true })
      setRollbackPreviewOpen(false)
      pushToast(t('tickets.detailActions.rollbackCreated', { ticketNo: response.ticket.ticket_no }), 'success')
    } catch (actionError) {
      setError(actionError instanceof ApiError ? actionError.message : t('tickets.detailActions.errors.rollbackCreate'))
    } finally {
      setRollbackCreateLoading(false)
    }
  }

  async function handleDownloadExport() {
    if (!exportDownloadURL || downloadingExport) {
      return
    }

    setDownloadingExport(true)
    try {
      await downloadTicketExport(exportDownloadURL)
    } catch (downloadError) {
      pushToast(downloadError instanceof ApiError ? downloadError.message : t('tickets.detailActions.errors.download'), 'error', {
        placement: 'center',
        durationMs: 3600,
      })
    } finally {
      setDownloadingExport(false)
    }
  }

  function handleReapplyTicket() {
    if (!ticket || !canReapplyTicket) {
      return
    }
    navigate('/tickets/new', {
      state: {
        reapplyTicket: {
          title: ticket.title,
          description: ticket.description ?? '',
          ticketType: ticket.ticket_type,
          dbConnectionId: ticket.db_connection_id ?? null,
          databaseName: ticket.database_name ?? '',
          sqlContent: ticket.sql_content,
        },
      },
    })
  }

  // Scopes and actions are not tables and get no card of their own: they close the card above them (the
  // statements, the SQL, or the access request they act on), under a divider, as they sat in the single
  // card this page used to be.
  const renderCardFooter = () => (detail && ticket && (detail.scopes.length > 0 || showActionsSection) ? (
    <>
            {detail.scopes.length > 0 ? (
              <div className="border-t border-border px-4 py-4">
                <h2 className="text-[13px] font-semibold text-ink">{t('tickets.detail.scopes')}</h2>
                <div className="mt-3 space-y-2">
                  {detail.scopes.map((scope) => (
                    <ScopeRow key={scope.id} scope={scope} ticket={ticket} />
                  ))}
                </div>
              </div>
            ) : null}

            {showActionsSection ? (
              <div className="border-t border-border px-4 py-4">
                <h2 className="text-[13px] font-semibold text-ink">{t('tickets.detailActions.actions')}</h2>
                <div className="mt-3 space-y-4">
                  {shouldShowActionPanel ? (
                    <>
                  {(canReview || canWithdraw) && ticket.status === 'pending_review' ? (
                    <div className="p-0">
                      <div className="flex flex-col gap-2">
                        {canReview || canWithdraw ? (
                          <textarea
                            value={comment}
                            onChange={(event) => setComment(event.target.value)}
                            rows={1}
                            className="min-h-[38px] rounded-lg border border-border bg-panel px-3 py-2 text-[13px] leading-5 text-ink outline-none transition focus:border-accent focus:ring-2 focus:ring-accent/20"
                            placeholder={canReview ? t('tickets.detailActions.reviewPlaceholder') : t('tickets.detailActions.withdrawPlaceholder')}
                            disabled={acting !== null}
                          />
                        ) : null}
                        <div className="flex flex-wrap items-center gap-2">
                          {canReview ? (
                            <>
                              <button
                                type="button"
                                disabled={acting !== null}
                                onClick={() => void runAction('approve', () => approveTicket(ticket.ticket_no, comment))}
                                className="inline-flex h-9 w-auto items-center justify-center gap-2 rounded-lg bg-brand px-3 text-[12px] font-medium text-brand-fg transition hover:bg-brand/90 disabled:cursor-not-allowed disabled:opacity-50"
                              >
                                {acting === 'approve' ? <Loader2 className="h-4 w-4 animate-spin" /> : <ShieldCheck className="h-4 w-4" />}
                                {t('tickets.detailActions.approve')}
                              </button>
                              <button
                                type="button"
                                disabled={acting !== null || comment.trim() === ''}
                                onClick={() => void runAction('reject', () => rejectTicket(ticket.ticket_no, comment.trim()))}
                                className="inline-flex h-9 w-auto items-center justify-center gap-2 rounded-lg border border-danger/20 bg-red-50 px-3 text-[12px] font-medium text-danger transition hover:bg-red-100 disabled:cursor-not-allowed disabled:opacity-50 dark:bg-red-950/50 dark:text-red-300 dark:hover:bg-red-950/70"
                              >
                                {acting === 'reject' ? <Loader2 className="h-4 w-4 animate-spin" /> : <ShieldX className="h-4 w-4" />}
                                {t('tickets.detailActions.reject')}
                              </button>
                            </>
                          ) : null}
                          {canWithdraw ? (
                            <button
                              type="button"
                              disabled={acting !== null}
                              onClick={() => setConfirmAction('withdraw')}
                              className="inline-flex h-9 w-auto items-center justify-center gap-2 rounded-lg border border-danger/20 bg-red-50 px-3 text-[12px] font-medium text-danger transition hover:bg-red-100 disabled:cursor-not-allowed disabled:opacity-50 dark:bg-red-950/50 dark:text-red-300 dark:hover:bg-red-950/70"
                            >
                              {acting === 'withdraw' ? <Loader2 className="h-4 w-4 animate-spin" /> : <ShieldX className="h-4 w-4" />}
                              {t('tickets.detailActions.withdrawTicket')}
                            </button>
                          ) : null}
                        </div>
                      </div>
                    </div>
                  ) : null}

                  {canRetryWorkflow && ticket.status === 'needs_admin_attention' ? (
                    <div className="p-0">
                      <button
                        type="button"
                        disabled={acting !== null}
                        onClick={() => void runAction('retry_workflow', () => retryWorkflowResolution(ticket.ticket_no).then((response) => response.ticket))}
                        className="inline-flex h-9 w-auto items-center justify-center gap-2 rounded-lg border border-orange-200 bg-orange-50 px-3 text-[12px] font-medium text-orange-700 transition hover:bg-orange-100 disabled:cursor-not-allowed disabled:opacity-50"
                      >
                        {acting === 'retry_workflow' ? <Loader2 className="h-4 w-4 animate-spin" /> : <ShieldCheck className="h-4 w-4" />}
                        {t('tickets.detailActions.retryWorkflow')}
                      </button>
                    </div>
                  ) : null}

                  {showExecutionActions ? (
                    <div className="p-0">
                      <div className="flex flex-col gap-2">
                        {canReject && (ticket.status === 'approved' || ticket.status === 'pending_execution') ? (
                          <>
                            <label className="flex flex-col gap-1.5">
                              <textarea
                                value={reason}
                                onChange={(event) => setReason(event.target.value)}
                                rows={1}
                                className="min-h-[38px] rounded-lg border border-border bg-panel px-3 py-2 text-[13px] leading-5 text-ink outline-none transition focus:border-accent focus:ring-2 focus:ring-accent/20"
                                placeholder={t('tickets.detailActions.executionPlaceholder')}
                                disabled={acting !== null}
                              />
                            </label>
                          </>
                        ) : null}
                        {ticket.status === 'pending_execution' ? (
                          <div className="flex flex-wrap items-center gap-2">
                            {canExecute && planCounts.needsConfirm > 0 ? (
                              <button
                                type="button"
                                disabled={acting !== null || confirmingPlan}
                                onClick={() => void confirmPlan()}
                                className="inline-flex h-9 w-auto items-center justify-center gap-2 rounded-lg border border-border bg-panel px-3 text-[12px] font-medium text-ink transition hover:bg-panel-soft disabled:cursor-not-allowed disabled:opacity-50"
                              >
                                {confirmingPlan ? <Loader2 className="h-4 w-4 animate-spin" /> : <ShieldCheck className="h-4 w-4" />}
                                {t('executionPlan.confirm')}
                              </button>
                            ) : null}
                            <button
                              type="button"
                              disabled={acting !== null || !canExecute || planBlocksExecution}
                              title={planBlocksExecution ? planBlockedSummary : undefined}
                              onClick={openExecuteConfirm}
                              className="inline-flex h-9 w-auto items-center justify-center gap-2 rounded-lg bg-brand px-3 text-[12px] font-medium text-brand-fg transition hover:bg-brand/90 disabled:cursor-not-allowed disabled:opacity-50"
                            >
                              {acting === 'execute' ? <Loader2 className="h-4 w-4 animate-spin" /> : <Play className="h-4 w-4" />}
                              {t('tickets.detailActions.executeTicket')}
                            </button>
                            {canReject ? (
                              <button
                                type="button"
                                disabled={acting !== null || reason.trim() === ''}
                                onClick={() => void runAction('reject', () => rejectTicket(ticket.ticket_no, reason.trim()))}
                                className="inline-flex h-9 w-auto items-center justify-center gap-2 rounded-lg border border-danger/20 bg-red-50 px-3 text-[12px] font-medium text-danger transition hover:bg-red-100 disabled:cursor-not-allowed disabled:opacity-50 dark:bg-red-950/50 dark:text-red-300 dark:hover:bg-red-950/70"
                              >
                                {acting === 'reject' ? <Loader2 className="h-4 w-4 animate-spin" /> : <ShieldX className="h-4 w-4" />}
                                {t('tickets.detailActions.reject')}
                              </button>
                            ) : null}
                          </div>
                        ) : null}
                        {canRevoke ? (
                          <button
                            type="button"
                            disabled={acting !== null || ticket.status !== 'approved' || (ticket.ticket_type !== 'sensitive_query_access' && ticket.ticket_type !== 'query_access')}
                            onClick={() => setConfirmAction('revoke')}
                            className="inline-flex h-9 w-auto self-start items-center justify-center gap-2 rounded-lg border border-danger/20 bg-red-50 px-3 text-[12px] font-medium text-danger transition hover:bg-red-100 disabled:cursor-not-allowed disabled:opacity-50 dark:bg-red-950/50 dark:text-red-300 dark:hover:bg-red-950/70"
                          >
                            {acting === 'revoke' ? <Loader2 className="h-4 w-4 animate-spin" /> : <ShieldX className="h-4 w-4" />}
                            {ticket.ticket_type === 'query_access' ? t('tickets.detailActions.revokeQueryAccess') : t('tickets.detailActions.revokeAccess')}
                          </button>
                        ) : null}
                      </div>
                    </div>
                  ) : null}

                  {ticket.ticket_type === 'sql_export' && detail.capabilities.can_download_export && exportDownloadURL ? (
                    <div className="p-0">
                      <button
                        type="button"
                        onClick={() => void handleDownloadExport()}
                        disabled={downloadingExport}
                        className="inline-flex h-9 w-auto items-center justify-center gap-2 rounded-lg bg-brand px-3 text-[12px] font-medium text-brand-fg transition hover:bg-brand/90 disabled:cursor-not-allowed disabled:opacity-50"
                      >
                        {downloadingExport ? <Loader2 className="h-4 w-4 animate-spin" /> : <Download className="h-4 w-4" />}
                        {downloadingExport ? t('tickets.detailActions.downloading') : t('tickets.detailActions.downloadExport')}
                      </button>
                      <p className="mt-3 text-[12px] text-muted">
                        {t('tickets.detailActions.expires')}: {detail.export_request?.expires_at ? formatDateTime(detail.export_request.expires_at, true) : '—'}
                      </p>
                      {detail.export_request?.downloaded_at ? (
                        <p className="mt-1 text-[12px] text-muted">
                          {t('tickets.detailActions.firstDownloaded')}: {formatDateTime(detail.export_request.downloaded_at, true)}
                        </p>
                      ) : null}
                    </div>
                  ) : null}
                    </>
                  ) : null}
                  {canCreateRollbackTicket || canReapplyTicket ? (
                    <div className="flex flex-wrap items-center gap-2">
                  {canCreateRollbackTicket ? (
                    <button
                      type="button"
                      onClick={() => void openRollbackPreview()}
                      disabled={rollbackPreviewLoading}
                      className="inline-flex h-9 items-center gap-2 rounded-lg border border-border bg-panel px-3 text-[12px] font-medium text-ink transition hover:bg-panel-soft disabled:cursor-not-allowed disabled:opacity-60"
                    >
                      {rollbackPreviewLoading ? <Loader2 className="h-4 w-4 animate-spin" /> : <RotateCcw className="h-4 w-4" />}
                      {t('tickets.detailActions.rollback')}
                    </button>
                  ) : null}
                  {canReapplyTicket ? (
                    <button
                      type="button"
                      onClick={handleReapplyTicket}
                      className="inline-flex h-9 items-center gap-2 rounded-lg bg-brand px-3 text-[12px] font-medium text-brand-fg transition hover:bg-brand/90"
                    >
                      <RotateCcw className="h-4 w-4" />
                      {t('tickets.detailActions.resubmit')}
                    </button>
                  ) : null}
                    </div>
                  ) : null}
                </div>
              </div>
            ) : null}
    </>
  ) : null)

  return (
    <div className="flex min-h-full flex-col gap-3 p-3 sm:p-4">
      {error ? <InlineAlert>{error}</InlineAlert> : null}

      {loading ? (
        <LoadingBlock message={t('tickets.detail.loading')} className="min-h-[420px] rounded-xl border-border bg-panel" />
      ) : !ticket || !detail ? (
        <div className="rounded-xl border border-border bg-panel p-6 text-sm text-muted shadow-soft">{t('tickets.detail.notFound')}</div>
      ) : (
        <div className="space-y-3">
          <WorkflowTimeline
            ticket={ticket}
            workflowParticipants={detail.workflow_participants}
            workflowResolution={detail.workflow_resolution}
            activityLogs={detail.activity_logs}
            highlight={statusTransitioning}
          />
          <div className="grid gap-3">
            {/* Who submitted, reviewed and executed is in the approval flow above, with the candidates while a
                stage is still open; the overview does not repeat them. */}
            <DetailCard title={t('tickets.detail.overview')}>
              <DetailTable
                flush
                headers={[
                  t('tickets.detail.fields.title'),
                  t('tickets.detail.fields.ticketType'), t('tickets.detail.fields.dbConnection'), t('tickets.detail.fields.databaseSchema'),
                  t('tickets.detail.fields.description'), t('tickets.detail.fields.currentStatus'),
                ]}
                rows={[[
                  <ClampedText text={ticket.title} label={t('tickets.detail.fields.title')} className="max-w-[320px] font-medium text-ink" />,
                  formatTicketTypeLabel(ticket.ticket_type),
                  ticket.ticket_type === 'query_access' ? queryAccessConnections : connectionLabel(ticket.db_connection_name, ticket.db_connection_deleted_at) || ticket.db_connection_id || t('tickets.detail.notSpecified'),
                  formatTicketDatabaseScope(ticket, queryAccessScopeSummary),
                  ticket.description ? <ClampedText text={ticket.description} label={t('tickets.detail.fields.description')} className="max-w-[360px]" /> : '—',
                  <StatusBadge status={ticket.status} className={cn(statusTransitioning ? 'scale-[1.03] ring-4 ring-accent/15' : '')} />,
                ]]}
              />
            </DetailCard>

            {ticket.ticket_type === 'query_access' ? (
              <DetailCard title={t('tickets.detail.queryAccessDetails')} footer={renderCardFooter()}>
                <DetailTable
                  flush
                  headers={[t('tickets.detail.queryAccess.ruleCount'), t('tickets.detail.queryAccess.accessDuration'), t('tickets.detail.queryAccess.approvedUntil'), t('tickets.detail.queryAccess.revokedAt'), t('tickets.detail.queryAccess.revokedBy')]}
                  rows={[[
                    queryAccessItems.length,
                    formatQueryAccessDuration(ticket.approved_duration_minutes),
                    ticket.approved_until ? formatDateTime(ticket.approved_until, true) : '—',
                    ticket.revoked_at ? formatDateTime(ticket.revoked_at, true) : '—',
                    formatTicketActor(ticket.revoked_by_name, ticket.revoked_by ?? null),
                  ]]}
                />
                <div className={cn(CARD_TABLE_CLASS, 'border-t border-border')}>
                  <DataTable>
                    <DataTableHead>
                      <tr>
                        <DataTableHeaderCell>ID</DataTableHeaderCell>
                        <DataTableHeaderCell>{t('tickets.detail.queryAccess.effect')}</DataTableHeaderCell>
                        <DataTableHeaderCell>{t('tickets.detail.queryAccess.connection')}</DataTableHeaderCell>
                        <DataTableHeaderCell>{t('tickets.detail.queryAccess.database')}</DataTableHeaderCell>
                        <DataTableHeaderCell>{t('tickets.detail.queryAccess.table')}</DataTableHeaderCell>
                        <DataTableHeaderCell>{t('tickets.detail.queryAccess.summary')}</DataTableHeaderCell>
                      </tr>
                    </DataTableHead>
                    <DataTableBody>
                      {/* Number rules 1..n: the row id would reveal how many rules exist platform-wide. */}
                      {queryAccessItems.map((item, index) => (
                        <DataTableRow key={item.id}>
                          <DataTableCell className="align-top">{index + 1}</DataTableCell>
                          <DataTableCell className="align-top">
                            <span className={`inline-flex rounded-full px-2 py-1 text-[11px] font-semibold ${
                              item.effect === 'deny'
                                ? 'bg-red-50 text-danger dark:bg-red-950/50 dark:text-red-300'
                                : 'bg-emerald-50 text-emerald-700 dark:bg-emerald-950/50 dark:text-emerald-300'
                            }`}>
                              {item.effect === 'deny' ? t('tickets.detail.queryAccess.deny') : t('tickets.detail.queryAccess.allow')}
                            </span>
                          </DataTableCell>
                          <DataTableCell className="align-top">{formatQueryAccessConnection(item)}</DataTableCell>
                          <DataTableCell className="align-top">{item.database_pattern === '*' ? t('tickets.detail.queryAccess.allDatabases') : item.database_pattern || item.database_name}</DataTableCell>
                          <DataTableCell className="align-top">{item.table_pattern === '*' ? t('tickets.detail.queryAccess.allTables') : item.table_pattern || item.table_name || '—'}</DataTableCell>
                          <DataTableCell className="align-top">{formatQueryAccessRuleSummary(item)}</DataTableCell>
                        </DataTableRow>
                      ))}
                    </DataTableBody>
                  </DataTable>
                </div>
              </DetailCard>
            ) : null}

            {ticket.ticket_type === 'query_access' ? null : statementResults.length === 0 ? (
              <DetailCard title={t('tickets.detail.sqlContent')} footer={renderCardFooter()}>
                <pre className="overflow-x-auto bg-panel-soft p-4 font-mono text-[13px] leading-7 text-ink">
                  <code>{displaySQLContent}</code>
                </pre>
              </DetailCard>
            ) : (
              <DetailCard
                title={t('tickets.detail.statementResults')}
                footer={renderCardFooter()}
              >
                  {showWholeTicketRollbackNotice ? (
                    <div className="border-b border-border px-4 py-3">
                      <InlineAlert tone="warning" className="text-[12px]">
                        {t('tickets.detail.wholeTicketRollback')}
                      </InlineAlert>
                    </div>
                  ) : null}
                <div className={CARD_TABLE_CLASS}>
                  <DataTable className="w-max min-w-0 table-auto">
                    <colgroup>
                      <col className="w-[28px]" />
                      <col className="w-[36px]" />
                      <col className="w-auto" />
                      {showStatementTableMetadata ? <col className="w-[150px]" /> : null}
                      {showStatementTableMetadata ? <col className="w-[150px]" /> : null}
                      {showStatementScanRows ? <col className="w-[140px]" /> : null}
                      <col className="w-[140px]" />
                      {showReviewMessageColumn ? <col className="w-[180px]" /> : null}
                      {showStatementRowsAffected ? <col className="w-[150px]" /> : null}
                      <col className="w-[150px]" />
                      {showStatementRollback ? <col className="w-[210px]" /> : null}
                      <col className="w-[90px]" />
                      {showErrorMessageColumn ? <col className="w-[220px]" /> : null}
                      {/* The plan status badge sits on the same line as the mode dropdown and Execute, so the column is wider. */}
                      <col className={ticket.ticket_type !== 'ddl' ? 'w-[120px]' : executionPlan.length > 0 ? 'w-[400px]' : 'w-[260px]'} />
                    </colgroup>
                    <DataTableHead>
                      <tr>
                        {/* Expand or collapse every statement: the same control as each row's, in the same column. */}
                        <DataTableHeaderCell className="py-0 pl-2 pr-1" aria-label={expandableStatementKeys.length > 0 ? undefined : t('tickets.detail.expandSQL')}>
                          {expandableStatementKeys.length > 0 ? (
                            <button
                              type="button"
                              onClick={toggleAllStatementSQLs}
                              className="inline-flex h-6 w-5 shrink-0 items-center justify-center rounded-md text-primary transition hover:bg-panel-soft focus:outline-none focus:ring-2 focus:ring-primary/20"
                              aria-expanded={allStatementSQLsExpanded}
                              aria-label={allStatementSQLsExpanded ? t('tickets.detail.collapseAllSQL') : t('tickets.detail.showAllSQL')}
                              title={allStatementSQLsExpanded ? t('tickets.detail.collapseAllSQL') : t('tickets.detail.showAllSQL')}
                            >
                              {allStatementSQLsExpanded ? <Minus className="h-3.5 w-3.5" /> : <Plus className="h-3.5 w-3.5" />}
                            </button>
                          ) : null}
                        </DataTableHeaderCell>
                        <DataTableHeaderCell className="pl-1 pr-2">ID</DataTableHeaderCell>
                        <DataTableHeaderCell className="pl-1 pr-2">SQL</DataTableHeaderCell>
                        {showStatementTableMetadata ? <DataTableHeaderCell>{t('tickets.detail.columns.tableRows')}</DataTableHeaderCell> : null}
                        {showStatementTableMetadata ? <DataTableHeaderCell>{t('tickets.detail.columns.tableSize')}</DataTableHeaderCell> : null}
                        {showStatementScanRows ? <DataTableHeaderCell>{t('tickets.detail.columns.scanRows')}</DataTableHeaderCell> : null}
                        <DataTableHeaderCell>{t('tickets.detail.columns.reviewStatus')}</DataTableHeaderCell>
                        {showReviewMessageColumn ? <DataTableHeaderCell>{t('tickets.detail.columns.reviewMessage')}</DataTableHeaderCell> : null}
                        {showStatementRowsAffected ? <DataTableHeaderCell>{t('tickets.detail.columns.rowsAffected')}</DataTableHeaderCell> : null}
                        <DataTableHeaderCell>{t('tickets.detail.columns.executionStatus')}</DataTableHeaderCell>
                        {showStatementRollback ? <DataTableHeaderCell>{t('tickets.detail.columns.rollback')}</DataTableHeaderCell> : null}
                        <DataTableHeaderCell>{t('tickets.detail.columns.duration')}</DataTableHeaderCell>
                        {showErrorMessageColumn ? <DataTableHeaderCell>{t('tickets.detail.columns.errorMessage')}</DataTableHeaderCell> : null}
                        <DataTableHeaderCell>{t('tickets.detail.columns.action')}</DataTableHeaderCell>
                      </tr>
                    </DataTableHead>
                    <DataTableBody>
                      {displayStatementResults.map((row) => {
                        const rowKey = statementResultKey(row)
                        const rowExpanded = expandedStatementSQLs.has(rowKey)
                        const rowExpandable = isExpandableSql(row.sql)
                        const rowActionBusy = actingExecutionID === row.executionID
                        const rowOnlineDDLRun = (detail.online_ddl_runs ?? []).find((run) => run.execution_id === row.executionID)
                        const rowExecution = detail.executions.find((execution) => execution.id === row.executionID)
                        const rowPlan = executionPlan.find((item) => item.execution_id === row.executionID)
                        const rowCanExecute = Boolean(canExecute && !isFullTicketExecutionRunMode(ticket.execution_run_mode) && !isWholeTicketDMLExecutionMode(ticket.dml_execution_mode) && ticket.ticket_type === 'dml' && ticket.status !== 'completed' && ticket.status !== 'failed' && row.executionID && row.executionStatus === 'pending')
                        const rowCanStop = Boolean(canStop && !rowOnlineDDLRun && row.executionID && row.executionStatus === 'running')
                        const rowLockWaitRetryCount = rowExecution?.lock_wait_retry_count ?? 0
                        // A statement stopped by a failed dry-run was never sent to the database: it can be retried,
                        // and its plan opens again so another mode can be chosen first.
                        const rowDryRunFailed = Boolean(rowExecution && rowExecution.status === 'failed' && rowExecution.interruption_reason === 'dry_run_failed')
                        const statementByStatement = ticket.execution_run_mode === 'manual_statement' && (ticket.status === 'executing' || ticket.status === 'failed')
                        const rowPlanEditable = Boolean(rowPlan && rowExecution && (
                          ticket.status === 'pending_execution' ||
                          (statementByStatement && (rowExecution.status === 'pending' || rowDryRunFailed)) ||
                          (planBatchRunning && ticket.status === 'failed' && rowDryRunFailed)))
                        const rowCanRetryStatement = rowDryRunFailed && canRetryStatement
                        const rowCanRetryLockWait = Boolean(canRetryLockWait && rowExecution && rowExecution.status === 'failed' && rowExecution.interruption_reason === 'lock_wait_timeout' && rowLockWaitRetryCount < lockWaitMaxRetries)
                        return (
                          <DataTableRow
                            key={rowKey}
                            className={cn(
                              'transition-colors duration-500',
                              row.executionStatus === 'running' ? 'bg-blue-50/35 hover:bg-blue-50/60' : '',
                            )}
                          >
                            <DataTableCell className="pl-2 pr-1 align-middle">
                              {rowExpandable ? (
                                <button
                                  type="button"
                                  onClick={() => setStatementSQLExpanded(rowKey, !rowExpanded)}
                                  className="inline-flex h-6 w-5 shrink-0 items-center justify-center rounded-md text-primary transition hover:bg-panel-soft focus:outline-none focus:ring-2 focus:ring-primary/20"
                                  aria-expanded={rowExpanded}
                                  aria-label={t(rowExpanded ? 'tickets.detail.collapseSQL' : 'tickets.detail.showSQL', { number: row.seq })}
                                >
                                  {rowExpanded ? <Minus className="h-3.5 w-3.5" /> : <Plus className="h-3.5 w-3.5" />}
                                </button>
                              ) : null}
                            </DataTableCell>
                            <DataTableCell className="pl-1 pr-2 align-middle leading-6">
                              {row.seq}
                            </DataTableCell>
                            <DataTableCell className="w-fit max-w-[600px] min-w-0 overflow-hidden pl-1 pr-2 align-middle">
                              {/* The minimum width is the SQL's length on one line (in the monospace font, capped at the
                                  column's maximum). The SQL is formatted over several short lines, so without it the
                                  column shrinks to the longest of them when expanded and every column to its right
                                  jumps left. */}
                              <div
                                className="inline-block w-fit max-w-[590px] overflow-hidden align-middle font-mono text-[12px]"
                                style={{ minWidth: `min(${row.sql.replace(/\s+/g, ' ').trim().length}ch, 590px)` }}
                              >
                                <ExpandableSql
                                  value={row.sql}
                                  expanded={rowExpanded}
                                  onExpandedChange={(expanded) => setStatementSQLExpanded(rowKey, expanded)}
                                  showToggle={false}
                                  expandedMaxHeight={false}
                                />
                              </div>
                            </DataTableCell>
                            {showStatementTableMetadata ? (
                              <DataTableCell className="break-words whitespace-pre-line align-middle leading-6 tabular-nums">{formatReviewTableRows(row.tables)}</DataTableCell>
                            ) : null}
                            {showStatementTableMetadata ? (
                              <DataTableCell className="break-words whitespace-pre-line align-middle leading-6">{formatReviewTableSizes(row.tables)}</DataTableCell>
                            ) : null}
                            {showStatementScanRows ? (
                              <DataTableCell className="break-words align-middle leading-6">{formatReviewRows(row.scanRows)}</DataTableCell>
                            ) : null}
                            <DataTableCell className="break-words align-middle leading-6">
                              {row.reviewStatus ? (
                                <span className={`inline-flex rounded-full px-2 py-1 text-[11px] font-medium ${reviewStatusClass(row.reviewStatus)}`}>
                                  {row.reviewStatus === 'pass' || row.reviewStatus === 'warn' || row.reviewStatus === 'error'
                                    ? t(`tickets.detail.reviewStatuses.${row.reviewStatus}`)
                                    : row.reviewStatus}
                                </span>
                              ) : '—'}
                            </DataTableCell>
                            {showReviewMessageColumn ? (
                              <DataTableCell className="break-words align-middle leading-6"><ReviewMessages value={row.reviewMessage} issues={row.reviewIssues} /></DataTableCell>
                            ) : null}
                            {showStatementRowsAffected ? (
                              <DataTableCell className="break-words align-middle leading-6">{row.rowsAffected ?? '—'}</DataTableCell>
                            ) : null}
                            <DataTableCell className="break-words align-middle leading-6"><StatementExecutionBadge status={row.executionStatus} /></DataTableCell>
                            {showStatementRollback ? (
                              <DataTableCell className="align-middle leading-6">
                                <RollbackStatusCell rollback={row.rollback} />
                              </DataTableCell>
                            ) : null}
                            <DataTableCell className="break-words align-middle leading-6">
                              <span className="inline-flex items-center whitespace-nowrap">
                                {row.duration ?? '—'}
                                {row.warmup ? <ExecutionWarmupInfo warmup={row.warmup} durationMs={row.durationMs} /> : null}
                              </span>
                            </DataTableCell>
                            {showErrorMessageColumn ? (
                              <DataTableCell className="align-middle leading-6 text-muted">
                                {row.errorMessage ? <ClampedText text={row.errorMessage} label={t('tickets.detail.columns.errorMessage')} className="w-[196px]" /> : '—'}
                              </DataTableCell>
                            ) : null}
                            <DataTableCell className="align-middle">
                              {rowCanRetryLockWait && rowExecution ? (
                                <button
                                  type="button"
                                  onClick={() => void runNativeDDLWithPrecheck(rowExecution.id, () => retryTicketStatementLockWait(ticket.ticket_no, rowExecution.id))}
                                  disabled={rowActionBusy}
                                  className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-border bg-panel px-2.5 text-[12px] font-medium text-ink transition hover:bg-panel-soft disabled:cursor-not-allowed disabled:opacity-60"
                                >
                                  {rowActionBusy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RotateCcw className="h-3.5 w-3.5" />}
                                  {t('tickets.detailActions.retryLockWait', { count: rowLockWaitRetryCount, max: lockWaitMaxRetries })}
                                </button>
                              ) : ticket.ticket_type === 'ddl' && rowExecution && (!isFullTicketExecutionRunMode(ticket.execution_run_mode) || planBatchRunning) ? (
                                <div className="flex items-center gap-2">
                                <OnlineDDLExecutionPanel
                                  ticketRef={ticket.ticket_no}
                                  execution={rowExecution}
                                  run={rowOnlineDDLRun}
                                  plan={rowPlan}
                                  planLocked={planBatchRunning && !rowPlanEditable}
                                  onPlanSave={rowPlan && rowPlanEditable ? (mode, parameters, preset) => savePlanItem(rowExecution.id, rowPlan.version, mode, parameters, preset) : undefined}
                                  modes={onlineDDLModes}
                                  onlineDDLEligible={detail.online_ddl_eligible_execution_ids?.includes(rowExecution.id) ?? true}
                                  canExecute={canExecute || (rowPlanEditable && canRetryStatement)}
                                  canStop={canStop}
                                  busy={rowActionBusy}
                                  onRunChange={updateOnlineDDLRun}
                                  onExecute={(mode, parameters) => mode === 'native'
                                    ? runNativeDDLWithPrecheck(rowExecution.id, () => executeTicketStatement(ticket.ticket_no, rowExecution.id, mode, parameters))
                                    : runStatementAction(rowExecution.id, () => executeTicketStatement(ticket.ticket_no, rowExecution.id, mode, parameters))}
                                />
                                {rowCanRetryStatement ? (
                                  <button
                                    type="button"
                                    onClick={() => void runStatementAction(rowExecution.id, () => retryTicketStatement(ticket.ticket_no, rowExecution.id))}
                                    disabled={rowActionBusy}
                                    title={t('tickets.detailActions.retryStatementHint')}
                                    className="inline-flex h-8 shrink-0 items-center gap-1.5 rounded-lg bg-brand px-2.5 text-[12px] font-medium text-brand-fg transition hover:bg-brand/90 disabled:cursor-not-allowed disabled:opacity-50"
                                  >
                                    {rowActionBusy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RotateCcw className="h-3.5 w-3.5" />}
                                    {t('tickets.detailActions.retryStatement')}
                                  </button>
                                ) : null}
                                </div>
                              ) : rowCanExecute && row.executionID ? (
                                <button
                                  type="button"
                                  onClick={() => void runStatementAction(row.executionID!, () => executeTicketStatement(ticket.ticket_no, row.executionID!))}
                                  disabled={rowActionBusy}
                                  className="inline-flex h-8 shrink-0 items-center gap-1.5 rounded-lg bg-brand px-2.5 text-[12px] font-medium text-brand-fg transition hover:bg-brand/90 disabled:cursor-not-allowed disabled:opacity-50"
                                >
                                  {rowActionBusy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Play className="h-3.5 w-3.5" />}
                                  {t('tickets.detailActions.execute')}
                                </button>
                              ) : rowCanStop && row.executionID ? (
                                <button
                                  type="button"
                                  onClick={() => void runStatementAction(row.executionID!, () => stopTicketStatement(ticket.ticket_no, row.executionID!))}
                                  disabled={rowActionBusy}
                                  className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-rose-200 bg-rose-50 px-2.5 text-[12px] font-medium text-rose-700 transition hover:bg-rose-100 disabled:cursor-not-allowed disabled:opacity-60 dark:border-rose-900 dark:bg-rose-950/50 dark:text-rose-300 dark:hover:bg-rose-950/70"
                                >
                                  {rowActionBusy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Square className="h-3.5 w-3.5" />}
                                  {t('tickets.detailActions.stop')}
                                </button>
                              ) : (
                                <span className="text-muted">—</span>
                              )}
                            </DataTableCell>
                          </DataTableRow>
                        )
                      })}
                    </DataTableBody>
                  </DataTable>
                </div>
              </DetailCard>
            )}

            <section className="overflow-hidden rounded-xl border border-border bg-panel shadow-soft">
              <button
                type="button"
                onClick={() => setOtherDetailsOpen((current) => !current)}
                className="flex min-h-11 w-full items-center justify-between gap-3 px-4 py-2.5 text-left hover:bg-panel-soft/60"
                aria-expanded={otherDetailsOpen}
              >
                <span className="text-[13px] font-semibold text-ink">{t('tickets.detail.otherDetails')}</span>
                <ChevronDown className={`h-4 w-4 text-muted transition-transform ${otherDetailsOpen ? 'rotate-180' : ''}`} />
              </button>
              {otherDetailsOpen ? (
                <div>
                  {executionRuntimeRows.length > 0 ? (
                    <div className="border-t border-border">
                      <p className="border-b border-border bg-panel-soft px-4 py-2 text-[12px] font-medium text-ink">{t('tickets.detail.statementRuntime')}</p>
                      <DetailTable
                        flush
                        headers={['ID', t('tickets.detail.runtime.sentToDB'), t('tickets.detail.runtime.dbProcess'), t('tickets.detail.runtime.outcome'), t('tickets.detail.runtime.reason')]}
                        rows={executionRuntimeRows.map((row) => [
                          row.seq,
                          row.sentToDBAt ? formatDateTime(row.sentToDBAt, true) : '—',
                          formatExecutionRuntimeProcess(row),
                          row.outcomeConfidence || '—',
                          row.interruptionReason || '—',
                        ])}
                      />
                    </div>
                  ) : null}
                  <div className="border-t border-border">
                    <p className="border-b border-border bg-panel-soft px-4 py-2 text-[12px] font-medium text-ink">{t('tickets.detail.activityLog')}</p>
                    <DetailTable
                      flush
                      headers={[t('tickets.detail.activity.action'), t('tickets.detail.activity.actor'), t('tickets.detail.activity.timestamp'), t('tickets.detail.activity.detail')]}
                      rows={detail.activity_logs.map((log) => [
                        formatActivityAction(log.action_type),
                        log.actor_name?.trim() ? log.actor_name : log.actor_id ? String(log.actor_id) : t('tickets.detail.system'),
                        formatDateTime(log.created_at, true),
                        formatActivityDetail(log),
                      ])}
                    />
                  </div>
                </div>
              ) : null}
            </section>

            {canViewWorkflowTrace && detail.workflow_resolution_trace ? (
              <section className="rounded-xl border border-border bg-panel px-4 py-3 shadow-soft">
                <button
                  type="button"
                  onClick={() => setDebugTraceOpen((current) => !current)}
                  className="inline-flex items-center gap-1.5 text-left"
                  aria-expanded={debugTraceOpen}
                >
                  <span className="text-[12px] font-medium text-muted">{t('tickets.detail.debugTrace')}</span>
                  <ChevronDown className={`h-4 w-4 text-muted transition-transform ${debugTraceOpen ? 'rotate-180' : ''}`} />
                </button>
                {debugTraceOpen ? (
                  <DebugWorkflowResolutionTrace
                    trace={detail.workflow_resolution_trace}
                    participants={detail.workflow_participants}
                    ticket={ticket}
                  />
                ) : null}
              </section>
            ) : null}
          </div>
        </div>
      )}

      <ConfirmDialog
        open={rollbackPreviewOpen}
        title={t('tickets.detailActions.rollbackDialog.title')}
        panelClassName="max-w-5xl"
        description={(
          <div className="grid max-h-[70vh] gap-3 overflow-y-auto pr-1">
            <p className="text-[12px] leading-5 text-muted">
              {t('tickets.detailActions.rollbackDialog.description')}
            </p>
            {rollbackPreviewItems.length > 0 ? (
              <p className={cn('text-[12px] leading-5', rollbackSelectionTooLarge ? 'font-semibold text-danger' : 'text-muted')}>
                {t(rollbackSelectionTooLarge ? 'tickets.detailActions.rollbackDialog.tooLarge' : 'tickets.detailActions.rollbackDialog.selected', {
                  count: selectedRollbackIDs.size, total: rollbackPreviewItems.length, size: formatByteSize(rollbackSelectedBytes), max: formatByteSize(rollbackTicketMaxBytes),
                })}
              </p>
            ) : null}
            {rollbackPreviewItems.length === 0 ? (
              <div className="rounded-lg border border-border bg-panel-soft px-3 py-4 text-[12px] text-muted">
                {t('tickets.detailActions.rollbackDialog.empty')}
              </div>
            ) : (
              <div className="grid gap-3">
                {rollbackPreviewItems.map((item) => {
                  const selected = selectedRollbackIDs.has(item.rollback.id)
                  return (
                    <div key={item.rollback.id} className="grid gap-2 rounded-lg border border-border bg-panel p-3 text-left">
                      <label className="flex cursor-pointer items-center gap-2 text-[12px] font-medium text-ink">
                        <input
                          type="checkbox"
                          checked={selected}
                          onChange={(event) => {
                            setSelectedRollbackIDs((current) => {
                              const next = new Set(current)
                              if (event.target.checked) {
                                next.add(item.rollback.id)
                              } else {
                                next.delete(item.rollback.id)
                              }
                              return next
                            })
                          }}
                        />
                        {t('tickets.detailActions.rollbackDialog.statement', { number: item.rollback.seq })}
                        <span className="font-normal text-muted">{t('tickets.detailActions.rollbackDialog.size', { count: item.rollback.statement_count ?? 0, statements: formatNumber(item.rollback.statement_count ?? 0), size: formatByteSize(item.rollback.rollback_sql_bytes ?? 0) })}</span>
                      </label>
                      <div className="grid gap-2 lg:grid-cols-2">
                        <div>
                          <p className="mb-1 text-[11px] font-medium text-muted">{t('tickets.detailActions.rollbackDialog.originalSQL')}</p>
                          <pre className="max-h-40 overflow-auto rounded-lg border border-border bg-panel-soft p-2 font-mono text-[11px] leading-5 text-ink">{item.original_sql || '—'}</pre>
                        </div>
                        <div>
                          <p className="mb-1 text-[11px] font-medium text-muted">{t('tickets.detailActions.rollbackDialog.rollbackSQL')}</p>
                          {rollbackSQLByID[item.rollback.id]?.data ? (
                            <>
                              <pre className="max-h-40 overflow-auto rounded-lg border border-border bg-panel-soft p-2 font-mono text-[11px] leading-5 text-ink">{rollbackSQLByID[item.rollback.id]?.data?.rollback_sql}</pre>
                              {rollbackSQLByID[item.rollback.id]?.data?.truncated ? (
                                <p className="mt-1 text-[11px] text-muted">{t('tickets.detailActions.rollbackDialog.truncated', { size: formatByteSize(rollbackSQLByID[item.rollback.id]?.data?.total_bytes ?? 0) })}</p>
                              ) : null}
                            </>
                          ) : (
                            <div className="grid gap-1">
                              <button type="button" disabled={rollbackSQLByID[item.rollback.id]?.loading} onClick={() => void loadRollbackSQL(item.rollback.id)} className="inline-flex h-8 w-fit items-center gap-1.5 rounded-lg border border-border bg-panel-soft px-3 text-[12px] font-medium text-ink transition hover:bg-page disabled:opacity-60">
                                {rollbackSQLByID[item.rollback.id]?.loading ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : null}
                                {t('tickets.detailActions.rollbackDialog.showSQL')}
                              </button>
                              {rollbackSQLByID[item.rollback.id]?.error ? <p className="text-[11px] text-danger">{rollbackSQLByID[item.rollback.id]?.error}</p> : null}
                            </div>
                          )}
                        </div>
                      </div>
                    </div>
                  )
                })}
              </div>
            )}
          </div>
        )}
        confirmLabel={t('tickets.detailActions.rollbackDialog.create')}
        loading={rollbackCreateLoading}
        confirmDisabled={rollbackPreviewItems.length === 0 || selectedRollbackIDs.size === 0 || rollbackSelectionTooLarge}
        onCancel={() => {
          if (!rollbackCreateLoading) {
            setRollbackPreviewOpen(false)
          }
        }}
        onConfirm={() => {
          void runRollbackAction()
        }}
      />

      <ConfirmDialog
        open={statementPrecheck !== null}
        title={statementPrecheck?.result?.status === 'clear' ? t('tickets.ddlPrecheck.confirmTitleClear') : t('tickets.ddlPrecheck.confirmTitle')}
        description={
          <div className="space-y-3">
            <DDLPrecheckSummary loading={false} result={statementPrecheck?.result ?? null} requestError={statementPrecheck?.error ?? ''} />
            {ticket && statementPrecheck ? <DDLStatsWarmupPanel ticketNo={ticket.ticket_no} executionID={statementPrecheck.executionID} /> : null}
          </div>
        }
        confirmLabel={statementPrecheck?.result?.status === 'clear' ? t('tickets.ddlPrecheck.proceedClear') : t('tickets.ddlPrecheck.proceed')}
        tone={statementPrecheck?.result?.status === 'clear' ? 'default' : 'danger'}
        panelClassName="max-w-2xl"
        onCancel={() => setStatementPrecheck(null)}
        onConfirm={() => {
          if (!statementPrecheck) return
          const { executionID, action } = statementPrecheck
          setStatementPrecheck(null)
          void runStatementAction(executionID, action)
        }}
      />

      <ConfirmDialog
        open={confirmAction !== null}
        title={
          confirmAction === 'withdraw'
            ? t('tickets.detailActions.confirm.withdrawTitle')
            : confirmAction === 'execute'
                ? t('tickets.detailActions.confirm.executeTitle')
                : ticket?.ticket_type === 'query_access'
                  ? t('tickets.detailActions.confirm.revokeQueryTitle')
                  : t('tickets.detailActions.confirm.revokeSensitiveTitle')
        }
        description={
          confirmAction === 'withdraw'
            ? t('tickets.detailActions.confirm.withdrawDescription')
            : confirmAction === 'execute'
              ? (
                  <div className="space-y-3">
                    <p>
                      {ticket?.ticket_type === 'dml'
                        ? t('tickets.detailActions.confirm.executeDML')
                        : t('tickets.detailActions.confirm.executeOther')}
                    </p>
                    {ticket?.ticket_type === 'ddl' ? (
                      <DDLPrecheckSummary loading={executePrecheck.loading} result={executePrecheck.result} requestError={executePrecheck.error} />
                    ) : null}
                    {ticket?.ticket_type === 'ddl' ? <DDLStatsWarmupPanel ticketNo={ticket.ticket_no} /> : null}
                    {ticket?.ticket_type === 'dml' ? (
                      <div className="space-y-2">
                        <p className="text-[12px] font-medium text-muted">{t('tickets.detailActions.confirm.dmlMode')}</p>
                        <div className="grid grid-cols-2 gap-2">
                          <button
                            type="button"
                            onClick={() => setExecuteMode('per_statement')}
                            className={cn(
                              'inline-flex h-9 items-center justify-center rounded-lg border px-3 text-[12px] font-medium transition',
                              executeMode === 'per_statement'
                                ? 'border-accent bg-accent/10 text-accent'
                                : 'border-border bg-panel text-ink hover:bg-panel-soft',
                            )}
                          >
                            {t('tickets.detailActions.confirm.perStatement')}
                          </button>
                          <button
                            type="button"
                            onClick={() => setExecuteMode('whole_ticket')}
                            className={cn(
                              'inline-flex h-9 items-center justify-center rounded-lg border px-3 text-[12px] font-medium transition',
                              executeMode === 'whole_ticket'
                                ? 'border-accent bg-accent/10 text-accent'
                                : 'border-border bg-panel text-ink hover:bg-panel-soft',
                            )}
                          >
                            {t('tickets.detailActions.confirm.wholeTicket')}
                          </button>
                        </div>
                        <p className="text-[12px] text-muted">
                          {t('tickets.detailActions.confirm.modeHelp')}
                        </p>
                      </div>
                    ) : null}
                  </div>
                )
              : ticket?.ticket_type === 'query_access'
                ? t('tickets.detailActions.confirm.revokeQueryDescription')
                : t('tickets.detailActions.confirm.revokeSensitiveDescription')
        }
        confirmLabel={
          confirmAction === 'withdraw'
            ? t('tickets.detailActions.confirm.withdraw')
            : confirmAction === 'execute'
                ? ticket?.ticket_type === 'ddl' && !executePrecheck.loading && (executePrecheck.error || (executePrecheck.result && executePrecheck.result.status !== 'clear'))
                  ? t('tickets.ddlPrecheck.proceed')
                  : t('tickets.detailActions.executeTicket')
                : t('tickets.detailActions.confirm.revoke')
        }
        loading={confirmAction !== null && acting === confirmAction}
        panelClassName={confirmAction === 'execute' && ticket?.ticket_type === 'ddl' ? 'max-w-2xl' : undefined}
        onCancel={() => setConfirmAction(null)}
        onConfirm={() => {
          if (!ticket) return
          if (confirmAction === 'withdraw') {
            void runAction('withdraw', () => withdrawTicket(ticket.ticket_no, comment.trim())).finally(() => setConfirmAction(null))
          }
          if (confirmAction === 'execute') {
            void runAction('execute', () => executeTicket(ticket.ticket_no, reason, ticket.ticket_type === 'dml' ? executeMode : undefined)).finally(() => setConfirmAction(null))
          }
          if (confirmAction === 'revoke') {
            void runAction('revoke', () => revokeTicket(ticket.ticket_no)).finally(() => setConfirmAction(null))
          }
        }}
      />
    </div>
  )
}

function ScopeRow({ scope, ticket }: { scope: TicketScope; ticket: Ticket }) {
  if ((ticket.ticket_type === 'sql_export' || ticket.ticket_type === 'sensitive_query_access') && scope.is_sensitive) {
    return (
      <div className="rounded-lg border border-border bg-panel-soft px-3 py-2 text-[12px] text-ink">
        <div className="flex flex-wrap items-center gap-2.5">
          <span className="font-mono text-[12px] text-ink">{scope.column_name}</span>
          <span className="rounded-full border border-rose-200 bg-rose-50 px-2 py-0.5 text-[10px] font-semibold text-rose-700 dark:border-rose-900 dark:bg-rose-950/50 dark:text-rose-300">{i18n.t('tickets.detail.sensitiveColumn')}</span>
        </div>
      </div>
    )
  }

  const scopeConnectionLabel = scope.connection_id === ticket.db_connection_id && ticket.db_connection_name
    ? connectionLabel(ticket.db_connection_name, ticket.db_connection_deleted_at)
    : `${i18n.t('tickets.detail.scope.connection')} #${scope.connection_id}`
  const scopeParts = [
    { label: i18n.t('tickets.detail.scope.connection'), value: scopeConnectionLabel },
    { label: i18n.t('tickets.detail.scope.database'), value: scope.database_name || '—' },
    ...(scope.schema_name ? [{ label: i18n.t('tickets.detail.scope.schema'), value: scope.schema_name }] : []),
    { label: i18n.t('tickets.detail.scope.table'), value: scope.table_name || '—' },
    { label: i18n.t('tickets.detail.scope.column'), value: scope.column_name },
  ]

  return (
    <div className="rounded-lg border border-border bg-panel-soft px-3 py-2 text-[12px] text-ink">
      <div className="flex flex-wrap items-center gap-2.5">
        {scopeParts.map((part) => (
          <span key={part.label} className="inline-flex items-center gap-1.5">
            <span className="text-[10px] font-semibold text-muted">{part.label}</span>
            <span className="font-mono text-[12px] text-ink">{part.value}</span>
          </span>
        ))}
        {scope.is_sensitive ? (
          <span className="rounded-full border border-rose-200 bg-rose-50 px-2 py-0.5 text-[10px] font-semibold text-rose-700 dark:border-rose-900 dark:bg-rose-950/50 dark:text-rose-300">{i18n.t('tickets.detail.sensitiveColumn')}</span>
        ) : null}
        <span className="rounded-full border border-border bg-panel px-2 py-0.5 text-[10px] font-semibold uppercase tracking-[0.08em] text-muted">
          {scope.source_kind}
        </span>
      </div>
    </div>
  )
}
