import { useEffect, useMemo, useRef, useState } from 'react'
import CodeMirror from '@uiw/react-codemirror'
import { oneDark } from '@codemirror/theme-one-dark'
import { sql } from '@codemirror/lang-sql'
import { ArrowDown, ArrowUp, CheckCircle2, FileText, Loader2, Minus, Plus, ScrollText, Trash2, XCircle } from 'lucide-react'
import { Link, useNavigate, useSearchParams } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { ApiError } from '@/shared/api/client'
import { i18n } from '@/shared/i18n/i18n'
import { formatNumber } from '@/shared/lib/format'
import { useTheme } from '@/shared/theme/ThemeContext'
import { DropdownSelect } from '@/shared/ui/DropdownSelect'
import { DataTable, DataTableBody, DataTableCell, DataTableHead, DataTableHeaderCell, DataTableRow } from '@/shared/ui/DataTable'
import { ExpandableSql, isExpandableSql } from '@/shared/ui/ExpandableSql'
import { ReviewMessages } from '@/shared/ui/ReviewMessages'
import { reviewIssuesOf, type ReviewIssue } from '@/shared/review/reviewIssues'
import { createChangePlan, getChangePlanContinuation, listConnections, listTicketDatabases, previewChangePlan, submitChangePlan } from '@/modules/tickets/api'
import { groupConnectionOptions } from '@/modules/tickets/connectionOptions'
import type { ChangePlanPreview, ChangePlanStatement } from '@/modules/tickets/api'
import type { DBConnection } from '@/shared/types/dbConnection'

const editorExtensions = [sql()]
const inputClass = 'h-10 rounded-lg border border-border bg-panel-soft px-3 text-[13px] text-ink outline-none focus:border-accent focus:ring-2 focus:ring-accent/20'

type SQLBlockDraft = {
  id: number
  connectionID: string
  databaseName: string
  sqlContent: string
  databases: string[]
  loadingDatabases: boolean
}

function createSQLBlock(id: number): SQLBlockDraft {
  return { id, connectionID: '', databaseName: '', sqlContent: '', databases: [], loadingDatabases: false }
}

function previewErrorBlockPosition(error: ApiError) {
  const data = error.data
  if (typeof data !== 'object' || data === null || Array.isArray(data)) return null
  const position = data.block_position
  return typeof position === 'number' && Number.isInteger(position) && position > 0 ? position : null
}

function isStatementReviewError(error: ApiError) {
  return error.status === 422 && previewErrorBlockPosition(error) !== null
}

function reviewStatusClass(status: ChangePlanStatement['status']) {
  if (status === 'error') return 'border-danger/30 bg-danger/10 text-danger'
  if (status === 'warn') return 'bg-amber-50 text-amber-700 dark:bg-amber-950/50 dark:text-amber-300'
  return 'bg-emerald-50 text-emerald-700 dark:bg-emerald-950/50 dark:text-emerald-300'
}

function reviewStatusLabel(status: ChangePlanStatement['status']) {
  if (status === 'pass') return i18n.t('tickets.changePlanCreate.review.pass')
  if (status === 'warn') return i18n.t('tickets.changePlanCreate.review.warn')
  if (status === 'error') return i18n.t('tickets.changePlanCreate.review.error')
  return status
}

// Show every review message (warnings and notes such as the DDL execution method), matching ordinary
// tickets; the untrusted scan-rows note is added rather than replacing the findings.
function reviewNote(statement: ChangePlanStatement): ReviewIssue[] {
  const issues = reviewIssuesOf(statement)
  if (issues.length === 0 && (statement.status === 'error' || statement.status === 'warn')) {
    issues.push({ text: statement.reason_code?.replace(/_/g, ' ') || i18n.t('tickets.changePlanCreate.review.attention') })
  }
  if (statement.scan_rows_confidence === 'untrusted') {
    issues.push({ text: i18n.t('tickets.changePlanCreate.review.untrusted') })
  }
  return issues
}

