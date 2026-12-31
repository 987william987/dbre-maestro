import { Fragment, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import CodeMirror from '@uiw/react-codemirror'
import { oneDark } from '@codemirror/theme-one-dark'
import { javascript } from '@codemirror/lang-javascript'
import { MySQL, PostgreSQL, StandardSQL, sql, type SQLNamespace } from '@codemirror/lang-sql'
import { autocompletion, type Completion, type CompletionSource } from '@codemirror/autocomplete'
import { Prec } from '@codemirror/state'
import { keymap } from '@codemirror/view'
import { format as formatSQL, type SqlLanguage } from 'sql-formatter'
import {
  ChevronDown,
  ChevronRight,
  Database,
  Download,
  FileClock,
  Filter,
  Folder,
  History,
  Layers3,
  Play,
  Plus,
  RefreshCw,
  ShieldAlert,
  Square,
  Star,
  StarOff,
  Table2,
  Trash2,
  Workflow,
  X,
} from 'lucide-react'
import { cn } from '@/lib/utils'
import { ApiError } from '@/shared/api/client'
import { useAuth } from '@/shared/auth/AuthContext'
import { formatDateTime } from '@/shared/lib/format'
import { useDebouncedValue } from '@/shared/lib/useDebouncedValue'
import type { DBConnection } from '@/shared/types/dbConnection'
import type { MetadataColumn, MetadataDefinition, MetadataItem, QueryHistoryEntry, QueryResult, SavedQuery } from '@/shared/types/sqlEditor'
import { InlineAlert } from '@/shared/ui/InlineAlert'
import { AttentionPulse } from '@/shared/ui/AttentionPulse'
import { LoadingBlock } from '@/shared/ui/LoadingBlock'
import { Pagination } from '@/shared/ui/Pagination'
import { useToast } from '@/shared/ui/ToastContext'
import { useTheme } from '@/shared/theme/ThemeContext'
import { ConfirmDialog } from '@/shared/ui/ConfirmDialog'
import { DataTable, DataTableBody, DataTableCell, DataTableHead, DataTableHeaderCell, DataTableRow } from '@/shared/ui/DataTable'
import { SearchInput } from '@/shared/ui/SearchInput'
import { useNavigate } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { i18n } from '@/shared/i18n/i18n'
import { createExportRequest } from '@/modules/exports/api'
import { AdminQueryConsole } from '@/modules/sql-editor/components/AdminQueryConsole'
import {
  activateAdminMode,
  cancelQueryExecution,
  createSavedQuery,
  createSensitiveAccessTicket,
  deleteSavedQuery,
  executeQuery,
  getQueryConstraints,
  listQueryConnections,
  listMetadata,
  listMetadataColumns,
  listMetadataDefinition,
  listMetadataSearchIndex,
  listQueryHistory,
  listSavedQueries,
} from '@/modules/sql-editor/api'
import {
  getSQLEditorWorkspaceSnapshot,
  saveSQLEditorWorkspaceSnapshot,
} from '@/modules/sql-editor/workspaceMemory'

const IS_MAC_PLATFORM = typeof navigator !== 'undefined' && /Mac/i.test(navigator.userAgent)
const RUN_QUERY_SHORTCUT_LABEL = IS_MAC_PLATFORM ? '⌘+↵' : 'Ctrl+↵'
const EXPLAIN_SHORTCUT_LABEL = IS_MAC_PLATFORM ? '⌘+E' : 'Ctrl+E'
const FORMAT_SHORTCUT_LABEL = IS_MAC_PLATFORM ? '⌘+⇧+F' : 'Ctrl+Shift+F'

type EditorTab = {
  id: string
  title: string
  connectionId: number | null
  database: string
  schema: string
  selectedTable: MetadataItem | null
  metadataError: string
  explorerNodes: AssetTreeNode[]
  searchTreeNodes: AssetTreeNode[]
  explorerSearch: string
  searchingAssets: boolean
  searchIndexStatus: 'idle' | 'loading' | 'ready' | 'error' | 'stale'
  searchIndexItems: MetadataItem[]
  searchIndexTruncated: boolean
  searchIndexSkippedDatabases?: string[]
  searchIndexError: string
  assetPickerOpen: boolean
  assetPickerSearch: string
  resultView: 'result' | 'vertical' | 'object-meta' | 'history' | 'saved'
  objectMetaTab: 'columns' | 'definition'
  columns: MetadataColumn[]
  definition: MetadataDefinition | null
  columnsLoading: boolean
  definitionLoading: boolean
  columnFilterOpen: boolean
  visibleColumnIndexes: number[] | null
  selectedSQL: string
  sensitiveAccessDuration: number
  resultPage: number
  sql: string
  executedSQL: string | null
  executedConnectionId: number | null
  executedDatabase: string
  executedSchema: string
  result: QueryResult | null
  error: string
  lastRunAt: string | null
}

type AssetTreeNode = {
  id: string
  kind: 'connection' | 'database' | 'schema' | 'table' | 'redis_db'
  connectionId: number
  label: string
  database?: string
  schema?: string
  meta?: string
  active: boolean
  selectable: boolean
  expanded: boolean
  loaded: boolean
  loading: boolean
  item?: MetadataItem
  children: AssetTreeNode[]
}

type QueryRequestConfirmState = {
  kind: 'export' | 'sensitive-access'
  tabID: string
  connectionId: number
  connectionName: string
  connectionType: string
  database: string
  schema: string
  contextSchema: string
  tableName: string
  sql: string
  queryContextToken: string
  sensitiveAccessDuration: number
}

type SensitiveAccessDurationDialogState = {
  tabID: string
  value: string
  error: string
}

type SaveQueryDialogState = {
  tabID: string
  label: string
  error: string
  connectionId: number
  database: string
  schema: string
  redisDbIndex?: number
  sql: string
}

type SQLEditorWorkspaceDraft = {
  tabs: EditorTab[]
  activeTabId: string
  editorHeights: Record<string, string>
}

const EMPTY_CONNECTION_IDS: number[] = []
const EMPTY_ASSET_TREE_NODES: AssetTreeNode[] = []
const EMPTY_METADATA_COLUMNS: MetadataColumn[] = []
const DEFAULT_SQL = 'SELECT 1;'
const HISTORY_LIMIT = 20
const SAVED_QUERY_LIMIT = 20
const SAVED_QUERY_LABEL_MAX_LENGTH = 255
const MAX_EDITOR_TABS = 10
// More accessible connections than this and the connection list opens with its groups collapsed.
const CONNECTION_GROUP_COLLAPSE_THRESHOLD = 30
const SEARCH_INDEX_MIN_KEYWORD_LENGTH = 3
const EDITOR_BASE_VISIBLE_LINES = 12
const EDITOR_MAX_HEIGHT = 840
type QueryConstraints = {
  default_limit: number
  max_limit: number
  app_timeout_seconds: number
  mysql_max_execution_time_ms: number
  postgres_statement_timeout_ms: number
}

const DEFAULT_QUERY_CONSTRAINTS = {
  default_limit: 200,
  max_limit: 1000,
  app_timeout_seconds: 30,
  mysql_max_execution_time_ms: 25000,
  postgres_statement_timeout_ms: 25000,
} satisfies QueryConstraints
const EDITOR_LINE_HEIGHT = 18.2
const EDITOR_VERTICAL_PADDING = 8
const EDITOR_MIN_HEIGHT = EDITOR_VERTICAL_PADDING + EDITOR_BASE_VISIBLE_LINES * EDITOR_LINE_HEIGHT
const RESULT_PAGE_SIZE = 50
const EMPTY_RESULT_BLOCK_MIN_HEIGHT = 180
const metadataErrorMessage = () => i18n.t('sqlEditorPage.errors.metadataUnavailable')
const DEFAULT_SENSITIVE_ACCESS_DURATION_MINUTES = 10
const MAX_SENSITIVE_ACCESS_DURATION_MINUTES = 3 * 24 * 60
const SENSITIVE_ACCESS_DURATION_PRESETS = [
  { label: '30m', minutes: 30 },
  { label: '2h', minutes: 120 },
  { label: '8h', minutes: 480 },
  { label: '1d', minutes: 1440 },
  { label: '3d', minutes: 4320 },
] as const
const SQL_EDITOR_PROFILE_ENABLED = import.meta.env.DEV
const REDIS_EDITOR_EXTENSIONS = [javascript()]
const SQL_EDITOR_BASIC_SETUP = {
  lineNumbers: true,
  foldGutter: false,
  highlightActiveLine: false,
}

function shouldAutofillTableQuery(sqlText: string) {
  const trimmed = sqlText.trim()
  return trimmed === '' || trimmed === DEFAULT_SQL
}

function buildTableSelectSQL(tableName: string) {
  return `SELECT * FROM ${tableName};`
}

type SQLFormatProfile = {
  id: number
  tabID: string
  startedAt: number
  sourceLength: number
  selectedLength: number
  targetLength: number
  nextLength: number
  formatterMs: number
  stateScheduleMs?: number
  layoutMeasureMs?: number
  rafMeasureMs?: number
  totalMs?: number
  expectedSQL: string
}

function logSQLFormatProfile(stage: string, profile: Record<string, unknown>) {
  if (!SQL_EDITOR_PROFILE_ENABLED) {
    return
  }
  console.info('[SQL Editor][Format Profile]', stage, profile)
}

function parsePixelValue(value: string): number {
  const parsed = Number.parseFloat(value)
  return Number.isFinite(parsed) ? parsed : 0
}

function createQueryExecutionID() {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
    return crypto.randomUUID()
  }
  return `query-${Date.now()}-${Math.random().toString(16).slice(2)}`
}

function buildQueryPayload(tab: EditorTab, sqlText: string, connection: DBConnection | null, queryExecutionID: string) {
  return {
    db_connection_id: tab.connectionId!,
    sql: sqlText,
    database: tab.database || undefined,
    schema: queryContextSchemaName(connection, tab.schema) || undefined,
    redis_db_index: connection?.db_type === 'redis' && tab.database ? Number(tab.database) : undefined,
    query_execution_id: queryExecutionID,
  }
}

function queryContextSchemaName(connection: DBConnection | null, schema: string) {
  return connection?.db_type === 'postgres' ? schema.trim() : ''
}

function buildExplainSQL(sqlText: string) {
  const trimmed = sqlText.trim().replace(/;+\s*$/, '')
  if (!trimmed) {
    return ''
  }
  if (/^EXPLAIN\b/i.test(trimmed)) {
    return `${trimmed};`
  }
  if (trimmed.includes(';')) {
    throw new Error(i18n.t('sqlEditorPage.errors.explainSingleStatement'))
  }
  return `EXPLAIN ${trimmed};`
}

function getSQLFormatterDialect(connection: DBConnection | null): SqlLanguage {
  if (connection?.db_type === 'postgres') {
    return 'postgresql'
  }
  if (connection?.db_type === 'mysql') {
    return 'mysql'
  }
  return 'sql'
}

function replaceSelectedSQL(sourceSQL: string, selectedSQL: string, replacement: string) {
  const trimmedSelected = selectedSQL.trim()
  if (!trimmedSelected) {
    return replacement
  }

  const index = sourceSQL.indexOf(selectedSQL)
  if (index >= 0) {
    return `${sourceSQL.slice(0, index)}${replacement}${sourceSQL.slice(index + selectedSQL.length)}`
  }

  const trimmedIndex = sourceSQL.indexOf(trimmedSelected)
  if (trimmedIndex >= 0) {
    return `${sourceSQL.slice(0, trimmedIndex)}${replacement}${sourceSQL.slice(trimmedIndex + trimmedSelected.length)}`
  }

  return replacement
}

function hasTabPatchChanges(tab: EditorTab, patch: Partial<EditorTab>) {
  const entries = Object.entries(patch) as Array<[keyof EditorTab, EditorTab[keyof EditorTab]]>
  return entries.some(([key, value]) => !Object.is(tab[key], value))
}

function measureEditorHeight(container: HTMLDivElement | null, sqlText: string): number {
  if (!container) {
    return EDITOR_MIN_HEIGHT
  }

  const content = container.querySelector('.cm-content')
  const line = container.querySelector('.cm-line')

  if (!(content instanceof HTMLElement)) {
    return EDITOR_MIN_HEIGHT
  }

  const contentStyles = window.getComputedStyle(content)
  const lineStyles = window.getComputedStyle(line instanceof HTMLElement ? line : content)
  const measuredLineHeight = parsePixelValue(lineStyles.lineHeight) || EDITOR_LINE_HEIGHT
  const verticalPadding = parsePixelValue(contentStyles.paddingTop) + parsePixelValue(contentStyles.paddingBottom)
  const minimumHeight = verticalPadding + measuredLineHeight * EDITOR_BASE_VISIBLE_LINES
  const contentLineCount = Math.max(1, sqlText.split('\n').length)
  const contentHeight = verticalPadding + measuredLineHeight * contentLineCount

  return Math.min(EDITOR_MAX_HEIGHT, Math.max(minimumHeight, contentHeight))
}

function formatMetadataError(error: unknown): string {
  if (error instanceof ApiError && error.status < 500) {
    return error.message
  }
  return metadataErrorMessage()
}

function isQueryAccessDeniedMessage(message: string) {
  return /query access/i.test(message)
}

function buildQueryAccessTicketURL(params: {
  connectionId: number
  database?: string
  tableName?: string
}) {
  const searchParams = new URLSearchParams({
    ticket_type: 'query_access',
    db_connection_id: String(params.connectionId),
  })
  if (params.database?.trim()) {
    searchParams.set('database_name', params.database.trim())
  }
  if (params.tableName?.trim()) {
    searchParams.set('table_name', params.tableName.trim())
  }
  return `/tickets/new?${searchParams.toString()}`
}

function formatResultMetaLine(params: {
  resultView: 'result' | 'vertical' | 'object-meta' | 'history' | 'saved'
  result: QueryResult | null
  selectedTable: MetadataItem | null
  detailHint: string
  historyCount: number
  historyRetentionDays: number
  savedCount: number
  currentPage: number
  totalPages: number
}): string {
  const { resultView, result, selectedTable, detailHint, historyCount, historyRetentionDays, savedCount, currentPage, totalPages } = params

  if ((resultView === 'result' || resultView === 'vertical') && result) {
    const parts = [i18n.t('sqlEditorPage.rowCount', { count: result.row_count }), `${result.duration_ms} ms`]
    if (totalPages > 1) {
      parts.push(i18n.t('sqlEditorPage.page', { current: currentPage, total: totalPages }))
    }
    return parts.join(' / ')
  }
  if (resultView === 'object-meta') {
    return selectedTable ? `${selectedTable.schema}.${selectedTable.name}` : detailHint || i18n.t('sqlEditorPage.results.selectTable')
  }
  if (resultView === 'history') {
    return i18n.t('sqlEditorPage.results.historyMeta', { count: historyCount, days: historyRetentionDays })
  }
  return i18n.t('sqlEditorPage.results.entries', { count: savedCount })
}

function validateSensitiveAccessDurationInput(rawValue: string) {
  const value = rawValue.trim()
  if (!value) {
    return { error: i18n.t('sqlEditorPage.errors.durationRange', { max: MAX_SENSITIVE_ACCESS_DURATION_MINUTES }) }
  }
  if (!/^\d+$/.test(value)) {
    return { error: i18n.t('sqlEditorPage.errors.durationWhole') }
  }

  const minutes = Number(value)
  if (!Number.isInteger(minutes) || minutes < 1 || minutes > MAX_SENSITIVE_ACCESS_DURATION_MINUTES) {
    return { error: i18n.t('sqlEditorPage.errors.durationRange', { max: MAX_SENSITIVE_ACCESS_DURATION_MINUTES }) }
  }

  return { minutes }
}

function formatSensitiveAccessDuration(minutes: number) {
  if (minutes < 60) {
    return i18n.t('sqlEditorPage.duration.minutes', { count: minutes })
  }

  const days = Math.floor(minutes / 1440)
  const hours = Math.floor((minutes % 1440) / 60)
  const remainingMinutes = minutes % 60
  const parts: string[] = []

  if (days > 0) {
    parts.push(i18n.t('sqlEditorPage.duration.days', { count: days }))
  }
  if (hours > 0) {
    parts.push(i18n.t('sqlEditorPage.duration.hours', { count: hours }))
  }
  if (remainingMinutes > 0) {
    parts.push(i18n.t('sqlEditorPage.duration.minutes', { count: remainingMinutes }))
  }

  return parts.join(' ')
}

function formatSensitiveAccessExpiry(minutes: number) {
  const expiresAt = new Date(Date.now() + minutes * 60 * 1000)
  return formatDateTime(expiresAt.toISOString(), true)
}

function formatQuerySchema(entry: Pick<QueryHistoryEntry, 'database_name' | 'schema_name' | 'redis_db_index'>) {
  if (entry.redis_db_index !== undefined && entry.redis_db_index !== null) {
    return `DB ${entry.redis_db_index}`
  }
  const databaseName = entry.database_name?.trim() ?? ''
  const schemaName = entry.schema_name?.trim() ?? ''
  if (databaseName && schemaName && databaseName !== schemaName) {
    return `${databaseName} / ${schemaName}`
  }
  return schemaName || databaseName || '-'
}

function displayEditorTabTitle(title: string) {
  const match = /^Query (\d+)$/.exec(title)
  return match ? i18n.t('sqlEditorPage.queryTab', { number: Number(match[1]) }) : title
}

function createTab(seed = 1): EditorTab {
  return {
    id: `tab-${Date.now()}-${seed}`,
    title: `Query ${seed}`,
    connectionId: null,
    database: '',
    schema: '',
    selectedTable: null,
    metadataError: '',
    explorerNodes: [],
    searchTreeNodes: [],
    explorerSearch: '',
    searchingAssets: false,
    searchIndexStatus: 'idle',
    searchIndexItems: [],
    searchIndexTruncated: false,
    searchIndexError: '',
    assetPickerOpen: false,
    assetPickerSearch: '',
    resultView: 'result',
    objectMetaTab: 'columns',
    columns: [],
    definition: null,
    columnsLoading: false,
    definitionLoading: false,
    columnFilterOpen: false,
    visibleColumnIndexes: null,
    selectedSQL: '',
    sensitiveAccessDuration: DEFAULT_SENSITIVE_ACCESS_DURATION_MINUTES,
    resultPage: 1,
    sql: DEFAULT_SQL,
    executedSQL: null,
    executedConnectionId: null,
    executedDatabase: '',
    executedSchema: '',
    result: null,
    error: '',
    lastRunAt: null,
  }
}

function sanitizeAssetTreeForWorkspaceMemory(nodes: AssetTreeNode[]): AssetTreeNode[] {
  return nodes.map((node) => ({
    ...node,
    loading: false,
    children: sanitizeAssetTreeForWorkspaceMemory(node.children),
  }))
}

function sanitizeTabForWorkspaceMemory(tab: EditorTab): EditorTab {
  return {
    ...tab,
    metadataError: '',
    explorerNodes: sanitizeAssetTreeForWorkspaceMemory(tab.explorerNodes),
    searchTreeNodes: sanitizeAssetTreeForWorkspaceMemory(tab.searchTreeNodes),
    searchingAssets: false,
    searchIndexStatus: tab.searchIndexStatus === 'ready' ? 'ready' : 'idle',
    searchIndexError: '',
    assetPickerOpen: false,
    resultView: tab.resultView === 'vertical' ? 'result' : tab.resultView,
    columns: [],
    definition: null,
    columnsLoading: false,
    definitionLoading: false,
    columnFilterOpen: false,
    visibleColumnIndexes: null,
    executedSQL: null,
    executedConnectionId: null,
    executedDatabase: '',
    executedSchema: '',
    result: null,
    error: '',
    lastRunAt: null,
  }
}

