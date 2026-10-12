import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import CodeMirror from '@uiw/react-codemirror'
import { oneDark } from '@codemirror/theme-one-dark'
import { MySQL, PostgreSQL, sql } from '@codemirror/lang-sql'
import { CheckCircle2, FileText, Loader2, Minus, Plus, ScrollText, Trash2, Wand2, XCircle } from 'lucide-react'
import { Link, useLocation, useNavigate, useSearchParams } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { format as formatSQL } from 'sql-formatter'
import { ApiError } from '@/shared/api/client'
import { i18n } from '@/shared/i18n/i18n'
import { formatNumber } from '@/shared/lib/format'
import { DataTable, DataTableBody, DataTableCell, DataTableHead, DataTableHeaderCell, DataTableRow } from '@/shared/ui/DataTable'
import { DropdownSelect } from '@/shared/ui/DropdownSelect'
import { ExpandableSql, isExpandableSql } from '@/shared/ui/ExpandableSql'
import { ReviewMessages } from '@/shared/ui/ReviewMessages'
import { useTheme } from '@/shared/theme/ThemeContext'
import type { DBConnection } from '@/shared/types/dbConnection'
import type { MetadataResponse } from '@/shared/types/sqlEditor'
import type { TicketReviewResult, TicketType } from '@/shared/types/ticket'
import { listMetadata } from '@/modules/sql-editor/api'
import { createTicket, listConnections, listTicketDatabases, reviewTicketSQL } from '@/modules/tickets/api'
import { groupConnectionOptions } from '@/modules/tickets/connectionOptions'

const MYSQL_TICKET_EDITOR_EXTENSIONS = [sql({ dialect: MySQL })]
const POSTGRES_TICKET_EDITOR_EXTENSIONS = [sql({ dialect: PostgreSQL })]
const GENERIC_SQL_TICKET_EDITOR_EXTENSIONS = [sql()]
const REDIS_TICKET_EDITOR_EXTENSIONS: never[] = []
const TICKET_EDITOR_BASIC_SETUP = {
  lineNumbers: true,
  foldGutter: false,
  highlightActiveLine: true,
}

function ticketEditorExtensions(ticketType: TicketType, connection?: DBConnection | null) {
  if (ticketType === 'redis_command') {
    return REDIS_TICKET_EDITOR_EXTENSIONS
  }
  if (connection?.db_type === 'mysql') {
    return MYSQL_TICKET_EDITOR_EXTENSIONS
  }
  if (connection?.db_type === 'postgres') {
    return POSTGRES_TICKET_EDITOR_EXTENSIONS
  }
  return GENERIC_SQL_TICKET_EDITOR_EXTENSIONS
}

type QueryAccessTableOption = {
  key: string
  label: string
  databaseName: string
  tableName: string
}

type QueryAccessRuleDraft = {
  id: string
  connectionId: string
  databasePattern: string
  tablePattern: string
}

type ReapplyTicketState = {
  reapplyTicket?: {
    title?: string
    description?: string | null
    ticketType?: TicketType
    dbConnectionId?: number | null
    databaseName?: string | null
    sqlContent?: string
  }
}

function getReapplyTicketState(value: unknown): ReapplyTicketState['reapplyTicket'] | null {
  if (!value || typeof value !== 'object' || Array.isArray(value)) {
    return null
  }
  const draft = (value as ReapplyTicketState).reapplyTicket
  if (!draft || typeof draft !== 'object' || Array.isArray(draft)) {
    return null
  }
  return draft
}
const MAX_QUERY_ACCESS_DURATION_MINUTES = 3 * 365 * 24 * 60

function createQueryAccessRuleDraft(overrides: Partial<QueryAccessRuleDraft> = {}): QueryAccessRuleDraft {
  return {
    id: `rule-${Date.now()}-${Math.random().toString(16).slice(2)}`,
    connectionId: '',
    databasePattern: '*',
    tablePattern: '*',
    ...overrides,
  }
}

function parseTicketType(value: string | null): TicketType | null {
  switch (value) {
    case 'ddl':
    case 'dml':
    case 'redis_command':
    case 'sql_export':
    case 'sensitive_query_access':
    case 'query_access':
      return value
    default:
      return null
  }
}

function normalizeTableOptions(response: MetadataResponse, databaseName: string) {
  return response.items
    .filter((item) => item.kind === 'table')
    .map((item) => {
      const schemaLabel = item.schema && item.schema !== databaseName ? `${item.schema}.` : ''
      return {
        key: `${item.schema ?? ''}:${item.name}`,
        label: `${schemaLabel}${item.name}`,
        databaseName,
        tableName: item.name,
      } satisfies QueryAccessTableOption
    })
}

function ReviewResultColumnGroup() {
  return (
    <colgroup>
      <col className="w-9" />
      <col className="w-12" />
      <col className="w-[360px]" />
      <col className="w-28" />
      <col className="w-24" />
      <col className="w-20" />
      <col className="w-20" />
      <col className="w-28" />
      <col className="w-24" />
      <col className="w-48" />
    </colgroup>
  )
}

function ReviewSummaryColumnGroup({ showScanRows }: { showScanRows: boolean }) {
  return (
    <colgroup>
      <col className="w-9" />
      <col className="w-12" />
      <col className="w-[360px]" />
      <col className="w-28" />
      <col className="w-28" />
      {showScanRows ? <col className="w-28" /> : null}
      <col className="w-24" />
      <col className="w-56" />
    </colgroup>
  )
}

type ReviewSummaryRow = {
  seq: number
  sqlStmt: string
  status: string
  messages: string[]
  tables: ReviewSummaryTable[]
  scanRows: number | null
}

type ReviewSummaryTable = {
  key: string
  label: string
  rowCount: number | null
  dataSizeBytes: number | null
}

function reviewResultKey(section: string, result: TicketReviewResult, index: number) {
  return `${section}-${result.seq}-${index}`
}

function buildReviewSummaryRows(results: TicketReviewResult[]): ReviewSummaryRow[] {
  const rows = new Map<number, ReviewSummaryRow>()
  results.forEach((result) => {
    const current = rows.get(result.seq)
    const next: ReviewSummaryRow = current ?? {
      seq: result.seq,
      sqlStmt: result.sql_stmt,
      status: 'pass',
      messages: [],
      tables: [],
      scanRows: null,
    }

    if (!next.sqlStmt && result.sql_stmt) {
      next.sqlStmt = result.sql_stmt
    }
    if (Array.isArray(result.tables)) {
      result.tables.forEach((table) => {
        const label = reviewTableLabel(table)
        const key = `${table.database_name ?? ''}:${table.schema_name ?? ''}:${table.table_name}`
        if (next.tables.some((item) => item.key === key)) {
          return
        }
        next.tables.push({
          key,
          label,
          rowCount: typeof table.row_count === 'number' ? table.row_count : null,
          dataSizeBytes: typeof table.data_size_bytes === 'number' ? table.data_size_bytes : null,
        })
      })
    }
    if (typeof result.scan_rows === 'number') {
      next.scanRows = Math.max(next.scanRows ?? 0, result.scan_rows)
    }
    if (result.status !== 'pass') {
      if (result.status === 'error') {
        next.status = 'error'
      } else if (next.status !== 'error') {
        next.status = result.status || 'warn'
      }
      splitReviewMessages(result.message).forEach((message) => {
        next.messages.push(message)
      })
    }
    rows.set(result.seq, next)
  })
  return Array.from(rows.values()).sort((left, right) => left.seq - right.seq)
}