function formatTableRows(statement: ChangePlanStatement) {
  const tables = statement.tables ?? []
  const value = (rows?: number | null) => rows == null ? '—' : formatNumber(Math.round(rows))
  if (tables.length === 0) return '—'
  if (tables.length === 1) return value(tables[0].row_count)
  return tables.map((table) => `${table.table_name}: ${value(table.row_count)}`).join('\n')
}

function formatTableSizes(statement: ChangePlanStatement) {
  const tables = statement.tables ?? []
  const value = (bytes?: number | null) => {
    if (bytes == null) return '—'
    if (bytes <= 0) return '0.00 GB'
    const gb = bytes / 1024 / 1024 / 1024
    return `${formatNumber(gb, { minimumFractionDigits: gb < 10 ? 2 : 1, maximumFractionDigits: gb < 10 ? 2 : 1 })} GB`
  }
  if (tables.length === 0) return '—'
  if (tables.length === 1) return value(tables[0].data_size_bytes)
  return tables.map((table) => `${table.table_name}: ${value(table.data_size_bytes)}`).join('\n')
}

export function ChangePlanCreatePage() {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const [searchParams] = useSearchParams()
  const continueFrom = searchParams.get('continueFrom')
  const { resolvedMode } = useTheme()
  const [step, setStep] = useState(1)
  const [title, setTitle] = useState('')
  const [description, setDescription] = useState('')
  const [sqlBlocks, setSQLBlocks] = useState<SQLBlockDraft[]>(() => [createSQLBlock(1)])
  const [connections, setConnections] = useState<DBConnection[]>([])
  const [preview, setPreview] = useState<ChangePlanPreview | null>(null)
  const [reviewErrorStatements, setReviewErrorStatements] = useState<ChangePlanStatement[]>([])
  const [expandedStatementSQLs, setExpandedStatementSQLs] = useState<Set<string>>(() => new Set())
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [blockErrors, setBlockErrors] = useState<Record<number, string>>({})
  const [sourcePlan, setSourcePlan] = useState<{ id: number; planNo: string } | null>(null)
  const nextBlockID = useRef(2)
  const requestRef = useRef(0)
  const abortRef = useRef<AbortController | null>(null)

  useEffect(() => {
    let active = true
    void listConnections().then((response) => {
      if (active) setConnections(response.connections.filter((item) => item.db_type === 'mysql' || item.db_type === 'postgres'))
    }).catch((loadError) => {
      if (active) setError(loadError instanceof ApiError ? loadError.message : i18n.t('tickets.changePlanCreate.errors.connections'))
    })
    return () => {
      active = false
      abortRef.current?.abort()
    }
  }, [])

  useEffect(() => {
    if (!continueFrom) return
    let active = true
    void getChangePlanContinuation(continueFrom).then((continuation) => {
      if (!active) return
      setTitle(continuation.title)
      setDescription(continuation.description ?? '')
      setSourcePlan({ id: continuation.source_change_plan_id, planNo: continuation.source_plan_no })
      setSQLBlocks(continuation.sql_blocks.map((block, index) => ({ id: index + 1, connectionID: String(block.db_connection_id), databaseName: block.database_name, sqlContent: block.sql_content, databases: [block.database_name], loadingDatabases: false })))
      nextBlockID.current = continuation.sql_blocks.length + 1
    }).catch((loadError) => {
      if (active) setError(loadError instanceof ApiError ? loadError.message : i18n.t('tickets.changePlanCreate.errors.continuation'))
    })
    return () => { active = false }
  }, [continueFrom])

  const connectionOptions = useMemo(() => [
    { value: '', label: t('tickets.changePlanCreate.selectConnection') },
    ...groupConnectionOptions(connections),
  ], [connections, t])

  function updateBlock(id: number, update: (block: SQLBlockDraft) => SQLBlockDraft) {
    setSQLBlocks((current) => current.map((block) => block.id === id ? update(block) : block))
    setPreview(null)
    setReviewErrorStatements([])
    setBlockErrors((current) => {
      if (!(id in current)) return current
      const next = { ...current }
      delete next[id]
      return next
    })
  }

  async function selectConnection(id: number, connectionID: string) {
    updateBlock(id, (block) => ({ ...block, connectionID, databaseName: '', databases: [], loadingDatabases: Boolean(connectionID) }))
    if (!connectionID) return
    try {
      const response = await listTicketDatabases(Number(connectionID))
      updateBlock(id, (block) => block.connectionID === connectionID
        ? { ...block, databases: response.databases.map((item) => item.name), loadingDatabases: false }
        : block)
    } catch (loadError) {
      updateBlock(id, (block) => block.connectionID === connectionID ? { ...block, loadingDatabases: false } : block)
      setError(loadError instanceof ApiError ? loadError.message : t('tickets.changePlanCreate.errors.databases'))
    }
  }

  function moveBlock(index: number, direction: -1 | 1) {
    setPreview(null)
    setReviewErrorStatements([])
    setSQLBlocks((current) => {
      const target = index + direction
      if (target < 0 || target >= current.length) return current
      const next = [...current]
      ;[next[index], next[target]] = [next[target], next[index]]
      return next
    })
  }

  async function continueFromInput() {
    if (!title.trim() || sqlBlocks.some((block) => !block.connectionID || !block.databaseName || !block.sqlContent.trim())) {
      setError(t('tickets.changePlanCreate.errors.required'))
      return
    }
    abortRef.current?.abort()
    const controller = new AbortController()
    abortRef.current = controller
    const requestID = ++requestRef.current
    const requestedBlockIDs = sqlBlocks.map((block) => block.id)
    setLoading(true)
    setError(null)
    setBlockErrors({})
    setReviewErrorStatements([])
    try {
      const result = await previewChangePlan({
        title: title.trim(),
        description: description.trim() || null,
        sql_blocks: sqlBlocks.map((block, index) => ({
          position: index + 1,
          db_connection_id: Number(block.connectionID),
          database_name: block.databaseName,
          sql_content: block.sqlContent,
        })),
      }, controller.signal)
      if (requestID !== requestRef.current) return
      setExpandedStatementSQLs(new Set())
      setPreview(result)
    } catch (previewError) {
      if (controller.signal.aborted || requestID !== requestRef.current) return
      if (previewError instanceof ApiError) {
        const blockPosition = previewErrorBlockPosition(previewError)
        const blockID = blockPosition === null ? undefined : requestedBlockIDs[blockPosition - 1]
        const block = blockID === undefined ? undefined : sqlBlocks.find((item) => item.id === blockID)
        if (block && isStatementReviewError(previewError)) {
          setReviewErrorStatements([{
            seq: 1,
            kind: 'unknown',
            raw_sql: block.sqlContent,
            normalized_sql: block.sqlContent,
            status: 'error',
            message: previewError.message,
          }])
          return
        }
        if (blockID !== undefined) {
          setBlockErrors({ [blockID]: previewError.message })
          return
        }
        setError(previewError.message)
      } else {
        setError(t('tickets.changePlanCreate.errors.preview'))
      }
    } finally {
      if (requestID === requestRef.current) setLoading(false)
    }
  }

  async function handleSubmit() {
    if (!preview?.preview_hash) return
    setLoading(true)
    setError(null)
    try {
      const created = await createChangePlan({ title: title.trim(), description: description.trim() || null, preview_hash: preview.preview_hash, source_change_plan_id: sourcePlan?.id, stages: preview.stages })
      const submitted = await submitChangePlan(created.id, preview.preview_hash)
      navigate(`/tickets/change-plans/${submitted.id}`, { replace: true })
    } catch (submitError) {
      setError(submitError instanceof ApiError ? submitError.message : t('tickets.changePlanCreate.errors.submit'))
    } finally {
      setLoading(false)
    }
  }

  const connectionName = (id: number) => connections.find((connection) => connection.id === id)?.name ?? t('tickets.changePlanCreate.connectionFallback', { id })
  const reviewStatements = preview?.stages.flatMap((stage) => stage.items.flatMap((item) => item.statements ?? [])) ?? reviewErrorStatements
  const reviewFailed = reviewErrorStatements.length > 0 || preview?.full_review_status === 'failed'
  const reviewDisabled = loading || !title.trim() || sqlBlocks.some((block) => !block.connectionID || !block.databaseName || !block.sqlContent.trim())

  return (
    <div className="flex min-h-full flex-col gap-3 p-3 sm:p-4">
      <div className="flex w-fit max-w-full shrink-0 gap-1 overflow-x-auto rounded-lg border border-border bg-panel-soft p-1">
        {[t('tickets.changePlanCreate.steps.input'), t('tickets.changePlanCreate.steps.preview')].map((label, index) => <span key={label} className={`whitespace-nowrap rounded-lg px-3 py-1.5 text-[12px] ${step === index + 1 ? 'bg-panel font-semibold text-ink shadow-sm' : 'text-muted'}`}>{index + 1}. {label}</span>)}
      </div>

      {error ? <div role="alert" className="rounded-lg border border-danger/30 bg-danger/10 px-3 py-2 text-[12px] text-danger">{error}</div> : null}
      {sourcePlan ? <div className="rounded-lg border border-warning/30 bg-warning/10 px-3 py-2 text-[12px] text-warning">{t('tickets.changePlanCreate.continuationPrefix')} <Link className="font-semibold underline" to={`/tickets/change-plans/${sourcePlan.id}`}>{sourcePlan.planNo}</Link>. {t('tickets.changePlanCreate.continuationSuffix')}</div> : null}

      {step === 1 ? <div className="grid gap-3">
        <section className="rounded-xl border border-border bg-panel shadow-soft">
          <div className="border-b border-border/80 px-4 py-3"><div className="flex items-center gap-2"><FileText className="h-4 w-4 text-muted" /><p className="text-[13px] font-semibold text-ink">{t('tickets.changePlanCreate.planInfo')}</p></div></div>
          <div className="grid gap-3 px-4 py-4 lg:grid-cols-2">
            <label className="flex flex-col gap-1.5">
              <span className="text-[12px] font-semibold text-ink">{t('tickets.changePlanCreate.title')} <span className="text-danger">*</span></span>
              <input aria-label={t('tickets.changePlanCreate.planTitleAria')} className={inputClass} value={title} placeholder={t('tickets.changePlanCreate.titlePlaceholder')} onChange={(event) => { setTitle(event.target.value); setPreview(null); setReviewErrorStatements([]) }} />
            </label>
            <label className="flex flex-col gap-1.5">
              <span className="text-[12px] font-semibold text-ink">{t('tickets.changePlanCreate.description')}</span>
              <input aria-label={t('tickets.changePlanCreate.description')} className={inputClass} value={description} placeholder={t('tickets.changePlanCreate.descriptionPlaceholder')} onChange={(event) => { setDescription(event.target.value); setPreview(null); setReviewErrorStatements([]) }} />
            </label>
          </div>
        </section>
        {sqlBlocks.map((block, index) => <section key={block.id} className="rounded-xl border border-border bg-panel shadow-soft">
          <div className="flex items-center justify-between gap-3 border-b border-border px-4 py-3">
            <div className="flex items-center gap-2"><ScrollText className="h-4 w-4 text-muted" /><p className="text-[13px] font-semibold text-ink">{t('tickets.changePlanCreate.sqlContent', { number: index + 1 })} <span className="text-danger">*</span></p></div>
            <div className="flex items-center gap-1">
              <button type="button" aria-label={t('tickets.changePlanCreate.moveUp', { number: index + 1 })} disabled={index === 0} onClick={() => moveBlock(index, -1)} className="rounded-md p-2 text-muted hover:bg-panel-soft hover:text-ink disabled:opacity-30"><ArrowUp className="h-4 w-4" /></button>
              <button type="button" aria-label={t('tickets.changePlanCreate.moveDown', { number: index + 1 })} disabled={index === sqlBlocks.length - 1} onClick={() => moveBlock(index, 1)} className="rounded-md p-2 text-muted hover:bg-panel-soft hover:text-ink disabled:opacity-30"><ArrowDown className="h-4 w-4" /></button>
              <button type="button" aria-label={t('tickets.changePlanCreate.remove', { number: index + 1 })} disabled={sqlBlocks.length === 1} onClick={() => { setSQLBlocks((current) => current.filter((item) => item.id !== block.id)); setPreview(null); setReviewErrorStatements([]) }} className="rounded-md p-2 text-danger hover:bg-danger/10 disabled:opacity-30"><Trash2 className="h-4 w-4" /></button>
            </div>
          </div>
          <div className="grid gap-3 p-4">
            {blockErrors[block.id] ? <div role="alert" className="rounded-lg border border-danger/30 bg-danger/10 px-3 py-2 text-[12px] text-danger">{blockErrors[block.id]}</div> : null}
            <div className="grid gap-3 lg:grid-cols-2">
              <label className="flex flex-col gap-1.5">
                <span className="text-[12px] font-semibold text-ink">{t('tickets.changePlanCreate.targetInstance')} <span className="text-danger">*</span></span>
                <DropdownSelect ariaLabel={t('tickets.changePlanCreate.connectionAria', { number: index + 1 })} value={block.connectionID} onChange={(value) => void selectConnection(block.id, value)} options={connectionOptions} searchable />
              </label>
              <label className="flex flex-col gap-1.5">
                <span className="text-[12px] font-semibold text-ink">{t('tickets.changePlanCreate.targetDatabase')} <span className="text-danger">*</span></span>
                <DropdownSelect ariaLabel={t('tickets.changePlanCreate.databaseAria', { number: index + 1 })} value={block.databaseName} onChange={(value) => updateBlock(block.id, (current) => ({ ...current, databaseName: value }))} options={[{ value: '', label: block.loadingDatabases ? t('tickets.changePlanCreate.loadingDatabases') : t('tickets.changePlanCreate.selectDatabase') }, ...block.databases.map((name) => ({ value: name, label: name }))]} searchable disabled={!block.connectionID || block.loadingDatabases} />
              </label>
            </div>
            <label className="grid gap-1.5">
              <span className="sr-only">{t('tickets.changePlanCreate.sqlContent', { number: index + 1 })}</span>
              <CodeMirror aria-label={t('tickets.changePlanCreate.sqlAria', { number: index + 1 })} value={block.sqlContent} onChange={(value) => updateBlock(block.id, (current) => ({ ...current, sqlContent: value }))} extensions={editorExtensions} theme={resolvedMode === 'dark' ? oneDark : 'light'} basicSetup={{ lineNumbers: true, foldGutter: false, highlightActiveLine: true }} minHeight="220px" className="overflow-hidden rounded-lg border border-border text-[13px]" />
            </label>
          </div>
        </section>)}
        {reviewFailed ? <div className="rounded-lg border border-danger/20 bg-red-50 px-4 py-3 text-[13px] text-danger dark:bg-red-950/50 dark:text-red-300">{t('tickets.changePlanCreate.review.failedMessage')}</div> : null}
        {reviewStatements.length > 0 ? <section className="overflow-hidden rounded-xl border border-border bg-panel shadow-soft">
          <div className="flex items-center justify-between border-b border-border px-4 py-3"><p className="text-[13px] font-semibold text-ink">{t('tickets.changePlanCreate.review.results')}</p><span className={`inline-flex items-center gap-1 rounded-full px-2.5 py-1 text-[11px] font-semibold ${reviewFailed ? 'bg-red-50 text-danger dark:bg-red-950/50 dark:text-red-300' : 'bg-emerald-50 text-emerald-700 dark:bg-emerald-950/50 dark:text-emerald-300'}`}>{reviewFailed ? <XCircle className="h-3.5 w-3.5" /> : <CheckCircle2 className="h-3.5 w-3.5" />}{reviewFailed ? t('tickets.changePlanCreate.review.failed') : t('tickets.changePlanCreate.review.passed')}</span></div>
          <div className="overflow-x-auto p-4"><DataTable className="min-w-[980px] w-full table-fixed">
            <colgroup><col className="w-[36px]" /><col className="w-[52px]" /><col className="w-[38%]" /><col className="w-[100px]" /><col className="w-[100px]" /><col className="w-[100px]" /><col className="w-[100px]" /><col /></colgroup>
            <DataTableHead><tr><DataTableHeaderCell aria-label={t('tickets.changePlanCreate.review.expandSQL')} /><DataTableHeaderCell>ID</DataTableHeaderCell><DataTableHeaderCell>SQL</DataTableHeaderCell><DataTableHeaderCell>{t('tickets.changePlanCreate.review.tableRows')}</DataTableHeaderCell><DataTableHeaderCell>{t('tickets.changePlanCreate.review.tableSize')}</DataTableHeaderCell><DataTableHeaderCell>{t('tickets.changePlanCreate.review.scanRows')}</DataTableHeaderCell><DataTableHeaderCell>{t('tickets.changePlanCreate.review.result')}</DataTableHeaderCell><DataTableHeaderCell>{t('tickets.changePlanCreate.review.message')}</DataTableHeaderCell></tr></DataTableHead>
            <DataTableBody>{reviewStatements.map((statement, index) => {
              const rowKey = `review-${index}`
              const expanded = expandedStatementSQLs.has(rowKey)
              const expandable = isExpandableSql(statement.raw_sql)
              const note = reviewNote(statement)
              return <DataTableRow key={rowKey}><DataTableCell className="px-2 align-top">{expandable ? <button type="button" onClick={() => setExpandedStatementSQLs((current) => { const next = new Set(current); if (expanded) next.delete(rowKey); else next.add(rowKey); return next })} className="inline-flex h-6 w-5 items-center justify-center rounded-md text-primary hover:bg-panel-soft" aria-expanded={expanded} aria-label={t(expanded ? 'tickets.changePlanCreate.review.collapseStatement' : 'tickets.changePlanCreate.review.showStatement', { number: index + 1 })}>{expanded ? <Minus className="h-3.5 w-3.5" /> : <Plus className="h-3.5 w-3.5" />}</button> : null}</DataTableCell><DataTableCell className="align-top tabular-nums">{index + 1}</DataTableCell><DataTableCell className="min-w-0 overflow-hidden align-top"><ExpandableSql value={statement.raw_sql} label={t('tickets.changePlanCreate.review.statementSQL', { number: index + 1 })} expanded={expanded} showToggle={false} expandedMaxHeight={false} /></DataTableCell><DataTableCell className="whitespace-pre-line align-top tabular-nums">{formatTableRows(statement)}</DataTableCell><DataTableCell className="whitespace-pre-line align-top">{formatTableSizes(statement)}</DataTableCell><DataTableCell className="align-top tabular-nums text-muted">{statement.scan_rows ?? t('tickets.changePlanCreate.review.unavailable')}</DataTableCell><DataTableCell className="align-top"><span className={`inline-flex rounded-full px-2 py-1 text-[11px] font-semibold ${reviewStatusClass(statement.status)}`}>{reviewStatusLabel(statement.status)}</span></DataTableCell><DataTableCell className="align-top">{note.length > 0 ? <ReviewMessages issues={note} empty="" /> : <span className="text-muted">—</span>}</DataTableCell></DataTableRow>
            })}</DataTableBody>
          </DataTable></div>
        </section> : null}
        <div className="flex flex-wrap items-center justify-between gap-3">
          <button type="button" onClick={() => { setSQLBlocks((current) => [...current, createSQLBlock(nextBlockID.current++)]); setPreview(null); setReviewErrorStatements([]) }} className="inline-flex h-9 items-center gap-2 rounded-lg border border-border px-3 text-[12px] font-semibold text-ink"><Plus className="h-4 w-4" />{t('tickets.changePlanCreate.addBlock')}</button>
          <div className="flex items-center gap-2"><button type="button" onClick={() => void continueFromInput()} disabled={reviewDisabled} className="inline-flex h-10 items-center gap-2 rounded-lg border border-border bg-panel px-4 text-[13px] font-semibold text-ink transition hover:bg-panel-soft disabled:cursor-not-allowed disabled:opacity-50">{loading ? <Loader2 className="h-4 w-4 animate-spin" /> : null}{t('tickets.changePlanCreate.sqlReview')}</button><button type="button" onClick={() => setStep(2)} disabled={!preview || preview.full_review_status === 'failed'} className="h-10 rounded-lg bg-brand px-4 text-[13px] font-semibold text-brand-fg transition hover:bg-brand/90 disabled:cursor-not-allowed disabled:opacity-50">{t('tickets.changePlanCreate.continuePreview')}</button></div>
        </div>
      </div> : null}

      {step === 2 && preview ? <section className="grid gap-3">
        {preview.stages.map((stage) => <div key={stage.position} className="rounded-lg border border-border bg-panel shadow-soft">
          <div className="border-b border-border px-4 py-3"><p className="text-[13px] font-semibold text-ink">{t('tickets.changePlanCreate.stage', { number: stage.position })}: {stage.name.replace(/^Stage \d+\s*-\s*/i, '')}</p></div>
          <div className="divide-y divide-border">{stage.items.map((item) => <div key={item.position} className="grid min-w-0 gap-3 p-4">
            <div className="grid gap-3 sm:grid-cols-[auto_minmax(160px,1fr)_minmax(140px,1fr)] sm:items-center">
              <span className={`h-fit w-fit rounded px-2 py-1 text-[11px] font-semibold ${item.ticket_type === 'ddl' ? 'bg-accent/10 text-accent' : 'bg-warning/10 text-warning'}`}>{item.ticket_type.toUpperCase()}</span>
              <div className="min-w-0"><p className="text-[11px] font-medium text-muted">{t('tickets.changePlanCreate.connection')}</p><p className="mt-1 truncate text-[12px] font-semibold text-ink" title={connectionName(item.db_connection_id)}>{connectionName(item.db_connection_id)}</p></div>
              <div className="min-w-0"><p className="text-[11px] font-medium text-muted">{t('tickets.changePlanCreate.database')}</p><p className="mt-1 truncate text-[12px] font-semibold text-ink" title={item.database_name}>{item.database_name}</p></div>
            </div>
            <div className="rounded-lg border border-border bg-panel p-3"><ExpandableSql value={item.sql_content} label={t('tickets.changePlanCreate.stageSQL', { number: stage.position })} /></div>
          </div>)}</div>
        </div>)}
        <div className="flex flex-wrap items-end justify-between gap-3">
          <button type="button" onClick={() => setStep(1)} className="h-9 rounded-lg border border-border px-4 text-[12px] font-semibold text-ink">{t('tickets.changePlanCreate.back')}</button>
          <button type="button" onClick={() => void handleSubmit()} disabled={loading || preview.full_review_status === 'failed'} className="inline-flex h-9 items-center gap-2 rounded-lg bg-brand px-4 text-[12px] font-semibold text-brand-fg transition hover:bg-brand/90 disabled:opacity-50">{loading ? <Loader2 className="h-4 w-4 animate-spin" /> : null}{t('tickets.changePlanCreate.submit')}</button>
        </div>
      </section> : null}
    </div>
  )
}