function workspaceDraftFromSnapshot(ownerKey: string): SQLEditorWorkspaceDraft | null {
  const snapshot = getSQLEditorWorkspaceSnapshot<EditorTab>(ownerKey)
  if (!snapshot || snapshot.tabs.length === 0) {
    return null
  }
  const tabs = snapshot.tabs.map(sanitizeTabForWorkspaceMemory)
  const activeTabId = tabs.some((tab) => tab.id === snapshot.activeTabId)
    ? snapshot.activeTabId
    : tabs[0].id
  return {
    tabs,
    activeTabId,
    editorHeights: { ...snapshot.editorHeights },
  }
}

function getNextTabSeed(tabs: EditorTab[]) {
  const usedSeeds = new Set<number>()
  tabs.forEach((tab) => {
    const match = /^Query (\d+)$/.exec(tab.title)
    if (match) {
      usedSeeds.add(Number(match[1]))
    }
  })

  for (let seed = 1; seed <= tabs.length + 1; seed += 1) {
    if (!usedSeeds.has(seed)) {
      return seed
    }
  }

  return tabs.length + 1
}

function createConnectionNode(connection: DBConnection, activeConnectionId: number | null): AssetTreeNode {
  return {
    id: `connection-${connection.id}`,
    kind: 'connection',
    connectionId: connection.id,
    label: connection.name,
    meta: connection.db_type.toUpperCase(),
    active: connection.id === activeConnectionId,
    selectable: true,
    expanded: connection.id === activeConnectionId,
    loaded: false,
    loading: false,
    children: [],
  }
}