function splitReviewMessages(message?: string | null) {
  return (message ?? '')
    .split(/\n|;\s+/)
    .map((item) => item.trim())
    .filter(Boolean)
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

function formatReviewTableRows(tables: ReviewSummaryTable[]) {
  if (tables.length === 0) {
    return '—'
  }
  if (tables.length === 1) {
    return formatReviewRows(tables[0].rowCount)
  }
  return tables.map((table) => `${table.label}: ${formatReviewRows(table.rowCount)}`).join('\n')
}

function formatReviewTableSizes(tables: ReviewSummaryTable[]) {
  if (tables.length === 0) {
    return '—'
  }
  if (tables.length === 1) {
    return formatReviewBytes(tables[0].dataSizeBytes)
  }
  return tables.map((table) => `${table.label}: ${formatReviewBytes(table.dataSizeBytes)}`).join('\n')
}

function reviewSummaryStatusClass(status: string) {
  if (status === 'pass') {
    return 'bg-emerald-50 text-emerald-700 dark:bg-emerald-950/50 dark:text-emerald-300'
  }
  if (status === 'warn') {
    return 'bg-amber-50 text-amber-700 dark:bg-amber-950/50 dark:text-amber-300'
  }
  return 'bg-red-50 text-danger dark:bg-red-950/50 dark:text-red-300'
}

function parseQueryAccessDuration(rawValue: string) {
  const value = rawValue.trim()
  if (!/^\d+$/.test(value)) {
    return { error: i18n.t('tickets.create.errors.durationWholeMinutes') }
  }

  const minutes = Number(value)
  if (minutes < 1 || minutes > MAX_QUERY_ACCESS_DURATION_MINUTES) {
    return { error: i18n.t('tickets.create.errors.durationRange', { max: MAX_QUERY_ACCESS_DURATION_MINUTES }) }
  }

  return { minutes }
}

export function NewTicketPage() {
  const { t } = useTranslation()
  const { resolvedMode } = useTheme()
  const [searchParams] = useSearchParams()
  const location = useLocation()
  const navigate = useNavigate()
  const reapplyDraft = getReapplyTicketState(location.state)
  const prefilledTicketType = parseTicketType(searchParams.get('ticket_type'))
  const prefilledConnectionId = searchParams.get('db_connection_id')?.trim() ?? ''
  const prefilledDatabaseName = searchParams.get('database_name')?.trim() ?? ''
  const prefilledTableName = searchParams.get('table_name')?.trim() ?? ''
  const [title, setTitle] = useState(reapplyDraft?.title ?? '')
  const [description, setDescription] = useState(reapplyDraft?.description ?? '')
  const [ticketType, setTicketType] = useState<TicketType>(reapplyDraft?.ticketType ?? prefilledTicketType ?? 'ddl')
  const [dbConnectionId, setDbConnectionId] = useState(reapplyDraft?.dbConnectionId != null ? String(reapplyDraft.dbConnectionId) : prefilledConnectionId)
  const [databaseName, setDatabaseName] = useState(reapplyDraft?.databaseName?.trim() ?? prefilledDatabaseName)
  const [sqlContent, setSqlContent] = useState(reapplyDraft?.sqlContent ?? '')
  const [reviewResults, setReviewResults] = useState<TicketReviewResult[]>([])
  const [reviewPassed, setReviewPassed] = useState(false)
  const [expandedReviewResultSQLs, setExpandedReviewResultSQLs] = useState<Set<string>>(() => new Set())
  const [showDetailedReviewChecks, setShowDetailedReviewChecks] = useState(false)
  const [connections, setConnections] = useState<DBConnection[]>([])
  const [databases, setDatabases] = useState<string[]>([])
  const [queryAccessDuration, setQueryAccessDuration] = useState(String(24 * 60))
  const [queryAccessRules, setQueryAccessRules] = useState<QueryAccessRuleDraft[]>([
    createQueryAccessRuleDraft({
      connectionId: prefilledConnectionId,
      databasePattern: prefilledDatabaseName || '*',
      tablePattern: prefilledTableName || '*',
    }),
  ])
  const [queryAccessDatabasesByConnection, setQueryAccessDatabasesByConnection] = useState<Record<string, string[]>>({})
  const [queryAccessTablesByRule, setQueryAccessTablesByRule] = useState<Record<string, QueryAccessTableOption[]>>({})
  const loadingQueryAccessConnectionIDsRef = useRef(new Set<string>())
  const loadingQueryAccessRuleIDsRef = useRef(new Set<string>())
  const [loadingQueryAccessConnections, setLoadingQueryAccessConnections] = useState<Record<string, boolean>>({})
  const [loadingQueryAccessRuleTables, setLoadingQueryAccessRuleTables] = useState<Record<string, boolean>>({})
  const [loadingConnections, setLoadingConnections] = useState(true)
  const [loadingDatabases, setLoadingDatabases] = useState(false)
  const [reviewing, setReviewing] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const [error, setError] = useState('')

  const isQueryAccessTicket = ticketType === 'query_access'
  const selectedConnection = useMemo(
    () => connections.find((connection) => String(connection.id) === dbConnectionId) ?? null,
    [connections, dbConnectionId],
  )
  const filteredConnections = useMemo(() => {
    if (isQueryAccessTicket) {
      return connections
    }
    if (ticketType === 'redis_command') {
      return connections.filter((connection) => connection.db_type === 'redis')
    }
    return connections.filter((connection) => connection.db_type !== 'redis')
  }, [connections, isQueryAccessTicket, ticketType])
  const groupedConnectionOptions = useMemo(() => groupConnectionOptions(filteredConnections), [filteredConnections])
  const queryAccessDurationOptions = [
    { value: String(24 * 60), label: t('tickets.create.durations.day') },
    { value: String(7 * 24 * 60), label: t('tickets.create.durations.week') },
    { value: String(30 * 24 * 60), label: t('tickets.create.durations.month') },
    { value: String(365 * 24 * 60), label: t('tickets.create.durations.year') },
    { value: String(3 * 365 * 24 * 60), label: t('tickets.create.durations.threeYears') },
  ]
  const parserResults = useMemo(() => reviewResults.filter((result) => result.phase === 'parser'), [reviewResults])
  const validationResults = useMemo(() => reviewResults.filter((result) => !result.phase || result.phase === 'validation'), [reviewResults])
  const reviewSummaryRows = useMemo(() => buildReviewSummaryRows(reviewResults), [reviewResults])
  const showReviewScanRows = ticketType === 'dml'
  const reviewContentLabel = ticketType === 'redis_command' ? t('tickets.create.review.command') : t('tickets.create.review.sql')
  const reviewContentLabelLower = ticketType === 'redis_command' ? t('tickets.create.review.commandLower') : t('tickets.create.review.sql')
  const reviewStatusLabel = (status: string) => {
    if (status === 'pass' || status === 'warn' || status === 'error') {
      return t(`tickets.create.review.statuses.${status}`)
    }
    return status
  }
  const requiresDatabaseSelection = !isQueryAccessTicket
  const hasValidQueryAccessScope = isQueryAccessTicket && (
    queryAccessRules.length > 0 &&
    queryAccessRules.every((rule) =>
      rule.connectionId !== '' &&
      rule.databasePattern.trim() !== '' &&
      rule.tablePattern.trim() !== '',
    )
  )
  const canSubmit = isQueryAccessTicket
    ? title.trim() !== '' && hasValidQueryAccessScope
    : title.trim() !== '' &&
      sqlContent.trim() !== '' &&
      dbConnectionId !== '' &&
      (!requiresDatabaseSelection || databaseName.trim() !== '') &&
      reviewPassed

  useEffect(() => {
    let active = true

    async function loadConnections() {
      setLoadingConnections(true)
      try {
        const response = await listConnections()
        if (active) {
          setConnections(response.connections)
        }
      } catch (loadError) {
        if (active) {
          setError(loadError instanceof ApiError ? loadError.message : i18n.t('tickets.create.errors.loadConnections'))
        }
      } finally {
        if (active) {
          setLoadingConnections(false)
        }
      }
    }

    void loadConnections()

    return () => {
      active = false
    }
  }, [])

  useEffect(() => {
    setReviewResults([])
    setReviewPassed(false)
    setShowDetailedReviewChecks(false)
    setError('')
  }, [dbConnectionId, databaseName, sqlContent, ticketType])

  useEffect(() => {
    if (selectedConnection && ticketType === 'redis_command' && selectedConnection.db_type !== 'redis') {
      setDbConnectionId('')
      setDatabaseName('')
    }
    if (selectedConnection && !isQueryAccessTicket && ticketType !== 'redis_command' && selectedConnection.db_type === 'redis') {
      setDbConnectionId('')
      setDatabaseName('')
    }
  }, [isQueryAccessTicket, selectedConnection, ticketType])

  useEffect(() => {
    if (!isQueryAccessTicket) {
      return
    }
    setDbConnectionId('')
  }, [isQueryAccessTicket])

  useEffect(() => {
    if (!dbConnectionId) {
      setDatabases([])
      setDatabaseName('')
      return
    }

    let active = true

    async function loadDatabases() {
      setLoadingDatabases(true)
      try {
        const response = await listTicketDatabases(Number(dbConnectionId))
        if (!active) {
          return
        }
        const nextDatabases = response.databases
          .map((item) => item.name.trim())
          .filter((item) => item !== '')
        setDatabases(nextDatabases)

        if (!requiresDatabaseSelection) {
          return
        }
        const currentDatabase = databaseName.trim()
        if (currentDatabase !== '' && nextDatabases.includes(currentDatabase)) {
          return
        }
        const defaultDatabase = (selectedConnection?.database_name ?? '').trim()
        if (defaultDatabase !== '' && nextDatabases.includes(defaultDatabase)) {
          setDatabaseName(defaultDatabase)
          return
        }
        setDatabaseName('')
      } catch (loadError) {
        if (!active) {
          return
        }
        setDatabases([])
        setDatabaseName('')
        setError(loadError instanceof ApiError ? loadError.message : i18n.t('tickets.create.errors.loadDatabases'))
      } finally {
        if (active) {
          setLoadingDatabases(false)
        }
      }
    }

    void loadDatabases()

    return () => {
      active = false
    }
  }, [
    dbConnectionId,
    databaseName,
    isQueryAccessTicket,
    prefilledDatabaseName,
    requiresDatabaseSelection,
    selectedConnection?.database_name,
  ])

  useEffect(() => {
    if (!isQueryAccessTicket) {
      return
    }
    setDatabaseName('')
  }, [isQueryAccessTicket])

  const loadQueryAccessDatabases = useCallback(async (connectionId: string) => {
    if (connectionId === '' || queryAccessDatabasesByConnection[connectionId] || loadingQueryAccessConnectionIDsRef.current.has(connectionId)) {
      return
    }
    loadingQueryAccessConnectionIDsRef.current.add(connectionId)
    setLoadingQueryAccessConnections((current) => ({ ...current, [connectionId]: true }))
    try {
      const response = await listTicketDatabases(Number(connectionId))
      setQueryAccessDatabasesByConnection((current) => ({
        ...current,
        [connectionId]: response.databases.map((item) => item.name.trim()).filter((item) => item !== ''),
      }))
    } catch (loadError) {
      setError(loadError instanceof ApiError ? loadError.message : i18n.t('tickets.create.errors.loadQueryAccessDatabases'))
    } finally {
      loadingQueryAccessConnectionIDsRef.current.delete(connectionId)
      setLoadingQueryAccessConnections((current) => ({ ...current, [connectionId]: false }))
    }
  }, [queryAccessDatabasesByConnection])

  const loadQueryAccessRuleTables = useCallback(async (rule: QueryAccessRuleDraft) => {
    if (rule.connectionId === '' || rule.databasePattern === '*' || queryAccessTablesByRule[rule.id] || loadingQueryAccessRuleIDsRef.current.has(rule.id)) {
      return
    }
    loadingQueryAccessRuleIDsRef.current.add(rule.id)
    setLoadingQueryAccessRuleTables((current) => ({ ...current, [rule.id]: true }))
    try {
      const response = await listMetadata(Number(rule.connectionId), { database: rule.databasePattern })
      let nextTables = normalizeTableOptions(response, rule.databasePattern)
      if (response.level === 'schema') {
        const schemaResponses = await Promise.all(
          response.items
            .filter((item) => item.kind === 'schema')
            .map((item) => listMetadata(Number(rule.connectionId), {
              database: rule.databasePattern,
              schema: item.name,
            })),
        )
        nextTables = schemaResponses.flatMap((item) => normalizeTableOptions(item, rule.databasePattern))
      }
      setQueryAccessTablesByRule((current) => ({ ...current, [rule.id]: nextTables }))
    } catch (loadError) {
      setQueryAccessTablesByRule((current) => ({ ...current, [rule.id]: [] }))
      setError(loadError instanceof ApiError ? loadError.message : i18n.t('tickets.create.errors.loadQueryAccessTables'))
    } finally {
      loadingQueryAccessRuleIDsRef.current.delete(rule.id)
      setLoadingQueryAccessRuleTables((current) => ({ ...current, [rule.id]: false }))
    }
  }, [queryAccessTablesByRule])

  useEffect(() => {
    if (!isQueryAccessTicket) {
      return
    }
    queryAccessRules.forEach((rule) => {
      if (rule.connectionId !== '') {
        void loadQueryAccessDatabases(rule.connectionId)
      }
      if (rule.connectionId !== '' && rule.databasePattern !== '*') {
        void loadQueryAccessRuleTables(rule)
      }
    })
  }, [isQueryAccessTicket, loadQueryAccessDatabases, loadQueryAccessRuleTables, queryAccessRules])

  function updateQueryAccessRule(ruleId: string, patch: Partial<QueryAccessRuleDraft>) {
    setQueryAccessRules((current) => current.map((rule) => {
      if (rule.id !== ruleId) {
        return rule
      }
      const nextRule = { ...rule, ...patch }
      if (patch.connectionId != null) {
        nextRule.databasePattern = '*'
        nextRule.tablePattern = '*'
        setQueryAccessTablesByRule((tables) => {
          const nextTables = { ...tables }
          delete nextTables[ruleId]
          return nextTables
        })
        void loadQueryAccessDatabases(patch.connectionId)
      }
      if (patch.databasePattern != null) {
        nextRule.tablePattern = '*'
        setQueryAccessTablesByRule((tables) => {
          const nextTables = { ...tables }
          delete nextTables[ruleId]
          return nextTables
        })
        if (nextRule.connectionId !== '' && patch.databasePattern !== '*') {
          void loadQueryAccessRuleTables(nextRule)
        }
      }
      return nextRule
    }))
  }

  function handleFormatSQL() {
    if (!sqlContent.trim()) {
      return
    }
    if (ticketType === 'redis_command') {
      return
    }
    try {
      const language = selectedConnection?.db_type === 'postgres' ? 'postgresql' : selectedConnection?.db_type === 'mysql' ? 'mysql' : 'sql'
      const formatted = formatSQL(sqlContent, {
        language,
        keywordCase: 'upper',
      }).trimEnd()
      setSqlContent(formatted)
    } catch (formatError) {
      setError(formatError instanceof Error ? formatError.message : t('tickets.create.errors.formatSQL'))
    }
  }

  async function handleReviewSQL() {
    if (sqlContent.trim() === '' || dbConnectionId === '' || (requiresDatabaseSelection && databaseName.trim() === '')) {
      return
    }
    setReviewing(true)
    setError('')
    try {
      const response = await reviewTicketSQL({
        sql_content: sqlContent,
        ticket_type: ticketType,
        db_connection_id: Number(dbConnectionId),
        database_name: requiresDatabaseSelection ? databaseName.trim() : '',
      })
      setReviewResults(response.results)
      setReviewPassed(response.passed)
      setExpandedReviewResultSQLs(new Set())
      setShowDetailedReviewChecks(false)
      if (!response.passed) {
        setError(t('tickets.create.errors.reviewFailed'))
      }
    } catch (reviewError) {
      setReviewResults([])
      setReviewPassed(false)
      setExpandedReviewResultSQLs(new Set())
      setShowDetailedReviewChecks(false)
      setError(reviewError instanceof ApiError ? reviewError.message : t('tickets.create.errors.reviewSQL'))
    } finally {
      setReviewing(false)
    }
  }

  function setReviewResultSQLExpanded(key: string, expanded: boolean) {
    setExpandedReviewResultSQLs((current) => {
      const next = new Set(current)
      if (expanded) {
        next.add(key)
      } else {
        next.delete(key)
      }
      return next
    })
  }

  async function handleSubmit(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!canSubmit) {
      return
    }
    setError('')
    setSubmitting(true)

    try {
      if (isQueryAccessTicket) {
        const duration = parseQueryAccessDuration(queryAccessDuration)
        if ('error' in duration) {
          setError(duration.error ?? t('tickets.create.errors.durationInvalid'))
          return
        }

        const rules = queryAccessRules.map((rule) => ({
          effect: 'allow' as const,
          connection_id: Number(rule.connectionId),
          database_pattern: rule.databasePattern.trim() || '*',
          table_pattern: rule.tablePattern.trim() || '*',
        }))

        const created = await createTicket({
          title,
          description: description.trim() || null,
          sql_content: 'QUERY ACCESS REQUEST',
          ticket_type: ticketType,
          db_connection_id: rules[0]?.connection_id ?? null,
          database_name: rules[0]?.database_pattern === '*' ? null : rules[0]?.database_pattern ?? null,
          approved_duration_minutes: duration.minutes,
          rules,
        })
        navigate(`/tickets/${created.ticket_no}`, { replace: true })
        return
      }

      const created = await createTicket({
        title,
        description: description.trim() || null,
        sql_content: sqlContent,
        ticket_type: ticketType,
        db_connection_id: dbConnectionId ? Number(dbConnectionId) : null,
        database_name: requiresDatabaseSelection ? databaseName.trim() : null,
      })
      navigate(`/tickets/${created.ticket_no}`, { replace: true })
    } catch (submitError) {
      setError(submitError instanceof ApiError ? submitError.message : t('tickets.create.errors.createTicket'))
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <div className="flex min-h-full flex-col gap-3 p-3 sm:p-4">
      <form
        className="grid items-start gap-3"
        onSubmit={(event) => {
          void handleSubmit(event)
        }}
      >
        <section className="rounded-xl border border-border bg-panel shadow-soft">
          <div className="border-b border-border/80 px-4 py-3">
            <div className="flex items-center gap-2">
              <FileText className="h-4 w-4 text-muted" />
              <p className="text-[13px] font-semibold text-ink">{t('tickets.create.ticketInfo')}</p>
            </div>
          </div>

          <div className={`grid gap-3 px-4 py-4 ${
            isQueryAccessTicket
              ? 'lg:grid-cols-[minmax(220px,1.1fr)_minmax(240px,1.4fr)_170px]'
              : 'lg:grid-cols-[minmax(220px,1fr)_minmax(240px,1.25fr)_150px_minmax(340px,1.9fr)_minmax(220px,1fr)]'
          }`}>
            <label className="flex flex-col gap-1.5">
              <span className="text-[12px] font-semibold text-ink">
                {t('tickets.create.title')} <span className="text-danger">*</span>
              </span>
              <input
                value={title}
                onChange={(event) => setTitle(event.target.value)}
                className="h-10 rounded-lg border border-border bg-panel-soft px-3 text-[13px] text-ink outline-none transition focus:border-accent focus:ring-2 focus:ring-accent/20"
                placeholder={t('tickets.create.titlePlaceholder')}
                disabled={submitting}
              />
            </label>

            <label className="flex flex-col gap-1.5">
              <span className="text-[12px] font-semibold text-ink">{t('tickets.create.description')}</span>
              <input
                value={description}
                onChange={(event) => setDescription(event.target.value)}
                className="h-10 rounded-lg border border-border bg-panel-soft px-3 text-[13px] text-ink outline-none transition focus:border-accent focus:ring-2 focus:ring-accent/20"
                placeholder={t('tickets.create.descriptionPlaceholder')}
                disabled={submitting}
              />
            </label>

            <label className="flex flex-col gap-1.5">
              <span className="text-[12px] font-semibold text-ink">{t('tickets.create.ticketType')}</span>
              <DropdownSelect
                ariaLabel={t('tickets.create.ticketType')}
                value={ticketType}
                onChange={(value) => setTicketType(value as TicketType)}
                disabled={submitting}
                options={[
                  { value: 'ddl', label: t('tickets.types.ddl') },
                  { value: 'dml', label: t('tickets.types.dml') },
                  { value: 'redis_command', label: t('tickets.types.redis') },
                  { value: 'query_access', label: t('tickets.types.queryAccess') },
                ]}
              />
            </label>

            {!isQueryAccessTicket ? (
              <label className="flex flex-col gap-1.5">
                <span className="text-[12px] font-semibold text-ink">
                  {t('tickets.create.targetInstance')} <span className="text-danger">*</span>
                </span>
                <DropdownSelect
                  ariaLabel={t('tickets.create.targetInstance')}
                  value={dbConnectionId}
                  onChange={setDbConnectionId}
                  disabled={submitting || loadingConnections}
                  options={[
                    { value: '', label: t('tickets.create.notSelected') },
                    ...groupedConnectionOptions,
                  ]}
                />
              </label>
            ) : null}

            {requiresDatabaseSelection ? (
              <label className="flex flex-col gap-1.5">
                <span className="text-[12px] font-semibold text-ink">
                  {ticketType === 'redis_command' ? t('tickets.create.targetDatabaseIndex') : t('tickets.create.targetDatabase')} <span className="text-danger">*</span>
                </span>
                <DropdownSelect
                  ariaLabel={ticketType === 'redis_command' ? t('tickets.create.targetDatabaseIndex') : t('tickets.create.targetDatabase')}
                  value={databaseName}
                  onChange={setDatabaseName}
                  disabled={submitting || reviewing || loadingDatabases || dbConnectionId === '' || databases.length === 0}
                  placeholder={
                    loadingDatabases
                      ? t('tickets.create.loadingDatabases')
                      : dbConnectionId === ''
                        ? t('tickets.create.selectInstanceFirst')
                        : ticketType === 'redis_command'
                          ? t('tickets.create.selectDatabaseIndex')
                          : t('tickets.create.selectDatabase')
                  }
                  options={[
                    { value: '', label: t('tickets.create.notSelected') },
                    ...databases.map((name) => ({ value: name, label: name })),
                  ]}
                />
              </label>
            ) : null}
          </div>
        </section>

        <section className="flex flex-col rounded-xl border border-border bg-panel shadow-soft">
          <div className="border-b border-border/80 px-4 py-3">
            <div className="flex items-center gap-2">
              <ScrollText className="h-4 w-4 text-muted" />
              <p className="text-[13px] font-semibold text-ink">
                {isQueryAccessTicket ? t('tickets.create.queryAccessScope') : ticketType === 'redis_command' ? t('tickets.create.commandContent') : t('tickets.create.sqlContent')} {isQueryAccessTicket ? null : <span className="text-danger">*</span>}
              </p>
            </div>
          </div>

          {isQueryAccessTicket ? (
            <div className="grid gap-4 px-4 py-4">
              <label className="flex flex-col gap-1.5">
                <span className="text-[12px] font-semibold text-ink">
                  {t('tickets.create.accessDuration')} <span className="text-danger">*</span>
                </span>
                <DropdownSelect
                  ariaLabel={t('tickets.create.queryAccessDuration')}
                  value={queryAccessDuration}
                  onChange={setQueryAccessDuration}
                  disabled={submitting}
                  options={queryAccessDurationOptions}
                />
                <p className="text-[12px] text-muted">{t('tickets.create.maxAccessDuration')}</p>
              </label>

              <div className="space-y-3">
                <div className="flex items-center justify-between gap-3">
                  <div>
                    <p className="text-[12px] font-semibold text-ink">{t('tickets.create.accessRules')}</p>
                    <p className="text-[12px] text-muted">{t('tickets.create.accessRulesHelp')}</p>
                  </div>
                  <button
                    type="button"
                    onClick={() => setQueryAccessRules((current) => [...current, createQueryAccessRuleDraft()])}
                    disabled={submitting}
                    className="inline-flex h-9 items-center justify-center gap-2 rounded-lg border border-border bg-panel px-3 text-[12px] font-semibold text-ink transition hover:bg-panel-soft disabled:cursor-not-allowed disabled:opacity-50"
                  >
                    <Plus className="h-4 w-4" />
                    {t('tickets.create.addRule')}
                  </button>
                </div>

                <div className="space-y-3">
                  {queryAccessRules.map((rule, index) => {
                    const ruleDatabases = queryAccessDatabasesByConnection[rule.connectionId] ?? []
                    const ruleTables = queryAccessTablesByRule[rule.id] ?? []
                    const selectedRuleConnection = connections.find((connection) => String(connection.id) === rule.connectionId)
                    const tableOptions = rule.databasePattern === '*' ? [] : ruleTables
                    return (
                      <div key={rule.id} className="rounded-xl border border-border bg-panel-soft p-3">
                        <div className="mb-3 flex items-center justify-between gap-3">
                          <div className="flex min-w-0 items-center gap-3">
                            <p className="shrink-0 text-[12px] font-semibold text-ink">{t('tickets.create.rule', { number: index + 1 })}</p>
                            {selectedRuleConnection ? (
                              <p className="truncate text-[11px] text-muted">
                                {t('tickets.create.grantSummary', {
                                  connection: selectedRuleConnection.name,
                                  database: rule.databasePattern === '*' ? t('tickets.create.allDatabasesLower') : rule.databasePattern,
                                  table: rule.tablePattern === '*' ? t('tickets.create.allTablesLower') : rule.tablePattern,
                                })}
                              </p>
                            ) : null}
                          </div>
                          <button
                            type="button"
                            onClick={() => setQueryAccessRules((current) => current.length === 1 ? current : current.filter((item) => item.id !== rule.id))}
                            disabled={submitting || queryAccessRules.length === 1}
                            className="inline-flex h-8 items-center justify-center gap-1 rounded-lg border border-border bg-panel px-2 text-[12px] font-semibold text-muted transition hover:text-danger disabled:cursor-not-allowed disabled:opacity-50"
                          >
                            <Trash2 className="h-3.5 w-3.5" />
                            {t('tickets.create.remove')}
                          </button>
                        </div>
                        <div className="grid gap-3 lg:grid-cols-[minmax(0,1.2fr)_minmax(0,1fr)_minmax(0,1fr)]">
                          <label className="flex flex-col gap-1.5">
                            <span className="text-[11px] font-semibold uppercase tracking-wide text-faint">{t('tickets.create.instance')}</span>
                            <DropdownSelect
                              ariaLabel={t('tickets.create.ruleInstance', { number: index + 1 })}
                              value={rule.connectionId}
                              onChange={(value) => updateQueryAccessRule(rule.id, { connectionId: value })}
                              disabled={submitting || loadingConnections}
                              options={[
                                { value: '', label: t('tickets.create.notSelected') },
                                ...groupedConnectionOptions,
                              ]}
                            />
                          </label>
                          <label className="flex flex-col gap-1.5">
                            <span className="text-[11px] font-semibold uppercase tracking-wide text-faint">{t('tickets.create.database')}</span>
                            <DropdownSelect
                              ariaLabel={t('tickets.create.ruleDatabase', { number: index + 1 })}
                              value={rule.databasePattern}
                              onChange={(value) => updateQueryAccessRule(rule.id, { databasePattern: value })}
                              disabled={submitting || rule.connectionId === '' || loadingQueryAccessConnections[rule.connectionId]}
                              placeholder={rule.connectionId === '' ? t('tickets.create.selectInstanceFirst') : t('tickets.create.selectDatabase')}
                              options={[
                                { value: '*', label: t('tickets.create.allDatabases') },
                                ...ruleDatabases.map((name) => ({ value: name, label: name })),
                              ]}
                            />
                          </label>
                          <label className="flex flex-col gap-1.5">
                            <span className="text-[11px] font-semibold uppercase tracking-wide text-faint">{t('tickets.create.table')}</span>
                            <DropdownSelect
                              ariaLabel={t('tickets.create.ruleTable', { number: index + 1 })}
                              value={rule.tablePattern}
                              onChange={(value) => updateQueryAccessRule(rule.id, { tablePattern: value })}
                              disabled={submitting || rule.connectionId === '' || rule.databasePattern === '*' || loadingQueryAccessRuleTables[rule.id]}
                              placeholder={rule.databasePattern === '*' ? t('tickets.create.allTablesLower') : t('tickets.create.selectTable')}
                              options={[
                                { value: '*', label: t('tickets.create.allTables') },
                                ...tableOptions.map((item) => ({ value: item.tableName, label: item.label })),
                              ]}
                            />
                          </label>
                        </div>
                      </div>
                    )
                  })}
                </div>
              </div>
            </div>
          ) : (
            <>
              <div className="px-4 py-4">
                <span className="sr-only">{t('tickets.create.sqlContent')}</span>
                <div className="overflow-hidden rounded-xl border border-border bg-panel-soft focus-within:border-accent focus-within:ring-2 focus-within:ring-accent/20 [&_.cm-editor]:min-h-[360px] lg:[&_.cm-editor]:min-h-[420px]">
                  <CodeMirror
                    aria-label={t('tickets.create.sqlContent')}
                    value={sqlContent}
                    onChange={setSqlContent}
                    extensions={ticketEditorExtensions(ticketType, selectedConnection)}
                    basicSetup={TICKET_EDITOR_BASIC_SETUP}
                    theme={resolvedMode === 'dark' ? oneDark : 'light'}
                    minHeight="360px"
                    placeholder={ticketType === 'redis_command' ? t('tickets.create.redisPlaceholder') : t('tickets.create.sqlPlaceholder')}
                    editable={!submitting}
                    readOnly={submitting}
                  />
                </div>
              </div>

              <div className="px-4 pb-4">
                <div className="flex flex-wrap items-center justify-end gap-2">
                  <button
                    type="button"
                    onClick={handleFormatSQL}
                    disabled={submitting || reviewing || sqlContent.trim() === '' || ticketType === 'redis_command'}
                    className="inline-flex h-10 items-center justify-center gap-2 rounded-lg border border-border bg-panel px-4 text-[13px] font-semibold text-ink transition hover:bg-panel-soft disabled:cursor-not-allowed disabled:opacity-50"
                  >
                    <Wand2 className="h-4 w-4" />
                    {t('tickets.create.format')}
                  </button>
                  <button
                    type="button"
                    onClick={() => void handleReviewSQL()}
                    disabled={submitting || reviewing || sqlContent.trim() === '' || dbConnectionId === '' || (requiresDatabaseSelection && databaseName.trim() === '')}
                    className="inline-flex h-10 items-center justify-center gap-2 rounded-lg border border-border bg-panel px-4 text-[13px] font-semibold text-ink transition hover:bg-panel-soft disabled:cursor-not-allowed disabled:opacity-50"
                  >
                    {reviewing ? <Loader2 className="h-4 w-4 animate-spin" /> : null}
                    {reviewing ? t('tickets.create.reviewing') : t('tickets.create.sqlReview')}
                  </button>
                </div>
              </div>
            </>
          )}
        </section>

        <div>
          {error ? (
            <div className="mb-4 rounded-lg border border-danger/20 bg-red-50 px-4 py-3 text-[13px] text-danger dark:bg-red-950/50 dark:text-red-300">
              {error}
            </div>
          ) : null}

          {!isQueryAccessTicket && reviewResults.length > 0 ? (
            <section className="mb-4 overflow-hidden rounded-xl border border-border bg-panel shadow-soft">
              <div className="border-b border-border/80 px-4 py-3">
                <div className="flex items-center justify-between gap-3">
                  <p className="text-[13px] font-semibold text-ink">{t('tickets.create.review.results')}</p>
                  <span className={`inline-flex items-center gap-1 rounded-full px-2.5 py-1 text-[11px] font-semibold ${
                    reviewPassed
                      ? 'bg-emerald-50 text-emerald-700 dark:bg-emerald-950/50 dark:text-emerald-300'
                      : 'bg-red-50 text-danger dark:bg-red-950/50 dark:text-red-300'
                  }`}>
                    {reviewPassed ? <CheckCircle2 className="h-3.5 w-3.5" /> : <XCircle className="h-3.5 w-3.5" />}
                    {reviewPassed ? t('tickets.create.review.passed') : t('tickets.create.review.failed')}
                  </span>
                </div>
              </div>
              <div className="px-4 py-4">
                <p className="text-[12px] font-semibold text-ink">{t('tickets.create.review.summary')}</p>
                <div className="mt-3 overflow-x-auto rounded-xl border border-border">
                  <DataTable className={`${showReviewScanRows ? 'min-w-[1040px]' : 'min-w-[920px]'} w-full table-fixed`}>
                    <ReviewSummaryColumnGroup showScanRows={showReviewScanRows} />
                    <DataTableHead>
                      <tr>
                        <DataTableHeaderCell className="pl-2 pr-1" aria-label={t('tickets.create.review.expand', { content: reviewContentLabelLower })} />
                        <DataTableHeaderCell className="pl-1 pr-2">ID</DataTableHeaderCell>
                        <DataTableHeaderCell className="pl-1 pr-2">{reviewContentLabel}</DataTableHeaderCell>
                        <DataTableHeaderCell>{t('tickets.create.review.tableRows')}</DataTableHeaderCell>
                        <DataTableHeaderCell>{t('tickets.create.review.tableSize')}</DataTableHeaderCell>
                        {showReviewScanRows ? <DataTableHeaderCell>{t('tickets.create.review.scanRows')}</DataTableHeaderCell> : null}
                        <DataTableHeaderCell>{t('tickets.create.review.result')}</DataTableHeaderCell>
                        <DataTableHeaderCell>{t('tickets.create.review.message')}</DataTableHeaderCell>
                      </tr>
                    </DataTableHead>
                    <DataTableBody>
                      {reviewSummaryRows.map((result) => {
                        const rowKey = `summary-${result.seq}`
                        const rowExpanded = expandedReviewResultSQLs.has(rowKey)
                        const rowExpandable = isExpandableSql(result.sqlStmt)
                        return (
                          <DataTableRow key={rowKey}>
                            <DataTableCell className="pl-2 pr-1 align-top">
                              {rowExpandable ? (
                                <button
                                  type="button"
                                  onClick={() => setReviewResultSQLExpanded(rowKey, !rowExpanded)}
                                  className="inline-flex h-6 w-5 shrink-0 items-center justify-center rounded-md text-primary transition hover:bg-panel-soft focus:outline-none focus:ring-2 focus:ring-primary/20"
                                  aria-expanded={rowExpanded}
                                  aria-label={t(rowExpanded ? 'tickets.create.review.collapseStatement' : 'tickets.create.review.showStatement', { content: reviewContentLabelLower, number: result.seq })}
                                >
                                  {rowExpanded ? <Minus className="h-3.5 w-3.5" /> : <Plus className="h-3.5 w-3.5" />}
                                </button>
                              ) : null}
                            </DataTableCell>
                            <DataTableCell className="pl-1 pr-2 align-top">{result.seq}</DataTableCell>
                            <DataTableCell className="min-w-0 pl-1 pr-2 align-top">
                              <ExpandableSql
                                value={result.sqlStmt}
                                label={reviewContentLabelLower}
                                expanded={rowExpanded}
                                onExpandedChange={(expanded) => setReviewResultSQLExpanded(rowKey, expanded)}
                                showToggle={false}
                              />
                            </DataTableCell>
                            <DataTableCell className="align-top tabular-nums whitespace-pre-line">{formatReviewTableRows(result.tables)}</DataTableCell>
                            <DataTableCell className="align-top whitespace-pre-line">{formatReviewTableSizes(result.tables)}</DataTableCell>
                            {showReviewScanRows ? (
                              <DataTableCell className="align-top tabular-nums">{formatReviewRows(result.scanRows)}</DataTableCell>
                            ) : null}
                            <DataTableCell className="align-top">
                              <span className={`inline-flex rounded-full px-2 py-1 text-[11px] font-semibold ${reviewSummaryStatusClass(result.status)}`}>
                                {reviewStatusLabel(result.status)}
                              </span>
                            </DataTableCell>
                            <DataTableCell className="align-top"><ReviewMessages value={result.messages.join('\n')} empty="" /></DataTableCell>
                          </DataTableRow>
                        )
                      })}
                    </DataTableBody>
                  </DataTable>
                </div>
              </div>

              <div className="border-t border-border/80 px-4 py-3">
                <button
                  type="button"
                  onClick={() => setShowDetailedReviewChecks((current) => !current)}
                  className="inline-flex items-center gap-2 rounded-lg px-2 py-1.5 text-[12px] font-semibold text-primary transition hover:bg-panel-soft"
                  aria-expanded={showDetailedReviewChecks}
                >
                  {showDetailedReviewChecks ? <Minus className="h-3.5 w-3.5" /> : <Plus className="h-3.5 w-3.5" />}
                  {showDetailedReviewChecks ? t('tickets.create.review.hideDetails') : t('tickets.create.review.showDetails')}
                </button>
              </div>

              {showDetailedReviewChecks && parserResults.length > 0 ? (
                <div className="px-4 pt-4">
                  <p className="text-[12px] font-semibold text-ink">{t('tickets.create.review.parserResults')}</p>
                  <div className="mt-3 overflow-x-auto rounded-xl border border-border">
                    <DataTable className="min-w-[1060px] w-full table-fixed">
                      <ReviewResultColumnGroup />
                      <DataTableHead>
                        <tr>
                          <DataTableHeaderCell className="pl-2 pr-1" aria-label={t('tickets.create.review.expand', { content: reviewContentLabelLower })} />
                          <DataTableHeaderCell className="pl-1 pr-2">ID</DataTableHeaderCell>
                          <DataTableHeaderCell className="pl-1 pr-2">{reviewContentLabel}</DataTableHeaderCell>
                          <DataTableHeaderCell>{t('tickets.create.review.method')}</DataTableHeaderCell>
                          <DataTableHeaderCell>{t('tickets.create.review.stage')}</DataTableHeaderCell>
                          <DataTableHeaderCell>{t('tickets.create.review.kind')}</DataTableHeaderCell>
                          <DataTableHeaderCell>{t('tickets.create.review.object')}</DataTableHeaderCell>
                          <DataTableHeaderCell>{t('tickets.create.review.scanRows')}</DataTableHeaderCell>
                          <DataTableHeaderCell>{t('tickets.create.review.status')}</DataTableHeaderCell>
                          <DataTableHeaderCell>{t('tickets.create.review.message')}</DataTableHeaderCell>
                        </tr>
                      </DataTableHead>
                      <DataTableBody>
                        {parserResults.map((result, index) => {
                          const rowKey = reviewResultKey('parser', result, index)
                          const rowExpanded = expandedReviewResultSQLs.has(rowKey)
                          const rowExpandable = isExpandableSql(result.sql_stmt)
                          return (
                            <DataTableRow key={rowKey}>
                              <DataTableCell className="pl-2 pr-1 align-top">
                                {rowExpandable ? (
                                  <button
                                    type="button"
                                    onClick={() => setReviewResultSQLExpanded(rowKey, !rowExpanded)}
                                    className="inline-flex h-6 w-5 shrink-0 items-center justify-center rounded-md text-primary transition hover:bg-panel-soft focus:outline-none focus:ring-2 focus:ring-primary/20"
                                    aria-expanded={rowExpanded}
                                    aria-label={t(rowExpanded ? 'tickets.create.review.collapseStatement' : 'tickets.create.review.showStatement', { content: reviewContentLabelLower, number: result.seq })}
                                  >
                                    {rowExpanded ? <Minus className="h-3.5 w-3.5" /> : <Plus className="h-3.5 w-3.5" />}
                                  </button>
                                ) : null}
                              </DataTableCell>
                              <DataTableCell className="pl-1 pr-2 align-top">{result.seq}</DataTableCell>
                              <DataTableCell className="min-w-0 pl-1 pr-2 align-top">
                                <ExpandableSql
                                  value={result.sql_stmt}
                                  label={reviewContentLabelLower}
                                  expanded={rowExpanded}
                                  onExpandedChange={(expanded) => setReviewResultSQLExpanded(rowKey, expanded)}
                                  showToggle={false}
                                />
                              </DataTableCell>
                              <DataTableCell className="align-top">—</DataTableCell>
                              <DataTableCell className="align-top">—</DataTableCell>
                              <DataTableCell className="align-top">{result.statement_kind || '—'}</DataTableCell>
                              <DataTableCell className="align-top">{result.object_type || '—'}</DataTableCell>
                              <DataTableCell className="align-top">—</DataTableCell>
                              <DataTableCell className="align-top">
                                <span className={`inline-flex rounded-full px-2 py-1 text-[11px] font-semibold ${
                                  result.status === 'pass'
                                    ? 'bg-emerald-50 text-emerald-700 dark:bg-emerald-950/50 dark:text-emerald-300'
                                    : 'bg-red-50 text-danger dark:bg-red-950/50 dark:text-red-300'
                                }`}>
                                  {reviewStatusLabel(result.status)}
                                </span>
                              </DataTableCell>
                              <DataTableCell className="align-top"><ReviewMessages value={result.message} /></DataTableCell>
                            </DataTableRow>
                          )
                        })}
                      </DataTableBody>
                    </DataTable>
                  </div>
                </div>
              ) : null}

              {showDetailedReviewChecks && validationResults.length > 0 ? (
                <div className="px-4 py-4">
                  <p className="text-[12px] font-semibold text-ink">{t('tickets.create.review.validationResults')}</p>
                  <div className="mt-3 overflow-x-auto rounded-xl border border-border">
                    <DataTable className="min-w-[1060px] w-full table-fixed">
                      <ReviewResultColumnGroup />
                      <DataTableHead>
                        <tr>
                          <DataTableHeaderCell className="pl-2 pr-1" aria-label={t('tickets.create.review.expand', { content: reviewContentLabelLower })} />
                          <DataTableHeaderCell className="pl-1 pr-2">ID</DataTableHeaderCell>
                          <DataTableHeaderCell className="pl-1 pr-2">{reviewContentLabel}</DataTableHeaderCell>
                          <DataTableHeaderCell>{t('tickets.create.review.method')}</DataTableHeaderCell>
                          <DataTableHeaderCell>{t('tickets.create.review.stage')}</DataTableHeaderCell>
                          <DataTableHeaderCell>{t('tickets.create.review.kind')}</DataTableHeaderCell>
                          <DataTableHeaderCell>{t('tickets.create.review.object')}</DataTableHeaderCell>
                          <DataTableHeaderCell>{t('tickets.create.review.scanRows')}</DataTableHeaderCell>
                          <DataTableHeaderCell>{t('tickets.create.review.status')}</DataTableHeaderCell>
                          <DataTableHeaderCell>{t('tickets.create.review.message')}</DataTableHeaderCell>
                        </tr>
                      </DataTableHead>
                      <DataTableBody>
                        {validationResults.map((result, index) => {
                          const rowKey = reviewResultKey('validation', result, index)
                          const rowExpanded = expandedReviewResultSQLs.has(rowKey)
                          const rowExpandable = isExpandableSql(result.sql_stmt)
                          return (
                            <DataTableRow key={rowKey}>
                              <DataTableCell className="pl-2 pr-1 align-top">
                                {rowExpandable ? (
                                  <button
                                    type="button"
                                    onClick={() => setReviewResultSQLExpanded(rowKey, !rowExpanded)}
                                    className="inline-flex h-6 w-5 shrink-0 items-center justify-center rounded-md text-primary transition hover:bg-panel-soft focus:outline-none focus:ring-2 focus:ring-primary/20"
                                    aria-expanded={rowExpanded}
                                    aria-label={t(rowExpanded ? 'tickets.create.review.collapseStatement' : 'tickets.create.review.showStatement', { content: reviewContentLabelLower, number: result.seq })}
                                  >
                                    {rowExpanded ? <Minus className="h-3.5 w-3.5" /> : <Plus className="h-3.5 w-3.5" />}
                                  </button>
                                ) : null}
                              </DataTableCell>
                              <DataTableCell className="pl-1 pr-2 align-top">{result.seq}</DataTableCell>
                              <DataTableCell className="min-w-0 pl-1 pr-2 align-top">
                                <ExpandableSql
                                  value={result.sql_stmt}
                                  label={reviewContentLabelLower}
                                  expanded={rowExpanded}
                                  onExpandedChange={(expanded) => setReviewResultSQLExpanded(rowKey, expanded)}
                                  showToggle={false}
                                />
                              </DataTableCell>
                              <DataTableCell className="align-top">{result.validation_method || '—'}</DataTableCell>
                              <DataTableCell className="align-top">{result.validation_stage || '—'}</DataTableCell>
                              <DataTableCell className="align-top">{result.statement_kind || '—'}</DataTableCell>
                              <DataTableCell className="align-top">{result.object_type || '—'}</DataTableCell>
                              <DataTableCell className="align-top">{result.scan_rows}</DataTableCell>
                              <DataTableCell className="align-top">
                                <span className={`inline-flex rounded-full px-2 py-1 text-[11px] font-semibold ${
                                  result.status === 'pass'
                                    ? 'bg-emerald-50 text-emerald-700 dark:bg-emerald-950/50 dark:text-emerald-300'
                                    : 'bg-red-50 text-danger dark:bg-red-950/50 dark:text-red-300'
                                }`}>
                                  {reviewStatusLabel(result.status)}
                                </span>
                              </DataTableCell>
                              <DataTableCell className="align-top"><ReviewMessages value={result.message} /></DataTableCell>
                            </DataTableRow>
                          )
                        })}
                      </DataTableBody>
                    </DataTable>
                  </div>
                </div>
              ) : null}
            </section>
          ) : null}

          <div className="flex flex-wrap items-center justify-end gap-2.5 px-1 py-1">
            <Link
              to="/tickets"
              className="inline-flex h-10 items-center justify-center rounded-lg border border-border bg-panel px-4 text-[13px] font-semibold text-ink transition hover:bg-panel-soft"
            >
              {t('tickets.create.cancel')}
            </Link>
            <button
              type="submit"
              disabled={submitting || reviewing || !canSubmit}
              className="inline-flex h-10 items-center justify-center gap-2 rounded-lg bg-brand px-5 text-[13px] font-bold text-white shadow-soft transition hover:bg-brand/90 disabled:cursor-not-allowed disabled:opacity-50"
            >
              {submitting ? <Loader2 className="h-4 w-4 animate-spin" /> : null}
              {submitting ? t('tickets.create.submitting') : t('tickets.create.submitTicket')}
            </button>
          </div>
        </div>
      </form>
    </div>
  )
}