function formatConnectionBadge(connection: DBConnection) {
  return connection.db_type.toUpperCase()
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
    // The same order as every other connection picker (shared/lib/connectionOptions).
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

function effectiveTimeoutSeconds(constraints: QueryConstraints, connection: DBConnection | null) {
  const appTimeoutSeconds = constraints.app_timeout_seconds
  if (connection?.db_type === 'mysql') {
    return Math.min(appTimeoutSeconds, Math.floor(constraints.mysql_max_execution_time_ms / 1000))
  }
  if (connection?.db_type === 'postgres') {
    return Math.min(appTimeoutSeconds, Math.floor(constraints.postgres_statement_timeout_ms / 1000))
  }
  return appTimeoutSeconds
}

function getCodeMirrorSQLDialect(connection: DBConnection | null) {
  if (connection?.db_type === 'mysql') {
    return MySQL
  }
  if (connection?.db_type === 'postgres') {
    return PostgreSQL
  }
  return StandardSQL
}

function collectLoadedTables(nodes: AssetTreeNode[]): MetadataItem[] {
  return nodes.flatMap((node) => [
    ...(node.kind === 'table' && node.item ? [node.item] : []),
    ...collectLoadedTables(node.children),
  ])
}

function collectCompletionTables(params: {
  explorerNodes: AssetTreeNode[]
  searchTreeNodes: AssetTreeNode[]
  selectedTable: MetadataItem | null
}): MetadataItem[] {
  const tablesByKey = new Map<string, MetadataItem>()
  for (const table of [...collectLoadedTables(params.explorerNodes), ...collectLoadedTables(params.searchTreeNodes)]) {
    const key = `${table.database ?? ''}\u0000${table.schema ?? ''}\u0000${table.name}`
    tablesByKey.set(key, table)
  }
  if (params.selectedTable) {
    const key = `${params.selectedTable.database ?? ''}\u0000${params.selectedTable.schema ?? ''}\u0000${params.selectedTable.name}`
    tablesByKey.set(key, params.selectedTable)
  }
  return [...tablesByKey.values()]
}

function columnCompletion(column: MetadataColumn): Completion {
  return {
    label: column.name,
    type: 'property',
    detail: column.column_type || column.data_type,
    info: column.comment || undefined,
  }
}

function columnCompletionSchema(columns: MetadataColumn[]): SQLNamespace {
  return columns.map(columnCompletion)
}

function tableCompletion(table: MetadataItem): Completion {
  return {
    label: table.name,
    type: 'type',
    detail: table.schema || table.database,
    info: table.comment || undefined,
  }
}

function tableNamespace(table: MetadataItem, selectedTable: MetadataItem | null, columns: MetadataColumn[]): SQLNamespace {
  if (selectedTable?.name === table.name && selectedTable.schema === table.schema) {
    return columnCompletionSchema(columns)
  }
  return []
}

function isSQLNamespaceRecord(namespace: SQLNamespace | undefined): namespace is Record<string, SQLNamespace> {
  return !!namespace && !Array.isArray(namespace) && !('self' in namespace)
}

function buildSQLCompletionSchema(params: {
  connection: DBConnection | null
  explorerNodes: AssetTreeNode[]
  searchTreeNodes: AssetTreeNode[]
  selectedTable: MetadataItem | null
  columns: MetadataColumn[]
}): SQLNamespace | undefined {
  const { connection, explorerNodes, searchTreeNodes, selectedTable, columns } = params
  if (!connection || connection.db_type === 'redis') {
    return undefined
  }

  const tables = collectCompletionTables({ explorerNodes, searchTreeNodes, selectedTable })

  if (tables.length === 0) {
    return undefined
  }

  if (connection.db_type === 'postgres') {
    const schemaNamespace: Record<string, SQLNamespace> = {}
    for (const table of tables) {
      const schemaName = table.schema || 'public'
      const currentSchema = schemaNamespace[schemaName]
      const children: Record<string, SQLNamespace> =
        isSQLNamespaceRecord(currentSchema)
          ? { ...currentSchema }
          : {}
      children[table.name] = tableNamespace(table, selectedTable, columns)
      schemaNamespace[schemaName] = children
    }
    return schemaNamespace
  }

  const schema: Record<string, SQLNamespace> = {}
  for (const table of tables) {
    schema[table.name] = tableNamespace(table, selectedTable, columns)
  }
  return schema
}

function isTableCompletionContext(sourceBeforeCursor: string) {
  const statementStart = Math.max(sourceBeforeCursor.lastIndexOf(';') + 1, sourceBeforeCursor.length - 240)
  const tail = sourceBeforeCursor.slice(statementStart).toLowerCase()
  const compactTail = tail.replace(/`[^`]*$|"[^"]*$|'[^']*$/g, '')

  return (
    /(?:^|[\s(,])(?:from|join|update|into|describe|desc)\s+[`"[\]\w$.-]*$/.test(compactTail) ||
    /(?:^|[\s(,])(?:alter|drop|truncate)\s+table\s+[`"[\]\w$.-]*$/.test(compactTail) ||
    /(?:^|[\s(,])from\s+.*,\s*[`"[\]\w$.-]*$/.test(compactTail)
  )
}

function buildFocusedSQLCompletionSource(params: {
  columns: MetadataColumn[]
  tables: MetadataItem[]
}): CompletionSource {
  const columnOptions = params.columns.map(columnCompletion)
  const tableOptions = params.tables.map(tableCompletion)

  return (context) => {
    const sourceBeforeCursor = context.state.sliceDoc(0, context.pos)
    const tableContext = isTableCompletionContext(sourceBeforeCursor)
    const token = context.matchBefore(tableContext ? /[`"[\]\w$.-]*/ : /[\w$]*/)
    if (!token || (token.from === token.to && !context.explicit)) {
      return null
    }

    return {
      from: token.from,
      options: tableContext ? tableOptions : columnOptions,
      validFor: tableContext ? /^[`"[\]\w$.-]*$/ : /^[\w$]*$/,
    }
  }
}

function matchesAssetKeyword(node: {
  label: string
  meta?: string
  database?: string
  schema?: string
}, keyword: string) {
  const loweredKeyword = keyword.trim().toLowerCase()
  if (!loweredKeyword) {
    return true
  }

  return (
    node.label.toLowerCase().includes(loweredKeyword) ||
    (node.meta ? node.meta.toLowerCase().includes(loweredKeyword) : false) ||
    (node.database ? node.database.toLowerCase().includes(loweredKeyword) : false) ||
    (node.schema ? node.schema.toLowerCase().includes(loweredKeyword) : false)
  )
}

function matchesMetadataItemKeyword(item: MetadataItem, keyword: string) {
  return matchesAssetKeyword({
    label: item.name,
    database: item.database,
    schema: item.schema,
  }, keyword)
}

function buildSearchTreeFromIndex(
  connection: DBConnection,
  items: MetadataItem[],
  keyword: string,
  selectedDatabase: string,
  selectedSchema: string,
  selectedTable: MetadataItem | null,
): AssetTreeNode[] {
  const rootNode = createConnectionNode(connection, connection.id)
  rootNode.expanded = true
  rootNode.loaded = true

  if (connection.db_type === 'redis') {
    rootNode.children = items
      .filter((item) => item.kind === 'redis_db')
      .map((item) => ({
        id: `redis-db-${connection.id}-${item.name}`,
        kind: 'redis_db' as const,
        connectionId: connection.id,
        label: `DB ${item.name}`,
        database: item.name,
        schema: item.name,
        active: false,
        selectable: true,
        expanded: false,
        loaded: true,
        loading: false,
        item,
        children: [],
      }))
      .filter((node) => matchesAssetKeyword(node, keyword))
    return syncAssetTreeActiveStates([rootNode], connection.id, selectedDatabase, selectedSchema, selectedTable)
  }

  const databaseNodes = new Map<string, AssetTreeNode>()
  const schemaNodes = new Map<string, AssetTreeNode>()
  const ensureDatabaseNode = (database: string, item?: MetadataItem) => {
    const key = database
    const existing = databaseNodes.get(key)
    if (existing) {
      return existing
    }
    const node: AssetTreeNode = {
      id: `database-${connection.id}-${database}`,
      kind: 'database',
      connectionId: connection.id,
      label: database,
      database,
      schema: item?.schema,
      active: false,
      selectable: true,
      expanded: true,
      loaded: true,
      loading: false,
      item,
      children: [],
    }
    databaseNodes.set(key, node)
    return node
  }
  const ensureSchemaNode = (database: string, schema: string, item?: MetadataItem) => {
    const key = `${database}\u0000${schema}`
    const existing = schemaNodes.get(key)
    if (existing) {
      return existing
    }
    const databaseNode = ensureDatabaseNode(database)
    const node: AssetTreeNode = {
      id: `schema-${connection.id}-${database}-${schema}`,
      kind: 'schema',
      connectionId: connection.id,
      label: schema,
      database,
      schema,
      active: false,
      selectable: true,
      expanded: true,
      loaded: true,
      loading: false,
      item,
      children: [],
    }
    schemaNodes.set(key, node)
    databaseNode.children.push(node)
    return node
  }

  for (const item of items) {
    const matched = matchesMetadataItemKeyword(item, keyword)
    if (item.kind === 'database') {
      if (matched) {
        ensureDatabaseNode(item.name, item)
      }
      continue
    }
    if (item.kind === 'schema') {
      const database = item.database || ''
      if (database && matched) {
        ensureSchemaNode(database, item.schema || item.name, item)
      }
      continue
    }
    if (item.kind !== 'table' || !matched) {
      continue
    }
    const database = item.database || item.schema || ''
    const schema = item.schema || database
    if (!database) {
      continue
    }
    const tableNode: AssetTreeNode = {
      id: `table-${connection.id}-${database}-${schema}-${item.name}`,
      kind: 'table',
      connectionId: connection.id,
      label: item.name,
      database,
      schema,
      active: false,
      selectable: true,
      expanded: false,
      loaded: true,
      loading: false,
      item,
      children: [],
    }
    if (connection.db_type === 'postgres') {
      ensureSchemaNode(database, schema).children.push(tableNode)
    } else {
      ensureDatabaseNode(database).children.push(tableNode)
    }
  }

  rootNode.children = [...databaseNodes.values()].filter((node) => {
    if (node.children.length > 0) {
      return true
    }
    return matchesAssetKeyword(node, keyword)
  })
  return syncAssetTreeActiveStates([rootNode], connection.id, selectedDatabase, selectedSchema, selectedTable)
}

async function buildConnectionRootNode(connection: DBConnection): Promise<AssetTreeNode> {
  const rootNode = createConnectionNode(connection, connection.id)
  rootNode.expanded = true
  rootNode.loaded = true

  if (connection.db_type === 'redis') {
    const response = await listMetadata(connection.id)
    rootNode.children = response.items.map((item) => ({
      id: `redis-db-${connection.id}-${item.name}`,
      kind: 'redis_db' as const,
      connectionId: connection.id,
      label: `DB ${item.name}`,
      database: item.name,
      schema: item.name,
      active: false,
      selectable: true,
      expanded: false,
      loaded: true,
      loading: false,
      item,
      children: [],
    }))
    return rootNode
  }

  const response = await listMetadata(connection.id)
  rootNode.children = response.items.map((item) => ({
    id: `database-${connection.id}-${item.name}`,
    kind: 'database' as const,
    connectionId: connection.id,
    label: item.name,
    database: item.name,
    schema: item.schema,
    active: false,
    selectable: true,
    expanded: false,
    loaded: false,
    loading: false,
    item,
    children: [],
  }))
  return rootNode
}

async function buildConnectionRootNodeForContext(connection: DBConnection, database: string, schema: string): Promise<AssetTreeNode> {
  const rootNode = await buildConnectionRootNode(connection)
  if (!database) {
    return rootNode
  }

  const databaseIndex = rootNode.children.findIndex((node) => node.kind === 'database' && node.label === database)
  if (databaseIndex === -1) {
    return rootNode
  }

  const databaseNode = rootNode.children[databaseIndex]
  databaseNode.expanded = true
  databaseNode.loading = true

  const databaseResponse = await listMetadata(connection.id, { database })
  if (connection.db_type !== 'postgres') {
    databaseNode.children = databaseResponse.items.map((item) => ({
      id: `table-${connection.id}-${database}-${item.schema}-${item.name}`,
      kind: 'table' as const,
      connectionId: connection.id,
      label: item.name,
      database,
      schema: item.schema,
      active: false,
      selectable: true,
      expanded: false,
      loaded: true,
      loading: false,
      item,
      children: [],
    }))
    databaseNode.loaded = true
    databaseNode.loading = false
    return rootNode
  }

  databaseNode.children = databaseResponse.items.map((item) => ({
    id: `schema-${connection.id}-${database}-${item.name}`,
    kind: 'schema' as const,
    connectionId: connection.id,
    label: item.name,
    database,
    schema: item.name,
    active: false,
    selectable: true,
    expanded: item.name === schema,
    loaded: false,
    loading: false,
    item,
    children: [],
  }))
  databaseNode.loaded = true
  databaseNode.loading = false

  if (!schema) {
    return rootNode
  }

  const schemaIndex = databaseNode.children.findIndex((node) => node.kind === 'schema' && node.label === schema)
  if (schemaIndex === -1) {
    return rootNode
  }

  const schemaNode = databaseNode.children[schemaIndex]
  schemaNode.expanded = true
  schemaNode.loading = true
  const tableResponse = await listMetadata(connection.id, { database, schema })
  schemaNode.children = tableResponse.items.map((item) => ({
    id: `table-${connection.id}-${database}-${item.schema}-${item.name}`,
    kind: 'table' as const,
    connectionId: connection.id,
    label: item.name,
    database,
    schema: item.schema,
    active: false,
    selectable: true,
    expanded: false,
    loaded: true,
    loading: false,
    item,
    children: [],
  }))
  schemaNode.loaded = true
  schemaNode.loading = false
  return rootNode
}

function syncAssetTreeActiveStates(
  nodes: AssetTreeNode[],
  activeConnectionId: number | null,
  selectedDatabase: string,
  selectedSchema: string,
  selectedTable: MetadataItem | null,
): AssetTreeNode[] {
  return nodes.map((node) => {
    const active =
      (node.kind === 'connection' && node.connectionId === activeConnectionId) ||
      (node.kind === 'database' && node.connectionId === activeConnectionId && !!selectedDatabase && node.label === selectedDatabase) ||
      (node.kind === 'schema' && node.connectionId === activeConnectionId && !!selectedSchema && node.label === selectedSchema) ||
      (node.kind === 'table' &&
        node.connectionId === activeConnectionId &&
        selectedTable?.name === node.label &&
        selectedTable?.schema === node.schema) ||
      (node.kind === 'redis_db' && node.connectionId === activeConnectionId && !!selectedDatabase && node.label === `DB ${selectedDatabase}`)

    return {
      ...node,
      active,
      expanded: node.kind === 'connection' && node.connectionId === activeConnectionId ? true : node.expanded,
      children: syncAssetTreeActiveStates(node.children, activeConnectionId, selectedDatabase, selectedSchema, selectedTable),
    }
  })
}

function updateAssetTreeNode(
  nodes: AssetTreeNode[],
  nodeID: string,
  updater: (node: AssetTreeNode) => AssetTreeNode,
): AssetTreeNode[] {
  return nodes.map((node) => {
    if (node.id === nodeID) {
      return updater(node)
    }
    if (node.children.length === 0) {
      return node
    }
    return { ...node, children: updateAssetTreeNode(node.children, nodeID, updater) }
  })
}

function filterAssetTree(nodes: AssetTreeNode[], searchTerm: string): AssetTreeNode[] {
  const keyword = searchTerm.trim().toLowerCase()
  if (!keyword) {
    return nodes
  }

  return nodes.flatMap((node) => {
    const selfMatched = matchesAssetKeyword(node, keyword)

    const filteredChildren = filterAssetTree(node.children, keyword)
    if (!selfMatched && filteredChildren.length === 0) {
      return []
    }

    return [
      {
        ...node,
        expanded: keyword ? true : node.expanded,
        children: filteredChildren,
      },
    ]
  })
}

async function copyToClipboard(text: string): Promise<boolean> {
  if (typeof navigator === 'undefined' || !navigator.clipboard?.writeText) {
    return false
  }
  try {
    await navigator.clipboard.writeText(text)
    return true
  } catch {
    return false
  }
}

function AssetTree({
  nodes,
  onSelect,
  onToggle,
  onCopied,
}: {
  nodes: AssetTreeNode[]
  onSelect: (node: AssetTreeNode) => void
  onToggle: (node: AssetTreeNode) => void
  onCopied: (x: number, y: number) => void
}) {
  async function copyNodeLabel(label: string, x: number, y: number) {
    if (await copyToClipboard(label)) {
      onCopied(x, y)
    }
  }

  function iconForNode(node: AssetTreeNode) {
    if (node.kind === 'connection') {
      return <Workflow className="h-3.5 w-3.5" />
    }
    if (node.kind === 'schema') {
      return <Folder className="h-3.5 w-3.5" />
    }
    if (node.kind === 'table') {
      return <Table2 className="h-3.5 w-3.5" />
    }
    if (node.kind === 'redis_db') {
      return <Layers3 className="h-3.5 w-3.5" />
    }
    return <Database className="h-3.5 w-3.5" />
  }

  function renderNode(node: AssetTreeNode, depth = 0) {
    const hasChildren = node.children.length > 0
    const canExpand = node.kind !== 'table' && node.kind !== 'redis_db'
    const paddingLeft = 8 + depth * 14
    const handleNodeClick = (event: React.MouseEvent<HTMLButtonElement>) => {
      const x = event.clientX
      const y = event.clientY
      void copyNodeLabel(node.label, x, y)
      if (canExpand) {
        onSelect(node)
        onToggle(node)
        return
      }
      onSelect(node)
    }

    return (
      <div key={node.id}>
        <button
          type="button"
          onClick={handleNodeClick}
          className={`group flex min-w-max items-center rounded-md border border-transparent pr-2 text-[12px] leading-5 ${
            node.active ? 'bg-panel-soft text-ink' : 'text-muted hover:bg-panel-soft hover:text-ink'
          }`}
          style={{ paddingLeft }}
        >
          <span className="flex h-7 items-center gap-2 text-left">
            <span className="flex h-4 w-4 items-center justify-center text-faint group-hover:text-muted">{iconForNode(node)}</span>
            <span className="whitespace-nowrap font-medium">{node.label}</span>
            {node.loading ? <span className="whitespace-nowrap text-[10px] font-semibold text-muted">{i18n.t('sqlEditorPage.loading')}</span> : null}
          </span>
        </button>
        {node.expanded && hasChildren ? <div className="mt-0.5 space-y-0.5">{node.children.map((child) => renderNode(child, depth + 1))}</div> : null}
      </div>
    )
  }

  return <div translate="no" className="min-w-max space-y-0.5 pr-2">{nodes.map((node) => renderNode(node))}</div>
}

export function SQLEditorPage() {
  const { t } = useTranslation()
  const { resolvedMode } = useTheme()
  const editorContainerRef = useRef<HTMLDivElement | null>(null)
  const editorShellRef = useRef<HTMLElement | null>(null)
  const explorerSectionRef = useRef<HTMLElement | null>(null)
  const explorerTreeContainerRef = useRef<HTMLDivElement | null>(null)
  const resultBlockRef = useRef<HTMLDivElement | null>(null)
  const explorerTreeBaselineHeightRef = useRef<number | null>(null)
  const formatProfileRef = useRef<SQLFormatProfile | null>(null)
  const formatProfileIDRef = useRef(0)
  const navigate = useNavigate()
  const { user } = useAuth()
  const { pushToast } = useToast()
  const [copiedIndicator, setCopiedIndicator] = useState<{ x: number; y: number } | null>(null)
  // Which connection groups the person opened or closed by hand; the rest follow the default below.
  const [connectionGroupToggles, setConnectionGroupToggles] = useState<Record<string, boolean>>({})
  const copiedIndicatorTimeoutRef = useRef<ReturnType<typeof setTimeout> | null>(null)
  const showCopiedIndicator = useCallback((x: number, y: number) => {
    if (copiedIndicatorTimeoutRef.current !== null) {
      clearTimeout(copiedIndicatorTimeoutRef.current)
    }
    setCopiedIndicator({ x, y })
    copiedIndicatorTimeoutRef.current = setTimeout(() => {
      setCopiedIndicator(null)
      copiedIndicatorTimeoutRef.current = null
    }, 600)
  }, [])
  useEffect(() => {
    return () => {
      if (copiedIndicatorTimeoutRef.current !== null) {
        clearTimeout(copiedIndicatorTimeoutRef.current)
      }
    }
  }, [])
  const workspaceOwnerKey = user ? String(user.id) : ''
  const initialWorkspaceRef = useRef<SQLEditorWorkspaceDraft | null>(null)
  if (!initialWorkspaceRef.current) {
    initialWorkspaceRef.current = workspaceDraftFromSnapshot(workspaceOwnerKey) ?? {
      tabs: [createTab()],
      activeTabId: '',
      editorHeights: {},
    }
    if (!initialWorkspaceRef.current.activeTabId) {
      initialWorkspaceRef.current.activeTabId = initialWorkspaceRef.current.tabs[0].id
    }
  }
  const hasSensitiveOverride = Boolean(user?.permissions.includes('global.sensitive'))
  const canQuery = Boolean(user?.permissions.includes('sql_editor.query'))
  const canAdmin = Boolean(user?.permissions.includes('sql_editor.admin'))
  const canExport = Boolean(user?.permissions.includes('sql_editor.export'))
  const canApplySensitiveAccess = Boolean(user?.permissions.includes('sql_editor.sensitive_apply'))
  const canApplyTicket = Boolean(user?.permissions.includes('tickets.apply'))
  const accessibleConnectionIDs = user?.dbConnectionIds ?? EMPTY_CONNECTION_IDS
  const [connections, setConnections] = useState<DBConnection[]>([])
  const [connectionsLoading, setConnectionsLoading] = useState(true)
  const [connectionsError, setConnectionsError] = useState('')
  const [tabs, setTabs] = useState<EditorTab[]>(() => initialWorkspaceRef.current!.tabs)
  const [activeTabId, setActiveTabId] = useState<string>(() => initialWorkspaceRef.current!.activeTabId)
  const [history, setHistory] = useState<QueryHistoryEntry[]>([])
  const [historyOffset, setHistoryOffset] = useState(0)
  const [historyTotal, setHistoryTotal] = useState(0)
  const [historyRetentionDays, setHistoryRetentionDays] = useState(90)
  const [savedQueries, setSavedQueries] = useState<SavedQuery[]>([])
  const [queryConstraints, setQueryConstraints] = useState(DEFAULT_QUERY_CONSTRAINTS)
  const [runningTabIDs, setRunningTabIDs] = useState<string[]>([])
  const [adminMode, setAdminMode] = useState<{
    tabID: string
    connection: DBConnection
    database: string
    schema: string
    endpoint: string
    credentialRole: string
  } | null>(null)
  const runningControllersRef = useRef<Map<string, AbortController>>(new Map())
  const runningQueryExecutionIDsRef = useRef<Map<string, string>>(new Map())
  const [exportingTabIDs, setExportingTabIDs] = useState<string[]>([])
  const [sensitiveAccessTabIDs, setSensitiveAccessTabIDs] = useState<string[]>([])
  const [savedQueryToDelete, setSavedQueryToDelete] = useState<SavedQuery | null>(null)
  const [saveQueryDialog, setSaveQueryDialog] = useState<SaveQueryDialogState | null>(null)
  const [requestConfirmState, setRequestConfirmState] = useState<QueryRequestConfirmState | null>(null)
  const [exportReason, setExportReason] = useState('')
  const [sensitiveAccessDurationDialog, setSensitiveAccessDurationDialog] = useState<SensitiveAccessDurationDialogState | null>(null)
  const [editorHeights, setEditorHeights] = useState<Record<string, string>>(() => initialWorkspaceRef.current!.editorHeights)
  const [explorerTreeMaxHeight, setExplorerTreeMaxHeight] = useState(EMPTY_RESULT_BLOCK_MIN_HEIGHT)
  const [queryAccessAttentionKeys, setQueryAccessAttentionKeys] = useState<Record<string, number>>({})
  const workspaceOwnerKeyRef = useRef(workspaceOwnerKey)

  useEffect(() => {
    setAdminMode(null)
  }, [activeTabId])

  useEffect(() => {
    if (!workspaceOwnerKey) {
      return
    }
    if (workspaceOwnerKeyRef.current !== workspaceOwnerKey) {
      workspaceOwnerKeyRef.current = workspaceOwnerKey
      const nextDraft = workspaceDraftFromSnapshot(workspaceOwnerKey) ?? {
        tabs: [createTab()],
        activeTabId: '',
        editorHeights: {},
      }
      const nextActiveTabId = nextDraft.activeTabId || nextDraft.tabs[0].id
      setTabs(nextDraft.tabs)
      setActiveTabId(nextActiveTabId)
      setEditorHeights(nextDraft.editorHeights)
      setRunningTabIDs([])
      setExportingTabIDs([])
      setSensitiveAccessTabIDs([])
      setSavedQueryToDelete(null)
      setSaveQueryDialog(null)
      setRequestConfirmState(null)
      setExportReason('')
      setSensitiveAccessDurationDialog(null)
      setQueryAccessAttentionKeys({})
      return
    }
    saveSQLEditorWorkspaceSnapshot({
      ownerKey: workspaceOwnerKey,
      tabs: tabs.map(sanitizeTabForWorkspaceMemory),
      activeTabId,
      editorHeights,
    })
  }, [activeTabId, editorHeights, tabs, workspaceOwnerKey])

  useEffect(() => {
    let active = true

    async function loadConnections() {
      if (!canQuery) {
        setConnections([])
        setConnectionsLoading(false)
        setConnectionsError('')
        return
      }
      setConnectionsLoading(true)
      setConnectionsError('')
      try {
        const response = await listQueryConnections()
        if (!active) {
          return
        }

        setConnections(response.connections)
      } catch (error) {
        if (active) {
          setConnectionsError(error instanceof ApiError ? error.message : i18n.t('sqlEditorPage.errors.connections'))
        }
      } finally {
        if (active) {
          setConnectionsLoading(false)
        }
      }
    }

    void loadConnections()

    return () => {
      active = false
    }
  }, [canQuery])

  useEffect(() => {
    let active = true
    if (!canQuery) {
      setHistory([])
      setSavedQueries([])
      return () => {
        active = false
      }
    }

    async function loadQueryConstraints() {
      try {
        const response = await getQueryConstraints()
        if (active) {
          setQueryConstraints(response)
        }
      } catch {
        if (active) {
          setQueryConstraints(DEFAULT_QUERY_CONSTRAINTS)
        }
      }
    }

    void loadQueryConstraints()

    return () => {
      active = false
    }
  }, [canQuery, pushToast])

  const loadHistoryPage = useCallback(async (offset = 0) => {
    try {
      const response = await listQueryHistory(HISTORY_LIMIT, offset)
      setHistory(response.history)
      setHistoryOffset(response.offset)
      setHistoryTotal(response.total)
      setHistoryRetentionDays(response.retention_days)
    } catch (error) {
      pushToast(error instanceof ApiError ? error.message : i18n.t('sqlEditorPage.errors.history'), 'error')
    }
  }, [pushToast])

  useEffect(() => {
    let active = true
    if (!canQuery) {
      setHistory([])
      setHistoryOffset(0)
      setHistoryTotal(0)
      setHistoryRetentionDays(90)
      setSavedQueries([])
      return () => {
        active = false
      }
    }

    async function loadSavedQueries() {
      try {
        const response = await listSavedQueries()
        if (active) {
          setSavedQueries(response.saved_queries)
        }
      } catch (error) {
        if (active) {
          pushToast(error instanceof ApiError ? error.message : i18n.t('sqlEditorPage.errors.savedQueries'), 'error')
        }
      }
    }

    void listQueryHistory(HISTORY_LIMIT, 0)
      .then((response) => {
        if (active) {
          setHistory(response.history)
          setHistoryOffset(response.offset)
          setHistoryTotal(response.total)
          setHistoryRetentionDays(response.retention_days)
        }
      })
      .catch((error) => {
        if (active) {
          pushToast(error instanceof ApiError ? error.message : i18n.t('sqlEditorPage.errors.history'), 'error')
        }
      })
    void loadSavedQueries()

    return () => {
      active = false
    }
  }, [canQuery, pushToast])

  const activeTab = useMemo(
    () => tabs.find((tab) => tab.id === activeTabId) ?? tabs[0] ?? null,
    [activeTabId, tabs],
  )
  const accessibleConnections = useMemo(() => {
    if (!accessibleConnectionIDs.length) {
      return [] as DBConnection[]
    }

    const accessibleIDSet = new Set(accessibleConnectionIDs)
    return connections.filter((connection) => accessibleIDSet.has(connection.id))
  }, [accessibleConnectionIDs, connections])
  // History and saved queries keep the connection's name as it was. When that connection is gone (deleted,
  // or no longer accessible) a new connection may carry the same name, so the entry says it cannot be used.
  const artifactConnectionLabel = (connectionId: number, name: string) =>
    accessibleConnections.length === 0 || accessibleConnections.some((connection) => connection.id === connectionId)
      ? name
      : t('common.unavailableConnection', { name })
  const activeConnection = useMemo(
    () => accessibleConnections.find((connection) => connection.id === activeTab?.connectionId) ?? null,
    [activeTab?.connectionId, accessibleConnections],
  )
  const activeDatabase = activeTab?.database ?? ''
  const activeSchema = activeTab?.schema ?? ''
  const activeSelectedTable = activeTab?.selectedTable ?? null
  const activeExplorerNodes = activeTab?.explorerNodes ?? EMPTY_ASSET_TREE_NODES
  const activeSearchTreeNodes = activeTab?.searchTreeNodes ?? EMPTY_ASSET_TREE_NODES
  const activeExplorerSearch = activeTab?.explorerSearch ?? ''
  const activeSearchingAssets = activeTab?.searchingAssets ?? false
  const activeSearchIndexStatus = activeTab?.searchIndexStatus ?? 'idle'
  const activeSearchIndexError = activeTab?.searchIndexError ?? ''
  const activeSearchIndexTruncated = activeTab?.searchIndexTruncated ?? false
  const debouncedExplorerSearch = useDebouncedValue(activeExplorerSearch, 350)
  const activeAssetPickerOpen = activeTab?.assetPickerOpen ?? false
  const activeAssetPickerSearch = activeTab?.assetPickerSearch ?? ''
  const activeResultView = activeTab?.resultView ?? 'result'
  const activeObjectMetaTab = activeTab?.objectMetaTab ?? 'columns'
  const activeColumns = activeTab?.columns ?? EMPTY_METADATA_COLUMNS
  const activeDefinition = activeTab?.definition ?? null
  const activeColumnsLoading = activeTab?.columnsLoading ?? false
  const activeDefinitionLoading = activeTab?.definitionLoading ?? false
  const activeColumnFilterOpen = activeTab?.columnFilterOpen ?? false
  const activeVisibleColumnIndexes = activeTab?.visibleColumnIndexes ?? null
  const activeSelectedSQL = activeTab?.selectedSQL ?? ''
  const activeExecutionSQL = activeSelectedSQL.trim() || activeTab?.sql.trim() || ''
  const activeContextSchema = queryContextSchemaName(activeConnection, activeSchema)
  const activeResultMatchesSQL = Boolean(
    activeTab?.result?.query_context_token &&
    activeTab.executedSQL &&
    activeTab.executedSQL === activeExecutionSQL &&
    activeTab.executedConnectionId === activeTab.connectionId &&
    activeTab.executedDatabase === activeDatabase &&
    activeTab.executedSchema === activeContextSchema,
  )
  const activeResultHasSensitiveColumns = (activeTab?.result?.sensitive_column_indexes?.length ?? 0) > 0
  const activeSensitiveAccessDuration = activeTab?.sensitiveAccessDuration ?? DEFAULT_SENSITIVE_ACCESS_DURATION_MINUTES
  const activeResultPage = activeTab?.resultPage ?? 1
  const filteredExplorerNodes = useMemo(
    () => (activeExplorerSearch.trim() ? activeSearchTreeNodes : filterAssetTree(activeExplorerNodes, activeExplorerSearch)),
    [activeExplorerNodes, activeExplorerSearch, activeSearchTreeNodes],
  )
  const renderedExplorerNodes = useMemo(() => {
    if (filteredExplorerNodes.length === 1 && filteredExplorerNodes[0].kind === 'connection') {
      return filteredExplorerNodes[0].children
    }
    return filteredExplorerNodes
  }, [filteredExplorerNodes])
  const activeExplorerRootLoading = activeExplorerNodes.length === 1 && activeExplorerNodes[0].kind === 'connection' && activeExplorerNodes[0].loading
  const filteredConnections = useMemo(() => {
    const keyword = activeAssetPickerSearch.trim().toLowerCase()
    if (!keyword) {
      return accessibleConnections
    }
    return accessibleConnections.filter((connection) =>
      connection.name.toLowerCase().includes(keyword) ||
      connection.db_type.toLowerCase().includes(keyword) ||
      (connection.database_name ?? '').toLowerCase().includes(keyword),
    )
  }, [accessibleConnections, activeAssetPickerSearch])
  const groupedAssetPickerConnections = useMemo(() => {
    const groups = new Map<string, DBConnection[]>()
    filteredConnections.forEach((connection) => {
      groups.set(connection.db_type, [...(groups.get(connection.db_type) ?? []), connection])
    })

    return Array.from(groups.entries())
      .sort(([leftType], [rightType]) => {
        const orderDiff = getConnectionGroupOrder(leftType) - getConnectionGroupOrder(rightType)
        return orderDiff || formatConnectionGroupLabel(leftType).localeCompare(formatConnectionGroupLabel(rightType))
      })
      .map(([dbType, groupConnections]) => ({
        dbType,
        label: formatConnectionGroupLabel(dbType),
        connections: [...groupConnections].sort((left, right) => left.name.localeCompare(right.name)),
      }))
  }, [filteredConnections])
  // With many connections the list opens as a few group headings instead of one long column; a search
  // opens every group so its matches show. Nothing is hidden: every connection stays one click away.
  const connectionGroupsCollapsedByDefault = accessibleConnections.length > CONNECTION_GROUP_COLLAPSE_THRESHOLD && !activeAssetPickerSearch.trim()
  const isConnectionGroupCollapsed = (dbType: string) => connectionGroupToggles[dbType] ?? connectionGroupsCollapsedByDefault
  const renderConnectionPicker = () => (
    <>
                  <div className="flex items-center rounded-lg border border-border bg-panel px-2 transition focus-within:border-border-strong">
                    <div className="min-w-0 flex-1">
                      <SearchInput
                        aria-label={t('sqlEditorPage.assetPickerSearch')}
                        value={activeAssetPickerSearch}
                        onChange={(event) => updateActiveTab({ assetPickerSearch: event.target.value })}
                        placeholder={t('sqlEditorPage.searchAssets')}
                        wrapperClassName="h-8 rounded-none border-0 bg-transparent px-0 shadow-none focus-within:border-transparent"
                      />
                    </div>
                    <button
                      type="button"
                      aria-label={t('sqlEditorPage.reloadInstances')}
                      title={t('sqlEditorPage.reloadInstances')}
                      onClick={() => void handleReloadConnections()}
                      disabled={!canQuery || connectionsLoading}
                      className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-muted transition hover:bg-panel-soft hover:text-ink disabled:cursor-not-allowed disabled:opacity-40"
                    >
                      <RefreshCw className={`h-3.5 w-3.5 ${connectionsLoading ? 'animate-spin' : ''}`} />
                    </button>
                  </div>
                  <div className="mt-3 max-h-[440px] overflow-auto">
                    {filteredConnections.length === 0 ? (
                      <p className="px-1 py-2 text-[12px] text-muted">{t('sqlEditorPage.noMatchingAssets')}</p>
                    ) : (
                      <div>
                        {groupedAssetPickerConnections.map((group) => (
                          <div key={group.dbType} className="border-t border-border first:border-t-0">
                            <button
                              type="button"
                              aria-expanded={!isConnectionGroupCollapsed(group.dbType)}
                              onClick={() => setConnectionGroupToggles((current) => ({ ...current, [group.dbType]: !isConnectionGroupCollapsed(group.dbType) }))}
                              className="flex w-full items-center gap-1.5 rounded-lg px-2 py-1.5 text-left text-[12px] font-medium text-muted hover:bg-panel-soft/70 hover:text-ink"
                            >
                              {isConnectionGroupCollapsed(group.dbType) ? <ChevronRight className="h-3.5 w-3.5 shrink-0" /> : <ChevronDown className="h-3.5 w-3.5 shrink-0" />}
                              <span className="min-w-0 flex-1 truncate">{group.label}</span>
                              <span className="tabular-nums text-faint">{group.connections.length}</span>
                            </button>
                            {isConnectionGroupCollapsed(group.dbType) ? null : (
                            <div className="grid gap-0.5 pb-1.5">
                              {group.connections.map((connection) => {
                                const selected = activeConnection?.id === connection.id
                                return (
                                  <button
                                    key={connection.id}
                                    type="button"
                                    onClick={(event) => {
                                      const x = event.clientX
                                      const y = event.clientY
                                      void copyToClipboard(connection.name).then((copied) => {
                                        if (copied) {
                                          showCopiedIndicator(x, y)
                                        }
                                      })
                                      handleSelectConnection(connection)
                                    }}
                                    className={`flex w-full items-center rounded-lg px-3 py-1.5 text-left text-[12px] ${
                                      selected
                                        ? 'bg-panel-soft text-ink ring-1 ring-border'
                                        : 'text-ink hover:bg-panel-soft'
                                    }`}
                                  >
                                    <span className="min-w-0 flex-1 break-words font-medium" title={connection.name}>{connection.name}</span>
                                  </button>
                                )
                              })}
                            </div>
                            )}
                          </div>
                        ))}
                      </div>
                    )}
                  </div>
    </>
  )
  const activeTabRunning = activeTab ? runningTabIDs.includes(activeTab.id) : false
  const activeAdminMode = adminMode?.tabID === activeTab?.id ? adminMode : null
  const activeTabCanStop = activeTabRunning && activeConnection?.db_type !== 'redis'
  const activeTabExporting = activeTab ? exportingTabIDs.includes(activeTab.id) : false
  const activeTabCreatingSensitiveAccess = activeTab ? sensitiveAccessTabIDs.includes(activeTab.id) : false
  const activeQueryAccessAttentionKey = activeTab ? queryAccessAttentionKeys[activeTab.id] : undefined
  const activeEditorHeight = activeTab ? (editorHeights[activeTab.id] ?? `${EDITOR_MIN_HEIGHT}px`) : `${EDITOR_MIN_HEIGHT}px`
  const queryConstraintBadges = useMemo(() => {
    return {
      limit: queryConstraints.default_limit,
      timeoutSeconds: effectiveTimeoutSeconds(queryConstraints, activeConnection),
    }
  }, [activeConnection, queryConstraints])
  const requestConfirmLoading = requestConfirmState
    ? requestConfirmState.kind === 'export'
      ? exportingTabIDs.includes(requestConfirmState.tabID)
      : sensitiveAccessTabIDs.includes(requestConfirmState.tabID)
    : false

  const activeTabID = activeTab?.id
  const updateTabByID = useCallback((tabID: string, patch: Partial<EditorTab>) => {
    setTabs((currentTabs) => currentTabs.map((tab) => {
      if (tab.id !== tabID || !hasTabPatchChanges(tab, patch)) {
        return tab
      }
      return { ...tab, ...patch }
    }))
  }, [])

  const updateActiveTab = useCallback((patch: Partial<EditorTab>) => {
    if (!activeTabID) {
      return
    }

    updateTabByID(activeTabID, patch)
  }, [activeTabID, updateTabByID])

  const updateActiveTabExplorerNodes = useCallback((updater: (nodes: AssetTreeNode[]) => AssetTreeNode[]) => {
    if (!activeTabID) {
      return
    }
    setTabs((currentTabs) => currentTabs.map((tab) => (
      tab.id === activeTabID
        ? (() => {
            const nextNodes = updater(tab.explorerNodes)
            return nextNodes === tab.explorerNodes ? tab : { ...tab, explorerNodes: nextNodes }
          })()
        : tab
    )))
  }, [activeTabID])

  const updateActiveTabSearchTreeNodes = useCallback((updater: (nodes: AssetTreeNode[]) => AssetTreeNode[]) => {
    if (!activeTabID) {
      return
    }
    setTabs((currentTabs) => currentTabs.map((tab) => (
      tab.id === activeTabID
        ? (() => {
            const nextNodes = updater(tab.searchTreeNodes)
            return nextNodes === tab.searchTreeNodes ? tab : { ...tab, searchTreeNodes: nextNodes }
          })()
        : tab
    )))
  }, [activeTabID])

  const loadSearchIndexForTab = useCallback((tabID: string, connection: DBConnection) => {
    updateTabByID(tabID, {
      searchIndexStatus: 'loading',
      searchIndexError: '',
      searchIndexTruncated: false,
      searchIndexSkippedDatabases: [],
    })

    void listMetadataSearchIndex(connection.id)
      .then((response) => {
        updateTabByID(tabID, {
          searchIndexStatus: 'ready',
          searchIndexItems: response.items,
          searchIndexTruncated: response.truncated,
          searchIndexSkippedDatabases: response.skipped_databases ?? [],
          searchIndexError: '',
        })
      })
      .catch((error) => {
        updateTabByID(tabID, {
          searchIndexStatus: 'error',
          searchIndexItems: [],
          searchIndexTruncated: false,
          searchIndexError: error instanceof ApiError ? error.message : i18n.t('sqlEditorPage.errors.searchIndex'),
        })
      })
  }, [updateTabByID])

  useEffect(() => {
    if (connectionsLoading) {
      return
    }
    if (accessibleConnectionIDs.length > 0 && connections.length === 0) {
      return
    }

    if (accessibleConnections.length === 0) {
      setTabs((currentTabs) => {
        let changed = false
        const nextTabs = currentTabs.map((tab) => {
          if (tab.connectionId === null) {
            return tab
          }
          changed = true
          return { ...tab, connectionId: null }
        })
        return changed ? nextTabs : currentTabs
      })
      return
    }

    const accessibleIDSet = new Set(accessibleConnections.map((connection) => connection.id))
    setTabs((currentTabs) => {
      let changed = false
      const nextTabs = currentTabs.map((tab) => {
        if (tab.connectionId !== null && !accessibleIDSet.has(tab.connectionId)) {
          changed = true
          return { ...tab, connectionId: null }
        }
        return tab
      })
      return changed ? nextTabs : currentTabs
    })
  }, [accessibleConnectionIDs.length, accessibleConnections, connections.length, connectionsLoading])

  useEffect(() => {
    if (!activeConnection) {
      return
    }

    const nextExplorerNodes = updateAssetTreeNode(
      [createConnectionNode(activeConnection, activeConnection.id)],
      `connection-${activeConnection.id}`,
      (node) => node,
    )

    updateActiveTabExplorerNodes((current) => {
      const existing = current[0]
      if (existing && existing.connectionId === activeConnection.id) {
        return current
      }
      return nextExplorerNodes
    })
    if (activeTab?.searchTreeNodes.length) {
      updateActiveTab({ searchTreeNodes: [] })
    }
  }, [activeConnection, activeTab?.searchTreeNodes.length, updateActiveTab, updateActiveTabExplorerNodes])

  useEffect(() => {
    const keyword = debouncedExplorerSearch.trim()
    if (!keyword || !activeConnection) {
      if (activeTab?.searchTreeNodes.length || activeTab?.searchingAssets) {
        updateActiveTab({ searchTreeNodes: [], searchingAssets: false })
      }
      return
    }
    if (keyword.length < SEARCH_INDEX_MIN_KEYWORD_LENGTH) {
      if (activeTab?.searchTreeNodes.length || activeTab?.searchingAssets) {
        updateActiveTab({ searchTreeNodes: [], searchingAssets: false })
      }
      return
    }
    if (activeTab?.searchIndexStatus !== 'ready') {
      if (activeTab?.searchTreeNodes.length || !activeTab?.searchingAssets) {
        updateActiveTab({ searchTreeNodes: [], searchingAssets: activeTab?.searchIndexStatus === 'loading' })
      }
      return
    }

    const nodes = buildSearchTreeFromIndex(
      activeConnection,
      activeTab.searchIndexItems,
      keyword,
      activeDatabase,
      activeSchema,
      activeSelectedTable,
    )
    updateActiveTab({ searchTreeNodes: nodes, searchingAssets: false })
  }, [activeConnection, activeDatabase, activeSchema, activeSelectedTable, activeTab?.id, activeTab?.searchIndexItems, activeTab?.searchIndexStatus, activeTab?.searchTreeNodes.length, activeTab?.searchingAssets, debouncedExplorerSearch, updateActiveTab])

  useEffect(() => {
    if (!activeExplorerSearch.trim()) {
      return
    }

    updateActiveTabSearchTreeNodes((current) =>
      syncAssetTreeActiveStates(current, activeTab?.connectionId ?? null, activeDatabase, activeSchema, activeSelectedTable),
    )
  }, [activeDatabase, activeExplorerSearch, activeSchema, activeSelectedTable, activeTab?.connectionId, updateActiveTabSearchTreeNodes])

  useEffect(() => {
    if (!activeTabID || !activeConnection || activeSearchIndexStatus !== 'idle') {
      return
    }
    loadSearchIndexForTab(activeTabID, activeConnection)
  }, [activeConnection, activeSearchIndexStatus, activeTabID, loadSearchIndexForTab])

  useEffect(() => {
    updateActiveTabExplorerNodes((current) =>
      syncAssetTreeActiveStates(current, activeTab?.connectionId ?? null, activeDatabase, activeSchema, activeSelectedTable),
    )
  }, [activeDatabase, activeSchema, activeSelectedTable, activeTab?.connectionId, activeTab?.id, updateActiveTabExplorerNodes])

  useEffect(() => {
    if (!activeTabID || !activeTab?.connectionId || !activeSelectedTable || activeConnection?.db_type === 'redis') {
      return
    }

    let active = true
    const connectionId = activeTab.connectionId
    const schema = activeSelectedTable.schema
    const table = activeSelectedTable.name

    if (!schema) {
      updateActiveTab({ columns: [], definition: null })
      return
    }
    const schemaName = schema

    async function loadObjectMeta() {
      updateActiveTab({
        columnsLoading: true,
        definitionLoading: true,
        metadataError: '',
      })
      try {
        const [columnsResponse, definitionResponse] = await Promise.all([
          listMetadataColumns(connectionId, schemaName, table, activeDatabase || undefined),
          listMetadataDefinition(connectionId, schemaName, table, activeDatabase || undefined),
        ])
        if (active) {
          updateTabByID(activeTabID, {
            columns: columnsResponse.columns,
            definition: definitionResponse,
          })
        }
      } catch (error) {
        if (active) {
          updateTabByID(activeTabID, {
            metadataError: formatMetadataError(error),
            columns: [],
            definition: null,
          })
        }
      } finally {
        if (active) {
          updateTabByID(activeTabID, {
            columnsLoading: false,
            definitionLoading: false,
          })
        }
      }
    }

    void loadObjectMeta()

    return () => {
      active = false
    }
  }, [activeConnection?.db_type, activeDatabase, activeSelectedTable, activeTab?.connectionId, activeTabID, updateActiveTab, updateTabByID])

  async function loadNodeChildren(node: AssetTreeNode) {
    const connection = connections.find((item) => item.id === node.connectionId)
    if (!connection) {
      return
    }

    updateActiveTabExplorerNodes((current) =>
      updateAssetTreeNode(current, node.id, (target) => ({ ...target, loading: true, expanded: true })),
    )
    updateActiveTab({ metadataError: '' })

    try {
      let children: AssetTreeNode[] = []

      if (node.kind === 'connection') {
        if (connection.db_type === 'redis') {
          const response = await listMetadata(connection.id)
          children = response.items.map((item) => ({
            id: `redis-db-${connection.id}-${item.name}`,
            kind: 'redis_db',
            connectionId: connection.id,
            label: `DB ${item.name}`,
            database: item.name,
            schema: item.name,
            active: false,
            selectable: true,
            expanded: false,
            loaded: true,
            loading: false,
            item,
            children: [],
          }))
        } else {
          const response = await listMetadata(connection.id)
          children = response.items.map((item) => ({
            id: `database-${connection.id}-${item.name}`,
            kind: 'database',
            connectionId: connection.id,
            label: item.name,
            database: item.name,
            schema: item.schema,
            active: false,
            selectable: true,
            expanded: false,
            loaded: false,
            loading: false,
            item,
            children: [],
          }))
        }
      } else if (node.kind === 'database') {
        const response = await listMetadata(connection.id, { database: node.database || node.label })
        if (connection.db_type === 'postgres') {
          children = response.items.map((item) => ({
            id: `schema-${connection.id}-${node.label}-${item.name}`,
            kind: 'schema',
            connectionId: connection.id,
            label: item.name,
            database: node.database || node.label,
            schema: item.name,
            active: false,
            selectable: true,
            expanded: false,
            loaded: false,
            loading: false,
            item,
            children: [],
          }))
        } else {
          children = response.items.map((item) => ({
            id: `table-${connection.id}-${node.label}-${item.schema}-${item.name}`,
            kind: 'table',
            connectionId: connection.id,
            label: item.name,
            database: node.database || node.label,
            schema: item.schema,
            active: false,
            selectable: true,
            expanded: false,
            loaded: true,
            loading: false,
            item,
            children: [],
          }))
        }
      } else if (node.kind === 'schema') {
        const response = await listMetadata(connection.id, {
          database: node.database,
          schema: node.schema || node.label,
        })
        children = response.items.map((item) => ({
          id: `table-${connection.id}-${node.database}-${item.schema}-${item.name}`,
          kind: 'table',
          connectionId: connection.id,
          label: item.name,
          database: node.database,
          schema: item.schema,
          active: false,
          selectable: true,
          expanded: false,
          loaded: true,
          loading: false,
          item,
          children: [],
        }))
      }

      updateActiveTabExplorerNodes((current) =>
        syncAssetTreeActiveStates(
          updateAssetTreeNode(current, node.id, (target) => ({
            ...target,
            children,
            expanded: true,
            loaded: true,
            loading: false,
          })),
          activeTab?.connectionId ?? null,
          activeDatabase,
          activeSchema,
          activeSelectedTable,
        ),
      )
    } catch (error) {
      updateActiveTab({ metadataError: formatMetadataError(error) })
      updateActiveTabExplorerNodes((current) =>
        updateAssetTreeNode(current, node.id, (target) => ({ ...target, loading: false, expanded: true })),
      )
    }
  }

  function handleAddTab() {
    if (tabs.length >= MAX_EDITOR_TABS) {
      pushToast(i18n.t('sqlEditorPage.messages.maxTabs', { max: MAX_EDITOR_TABS }), 'info')
      return
    }
    const nextTab = createTab(getNextTabSeed(tabs))
    setTabs((current) => [...current, nextTab])
    setEditorHeights((current) => ({
      ...current,
      [nextTab.id]: `${measureEditorHeight(editorContainerRef.current, nextTab.sql)}px`,
    }))
    setActiveTabId(nextTab.id)
  }

  function handleSelectTab(tab: EditorTab) {
    if (tab.id === activeTabId) {
      return
    }
    setEditorHeights((current) => {
      const nextValue = `${measureEditorHeight(editorContainerRef.current, tab.sql)}px`
      if (current[tab.id] === nextValue) {
        return current
      }
      return {
        ...current,
        [tab.id]: nextValue,
      }
    })
    setActiveTabId(tab.id)
  }

  function handleCloseTab(id: string) {
    setTabs((currentTabs) => {
      if (currentTabs.length === 1) {
        const replacement = createTab()
        setActiveTabId(replacement.id)
        return [replacement]
      }

      const nextTabs = currentTabs.filter((tab) => tab.id !== id)
      if (activeTabId === id) {
        setActiveTabId(nextTabs[Math.max(0, currentTabs.findIndex((tab) => tab.id === id) - 1)].id)
      }
      return nextTabs
    })
  }

  async function executeEditorSQL(mode: 'run' | 'explain') {
    if (!canQuery) {
      updateActiveTab({ error: i18n.t('sqlEditorPage.errors.queryPermission') })
      return
    }
    const sqlToExecute = activeExecutionSQL
    if (!activeTab?.connectionId || !sqlToExecute) {
      updateActiveTab({ error: i18n.t('sqlEditorPage.errors.queryRequired') })
      return
    }

    const tabID = activeTab.id
    const tabSnapshot = activeTab
    const connectionSnapshot = activeConnection

    const controller = new AbortController()
    const queryExecutionID = createQueryExecutionID()
    runningControllersRef.current.set(tabID, controller)
    runningQueryExecutionIDsRef.current.set(tabID, queryExecutionID)
    setRunningTabIDs((current) => (current.includes(tabID) ? current : [...current, tabID]))
    updateTabByID(tabID, { error: '' })

    try {
      const finalSQL = mode === 'explain' ? buildExplainSQL(sqlToExecute) : sqlToExecute
      const result = await executeQuery(buildQueryPayload(tabSnapshot, finalSQL, connectionSnapshot ?? null, queryExecutionID), controller.signal)

      updateTabByID(tabID, {
        result,
        executedSQL: finalSQL,
        executedConnectionId: tabSnapshot.connectionId,
        executedDatabase: tabSnapshot.database,
        executedSchema: queryContextSchemaName(connectionSnapshot ?? null, tabSnapshot.schema),
        error: '',
        lastRunAt: new Date().toISOString(),
        resultView: 'result',
      })
      void loadHistoryPage(0)
      pushToast(mode === 'explain' ? i18n.t('sqlEditorPage.messages.explainCompleted') : i18n.t('sqlEditorPage.messages.queryCompleted'), 'success')
    } catch (error) {
      if (controller.signal.aborted) {
        updateTabByID(tabID, { error: '' })
        pushToast(i18n.t('sqlEditorPage.messages.queryStopped'), 'info')
        return
      }
      const message = error instanceof ApiError || error instanceof Error ? error.message : i18n.t('sqlEditorPage.errors.queryExecution')
      updateTabByID(tabID, {
        error: message,
        result: null,
        executedSQL: null,
        executedConnectionId: null,
        executedDatabase: '',
        executedSchema: '',
      })
      if (tabSnapshot.connectionId && isQueryAccessDeniedMessage(message)) {
        setQueryAccessAttentionKeys((current) => ({
          ...current,
          [tabID]: (current[tabID] ?? 0) + 1,
        }))
      }
    } finally {
      runningControllersRef.current.delete(tabID)
      runningQueryExecutionIDsRef.current.delete(tabID)
      setRunningTabIDs((current) => current.filter((id) => id !== tabID))
    }
  }

  function handleRunQuery() {
    void executeEditorSQL('run')
  }

  async function handleToggleAdminMode() {
    if (activeAdminMode) {
      setAdminMode(null)
      return
    }
    if (!canAdmin || !activeTab?.connectionId || !activeConnection) return
    try {
      const response = await activateAdminMode(activeTab.connectionId)
      setAdminMode({
        tabID: activeTab.id,
        connection: activeConnection,
        database: activeDatabase,
        schema: activeSchema,
        endpoint: response.endpoint,
        credentialRole: response.credential_role,
      })
    } catch (error) {
      pushToast(error instanceof Error ? error.message : i18n.t('sqlEditorPage.errors.adminMode'), 'error')
    }
  }

  function handleExplainQuery() {
    void executeEditorSQL('explain')
  }

  function handleStopQuery() {
    if (!activeTab) {
      return
    }
    const queryExecutionID = runningQueryExecutionIDsRef.current.get(activeTab.id)
    if (queryExecutionID) {
      void cancelQueryExecution(queryExecutionID).catch(() => undefined)
    }
    runningControllersRef.current.get(activeTab.id)?.abort()
  }

  function openQueryAccessTicket() {
    if (!canApplyTicket) {
      return
    }
    if (!activeTab?.connectionId) {
      pushToast(i18n.t('sqlEditorPage.messages.selectConnection'), 'info')
      return
    }

    navigate(buildQueryAccessTicketURL({
      connectionId: activeTab.connectionId,
      database: activeTab.database || undefined,
      tableName: activeTab.selectedTable?.name || undefined,
    }))
  }

  function handleFormatSQL() {
    if (!activeTab) {
      return
    }

    const tabID = activeTab.id
    const sourceSQL = activeTab.sql
    const selectedSQL = activeSelectedSQL.trim()
    const targetSQL = selectedSQL || sourceSQL.trim()
    if (!targetSQL) {
      return
    }

    try {
      const startedAt = performance.now()
      const formatterStartedAt = performance.now()
      const formatted = formatSQL(targetSQL, {
        language: getSQLFormatterDialect(activeConnection ?? null),
        keywordCase: 'upper',
      }).trimEnd()
      const formatterMs = performance.now() - formatterStartedAt
      const nextSQL = selectedSQL
        ? replaceSelectedSQL(sourceSQL, activeSelectedSQL, formatted)
        : formatted

      if (nextSQL === sourceSQL) {
        logSQLFormatProfile('noop', {
          tabID,
          sourceLength: sourceSQL.length,
          selectedLength: activeSelectedSQL.length,
          targetLength: targetSQL.length,
          formatterMs,
        })
        return
      }

      const profile: SQLFormatProfile = {
        id: ++formatProfileIDRef.current,
        tabID,
        startedAt,
        sourceLength: sourceSQL.length,
        selectedLength: activeSelectedSQL.length,
        targetLength: targetSQL.length,
        nextLength: nextSQL.length,
        formatterMs,
        stateScheduleMs: performance.now() - startedAt,
        expectedSQL: nextSQL,
      }
      formatProfileRef.current = profile
      logSQLFormatProfile('scheduled', {
        id: profile.id,
        tabID,
        sourceLength: profile.sourceLength,
        selectedLength: profile.selectedLength,
        targetLength: profile.targetLength,
        nextLength: profile.nextLength,
        formatterMs: Number(profile.formatterMs.toFixed(2)),
        stateScheduleMs: Number((profile.stateScheduleMs ?? 0).toFixed(2)),
      })

      updateTabByID(tabID, { sql: nextSQL, error: '', selectedSQL: '' })
    } catch (error) {
      const message = error instanceof Error ? error.message : 'SQL formatting failed.'
      pushToast(message, 'error')
    }
  }

  function buildRequestConfirmState(
    kind: QueryRequestConfirmState['kind'],
    options?: {
      tabID?: string
      sensitiveAccessDuration?: number
    },
  ): QueryRequestConfirmState | null {
    const sourceTab = tabs.find((tab) => tab.id === (options?.tabID ?? activeTab?.id)) ?? null
    const sourceConnection = sourceTab
      ? accessibleConnections.find((connection) => connection.id === sourceTab.connectionId) ?? null
      : null
    const sourceSQL = sourceTab?.selectedSQL.trim() || sourceTab?.sql.trim() || ''

    if (!sourceTab?.connectionId || !sourceConnection || !sourceSQL) {
      return null
    }
    const queryContextToken = sourceTab.result?.query_context_token ?? ''
    const contextSchema = queryContextSchemaName(sourceConnection, sourceTab.schema)
    if (
      !queryContextToken ||
      sourceTab.executedSQL !== sourceSQL ||
      sourceTab.executedConnectionId !== sourceTab.connectionId ||
      sourceTab.executedDatabase !== sourceTab.database ||
      sourceTab.executedSchema !== contextSchema
    ) {
      return null
    }

    return {
      kind,
      tabID: sourceTab.id,
      connectionId: sourceTab.connectionId,
      connectionName: sourceConnection.name,
      connectionType: sourceConnection.db_type,
      database: sourceTab.database,
      schema: sourceTab.schema,
      contextSchema,
      tableName: sourceTab.selectedTable?.name ?? '',
      sql: sourceSQL,
      queryContextToken,
      sensitiveAccessDuration: options?.sensitiveAccessDuration ?? sourceTab.sensitiveAccessDuration,
    }
  }

  function openExportConfirm() {
    if (!canExport) {
      return
    }
    const state = buildRequestConfirmState('export')
    if (!state) {
      pushToast(i18n.t('sqlEditorPage.messages.runBeforeExport'), 'info', { placement: 'center' })
      return
    }
    setRequestConfirmState(state)
  }

  function openSensitiveAccessConfirm() {
    if (!canApplySensitiveAccess) {
      return
    }
    if (activeConnection?.db_type !== 'mysql') {
      pushToast(i18n.t('sqlEditorPage.messages.sensitiveMySQLOnly'), 'info', { placement: 'center' })
      return
    }

    if (!activeTab) {
      return
    }

    setSensitiveAccessDurationDialog({
      tabID: activeTab.id,
      value: String(activeSensitiveAccessDuration),
      error: '',
    })
  }

  function handleSensitiveAccessDurationContinue() {
    if (!sensitiveAccessDurationDialog) {
      return
    }

    const validation = validateSensitiveAccessDurationInput(sensitiveAccessDurationDialog.value)
    if ('error' in validation) {
      const errorMessage = validation.error ?? 'Invalid duration.'
      setSensitiveAccessDurationDialog((current) => (current ? { ...current, error: errorMessage } : current))
      return
    }

    updateTabByID(sensitiveAccessDurationDialog.tabID, { sensitiveAccessDuration: validation.minutes })
    const state = buildRequestConfirmState('sensitive-access', {
      tabID: sensitiveAccessDurationDialog.tabID,
      sensitiveAccessDuration: validation.minutes,
    })
    if (!state) {
      pushToast(i18n.t('sqlEditorPage.messages.runBeforeSensitive'), 'info', { placement: 'center' })
      setSensitiveAccessDurationDialog(null)
      return
    }

    setSensitiveAccessDurationDialog(null)
    setRequestConfirmState(state)
  }

  async function handleConfirmRequest() {
    if (!requestConfirmState) {
      return
    }

    const {
      kind,
      tabID,
      connectionId,
      sql,
      database,
      contextSchema,
      queryContextToken,
      sensitiveAccessDuration,
    } = requestConfirmState
    const sourceTab = tabs.find((tab) => tab.id === tabID) ?? null
    if (
      !queryContextToken ||
      sourceTab?.executedSQL !== sql ||
      sourceTab.executedConnectionId !== connectionId ||
      sourceTab.executedDatabase !== database ||
      sourceTab.executedSchema !== contextSchema
    ) {
      pushToast(i18n.t('sqlEditorPage.messages.runBeforeRequest'), 'info', { placement: 'center' })
      setRequestConfirmState(null)
      return
    }

    const reason = exportReason.trim()
    if (!reason) {
      pushToast(kind === 'export' ? i18n.t('sqlEditorPage.messages.exportReasonRequired') : i18n.t('sqlEditorPage.messages.accessReasonRequired'), 'info', { placement: 'center' })
      return
    }

    if (kind === 'export') {
      setExportingTabIDs((current) => (current.includes(tabID) ? current : [...current, tabID]))
      try {
        const response = await createExportRequest({
          db_connection_id: connectionId,
          sql_content: sql,
          database_name: database || undefined,
          schema_name: contextSchema || undefined,
          query_context_token: queryContextToken,
          reason,
        })
        pushToast(i18n.t('sqlEditorPage.messages.exportCreated', { ticketNo: response.ticket_no }), 'success', { placement: 'center' })
        setRequestConfirmState(null)
        setExportReason('')
      } catch (error) {
        pushToast(error instanceof ApiError ? error.message : i18n.t('sqlEditorPage.errors.exportRequest'), 'error')
      } finally {
        setExportingTabIDs((current) => current.filter((id) => id !== tabID))
      }
      return
    }

    setSensitiveAccessTabIDs((current) => (current.includes(tabID) ? current : [...current, tabID]))
    try {
      const response = await createSensitiveAccessTicket({
        db_connection_id: connectionId,
        sql_content: sql,
        database_name: database || undefined,
        schema_name: contextSchema || undefined,
        approved_duration_minutes: sensitiveAccessDuration,
        query_context_token: queryContextToken,
        reason,
      })
      pushToast(i18n.t('sqlEditorPage.messages.sensitiveCreated', { ticketNo: response.ticket_no }), 'success', { placement: 'center' })
      setRequestConfirmState(null)
      setExportReason('')
    } catch (error) {
      pushToast(error instanceof ApiError ? error.message : i18n.t('sqlEditorPage.errors.sensitiveRequest'), 'error')
    } finally {
      setSensitiveAccessTabIDs((current) => current.filter((id) => id !== tabID))
    }
  }

  function findSavedQueryBySignature(params: {
    connectionId: number
    sql: string
    database: string
    schema: string
    redisDbIndex?: number
  }) {
    return savedQueries.find((item) =>
      item.db_connection_id === params.connectionId &&
      item.sql_content === params.sql &&
      (item.database_name ?? '') === params.database &&
      (item.schema_name ?? '') === params.schema &&
      (item.redis_db_index ?? null) === (params.redisDbIndex ?? null),
    )
  }

  function openSaveQueryDialog() {
    const sourceSQL = activeExecutionSQL
    if (!canQuery || !activeTab?.connectionId || !sourceSQL) {
      return
    }

    const redisDbIndex = activeConnection?.db_type === 'redis' && activeDatabase ? Number(activeDatabase) : undefined
    if (findSavedQueryBySignature({
      connectionId: activeTab.connectionId,
      sql: sourceSQL,
      database: activeDatabase,
      schema: activeSchema,
      redisDbIndex,
    })) {
      pushToast(i18n.t('sqlEditorPage.messages.alreadySaved'), 'info')
      return
    }

    if (savedQueries.length >= SAVED_QUERY_LIMIT) {
      pushToast(i18n.t('sqlEditorPage.messages.maxSaved', { max: SAVED_QUERY_LIMIT }), 'error')
      return
    }

    setSaveQueryDialog({
      tabID: activeTab.id,
      label: '',
      error: '',
      connectionId: activeTab.connectionId,
      database: activeDatabase,
      schema: activeSchema,
      redisDbIndex,
      sql: sourceSQL,
    })
  }

  async function handleConfirmSaveQuery() {
    if (!saveQueryDialog) {
      return
    }
    const label = saveQueryDialog.label.trim()
    if (!label) {
      setSaveQueryDialog((current) => current ? { ...current, error: i18n.t('sqlEditorPage.errors.aliasRequired') } : current)
      return
    }
    if (label.length > SAVED_QUERY_LABEL_MAX_LENGTH) {
      setSaveQueryDialog((current) => current ? { ...current, error: i18n.t('sqlEditorPage.errors.aliasLength', { max: SAVED_QUERY_LABEL_MAX_LENGTH }) } : current)
      return
    }

    if (findSavedQueryBySignature({
      connectionId: saveQueryDialog.connectionId,
      sql: saveQueryDialog.sql,
      database: saveQueryDialog.database,
      schema: saveQueryDialog.schema,
      redisDbIndex: saveQueryDialog.redisDbIndex,
    })) {
      pushToast(i18n.t('sqlEditorPage.messages.alreadySaved'), 'info')
      setSaveQueryDialog(null)
      return
    }

    try {
      const created = await createSavedQuery({
        label,
        db_connection_id: saveQueryDialog.connectionId,
        database: saveQueryDialog.database || undefined,
        schema: saveQueryDialog.schema || undefined,
        redis_db_index: saveQueryDialog.redisDbIndex,
        sql_content: saveQueryDialog.sql,
      })
      setSavedQueries((current) => [created, ...current].slice(0, SAVED_QUERY_LIMIT))
      setSaveQueryDialog(null)
    } catch (error) {
      pushToast(error instanceof ApiError ? error.message : i18n.t('sqlEditorPage.errors.saveQuery'), 'error')
      return
    }
    pushToast(i18n.t('sqlEditorPage.messages.savedAdded'), 'success')
  }

  const applySavedQuery = useCallback((entry: { connectionId: number; sql: string; label: string; database?: string | null; schema?: string | null; redisDbIndex?: number | null; preserveTitle?: boolean }) => {
    if (!activeTab) {
      return
    }

    const tabID = activeTab.id
    const connection = accessibleConnections.find((item) => item.id === entry.connectionId) ?? null
    const nextDatabase = entry.redisDbIndex !== undefined && entry.redisDbIndex !== null ? String(entry.redisDbIndex) : entry.database ?? ''
    const nextSchema = entry.redisDbIndex !== undefined && entry.redisDbIndex !== null ? '' : entry.schema ?? ''
    const loadingRootNode = connection
      ? {
        ...createConnectionNode(connection, connection.id),
        expanded: true,
        loading: true,
      }
      : null

    setActiveTabId(activeTab.id)
    updateActiveTab({
      connectionId: entry.connectionId,
      database: nextDatabase,
      schema: nextSchema,
      selectedTable: null,
      sql: entry.sql,
      ...(entry.preserveTitle ? {} : { title: entry.label }),
      result: null,
      error: '',
      columns: [],
      definition: null,
      objectMetaTab: 'columns',
      resultView: 'result',
      explorerSearch: '',
      searchTreeNodes: [],
      metadataError: connection ? '' : i18n.t('sqlEditorPage.errors.connectionUnavailable'),
      ...(loadingRootNode ? { explorerNodes: [loadingRootNode] } : {}),
    })

    if (!connection) {
      return
    }

    void buildConnectionRootNodeForContext(connection, nextDatabase, nextSchema)
      .then((rootNode) => {
        updateTabByID(tabID, {
          explorerNodes: syncAssetTreeActiveStates([rootNode], connection.id, nextDatabase, nextSchema, null),
          metadataError: '',
        })
      })
      .catch((error) => {
        updateTabByID(tabID, {
          explorerNodes: [{ ...createConnectionNode(connection, connection.id), expanded: true, loading: false, loaded: true }],
          metadataError: formatMetadataError(error),
        })
      })
  }, [accessibleConnections, activeTab, updateActiveTab, updateTabByID])

  const activeRedisDbIndex = activeConnection?.db_type === 'redis' && activeDatabase ? Number(activeDatabase) : undefined
  const isFavorited = !!(activeTab && activeExecutionSQL && findSavedQueryBySignature({
    connectionId: activeTab.connectionId ?? 0,
    sql: activeExecutionSQL,
    database: activeDatabase,
    schema: activeSchema,
    redisDbIndex: activeRedisDbIndex,
  }))
  const sqlCompletionSchema = useMemo(
    () => buildSQLCompletionSchema({
      connection: activeConnection,
      explorerNodes: activeExplorerNodes,
      searchTreeNodes: activeSearchTreeNodes,
      selectedTable: activeSelectedTable,
      columns: activeColumns,
    }),
    [activeConnection, activeColumns, activeExplorerNodes, activeSearchTreeNodes, activeSelectedTable],
  )
  const sqlCompletionTables = useMemo(
    () => collectCompletionTables({
      explorerNodes: activeExplorerNodes,
      searchTreeNodes: activeSearchTreeNodes,
      selectedTable: activeSelectedTable,
    }),
    [activeExplorerNodes, activeSearchTreeNodes, activeSelectedTable],
  )
  const sqlEditorSupport = useMemo(
    () => {
      const dialect = getCodeMirrorSQLDialect(activeConnection)
      if (activeSelectedTable && activeColumns.length > 0) {
        return [
          dialect.extension,
          autocompletion({
            override: [buildFocusedSQLCompletionSource({ columns: activeColumns, tables: sqlCompletionTables })],
          }),
        ]
      }

      return sql({
        dialect,
        schema: sqlCompletionSchema,
        defaultSchema: activeConnection?.db_type === 'postgres' ? activeSchema || activeSelectedTable?.schema : undefined,
        defaultTable: activeSelectedTable?.name,
      })
    },
    [activeColumns, activeConnection, activeSchema, activeSelectedTable, sqlCompletionSchema, sqlCompletionTables],
  )
  const editorActionHandlersRef = useRef({
    run: handleRunQuery,
    explain: handleExplainQuery,
    format: handleFormatSQL,
  })
  editorActionHandlersRef.current = {
    run: handleRunQuery,
    explain: handleExplainQuery,
    format: handleFormatSQL,
  }
  const editorExtensions = useMemo(
    () => [
      ...(activeConnection?.db_type === 'redis' ? REDIS_EDITOR_EXTENSIONS : [sqlEditorSupport]),
      Prec.highest(
        keymap.of([
          {
            key: 'Mod-Enter',
            run: () => {
              if (activeTabRunning || !activeTab?.connectionId || !(activeSelectedSQL.trim() || activeTab.sql.trim())) {
                return true
              }
              void editorActionHandlersRef.current.run()
              return true
            },
          },
          {
            key: 'Mod-e',
            run: () => {
              if (activeTabRunning || !activeTab?.connectionId || !(activeSelectedSQL.trim() || activeTab.sql.trim())) {
                return true
              }
              void editorActionHandlersRef.current.explain()
              return true
            },
          },
          {
            key: 'Mod-Shift-f',
            run: () => {
              if (!activeTab?.sql.trim()) {
                return true
              }
              editorActionHandlersRef.current.format()
              return true
            },
          },
        ]),
      ),
    ],
    [activeConnection?.db_type, activeSelectedSQL, activeTab, activeTabRunning, sqlEditorSupport],
  )
  const handleEditorChange = useCallback((value: string) => {
    updateActiveTab({ sql: value })
  }, [updateActiveTab])
  const handleEditorStatistics = useCallback((stats: { selectedText: boolean; selectionCode: string }) => {
    updateActiveTab({ selectedSQL: stats.selectedText ? stats.selectionCode : '' })
  }, [updateActiveTab])
  const visibleResultColumnIndexes = useMemo(() => {
    if (!activeTab?.result) {
      return []
    }
    if (activeVisibleColumnIndexes === null) {
      return activeTab.result.columns.map((_, index) => index)
    }
    return activeVisibleColumnIndexes.filter((index) => index >= 0 && index < activeTab.result!.columns.length)
  }, [activeTab?.result, activeVisibleColumnIndexes])
  const sensitiveColumnIndexSet = useMemo(
    () => new Set(activeTab?.result?.sensitive_column_indexes ?? []),
    [activeTab?.result?.sensitive_column_indexes],
  )
  const totalResultPages = useMemo(() => {
    if (!activeTab?.result) {
      return 1
    }
    return Math.max(1, Math.ceil(activeTab.result.rows.length / RESULT_PAGE_SIZE))
  }, [activeTab?.result])
  const pagedResultRows = useMemo(() => {
    if (!activeTab?.result) {
      return []
    }
    const start = (activeResultPage - 1) * RESULT_PAGE_SIZE
    return activeTab.result.rows.slice(start, start + RESULT_PAGE_SIZE)
  }, [activeResultPage, activeTab?.result])
  const detailHint = metadataHint(activeConnection?.db_type, activeSchema)
  const resultMetaLine = useMemo(() => formatResultMetaLine({
    resultView: activeResultView,
    result: activeTab?.result ?? null,
    selectedTable: activeSelectedTable,
    detailHint,
    historyCount: historyTotal,
    historyRetentionDays,
    savedCount: savedQueries.length,
    currentPage: activeResultPage,
    totalPages: totalResultPages,
  }), [activeResultPage, activeResultView, activeSelectedTable, activeTab?.result, detailHint, historyRetentionDays, historyTotal, savedQueries.length, totalResultPages])

  function handleSelectNode(node: AssetTreeNode) {
    if (activeExplorerSearch.trim() && activeConnection && node.kind !== 'connection' && node.kind !== 'redis_db') {
      const nextDatabase = node.database || (node.kind === 'database' ? node.label : activeDatabase)
      const nextSchema = node.kind === 'schema' || node.kind === 'table' ? node.schema || '' : ''
      void buildConnectionRootNodeForContext(activeConnection, nextDatabase, nextSchema)
        .then((rootNode) => {
          updateActiveTabExplorerNodes(() =>
            syncAssetTreeActiveStates([rootNode], activeConnection.id, nextDatabase, nextSchema, node.kind === 'table' ? node.item ?? null : null),
          )
        })
        .catch((error) => {
          updateActiveTab({ metadataError: formatMetadataError(error) })
        })
    }

    if (node.kind === 'connection') {
      if (activeTab?.connectionId !== node.connectionId) {
        updateActiveTab({
          connectionId: node.connectionId,
          database: '',
          schema: '',
          selectedTable: null,
          columns: [],
          definition: null,
          objectMetaTab: 'columns',
          result: null,
          error: '',
        })
      }
      return
    }

    if (node.kind === 'database') {
      updateActiveTab({
        database: node.database || node.label,
        schema: '',
        selectedTable: null,
        columns: [],
        definition: null,
        objectMetaTab: 'columns',
      })
      return
    }

    if (node.kind === 'schema') {
      updateActiveTab({
        database: node.database || activeDatabase,
        schema: node.schema || node.label,
        selectedTable: null,
        columns: [],
        definition: null,
        objectMetaTab: 'columns',
      })
      return
    }

    if (node.kind === 'table') {
      const tableItem = node.item ?? null
      updateActiveTab({
        database: node.database || activeDatabase,
        schema: node.schema || '',
        selectedTable: tableItem,
        objectMetaTab: 'columns',
        resultView: 'object-meta',
        ...(tableItem && activeTab && shouldAutofillTableQuery(activeTab.sql)
          ? { sql: buildTableSelectSQL(tableItem.name), selectedSQL: '' }
          : {}),
      })
      return
    }

    updateActiveTab({
      database: node.database || node.label.replace('DB ', ''),
      schema: '',
      selectedTable: null,
      columns: [],
      definition: null,
      objectMetaTab: 'columns',
    })
  }

  function handleSelectConnection(connection: DBConnection) {
    const tabID = activeTab?.id
    if (activeTab?.connectionId && activeTab.connectionId !== connection.id) {
      setAdminMode(null)
    }
    const loadingRootNode = {
      ...createConnectionNode(connection, connection.id),
      expanded: true,
      loading: true,
    }

    updateActiveTab({
      connectionId: connection.id,
      database: '',
      schema: '',
      selectedTable: null,
      columns: [],
      definition: null,
      objectMetaTab: 'columns',
      result: null,
      error: '',
      explorerSearch: '',
      assetPickerOpen: false,
      assetPickerSearch: '',
      metadataError: '',
      explorerNodes: [loadingRootNode],
      searchTreeNodes: [],
      searchIndexStatus: 'idle',
      searchIndexItems: [],
      searchIndexTruncated: false,
      searchIndexError: '',
    })

    if (tabID) {
      loadSearchIndexForTab(tabID, connection)
    }

    void buildConnectionRootNode(connection)
      .then((rootNode) => {
        if (!tabID) {
          return
        }
        updateTabByID(tabID, {
          explorerNodes: syncAssetTreeActiveStates([rootNode], connection.id, '', '', null),
          metadataError: '',
        })
      })
      .catch((error) => {
        if (!tabID) {
          return
        }
        updateTabByID(tabID, {
          explorerNodes: [{ ...loadingRootNode, loading: false, loaded: true }],
          metadataError: formatMetadataError(error),
        })
      })
  }

  function handleReloadAssets() {
    if (!activeTab || !activeConnection || activeSearchIndexStatus === 'loading' || activeExplorerRootLoading) {
      return
    }
    const tabID = activeTab.id
    const loadingRootNode = {
      ...createConnectionNode(activeConnection, activeConnection.id),
      expanded: true,
      loading: true,
    }
    updateActiveTab({
      metadataError: '',
      explorerNodes: [loadingRootNode],
      searchTreeNodes: [],
      searchIndexStatus: 'idle',
      searchIndexItems: [],
      searchIndexTruncated: false,
      searchIndexError: '',
    })
    loadSearchIndexForTab(tabID, activeConnection)
    void buildConnectionRootNode(activeConnection)
      .then((rootNode) => {
        updateTabByID(tabID, {
          explorerNodes: syncAssetTreeActiveStates([rootNode], activeConnection.id, activeDatabase, activeSchema, activeSelectedTable),
          metadataError: '',
        })
      })
      .catch((error) => {
        updateTabByID(tabID, {
          explorerNodes: [{ ...loadingRootNode, loading: false, loaded: true }],
          metadataError: formatMetadataError(error),
        })
      })
  }

  async function handleReloadConnections() {
    if (!canQuery || connectionsLoading) {
      return
    }

    setConnectionsLoading(true)
    setConnectionsError('')
    try {
      const response = await listQueryConnections()
      setConnections(response.connections)
    } catch (error) {
      setConnectionsError(error instanceof ApiError ? error.message : i18n.t('sqlEditorPage.errors.connections'))
    } finally {
      setConnectionsLoading(false)
    }
  }

  async function handleToggleNode(node: AssetTreeNode) {
    if (node.kind === 'table' || node.kind === 'redis_db') {
      return
    }

    if (node.kind === 'connection' && activeTab?.connectionId !== node.connectionId) {
      handleSelectNode(node)
    }

    if (!node.loaded) {
      await loadNodeChildren(node)
      return
    }

    const toggleNode = (current: AssetTreeNode[]) =>
      updateAssetTreeNode(current, node.id, (target) => ({ ...target, expanded: !target.expanded }))

    if (activeExplorerSearch.trim()) {
      updateActiveTabSearchTreeNodes(toggleNode)
      return
    }

    updateActiveTabExplorerNodes(toggleNode)
  }

  function metadataHint(dbType: string | undefined, schema: string) {
    if (dbType === 'redis') {
      return i18n.t('sqlEditorPage.results.redisHint')
    }
    if (dbType === 'postgres' && !schema) {
      return i18n.t('sqlEditorPage.results.selectSchema')
    }
    return ''
  }

  useEffect(() => {
    if (!activeTab?.result) {
      updateActiveTab({ visibleColumnIndexes: null })
      return
    }
    updateActiveTab({ visibleColumnIndexes: activeTab.result.columns.map((_, index) => index) })
  }, [activeTab?.result, updateActiveTab])

  useEffect(() => {
    if (activeResultView !== 'result' && activeResultView !== 'vertical') {
      if (activeResultPage !== 1) {
        updateActiveTab({ resultPage: 1 })
      }
      return
    }
    const nextPage = Math.min(activeResultPage, totalResultPages)
    if (nextPage !== activeResultPage) {
      updateActiveTab({ resultPage: nextPage })
    }
  }, [activeResultPage, activeResultView, activeTab?.id, activeTab?.result, totalResultPages, activeVisibleColumnIndexes, updateActiveTab])

  useLayoutEffect(() => {
    const explorerSection = explorerSectionRef.current
    const explorerTreeContainer = explorerTreeContainerRef.current
    const editorShell = editorShellRef.current
    if (!explorerSection || !explorerTreeContainer || !editorShell) {
      return
    }

    const updateExplorerHeight = () => {
      const explorerTop = explorerSection.getBoundingClientRect().top
      const treeTop = explorerTreeContainer.getBoundingClientRect().top - explorerTop
      const shellBottom = editorShell.getBoundingClientRect().bottom - explorerTop
      const measuredBaselineHeight = Math.max(EMPTY_RESULT_BLOCK_MIN_HEIGHT, Math.ceil(shellBottom - treeTop))
      if (explorerTreeBaselineHeightRef.current == null) {
        explorerTreeBaselineHeightRef.current = measuredBaselineHeight
      }

      const resultBlock = resultBlockRef.current
      const resultBlockHeight = resultBlock
        ? Math.ceil(resultBlock.getBoundingClientRect().bottom - explorerTop - treeTop)
        : EMPTY_RESULT_BLOCK_MIN_HEIGHT
      const nextHeight = Math.max(explorerTreeBaselineHeightRef.current, resultBlockHeight)
      if (nextHeight > 0) {
        setExplorerTreeMaxHeight(nextHeight)
      }
    }

    updateExplorerHeight()

    if (typeof ResizeObserver === 'undefined') {
      return
    }

    const observer = new ResizeObserver(updateExplorerHeight)
    observer.observe(editorShell)
    observer.observe(explorerSection)
    observer.observe(explorerTreeContainer)
    if (resultBlockRef.current) {
      observer.observe(resultBlockRef.current)
    }

    return () => observer.disconnect()
  }, [activeResultView, activeTab?.id, activeTab?.result, activeResultPage, activeVisibleColumnIndexes, activeConnection?.id])

  useLayoutEffect(() => {
    const profile = formatProfileRef.current
    const isPendingFormatProfile = Boolean(
      profile &&
      activeTab?.id === profile.tabID &&
      (activeTab?.sql ?? DEFAULT_SQL) === profile.expectedSQL,
    )

    const updateHeight = (stage: 'layout' | 'raf') => {
      const measureStartedAt = performance.now()
      const nextHeight = measureEditorHeight(editorContainerRef.current, activeTab?.sql ?? DEFAULT_SQL)
      if (activeTab?.id) {
        setEditorHeights((current) => {
          const nextValue = `${nextHeight}px`
          return current[activeTab.id] === nextValue ? current : { ...current, [activeTab.id]: nextValue }
        })
      }
      const measureMs = performance.now() - measureStartedAt

      if (profile && isPendingFormatProfile) {
        if (stage === 'layout') {
          profile.layoutMeasureMs = measureMs
          logSQLFormatProfile('layout', {
            id: profile.id,
            tabID: profile.tabID,
            layoutMeasureMs: Number(measureMs.toFixed(2)),
            elapsedMs: Number((performance.now() - profile.startedAt).toFixed(2)),
          })
        } else {
          profile.rafMeasureMs = measureMs
          profile.totalMs = performance.now() - profile.startedAt
          logSQLFormatProfile('paint', {
            id: profile.id,
            tabID: profile.tabID,
            rafMeasureMs: Number(measureMs.toFixed(2)),
            totalMs: Number((profile.totalMs ?? 0).toFixed(2)),
            formatterMs: Number(profile.formatterMs.toFixed(2)),
            stateScheduleMs: Number((profile.stateScheduleMs ?? 0).toFixed(2)),
            layoutMeasureMs: Number((profile.layoutMeasureMs ?? 0).toFixed(2)),
          })
          formatProfileRef.current = null
        }
      }
    }

    updateHeight('layout')
    const frameID = window.requestAnimationFrame(() => updateHeight('raf'))

    return () => {
      window.cancelAnimationFrame(frameID)
    }
  }, [activeTab?.id, activeTab?.sql])

  async function handleDeleteSavedQuery(entry: SavedQuery) {
    if (!canQuery) {
      return
    }
    try {
      await deleteSavedQuery(entry.id)
      setSavedQueries((current) => current.filter((item) => item.id !== entry.id))
      pushToast(i18n.t('sqlEditorPage.messages.savedDeleted'), 'success')
    } catch (error) {
      pushToast(error instanceof ApiError ? error.message : i18n.t('sqlEditorPage.errors.deleteSaved'), 'error')
    } finally {
      setSavedQueryToDelete(null)
    }
  }

  const toggleVisibleColumn = useCallback((index: number) => {
    const base = activeVisibleColumnIndexes ?? activeTab?.result?.columns.map((_, columnIndex) => columnIndex) ?? []
    let next: number[]
    if (base.includes(index)) {
      next = base.filter((item) => item !== index)
    } else {
      next = [...base, index].sort((left, right) => left - right)
    }
    updateActiveTab({ visibleColumnIndexes: next })
  }, [activeTab?.result?.columns, activeVisibleColumnIndexes, updateActiveTab])

  return (
    <div className="flex min-h-full flex-col gap-3 p-3 sm:p-4">
      {connectionsError ? <InlineAlert>{connectionsError}</InlineAlert> : null}

      <section ref={editorShellRef} className="flex min-h-0 flex-1 flex-col overflow-hidden rounded-xl border border-border bg-panel shadow-soft">
        <div className="border-b border-border/80 px-4">
          <div className="flex flex-wrap items-center gap-5">
            {tabs.map((tab) => (
              <button
                key={tab.id}
                type="button"
                onClick={() => handleSelectTab(tab)}
                className={cn(
                  'inline-flex items-center gap-2 border-b-2 px-0.5 py-3 text-[13px] font-medium transition-colors',
                  tab.id === activeTabId
                    ? 'border-ink text-ink'
                    : 'border-transparent text-muted hover:text-ink',
                )}
              >
                <span>{displayEditorTabTitle(tab.title)}</span>
                <span
                  role="button"
                  aria-label={t('sqlEditorPage.closeTab', { title: displayEditorTabTitle(tab.title) })}
                  onClick={(event) => {
                    event.stopPropagation()
                    handleCloseTab(tab.id)
                  }}
                  className="inline-flex h-4 w-4 items-center justify-center rounded-full text-muted hover:bg-panel-soft hover:text-ink"
                >
                  <X className="h-3.5 w-3.5" />
                </span>
              </button>
            ))}
            <button
              type="button"
              onClick={handleAddTab}
              disabled={tabs.length >= MAX_EDITOR_TABS}
              title={tabs.length >= MAX_EDITOR_TABS ? t('sqlEditorPage.messages.maxTabs', { max: MAX_EDITOR_TABS }) : undefined}
              className="inline-flex items-center gap-2 border-b-2 border-transparent px-0.5 py-3 text-[13px] font-medium text-muted transition-colors hover:text-ink disabled:cursor-not-allowed disabled:opacity-45 disabled:hover:text-muted"
            >
              <Plus className="h-4 w-4" />
              {t('sqlEditorPage.newTab')}
            </button>
          </div>
        </div>

        <div className="relative grid min-h-0 flex-1 items-start gap-3 xl:grid-cols-[280px_minmax(0,1fr)]">
          <div aria-hidden="true" className="pointer-events-none absolute bottom-0 left-[280px] top-0 hidden w-px bg-border/80 xl:block" />
          <section ref={explorerSectionRef} className="flex min-h-0 flex-col bg-panel">
            <div className="border-b border-border/70 px-3 py-2">
              <div className="relative">
                <button
                  type="button"
                  aria-label={t('sqlEditorPage.assetSelector')}
                  aria-expanded={activeAssetPickerOpen}
                  onClick={() => updateActiveTab({ assetPickerOpen: !activeAssetPickerOpen })}
                  // Before a connection is chosen this is the only control in the column, drawn as the
                  // dropdown it is (border and chevron), so it reads as the place to start.
                  className={cn(
                    'group flex min-h-10 w-full items-center gap-2 rounded-lg border px-2 py-1 text-left text-[12px] text-ink transition hover:bg-panel-soft focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent/30',
                    activeConnection ? 'border-border' : 'border-border-strong bg-panel shadow-soft',
                  )}
                >
                  <Database className="h-4 w-4 shrink-0 text-ink" />
                  {/* One line in both states. The engine is in the tooltip: the list groups connections by engine, and a second line under the name cost a row of the column. */}
                  <span
                    className="min-w-0 flex-1 truncate text-[13px] font-medium text-ink"
                    title={activeConnection ? `${activeConnection.name} · ${formatConnectionBadge(activeConnection)}` : undefined}
                  >
                    {activeConnection ? activeConnection.name : t('sqlEditorPage.chooseConnectionTitle')}
                  </span>
                  <ChevronDown className={cn('h-4 w-4 shrink-0 text-muted transition-transform', activeAssetPickerOpen && 'rotate-180')} />
                </button>

              {activeAssetPickerOpen ? (
                <div className="motion-pop absolute -left-3 -right-3 top-[calc(100%+8px)] z-20 rounded-lg border border-border bg-panel p-3 shadow-soft">
                  {renderConnectionPicker()}
                </div>
              ) : null}
              </div>
            </div>

            {!activeConnection ? (
              <p className="px-4 py-3 text-[12px] leading-5 text-muted">{connectionsLoading ? t('sqlEditorPage.loadingConnections') : t('sqlEditorPage.chooseConnectionHint')}</p>
            ) : (
            <div className="flex min-h-0 flex-1 flex-col px-3 pt-3 pb-3">
              {activeTab?.metadataError ? <InlineAlert className="mb-2" tone="info">{activeTab.metadataError}</InlineAlert> : null}
              <div className="flex items-center rounded-lg border border-border bg-panel px-2 transition focus-within:border-border-strong">
                <div className="min-w-0 flex-1">
                  <SearchInput
                    aria-label={t('sqlEditorPage.explorerSearch')}
                    value={activeExplorerSearch}
                    onChange={(event) => updateActiveTab({ explorerSearch: event.target.value })}
                    placeholder={t('sqlEditorPage.searchObjects')}
                    wrapperClassName="h-8 rounded-none border-0 bg-transparent px-0 shadow-none focus-within:border-transparent"
                  />
                </div>
                <button
                  type="button"
                  aria-label={t('sqlEditorPage.reloadAssets')}
                  title={t('sqlEditorPage.reloadAssets')}
                  onClick={handleReloadAssets}
                  disabled={!activeConnection || activeSearchIndexStatus === 'loading' || activeExplorerRootLoading}
                  className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-muted transition hover:bg-panel-soft hover:text-ink disabled:cursor-not-allowed disabled:opacity-40"
                >
                  <RefreshCw className={`h-3.5 w-3.5 ${activeSearchIndexStatus === 'loading' || activeExplorerRootLoading ? 'animate-spin' : ''}`} />
                </button>
              </div>
              {activeExplorerSearch.trim() && activeTab?.searchIndexStatus === 'ready' && activeTab.searchIndexSkippedDatabases?.length ? (
                <p className="mt-2 px-1 text-[12px] text-warning-strong">{t('sqlEditorPage.searchSkippedDatabases', { names: activeTab.searchIndexSkippedDatabases.join(', ') })}</p>
              ) : null}
              <div ref={explorerTreeContainerRef} className="mt-2 min-h-0 flex-1 overflow-auto" style={{ maxHeight: explorerTreeMaxHeight }}>
                {connectionsLoading ? (
                  <p className="px-1 py-1 text-[12px] text-muted">{t('sqlEditorPage.loadingConnections')}</p>
                ) : activeExplorerRootLoading ? (
                  <p className="px-1 py-1 text-[12px] text-muted">{t('sqlEditorPage.loadingAssets')}</p>
                ) : activeExplorerSearch.trim() && activeExplorerSearch.trim().length < SEARCH_INDEX_MIN_KEYWORD_LENGTH ? (
                  <p className="px-1 py-1 text-[12px] text-muted">{t('sqlEditorPage.searchMinimum', { count: SEARCH_INDEX_MIN_KEYWORD_LENGTH })}</p>
                ) : activeExplorerSearch.trim() && (activeSearchingAssets || activeSearchIndexStatus === 'loading') ? (
                  <p className="px-1 py-1 text-[12px] text-muted">{t('sqlEditorPage.loading')}</p>
                ) : activeExplorerSearch.trim() && activeSearchIndexStatus === 'error' ? (
                  <p className="px-1 py-1 text-[12px] text-muted">{activeSearchIndexError || t('sqlEditorPage.errors.objectSearch')}</p>
                ) : activeExplorerSearch.trim() && activeSearchIndexTruncated ? (
                  <p className="px-1 py-1 text-[12px] text-muted">{t('sqlEditorPage.metadataTooLarge')}</p>
                ) : !activeConnection || activeExplorerNodes.length === 0 ? (
                  <p className="px-1 py-1 text-[12px] text-muted">{t('sqlEditorPage.selectConnectionToBrowse')}</p>
                ) : renderedExplorerNodes.length === 0 ? (
                  <p className="px-1 py-1 text-[12px] text-muted">{t('sqlEditorPage.noMatchingAssets')}</p>
                ) : (
                  <AssetTree
                    nodes={renderedExplorerNodes}
                    onSelect={handleSelectNode}
                    onToggle={(node) => void handleToggleNode(node)}
                    onCopied={showCopiedIndicator}
                  />
                )}
              </div>
            </div>
            )}
          </section>

          <section className="flex min-h-0 flex-col bg-panel">
            {!activeTab ? (
              <LoadingBlock message={t('sqlEditorPage.loadingEditor')} className="m-4 min-h-[320px] rounded-xl border-border bg-panel" />
            ) : activeAdminMode ? (
              <AdminQueryConsole
                key={`${activeAdminMode.tabID}-${activeAdminMode.connection.id}`}
                connection={activeAdminMode.connection}
                database={activeAdminMode.database}
                schema={activeAdminMode.schema}
                endpoint={activeAdminMode.endpoint}
                credentialRole={activeAdminMode.credentialRole}
                onExit={() => setAdminMode(null)}
              />
            ) : (
              <div className="flex min-h-0 flex-1 flex-col">
                <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-2 px-4 pt-3 pb-2">
                  <div className="flex flex-wrap items-center gap-2 text-[13px] font-medium text-muted">
                    <span>{t('sqlEditorPage.limit', { value: queryConstraintBadges.limit })}</span>
                    <span className="text-faint">·</span>
                    <span>{t('sqlEditorPage.timeout', { value: queryConstraintBadges.timeoutSeconds })}</span>
                  </div>
                  <div className="flex flex-wrap items-center gap-2">
                    {canAdmin ? (
                      <button
                        type="button"
                        onClick={() => {
                          void handleToggleAdminMode()
                        }}
                        disabled={activeTabRunning || !activeTab.connectionId}
                        className={`inline-flex h-9 items-center gap-2 rounded-lg border px-3 text-[13px] font-medium transition disabled:cursor-not-allowed disabled:opacity-40 ${activeAdminMode ? 'border-amber-500 bg-amber-500 text-black' : 'border-border bg-panel text-ink hover:bg-page'}`}
                      >
                        <ShieldAlert className="h-4 w-4" />
                        {activeAdminMode ? t('sqlEditorPage.exitAdminMode') : t('sqlEditorPage.adminMode')}
                      </button>
                    ) : null}
                    <button
                      type="button"
                      onClick={handleFormatSQL}
                      disabled={!activeTab.sql.trim()}
                      className="inline-flex h-9 items-center gap-2 rounded-lg border border-border bg-panel px-4 text-[13px] font-medium text-ink transition hover:bg-page disabled:cursor-not-allowed disabled:text-faint disabled:hover:bg-panel"
                    >
                      {t('sqlEditorPage.format')}
                      <span aria-hidden="true" className="text-[11px] font-normal text-ink">{FORMAT_SHORTCUT_LABEL}</span>
                    </button>
                    <button
                      type="button"
                      onClick={handleExplainQuery}
                      disabled={!canQuery || activeTabRunning || !activeTab.connectionId || !(activeSelectedSQL.trim() || activeTab.sql.trim())}
                      className="inline-flex h-9 items-center gap-2 rounded-lg border border-border bg-panel px-4 text-[13px] font-medium text-ink transition hover:bg-page disabled:cursor-not-allowed disabled:text-faint disabled:hover:bg-panel"
                    >
                      {activeTabRunning ? t('sqlEditorPage.running') : (
                        <>
                          {t('sqlEditorPage.explain')}
                          <span aria-hidden="true" className="text-[11px] font-normal text-ink">{EXPLAIN_SHORTCUT_LABEL}</span>
                        </>
                      )}
                    </button>
                    <button
                      type="button"
                      onClick={activeTabCanStop ? handleStopQuery : handleRunQuery}
                      disabled={activeTabRunning ? !activeTabCanStop : (!canQuery || !activeTab.connectionId || !(activeSelectedSQL.trim() || activeTab.sql.trim()))}
                      title={activeTabCanStop ? t('sqlEditorPage.stopTitle') : !activeTab.connectionId ? t('sqlEditorPage.runNeedsConnection') : undefined}
                      className={`inline-flex h-9 items-center gap-2 rounded-lg px-4 text-[13px] font-bold transition disabled:cursor-not-allowed disabled:bg-border disabled:text-faint ${
                        activeTabCanStop ? 'bg-danger text-white hover:bg-red-700 dark:text-zinc-950' : 'bg-brand text-brand-fg hover:bg-brand/90'
                      }`}
                    >
                      {activeTabCanStop ? (
                        <>
                          <Square className="h-3.5 w-3.5" />
                          {t('sqlEditorPage.stop')}
                        </>
                      ) : activeTabRunning ? (
                        t('sqlEditorPage.running')
                      ) : (
                        <>
                          <Play className="h-4 w-4" />
                          {t('sqlEditorPage.run')}
                          <span aria-hidden="true" className="text-[11px] font-medium text-white">{RUN_QUERY_SHORTCUT_LABEL}</span>
                        </>
                      )}
                    </button>
                  </div>
                </div>

              <div className="shrink-0 px-4 pt-2 pb-3">
                <div ref={editorContainerRef} translate="no" className="overflow-hidden rounded-xl border border-border bg-panel-soft">
                  <CodeMirror
                    key={activeTab.id}
                    value={activeTab.sql}
                    height={activeEditorHeight}
                    extensions={editorExtensions}
                    onChange={handleEditorChange}
                    onStatistics={handleEditorStatistics}
                    theme={resolvedMode === 'dark' ? oneDark : 'light'}
                    basicSetup={SQL_EDITOR_BASIC_SETUP}
                  />
                </div>
              </div>

              <div className="flex min-h-0 flex-1 flex-col px-4 pt-2 pb-3">
                {hasSensitiveOverride || activeTab.result?.sensitive_override_active ? (
                  <div className="mb-3 rounded-lg border border-amber-200 bg-amber-50 px-3 py-2 text-[12px] text-amber-900 dark:border-amber-900 dark:bg-amber-950/50 dark:text-amber-200">
                    <span className="font-semibold">{t('sqlEditorPage.sensitiveOverrideTitle')}</span> {t('sqlEditorPage.sensitiveOverrideDescription')}
                  </div>
                ) : null}
                <div className="flex flex-wrap items-center justify-between gap-3">
                  <div className="flex flex-wrap items-center gap-3">
                    <div className="inline-flex items-center rounded-lg border border-border bg-panel p-1">
                      <button
                        type="button"
                        onClick={() => updateActiveTab({ resultView: 'result' })}
                        className={`inline-flex items-center gap-2 rounded-md px-3 py-1.5 ${
                          activeResultView === 'result' ? 'bg-panel-soft text-ink' : 'text-muted hover:text-ink'
                        }`}
                      >
                        <FileClock className="h-4 w-4" />
                        {t('sqlEditorPage.views.result')}
                      </button>
                      <button
                        type="button"
                        onClick={() => updateActiveTab({ resultView: 'vertical' })}
                        className={`inline-flex items-center gap-2 rounded-md px-3 py-1.5 ${
                          activeResultView === 'vertical' ? 'bg-panel-soft text-ink' : 'text-muted hover:text-ink'
                        }`}
                      >
                        <Layers3 className="h-4 w-4" />
                        {t('sqlEditorPage.views.vertical')}
                      </button>
                      <button
                        type="button"
                        onClick={() => updateActiveTab({ resultView: 'object-meta' })}
                        className={`inline-flex items-center gap-2 rounded-md px-3 py-1.5 ${
                          activeResultView === 'object-meta' ? 'bg-panel-soft text-ink' : 'text-muted hover:text-ink'
                        }`}
                      >
                        <Database className="h-4 w-4" />
                        {t('sqlEditorPage.views.objectMeta')}
                      </button>
                      <button
                        type="button"
                        onClick={() => updateActiveTab({ resultView: 'history' })}
                        className={`inline-flex items-center gap-2 rounded-md px-3 py-1.5 ${
                          activeResultView === 'history' ? 'bg-panel-soft text-ink' : 'text-muted hover:text-ink'
                        }`}
                      >
                        <History className="h-4 w-4" />
                        {t('sqlEditorPage.views.history')}
                      </button>
                    </div>
                  </div>
                  <div className="flex flex-wrap items-center gap-2">
                    <button
                      type="button"
                      onClick={() => updateActiveTab({ resultView: 'saved' })}
                      className="inline-flex h-9 items-center gap-2 rounded-lg border border-border bg-panel px-3 text-[12px] font-medium text-ink transition hover:bg-page disabled:cursor-not-allowed disabled:opacity-50"
                    >
                      <Star className="h-4 w-4" />
                      {t('sqlEditorPage.views.saved')}
                    </button>
                    <button
                      type="button"
                      onClick={openSaveQueryDialog}
                      disabled={!canQuery || !activeTab.connectionId || !activeExecutionSQL || isFavorited}
                      className="inline-flex h-9 items-center gap-2 rounded-lg border border-border bg-panel px-3 text-[12px] font-medium text-ink transition hover:bg-page disabled:cursor-not-allowed disabled:opacity-50"
                    >
                      {isFavorited ? <StarOff className="h-4 w-4" /> : <Star className="h-4 w-4" />}
                      {isFavorited ? t('sqlEditorPage.saved') : t('sqlEditorPage.save')}
                    </button>
                    <button
                      type="button"
                      onClick={openSensitiveAccessConfirm}
                      disabled={!canApplySensitiveAccess || activeTabCreatingSensitiveAccess || !activeTab.connectionId || !activeExecutionSQL || !activeResultMatchesSQL || !activeResultHasSensitiveColumns}
                      className="inline-flex h-9 items-center gap-2 rounded-lg border border-border bg-panel px-3 text-[12px] font-medium text-ink transition hover:bg-page disabled:cursor-not-allowed disabled:opacity-50"
                    >
                      {activeTabCreatingSensitiveAccess ? t('sqlEditorPage.submitting') : t('sqlEditorPage.sensitiveAccess')}
                    </button>
                    {canApplyTicket ? (
                    <AttentionPulse activeKey={activeQueryAccessAttentionKey} disabled={!activeTab.connectionId}>
                      <button
                        type="button"
                        onClick={openQueryAccessTicket}
                        disabled={!activeTab.connectionId}
                        className="inline-flex h-9 items-center gap-2 rounded-lg border border-border bg-panel px-3 text-[12px] font-medium text-ink transition hover:bg-page disabled:cursor-not-allowed disabled:opacity-50"
                      >
                        {t('sqlEditorPage.queryAccess')}
                      </button>
                    </AttentionPulse>
                    ) : null}
                    <div className="relative">
                      <button
                        type="button"
                        onClick={() => updateActiveTab({ columnFilterOpen: !activeColumnFilterOpen })}
                        disabled={!activeTab.result}
                        className="inline-flex h-9 items-center gap-2 rounded-lg border border-border bg-panel px-3 text-[12px] font-medium text-ink transition hover:bg-page disabled:cursor-not-allowed disabled:opacity-50"
                      >
                        <Filter className="h-4 w-4" />
                        {t('sqlEditorPage.filterColumns')}
                      </button>
                      {activeColumnFilterOpen && activeTab.result ? (
                        <div className="absolute right-0 top-[calc(100%+8px)] z-10 w-64 rounded-lg border border-border bg-panel p-3 shadow-soft">
                          <div className="mb-2 flex items-center justify-between">
                            <p className="text-[11px] font-medium text-muted">{t('sqlEditorPage.visibleColumns')}</p>
                            <button
                              type="button"
                              onClick={() => updateActiveTab({ visibleColumnIndexes: activeTab.result?.columns.map((_, index) => index) ?? [] })}
                              className="text-[11px] font-medium text-accent"
                            >
                              {t('sqlEditorPage.reset')}
                            </button>
                          </div>
                          <div className="max-h-64 space-y-2 overflow-y-auto">
                            {activeTab.result.columns.map((column, index) => {
                              const checked = visibleResultColumnIndexes.includes(index)
                              return (
                                <label key={`${column}-${index}`} className={`flex items-center gap-2 text-[12px] ${sensitiveColumnIndexSet.has(index) ? 'text-danger' : 'text-ink'}`}>
                                  <input
                                    type="checkbox"
                                    checked={checked}
                                    onChange={() => toggleVisibleColumn(index)}
                                  />
                                  <span className="truncate">{column}</span>
                                </label>
                              )
                            })}
                          </div>
                        </div>
                      ) : null}
                    </div>
                    <button
                      type="button"
                      onClick={openExportConfirm}
                      disabled={!canExport || activeTabExporting || !activeTab.connectionId || !activeExecutionSQL || !activeResultMatchesSQL}
                      className="inline-flex h-9 items-center gap-2 rounded-lg border border-border bg-panel px-3 text-[12px] font-medium text-ink transition hover:bg-page disabled:cursor-not-allowed disabled:opacity-50"
                    >
                      <Download className="h-4 w-4" />
                      {activeTabExporting ? t('sqlEditorPage.exporting') : t('sqlEditorPage.export')}
                    </button>
                  </div>
                </div>

                <div className="mt-3 flex flex-wrap items-center gap-2 text-[12px] text-muted">
                  {(activeResultView === 'result' || activeResultView === 'vertical') && activeTab.result ? (
                    <span className="inline-flex items-center rounded-full bg-emerald-50 px-3 py-1 font-semibold text-emerald-700 dark:bg-emerald-950/50 dark:text-emerald-300">
                      {t('sqlEditorPage.executedIn', { seconds: (activeTab.result.duration_ms / 1000).toFixed(activeTab.result.duration_ms >= 1000 ? 2 : 3) })}
                    </span>
                  ) : null}
                  {activeTab.lastRunAt ? (
                    <span>{formatDateTime(activeTab.lastRunAt, true)}</span>
                  ) : null}
                  <span>{resultMetaLine}</span>
                </div>

                {activeTab.error ? (
                  <div className="mt-3 space-y-2">
                    <InlineAlert>{activeTab.error}</InlineAlert>
                  </div>
                ) : null}

                <div ref={resultBlockRef}>
                  <div translate="no" className="mt-3 min-h-0 flex-1 overflow-auto rounded-xl border border-border bg-panel">
                    {activeResultView === 'history' ? (
                      history.length === 0 ? (
                        <div className="flex h-[180px] items-center justify-center text-[12px] text-muted">
                          {t('sqlEditorPage.results.noHistory')}
                        </div>
                      ) : (
                        <DataTable className="min-w-[980px]">
                          <DataTableHead>
                            <tr>
                              <DataTableHeaderCell>SQL</DataTableHeaderCell>
                              <DataTableHeaderCell>{t('sqlEditorPage.columns.connection')}</DataTableHeaderCell>
                              <DataTableHeaderCell>{t('sqlEditorPage.columns.schema')}</DataTableHeaderCell>
                              <DataTableHeaderCell>{t('sqlEditorPage.columns.rows')}</DataTableHeaderCell>
                              <DataTableHeaderCell>{t('sqlEditorPage.columns.duration')}</DataTableHeaderCell>
                              <DataTableHeaderCell>{t('sqlEditorPage.columns.executedAt')}</DataTableHeaderCell>
                            </tr>
                          </DataTableHead>
                          <DataTableBody>
                            {history.map((entry) => (
                              <DataTableRow
                                key={entry.id}
                                onClick={() => applySavedQuery({
                                  connectionId: entry.db_connection_id,
                                  sql: entry.sql_content,
                                  label: entry.db_connection_name,
                                  database: entry.database_name,
                                  schema: entry.schema_name,
                                  redisDbIndex: entry.redis_db_index,
                                  preserveTitle: true,
                                })}
                                className="cursor-pointer"
                              >
                                <DataTableCell className="max-w-[520px]">
                                  <p className="truncate font-semibold text-ink" title={entry.sql_content}>{entry.sql_content}</p>
                                </DataTableCell>
                                <DataTableCell className="whitespace-nowrap text-muted">{artifactConnectionLabel(entry.db_connection_id, entry.db_connection_name)}</DataTableCell>
                                <DataTableCell className="whitespace-nowrap text-muted">{formatQuerySchema(entry)}</DataTableCell>
                                <DataTableCell className="whitespace-nowrap text-muted">{entry.row_count ?? '-'}</DataTableCell>
                                <DataTableCell className="whitespace-nowrap text-muted">{entry.duration_ms} ms</DataTableCell>
                                <DataTableCell className="whitespace-nowrap text-muted">{formatDateTime(entry.created_at, true)}</DataTableCell>
                              </DataTableRow>
                            ))}
                          </DataTableBody>
                        </DataTable>
                      )
                    ) : activeResultView === 'saved' ? (
                    savedQueries.length === 0 ? (
                      <div className="flex h-[180px] items-center justify-center text-[12px] text-muted">
                        {t('sqlEditorPage.results.noSaved')}
                      </div>
                    ) : (
                      <DataTable className="min-w-[1040px]">
                        <DataTableHead>
                          <tr>
                            <DataTableHeaderCell>{t('sqlEditorPage.columns.label')}</DataTableHeaderCell>
                            <DataTableHeaderCell>SQL</DataTableHeaderCell>
                            <DataTableHeaderCell>{t('sqlEditorPage.columns.connection')}</DataTableHeaderCell>
                            <DataTableHeaderCell>{t('sqlEditorPage.columns.schema')}</DataTableHeaderCell>
                            <DataTableHeaderCell>{t('sqlEditorPage.columns.updated')}</DataTableHeaderCell>
                            {canQuery ? <DataTableHeaderCell className="text-right">{t('sqlEditorPage.columns.action')}</DataTableHeaderCell> : null}
                          </tr>
                        </DataTableHead>
                        <DataTableBody>
                          {savedQueries.map((entry) => (
                            <DataTableRow
                              key={entry.id}
                              onClick={() => applySavedQuery({
                                connectionId: entry.db_connection_id,
                                sql: entry.sql_content,
                                label: entry.label,
                                database: entry.database_name,
                                schema: entry.schema_name,
                                redisDbIndex: entry.redis_db_index,
                              })}
                              className="cursor-pointer"
                            >
                              <DataTableCell className="max-w-[220px]">
                                <p className="truncate font-semibold text-ink" title={entry.label}>{entry.label}</p>
                              </DataTableCell>
                              <DataTableCell className="max-w-[520px]">
                                <p className="truncate text-muted" title={entry.sql_content}>{entry.sql_content}</p>
                              </DataTableCell>
                              <DataTableCell className="whitespace-nowrap text-muted">{artifactConnectionLabel(entry.db_connection_id, entry.db_connection_name)}</DataTableCell>
                              <DataTableCell className="whitespace-nowrap text-muted">{formatQuerySchema(entry)}</DataTableCell>
                              <DataTableCell className="whitespace-nowrap text-muted">{formatDateTime(entry.updated_at, true)}</DataTableCell>
                              {canQuery ? (
                                <DataTableCell className="whitespace-nowrap text-right">
                                  <button
                                    type="button"
                                    onClick={(event) => {
                                      event.stopPropagation()
                                      setSavedQueryToDelete(entry)
                                    }}
                                    className="inline-flex h-8 w-8 items-center justify-center rounded-lg border border-border bg-panel text-muted transition hover:bg-page hover:text-danger"
                                    aria-label={t('sqlEditorPage.deleteSavedAria', { label: entry.label })}
                                  >
                                    <Trash2 className="h-4 w-4" />
                                  </button>
                                </DataTableCell>
                              ) : null}
                            </DataTableRow>
                          ))}
                        </DataTableBody>
                      </DataTable>
                    )
                  ) : activeResultView === 'object-meta' ? (
                    !activeSelectedTable ? (
                      <div className="flex h-[180px] items-center justify-center text-[12px] text-muted">
                        {detailHint || t('sqlEditorPage.results.selectTableLong')}
                      </div>
                    ) : (
                      <div className="flex min-h-[180px] flex-col">
                        <div className="border-b border-border px-3 py-2">
                          <div className="inline-flex items-center rounded-lg border border-border bg-panel p-1">
                            <button
                              type="button"
                              onClick={() => updateActiveTab({ objectMetaTab: 'columns' })}
                              className={`inline-flex items-center gap-2 rounded-md px-3 py-1.5 text-[12px] font-medium ${
                                activeObjectMetaTab === 'columns' ? 'bg-panel-soft text-ink' : 'text-muted hover:text-ink'
                              }`}
                            >
                              {t('sqlEditorPage.columns.columns')}
                            </button>
                            <button
                              type="button"
                              onClick={() => updateActiveTab({ objectMetaTab: 'definition' })}
                              className={`inline-flex items-center gap-2 rounded-md px-3 py-1.5 text-[12px] font-medium ${
                                activeObjectMetaTab === 'definition' ? 'bg-panel-soft text-ink' : 'text-muted hover:text-ink'
                              }`}
                            >
                              {t('sqlEditorPage.columns.definition')}
                            </button>
                          </div>
                        </div>
                        {activeObjectMetaTab === 'columns' ? (
                          activeColumnsLoading ? (
                            <div className="flex h-[180px] items-center justify-center text-[12px] text-muted">
                              {t('sqlEditorPage.results.loadingStructure')}
                            </div>
                          ) : activeColumns.length === 0 ? (
                            <div className="flex h-[180px] items-center justify-center text-[12px] text-muted">
                              {t('sqlEditorPage.results.noStructure')}
                            </div>
                          ) : (
                            <DataTable>
                              <DataTableHead>
                                <tr>
                                  <DataTableHeaderCell>{t('sqlEditorPage.columns.column')}</DataTableHeaderCell>
                                  <DataTableHeaderCell>{t('sqlEditorPage.columns.type')}</DataTableHeaderCell>
                                  <DataTableHeaderCell>{t('sqlEditorPage.columns.nullable')}</DataTableHeaderCell>
                                  <DataTableHeaderCell>{t('sqlEditorPage.columns.default')}</DataTableHeaderCell>
                                </tr>
                              </DataTableHead>
                              <DataTableBody>
                                {activeColumns.map((column) => (
                                  <DataTableRow key={column.name}>
                                    <DataTableCell>{column.name}</DataTableCell>
                                    <DataTableCell>{column.column_type}</DataTableCell>
                                    <DataTableCell>{column.is_nullable}</DataTableCell>
                                    <DataTableCell>{column.default || <span className="text-muted">{t('sqlEditorPage.none')}</span>}</DataTableCell>
                                  </DataTableRow>
                                ))}
                              </DataTableBody>
                            </DataTable>
                          )
                        ) : activeDefinitionLoading ? (
                          <div className="flex h-[180px] items-center justify-center text-[12px] text-muted">
                            {t('sqlEditorPage.results.loadingDefinition')}
                          </div>
                        ) : !activeDefinition?.definition.trim() ? (
                          <div className="flex h-[180px] items-center justify-center text-[12px] text-muted">
                            {t('sqlEditorPage.results.noDefinition')}
                          </div>
                        ) : (
                          <pre className="overflow-x-auto px-4 py-3 font-mono text-[12px] leading-6 text-ink">{activeDefinition.definition}</pre>
                        )}
                      </div>
                    )
                  ) : activeResultView === 'vertical' ? (
                    !activeTab.result ? (
                      <div className="flex h-[180px] items-center justify-center text-[12px] text-muted">
                        {t('sqlEditorPage.results.noQuery')}
                      </div>
                    ) : (
                      <div className="divide-y divide-border">
                        {pagedResultRows.map((row, rowOffset) => (
                          <div key={`${activeTab.id}-vertical-${activeResultPage}-${rowOffset}`} className="px-4 py-2.5">
                            <p className="mb-2 text-[11px] font-medium text-muted">
                              {t('sqlEditorPage.results.row', { number: (activeResultPage - 1) * RESULT_PAGE_SIZE + rowOffset + 1 })}
                            </p>
                            <div className="grid grid-cols-[max-content_minmax(240px,1fr)] rounded-lg border border-border bg-panel-soft">
                              {visibleResultColumnIndexes.map((columnIndex, fieldOffset) => (
                                <Fragment key={`${activeTab.id}-vertical-${rowOffset}-${columnIndex}`}>
                                  <p
                                    className={cn(
                                      // A column name is data: shown as the database spells it, never upper-cased.
                                      'whitespace-nowrap px-3 py-2 font-mono text-[11px] font-medium',
                                      fieldOffset > 0 ? 'border-t border-border' : '',
                                      sensitiveColumnIndexSet.has(columnIndex) ? 'text-danger' : 'text-faint',
                                    )}
                                  >
                                    {activeTab.result?.columns[columnIndex]}
                                  </p>
                                  <p className={cn('break-all px-3 py-2 text-[12px] text-ink', fieldOffset > 0 ? 'border-t border-border' : '')}>
                                    {!Array.isArray(row)
                                      ? <span className="text-muted">{t('sqlEditorPage.emptyValue')}</span>
                                      : row[columnIndex] === null
                                        ? <span className="text-muted">(null)</span>
                                        : String(row[columnIndex])}
                                  </p>
                                </Fragment>
                              ))}
                            </div>
                          </div>
                        ))}
                      </div>
                    )
                  ) : activeTab.result ? (
                    <DataTable>
                      <DataTableHead>
                        <tr>
                          {visibleResultColumnIndexes.map((columnIndex) => (
                            <DataTableHeaderCell
                              key={`${activeTab.result?.columns[columnIndex]}-${columnIndex}`}
                            >
                              {sensitiveColumnIndexSet.has(columnIndex) ? (
                                <span className="group/sensitive relative inline-flex items-center gap-1 text-danger">
                                  {activeTab.result?.columns[columnIndex]}
                                  <ShieldAlert className="h-3.5 w-3.5 shrink-0 text-warning" />
                                  <span className="pointer-events-none absolute left-1/2 top-full z-10 mt-1.5 hidden -translate-x-1/2 whitespace-nowrap rounded-lg bg-ink px-2.5 py-1.5 text-xs font-medium text-white shadow-lg group-hover/sensitive:block">
                                    {t('sqlEditorPage.sensitiveColumn')}
                                  </span>
                                </span>
                              ) : (
                                <span className="inline-flex items-center gap-1">
                                  {activeTab.result?.columns[columnIndex]}
                                </span>
                              )}
                            </DataTableHeaderCell>
                          ))}
                        </tr>
                      </DataTableHead>
                      <DataTableBody>
                        {pagedResultRows.map((row, rowOffset) => (
                          <DataTableRow key={`${activeTab.id}-row-${activeResultPage}-${rowOffset}`}>
                            {visibleResultColumnIndexes.map((columnIndex) => (
                              <DataTableCell key={`${activeTab.id}-cell-${rowOffset}-${columnIndex}`} className="whitespace-nowrap align-top">
                                {!Array.isArray(row)
                                  ? <span className="text-muted">{t('sqlEditorPage.emptyValue')}</span>
                                  : row[columnIndex] === null
                                    ? <span className="text-muted">(null)</span>
                                    : String(row[columnIndex])}
                              </DataTableCell>
                            ))}
                          </DataTableRow>
                        ))}
                      </DataTableBody>
                    </DataTable>
                  ) : (
                    <div className="flex h-[180px] items-center justify-center text-[12px] text-muted">
                      {t('sqlEditorPage.results.noQuery')}
                    </div>
                    )}
                  </div>
                  {(activeResultView === 'result' || activeResultView === 'vertical') && activeTab.result && totalResultPages > 1 ? (
                    <div className="mt-3">
                      <Pagination
                        offset={(activeResultPage - 1) * RESULT_PAGE_SIZE}
                        pageSize={RESULT_PAGE_SIZE}
                        count={Math.min(activeTab.result.rows.length - (activeResultPage - 1) * RESULT_PAGE_SIZE, RESULT_PAGE_SIZE)}
                        total={activeTab.result.rows.length}
                        onChange={(nextOffset) => updateActiveTab({ resultPage: Math.floor(nextOffset / RESULT_PAGE_SIZE) + 1 })}
                      />
                    </div>
                  ) : activeResultView === 'history' && historyTotal > HISTORY_LIMIT ? (
                    <div className="mt-3">
                      <Pagination
                        offset={historyOffset}
                        pageSize={HISTORY_LIMIT}
                        count={history.length}
                        total={historyTotal}
                        onChange={(nextOffset) => {
                          void loadHistoryPage(nextOffset)
                        }}
                      />
                    </div>
                  ) : null}
                </div>
              </div>
              </div>
            )}
          </section>
        </div>
      </section>
      <ConfirmDialog
        open={sensitiveAccessDurationDialog !== null}
        title={t('sqlEditorPage.dialogs.durationTitle')}
        description={sensitiveAccessDurationDialog ? (
          <div className="space-y-4">
            <p className="text-[13px] leading-6 text-muted">
              {t('sqlEditorPage.dialogs.durationDescription', { max: MAX_SENSITIVE_ACCESS_DURATION_MINUTES })}
            </p>
            <div className="space-y-2">
              <div className="flex flex-wrap gap-2">
                {SENSITIVE_ACCESS_DURATION_PRESETS.map((preset) => (
                  <button
                    key={preset.minutes}
                    type="button"
                    onClick={() =>
                      setSensitiveAccessDurationDialog((current) => (
                        current
                          ? {
                              ...current,
                              value: String(preset.minutes),
                              error: '',
                            }
                          : current
                      ))
                    }
                    className={cn(
                      'inline-flex h-8 items-center rounded-lg border px-3 text-[12px] font-medium transition',
                      sensitiveAccessDurationDialog.value.trim() === String(preset.minutes)
                        ? 'border-accent bg-accent/10 text-accent'
                        : 'border-border bg-panel text-ink hover:bg-page',
                    )}
                  >
                    {preset.label}
                  </button>
                ))}
              </div>
            </div>
            <div className="space-y-2">
              <label
                htmlFor="sensitive-access-duration"
                className="text-[11px] font-medium text-muted"
              >
                {t('sqlEditorPage.dialogs.requestedDurationMinutes')}
              </label>
              <input
                id="sensitive-access-duration"
                type="number"
                min={1}
                max={MAX_SENSITIVE_ACCESS_DURATION_MINUTES}
                step={1}
                inputMode="numeric"
                value={sensitiveAccessDurationDialog.value}
                onChange={(event) =>
                  setSensitiveAccessDurationDialog((current) => (
                    current
                      ? {
                          ...current,
                          value: event.target.value,
                          error: '',
                        }
                      : current
                  ))
                }
                className="h-10 w-full rounded-control border border-border bg-panel px-3 text-sm text-ink outline-none transition focus:border-accent focus:ring-2 focus:ring-accent/20"
              />
              <p className="text-[12px] text-muted">{t('sqlEditorPage.dialogs.durationExamples')}</p>
              {sensitiveAccessDurationDialog.error ? (
                <p className="text-[12px] font-medium text-danger">{sensitiveAccessDurationDialog.error}</p>
              ) : null}
            </div>
            {(() => {
              const validation = validateSensitiveAccessDurationInput(sensitiveAccessDurationDialog.value)
              if ('error' in validation) {
                return null
              }

              return (
                <div className="rounded-xl border border-border bg-panel/80 p-3">
                  <div className="grid gap-2 sm:grid-cols-2">
                    <div>
                      <p className="text-[11px] font-medium text-muted">{t('sqlEditorPage.dialogs.humanReadable')}</p>
                      <p className="mt-1 text-[13px] font-medium text-ink">{formatSensitiveAccessDuration(validation.minutes)}</p>
                    </div>
                    <div>
                      <p className="text-[11px] font-medium text-muted">{t('sqlEditorPage.dialogs.expiresAt')}</p>
                      <p className="mt-1 text-[13px] font-medium text-ink">{formatSensitiveAccessExpiry(validation.minutes)}</p>
                    </div>
                  </div>
                </div>
              )
            })()}
          </div>
        ) : null}
        confirmLabel={t('sqlEditorPage.dialogs.continue')}
        cancelLabel={t('common.actions.cancel')}
        panelClassName="max-w-lg"
        onCancel={() => setSensitiveAccessDurationDialog(null)}
        onConfirm={handleSensitiveAccessDurationContinue}
      />
      <ConfirmDialog
        open={requestConfirmState !== null}
        title={requestConfirmState?.kind === 'sensitive-access' ? t('sqlEditorPage.dialogs.confirmSensitive') : t('sqlEditorPage.dialogs.confirmExport')}
        description={requestConfirmState ? (
          <div className="space-y-4">
            <div className="rounded-xl border border-border bg-panel/80 p-3">
              <div className="grid gap-2 sm:grid-cols-2">
                <div>
                  <p className="text-[11px] font-medium text-muted">{t('sqlEditorPage.columns.connection')}</p>
                  <p className="mt-1 text-[13px] font-medium text-ink">{requestConfirmState.connectionName}</p>
                </div>
                <div>
                  <p className="text-[11px] font-medium text-muted">{t('sqlEditorPage.columns.type')}</p>
                  <p className="mt-1 text-[13px] font-medium uppercase text-ink">{requestConfirmState.connectionType}</p>
                </div>
                <div>
                  <p className="text-[11px] font-medium text-muted">{t('sqlEditorPage.columns.database')}</p>
                  <p className="mt-1 text-[13px] text-ink">{requestConfirmState.database || t('sqlEditorPage.notSelected')}</p>
                </div>
                <div>
                  <p className="text-[11px] font-medium text-muted">{t('sqlEditorPage.columns.schema')}</p>
                  <p className="mt-1 text-[13px] text-ink">{requestConfirmState.schema || t('sqlEditorPage.notSelected')}</p>
                </div>
                <div className="sm:col-span-2">
                  <p className="text-[11px] font-medium text-muted">{t('sqlEditorPage.dialogs.selectedTable')}</p>
                  <p className="mt-1 text-[13px] text-ink">{requestConfirmState.tableName || t('sqlEditorPage.dialogs.noTableSelected')}</p>
                </div>
                {requestConfirmState.kind === 'sensitive-access' ? (
                  <div className="sm:col-span-2">
                    <p className="text-[11px] font-medium text-muted">{t('sqlEditorPage.dialogs.requestedDuration')}</p>
                    <p className="mt-1 text-[13px] text-ink">{t('sqlEditorPage.duration.minutes', { count: requestConfirmState.sensitiveAccessDuration })}</p>
                  </div>
                ) : null}
              </div>
            </div>
            <div className="space-y-2">
              <label
                htmlFor="request-reason"
                className="text-[11px] font-medium text-muted"
              >
                {requestConfirmState.kind === 'export' ? t('sqlEditorPage.dialogs.exportReason') : t('sqlEditorPage.dialogs.accessReason')}
              </label>
              <textarea
                id="request-reason"
                value={exportReason}
                onChange={(event) => setExportReason(event.target.value)}
                rows={3}
                className="w-full resize-y rounded-control border border-border bg-panel px-3 py-2 text-sm text-ink outline-none transition focus:border-accent focus:ring-2 focus:ring-accent/20"
                placeholder={requestConfirmState.kind === 'export' ? t('sqlEditorPage.dialogs.exportReasonPlaceholder') : t('sqlEditorPage.dialogs.accessReasonPlaceholder')}
              />
            </div>
            <div className="rounded-xl border border-border bg-slate-950 p-3">
              <p className="text-[11px] font-medium text-slate-300">{t('sqlEditorPage.dialogs.sqlToSubmit')}</p>
              <pre className="mt-3 max-h-72 overflow-auto whitespace-pre-wrap break-all font-mono text-[12px] leading-5 text-slate-100">
                {requestConfirmState.sql}
              </pre>
            </div>
          </div>
        ) : null}
        confirmLabel={requestConfirmState?.kind === 'sensitive-access' ? t('sqlEditorPage.dialogs.confirmSubmit') : t('sqlEditorPage.dialogs.confirmAndExport')}
        cancelLabel={t('common.actions.cancel')}
        loading={requestConfirmLoading}
        confirmDisabled={requestConfirmState !== null && exportReason.trim() === ''}
        panelClassName="max-w-3xl"
        onCancel={() => {
          setRequestConfirmState(null)
          setExportReason('')
        }}
        onConfirm={() => {
          void handleConfirmRequest()
        }}
      />
      <ConfirmDialog
        open={saveQueryDialog !== null}
        title={t('sqlEditorPage.dialogs.saveSQL')}
        description={saveQueryDialog ? (
          <div className="space-y-4">
            <div className="space-y-2">
              <label
                htmlFor="saved-query-alias"
                className="text-[11px] font-medium text-muted"
              >
                {t('sqlEditorPage.dialogs.alias')}
              </label>
              <input
                id="saved-query-alias"
                value={saveQueryDialog.label}
                maxLength={SAVED_QUERY_LABEL_MAX_LENGTH}
                onChange={(event) =>
                  setSaveQueryDialog((current) => (
                    current
                      ? {
                          ...current,
                          label: event.target.value,
                          error: '',
                        }
                      : current
                  ))
                }
                className="h-10 w-full rounded-control border border-border bg-panel px-3 text-sm text-ink outline-none transition focus:border-accent focus:ring-2 focus:ring-accent/20"
                placeholder={t('sqlEditorPage.dialogs.aliasPlaceholder')}
                autoFocus
              />
              {saveQueryDialog.error ? (
                <p className="text-[12px] font-medium text-danger">{saveQueryDialog.error}</p>
              ) : null}
            </div>
            <div className="rounded-xl border border-border bg-slate-950 p-3">
              <p className="text-[11px] font-medium text-slate-300">{t('sqlEditorPage.dialogs.sqlToSave')}</p>
              <pre className="mt-3 max-h-56 overflow-auto whitespace-pre-wrap break-all font-mono text-[12px] leading-5 text-slate-100">
                {saveQueryDialog.sql}
              </pre>
            </div>
          </div>
        ) : null}
        confirmLabel={t('sqlEditorPage.save')}
        cancelLabel={t('common.actions.cancel')}
        confirmDisabled={saveQueryDialog !== null && saveQueryDialog.label.trim() === ''}
        panelClassName="max-w-2xl"
        onCancel={() => setSaveQueryDialog(null)}
        onConfirm={() => {
          void handleConfirmSaveQuery()
        }}
      />
      <ConfirmDialog
        open={savedQueryToDelete !== null}
        title={t('sqlEditorPage.dialogs.deleteSaved')}
        description={savedQueryToDelete ? t('sqlEditorPage.dialogs.deleteSavedDescription', { label: savedQueryToDelete.label, max: SAVED_QUERY_LIMIT }) : ''}
        confirmLabel={t('sqlEditorPage.delete')}
        cancelLabel={t('common.actions.cancel')}
        tone="danger"
        onCancel={() => setSavedQueryToDelete(null)}
        onConfirm={() => {
          if (savedQueryToDelete) {
            void handleDeleteSavedQuery(savedQueryToDelete)
          }
        }}
      />
      {copiedIndicator ? (
        <div
          className="pointer-events-none fixed z-50 -translate-y-1/2 rounded-md bg-ink px-2 py-1 text-[11px] font-medium text-white shadow-lg"
          style={{ left: copiedIndicator.x + 14, top: copiedIndicator.y }}
        >
          {t('sqlEditorPage.copied')}
        </div>
      ) : null}
    </div>
  )
}
