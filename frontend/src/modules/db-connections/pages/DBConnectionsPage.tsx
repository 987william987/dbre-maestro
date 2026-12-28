import { useDismissablePanel } from '@/shared/ui/useDismissablePanel'
import { useEffect, useMemo, useState } from 'react'
import type { FormEvent, ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import type { TFunction } from 'i18next'
import { createPortal } from 'react-dom'
import { Link } from 'react-router-dom'
import { Loader2, Pencil, Plus, ServerCog, Trash2, X } from 'lucide-react'
import { createDBConnection, deleteDBConnection, listDBConnections, patchDBConnection, testCredentialSecret, testDBConnection, testRollbackCapability } from '@/modules/db-connections/api'
import { cn } from '@/lib/utils'
import { STALE_ROWS_CLASS, useCachedQuery } from '@/shared/lib/useCachedQuery'
import { ApiError } from '@/shared/api/client'
import { useAuth } from '@/shared/auth/AuthContext'
import { i18n } from '@/shared/i18n/i18n'
import { formatDateTime } from '@/shared/lib/format'
import type { DBConnection } from '@/shared/types/dbConnection'
import { EmptyBlock } from '@/shared/ui/EmptyBlock'
import { ConfirmDialog } from '@/shared/ui/ConfirmDialog'
import { DropdownSelect } from '@/shared/ui/DropdownSelect'
import { InlineAlert } from '@/shared/ui/InlineAlert'
import { LoadingBlock } from '@/shared/ui/LoadingBlock'
import { Pagination } from '@/shared/ui/Pagination'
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
} from '@/shared/ui/DataTable'

type DrawerState =
  | { mode: 'create' }
  | { mode: 'edit'; connectionId: number }
  | null

type ConnectionForm = {
  name: string
  dbType: 'mysql' | 'postgres' | 'redis'
  readonlyHost: string
  readonlyPort: string
  readwriteHost: string
  readwritePort: string
  readonlyUsername: string
  readonlyPassword: string
  readwriteUsername: string
  readwritePassword: string
  rollbackUsername: string
  rollbackPassword: string
  operationsUsername: string
  operationsPassword: string
  sslMode: 'prefer' | 'disable' | 'require'
  credentialSources: Record<CredentialRole, CredentialSource>
  secretRefs: Record<CredentialRole, string>
}

type CredentialRole = 'readonly' | 'readwrite' | 'rollback' | 'operations'
/** manual：帳密存在 Maestro；secret：帳密從 AWS Secrets Manager 讀，Maestro 只存 secret 名稱或 ARN。 */
type CredentialSource = 'manual' | 'secret'

const CREDENTIAL_ROLES: CredentialRole[] = ['readonly', 'readwrite', 'rollback', 'operations']

const MANUAL_CREDENTIAL_SOURCES: Record<CredentialRole, CredentialSource> = {
  readonly: 'manual',
  readwrite: 'manual',
  rollback: 'manual',
  operations: 'manual',
}

const EMPTY_SECRET_REFS: Record<CredentialRole, string> = { readonly: '', readwrite: '', rollback: '', operations: '' }

const DEFAULT_PORT_BY_DB_TYPE: Record<ConnectionForm['dbType'], string> = {
  mysql: '3306',
  postgres: '5432',
  redis: '6379',
}

const EMPTY_FORM: ConnectionForm = {
  name: '',
  dbType: 'mysql',
  readonlyHost: '',
  readonlyPort: '3306',
  readwriteHost: '',
  readwritePort: '3306',
  readonlyUsername: '',
  readonlyPassword: '',
  readwriteUsername: '',
  readwritePassword: '',
  rollbackUsername: '',
  rollbackPassword: '',
  operationsUsername: '',
  operationsPassword: '',
  sslMode: 'prefer',
  credentialSources: MANUAL_CREDENTIAL_SOURCES,
  secretRefs: EMPTY_SECRET_REFS,
}

const SSL_MODE_OPTIONS = [
  { value: 'prefer', label: 'prefer' },
  { value: 'disable', label: 'disable' },
  { value: 'require', label: 'require' },
] as const

const DB_TYPE_OPTIONS = [
  { value: 'mysql', label: 'MySQL / MariaDB' },
  { value: 'postgres', label: 'PostgreSQL' },
  { value: 'redis', label: 'Redis' },
] as const

const PAGE_SIZE = 20

const EMPTY_CONNECTIONS: DBConnection[] = []

export function DBConnectionsPage() {
  const { t } = useTranslation()
  const { user } = useAuth()
  const { pushToast } = useToast()
  const canWrite = user?.permissions.includes('db_connections.write') ?? false
  const detailView = user?.permissions.includes('db_connections.overview') ? 'overview' : user?.permissions.includes('db_connections.databases') ? 'databases' : 'accounts'
  const connectionsQuery = useCachedQuery('db-connections:list', () => listDBConnections())
  const connections = connectionsQuery.data?.connections ?? EMPTY_CONNECTIONS
  const loading = !connectionsQuery.loaded
  const loadError = connectionsQuery.error
    ? (connectionsQuery.error instanceof ApiError ? connectionsQuery.error.message : i18n.t('dbConnections.list.errors.load'))
    : ''
  const [offset, setOffset] = useState(0)
  // Errors from actions (test, delete); the list's own load error is loadError.
  const [error, setError] = useState('')
  const [drawerState, setDrawerState] = useState<DrawerState>(null)
  const [drawerError, setDrawerError] = useState('')
  const [drawerLoading, setDrawerLoading] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const [form, setForm] = useState<ConnectionForm>(EMPTY_FORM)
  const [selectedConnection, setSelectedConnection] = useState<DBConnection | null>(null)
  const [connectionTestingId, setConnectionTestingId] = useState<number | null>(null)
  const [rollbackTestingId, setRollbackTestingId] = useState<number | null>(null)
  const [deletingId, setDeletingId] = useState<number | null>(null)
  const [pendingDeleteId, setPendingDeleteId] = useState<number | null>(null)
  const [nameKeyword, setNameKeyword] = useState('')
  const [typeKeyword, setTypeKeyword] = useState('')
  const [endpointKeyword, setEndpointKeyword] = useState('')

  const drawerReadOnly = !canWrite
  async function loadConnections() {
    setError('')
    await connectionsQuery.reload()
  }

  function openCreateDrawer() {
    setDrawerState({ mode: 'create' })
    setDrawerError('')
    setDrawerLoading(false)
    setSelectedConnection(null)
    setForm(EMPTY_FORM)
  }

  function openEditDrawer(connection: DBConnection) {
    setDrawerState({ mode: 'edit', connectionId: connection.id })
    setDrawerError('')
    setDrawerLoading(false)
    setSelectedConnection(connection)
    setForm({
      name: connection.name,
      dbType: normalizeDBType(connection.db_type),
      readonlyHost: connection.readonly_host || connection.host,
      readonlyPort: String(connection.readonly_port || connection.port),
      readwriteHost: connection.readwrite_host || connection.readonly_host || connection.host,
      readwritePort: String(connection.readwrite_port || connection.readonly_port || connection.port),
      readonlyUsername: findCredentialUsername(connection, 'readonly') ?? connection.username ?? '',
      readonlyPassword: '',
      readwriteUsername: findCredentialUsername(connection, 'readwrite') ?? '',
      readwritePassword: '',
      rollbackUsername: findCredentialUsername(connection, 'rollback') ?? '',
      rollbackPassword: '',
      operationsUsername: findCredentialUsername(connection, 'operations') ?? '',
      operationsPassword: '',
      sslMode: normalizeSSLMode(connection.ssl_mode),
      credentialSources: Object.fromEntries(
        CREDENTIAL_ROLES.map((role) => [role, findCredentialSecretRef(connection, role) ? 'secret' : 'manual']),
      ) as Record<CredentialRole, CredentialSource>,
      secretRefs: Object.fromEntries(CREDENTIAL_ROLES.map((role) => [role, findCredentialSecretRef(connection, role) ?? ''])) as Record<CredentialRole, string>,
    })
  }

  function closeDrawer() {
    setDrawerState(null)
    setDrawerError('')
    setDrawerLoading(false)
    setSubmitting(false)
    setSelectedConnection(null)
    setForm(EMPTY_FORM)
  }

  // Escape, a press outside the panel and the close button all ask first when something was edited.
  const drawerPanel = useDismissablePanel({ open: drawerState !== null, onClose: closeDrawer, busy: submitting })

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!canWrite) {
      return
    }
    if (!drawerState) {
      return
    }

    setSubmitting(true)
    setDrawerError('')

    try {
      if (drawerState.mode === 'create') {
        await createDBConnection(toPayload(form))
        pushToast(t('dbConnections.list.messages.created'), 'success')
      } else if (selectedConnection) {
        const endpointError = getEndpointPasswordError(selectedConnection, form, t)
        if (endpointError) {
          setDrawerError(endpointError)
          return
        }
        await patchDBConnection(selectedConnection.id, toPayload(form))
        pushToast(t('dbConnections.list.messages.updated'), 'success')
      }
      await loadConnections()
      closeDrawer()
    } catch (submitError) {
      setDrawerError(submitError instanceof ApiError ? submitError.message : t(drawerState.mode === 'create' ? 'dbConnections.list.errors.create' : 'dbConnections.list.errors.update'))
    } finally {
      setSubmitting(false)
    }
  }

  async function handleTest(id: number) {
    if (!canWrite) {
      return
    }
    setConnectionTestingId(id)
    setError('')
    const targetConnection = connections.find((connection) => connection.id === id)
    const connectionName = targetConnection?.name ?? `#${id}`
    try {
      const result = await testDBConnection(id)
      connectionsQuery.setData((current) => ({
        ...current,
        connections: current.connections.map((connection) => (
          connection.id === id
            ? {
              ...connection,
              last_test_status: result.last_test_status,
              last_test_error: result.last_test_error ?? null,
              last_tested_at: result.last_tested_at ?? new Date().toISOString(),
            }
            : connection
        )),
      }))
      if (result.ok) {
        pushToast(t('dbConnections.list.messages.testSucceeded', { name: connectionName, roles: formatTestedCredentialRoles(result, t) }), 'success', { placement: 'center' })
      } else {
        pushToast(t('dbConnections.list.messages.testFailed', { name: connectionName, error: formatConnectionTestFailure(result, t('dbConnections.list.errors.test')) }), 'error', { placement: 'center', durationMs: 4200 })
      }
    } catch (testError) {
      const message = testError instanceof ApiError ? testError.message : t('dbConnections.list.errors.test')
      pushToast(t('dbConnections.list.messages.testFailed', { name: connectionName, error: message }), 'error', { placement: 'center', durationMs: 3600 })
    } finally {
      setConnectionTestingId(null)
    }
  }

  async function handleTestRollback(id: number) {
    if (!canWrite) {
      return
    }
    setRollbackTestingId(id)
    setError('')
    const targetConnection = connections.find((connection) => connection.id === id)
    const connectionName = targetConnection?.name ?? `#${id}`
    try {
      const result = await testRollbackCapability(id)
      if (result.ok) {
        const binlog = result.binlog ? ` (${result.binlog.file}:${result.binlog.pos})` : ''
        pushToast(t('dbConnections.list.messages.rollbackPassed', { name: connectionName, binlog }), 'success', { placement: 'center', durationMs: 4200 })
      } else {
        pushToast(t('dbConnections.list.messages.rollbackFailed', { name: connectionName, error: result.message }), 'error', { placement: 'center', durationMs: 5200 })
      }
    } catch (testError) {
      const message = testError instanceof ApiError ? testError.message : t('dbConnections.list.errors.rollbackTest')
      pushToast(t('dbConnections.list.messages.rollbackFailed', { name: connectionName, error: message }), 'error', { placement: 'center', durationMs: 4200 })
    } finally {
      setRollbackTestingId(null)
    }
  }

  async function handleDelete(id: number) {
    if (!canWrite) {
      return
    }
    setDeletingId(id)
    setError('')
    try {
      await deleteDBConnection(id)
      await loadConnections()
      pushToast(t('dbConnections.list.messages.deleted'), 'success')
      if (drawerState?.mode === 'edit' && drawerState.connectionId === id) {
        closeDrawer()
      }
    } catch (deleteError) {
      setError(deleteError instanceof ApiError ? deleteError.message : t('dbConnections.list.errors.delete'))
    } finally {
      setDeletingId(null)
      setPendingDeleteId(null)
    }
  }

  const sortedConnections = useMemo(() => {
    const normalizedNameKeyword = nameKeyword.trim().toLowerCase()
    const normalizedTypeKeyword = typeKeyword.trim().toLowerCase()
    const normalizedEndpointKeyword = endpointKeyword.trim().toLowerCase()

    return connections.filter((connection) => {
      const nameMatches = normalizedNameKeyword === '' || connection.name.toLowerCase().includes(normalizedNameKeyword)
      const typeText = `${connection.db_type} ${formatDBType(connection.db_type)}`.toLowerCase()
      const typeMatches = normalizedTypeKeyword === '' || typeText.includes(normalizedTypeKeyword)
      const endpointText = [
        formatReadonlyConnectionTarget(connection),
        formatReadwriteConnectionTarget(connection),
        connection.host,
        connection.readonly_host,
        connection.readwrite_host,
      ].filter(Boolean).join(' ').toLowerCase()
      const endpointMatches = normalizedEndpointKeyword === '' || endpointText.includes(normalizedEndpointKeyword)
      return nameMatches && typeMatches && endpointMatches
    }).sort((left, right) => {
      const leftFailed = left.last_test_status === 'failed' ? 1 : 0
      const rightFailed = right.last_test_status === 'failed' ? 1 : 0
      if (leftFailed !== rightFailed) {
        return rightFailed - leftFailed
      }
      return right.created_at.localeCompare(left.created_at)
    })
  }, [connections, endpointKeyword, nameKeyword, typeKeyword])
  const pagedConnections = useMemo(() => sortedConnections.slice(offset, offset + PAGE_SIZE), [offset, sortedConnections])
  const endpointPasswordError = drawerState?.mode === 'edit' && selectedConnection
    ? getEndpointPasswordError(selectedConnection, form, t)
    : ''

  useEffect(() => {
    if (offset > 0 && offset >= sortedConnections.length) {
      setOffset(Math.max(0, Math.floor((Math.max(sortedConnections.length - 1, 0)) / PAGE_SIZE) * PAGE_SIZE))
    }
  }, [offset, sortedConnections.length])

  return (
    <div className="flex min-h-full flex-col gap-3 p-3 sm:p-4">
      <div className="grid gap-3 lg:grid-cols-[minmax(180px,0.85fr)_140px_minmax(260px,1fr)_auto]">
        <SearchInput
          aria-label={t('dbConnections.list.search.nameAria')}
          value={nameKeyword}
          onChange={(event) => {
            setNameKeyword(event.target.value)
            setOffset(0)
          }}
          placeholder={t('dbConnections.list.columns.name')}
        />
        <SearchInput
          aria-label={t('dbConnections.list.search.typeAria')}
          value={typeKeyword}
          onChange={(event) => {
            setTypeKeyword(event.target.value)
            setOffset(0)
          }}
          placeholder={t('dbConnections.list.columns.type')}
        />
        <SearchInput
          aria-label={t('dbConnections.list.search.endpointAria')}
          value={endpointKeyword}
          onChange={(event) => {
            setEndpointKeyword(event.target.value)
            setOffset(0)
          }}
          placeholder={t('dbConnections.list.search.endpoint')}
        />
        {canWrite ? (
        <div className="flex justify-end">
          <button
            type="button"
            onClick={openCreateDrawer}
            className="inline-flex h-9 shrink-0 items-center justify-center gap-2 rounded-lg bg-brand px-3 text-[12px] font-bold text-white shadow-soft transition hover:bg-brand/90"
          >
            <Plus className="h-4 w-4" />
            {t('dbConnections.list.actions.new')}
          </button>
        </div>
        ) : null}
      </div>

      {loadError || error ? <InlineAlert>{loadError || error}</InlineAlert> : null}

      <DataTableSurface>
            {loading ? (
              <LoadingBlock message={t('dbConnections.list.loading')} className="h-48 rounded-none border-0 bg-transparent" />
            ) : loadError && connections.length === 0 ? (
              <EmptyBlock>{t('common.loadFailed')}</EmptyBlock>
            ) : sortedConnections.length === 0 ? (
              <EmptyBlock>
                {connections.length === 0 ? t('dbConnections.list.empty') : t('dbConnections.list.noMatches')}
              </EmptyBlock>
            ) : (
              <DataTableScroll aria-busy={connectionsQuery.stale} className={connectionsQuery.stale ? STALE_ROWS_CLASS : undefined}>
                <DataTable>
                  <DataTableHead>
                    <tr>
                      <DataTableHeaderCell>{t('dbConnections.list.columns.name')}</DataTableHeaderCell>
                      <DataTableHeaderCell>{t('dbConnections.list.columns.type')}</DataTableHeaderCell>
                      <DataTableHeaderCell>{t('dbConnections.list.columns.readonlyEndpoint')}</DataTableHeaderCell>
                      <DataTableHeaderCell>{t('dbConnections.list.columns.readwriteEndpoint')}</DataTableHeaderCell>
                      <DataTableHeaderCell>{t('dbConnections.list.columns.credentialSource')}</DataTableHeaderCell>
                      <DataTableHeaderCell>
                        <div className="group relative inline-flex">
                          <span>SSL</span>
                          <div className="pointer-events-none absolute left-0 top-[calc(100%+8px)] z-10 hidden w-52 rounded-md border border-border bg-panel px-3 py-2 text-[11px] font-medium normal-case tracking-normal text-muted shadow-soft group-hover:block">
                            {t('dbConnections.list.sslHint')}
                          </div>
                        </div>
                      </DataTableHeaderCell>
                      <DataTableHeaderCell>{t('dbConnections.list.columns.created')}</DataTableHeaderCell>
                      <DataTableHeaderCell>{t('dbConnections.list.columns.updated')}</DataTableHeaderCell>
                      <DataTableHeaderCell>{t('dbConnections.list.columns.actions')}</DataTableHeaderCell>
                    </tr>
                  </DataTableHead>
                  <DataTableBody>
                    {pagedConnections.map((connection) => {
                      const isFailed = connection.last_test_status === 'failed'
                      return (
                        <DataTableRow
                          key={connection.id}
                          className={
                            isFailed
                              ? 'border-red-200 bg-red-50/75 text-danger hover:bg-red-50 dark:border-red-800 dark:bg-red-950/40 dark:hover:bg-red-950/60'
                              : undefined
                          }
                        >
                          <DataTableCell>
                            <Link to={`/db-connections/${connection.id}/${detailView}`} className="whitespace-nowrap font-medium text-accent hover:underline">{connection.name}</Link>
                          </DataTableCell>
                          <DataTableCell className={`whitespace-nowrap ${isFailed ? 'text-danger' : ''}`}>{formatDBType(connection.db_type)}</DataTableCell>
                          <DataTableCell>
                            <ExpandableEndpointValue value={formatReadonlyConnectionTarget(connection)} className={isFailed ? 'text-danger' : ''} />
                          </DataTableCell>
                          <DataTableCell>
                            <ExpandableEndpointValue value={formatReadwriteConnectionTarget(connection)} className={isFailed ? 'text-danger' : ''} />
                          </DataTableCell>
                          <DataTableCell className={`whitespace-nowrap ${isFailed ? 'text-danger' : ''}`}>{formatCredentialSource(connection, t)}</DataTableCell>
                          <DataTableCell className="whitespace-nowrap">
                            <p className={isFailed ? 'text-danger' : ''}>{connection.ssl_mode}</p>
                          </DataTableCell>
                          <DataTableCell className={`whitespace-nowrap ${isFailed ? 'text-danger/80' : ''}`}>{formatDateTime(connection.created_at)}</DataTableCell>
                          <DataTableCell className={`whitespace-nowrap ${isFailed ? 'text-danger/80' : ''}`}>{formatDateTime(connection.updated_at)}</DataTableCell>
                          <DataTableCell>
                            <div className="flex flex-nowrap items-center gap-1 whitespace-nowrap">
                              {canWrite ? (
                                <button
                                  type="button"
                                  onClick={() => void handleTest(connection.id)}
                                  disabled={connectionTestingId === connection.id}
                                  className="inline-flex h-7 items-center justify-center gap-1 rounded-md border border-border bg-panel-soft px-2 text-[11px] font-semibold text-ink transition hover:bg-page disabled:opacity-50"
                                >
                                  {connectionTestingId === connection.id ? <Loader2 className="h-3 w-3 animate-spin" /> : null}
                                  {t('dbConnections.list.actions.test')}
                                </button>
                              ) : null}
                              {canWrite && connection.db_type === 'mysql' ? (
                                <button
                                  type="button"
                                  onClick={() => void handleTestRollback(connection.id)}
                                  disabled={rollbackTestingId === connection.id}
                                  className="inline-flex h-7 items-center justify-center gap-1 rounded-md border border-border bg-panel-soft px-2 text-[11px] font-semibold text-ink transition hover:bg-page disabled:opacity-50"
                                >
                                  {rollbackTestingId === connection.id ? <Loader2 className="h-3 w-3 animate-spin" /> : null}
                                  {t('dbConnections.list.actions.testRollback')}
                                </button>
                              ) : null}
                              <button
                                type="button"
                                onClick={() => openEditDrawer(connection)}
                                className="inline-flex h-7 items-center justify-center gap-1 rounded-md border border-border bg-panel-soft px-2 text-[11px] font-semibold text-ink transition hover:bg-page"
                              >
                                {canWrite ? <Pencil className="h-3 w-3" /> : null}
                                {canWrite ? t('dbConnections.list.actions.edit') : t('dbConnections.list.actions.view')}
                              </button>
                              {canWrite ? (
                                <button
                                  type="button"
                                  onClick={() => setPendingDeleteId(connection.id)}
                                  disabled={deletingId === connection.id}
                                  className="inline-flex h-7 items-center justify-center gap-1 rounded-md border border-danger/20 bg-red-50 px-2 text-[11px] font-semibold text-danger transition hover:bg-red-100 disabled:opacity-50 dark:bg-red-950/40 dark:hover:bg-red-950/60"
                                >
                                  {deletingId === connection.id ? <Loader2 className="h-3 w-3 animate-spin" /> : <Trash2 className="h-3 w-3" />}
                                  {t('dbConnections.list.actions.delete')}
                                </button>
                              ) : null}
                            </div>
                          </DataTableCell>
                        </DataTableRow>
                      )
                    })}
                  </DataTableBody>
                </DataTable>
              </DataTableScroll>
            )}
      </DataTableSurface>

      <Pagination
        offset={offset}
        pageSize={PAGE_SIZE}
        count={pagedConnections.length}
        total={sortedConnections.length}
        onChange={setOffset}
      />


      {drawerState ? createPortal(
        <div className="fixed inset-0 z-[110] flex justify-end bg-slate-950/28 px-3 py-3 sm:px-4 sm:py-4" {...drawerPanel.backdropProps}>
          <div
            role="dialog"
            aria-modal="true"
            aria-labelledby="db-connections-drawer-title"
            className="flex h-full w-full max-w-[680px] flex-col overflow-hidden rounded-xl border border-border bg-panel shadow-[0_22px_60px_rgba(15,23,42,0.18)]"
            {...drawerPanel.panelProps}
          >
            <div className="flex items-start justify-between border-b border-border/80 px-5 py-4">
              <div>
                <p className="text-[10px] font-bold uppercase tracking-[0.16em] text-faint">{t('dbConnections.detail.title')}</p>
                <h3 id="db-connections-drawer-title" className="mt-1 text-[22px] font-bold tracking-[-0.03em] text-ink">
                  {drawerState.mode === 'create' ? t('dbConnections.list.actions.new') : selectedConnection?.name ?? (canWrite ? t('dbConnections.list.actions.editConnection') : t('dbConnections.list.actions.viewConnection'))}
                </h3>
              </div>
              <button
                type="button"
                onClick={drawerPanel.requestClose}
                className="inline-flex h-9 w-9 items-center justify-center rounded-lg border border-border bg-panel-soft text-muted transition hover:bg-page hover:text-ink"
                aria-label={t('dbConnections.list.actions.close')}
              >
                <X className="h-4 w-4" />
              </button>
            </div>

            <div className="min-h-0 flex-1 overflow-y-auto px-5 py-4">
              {drawerLoading ? (
                <LoadingBlock message={t('dbConnections.list.loadingDetails')} className="min-h-[240px] rounded-xl border-border bg-panel" />
              ) : (
                <div className="grid gap-4">
                  <CardSection title={t('dbConnections.list.form.profile')} icon={<ServerCog className="h-4 w-4 text-accent" />}>
                    <form
                      className="grid gap-3"
                      onSubmit={(event) => {
                        void handleSubmit(event)
                      }}
                    >
                      <label className="grid gap-1.5 text-[12px] font-medium text-muted">
                        {t('dbConnections.list.form.name')}
                        <input
                          value={form.name}
                          onChange={(event) => setForm((current) => ({ ...current, name: event.target.value }))}
                          className="h-10 rounded-lg border border-border bg-panel-soft px-3 text-[13px] text-ink outline-none transition focus:border-accent focus:ring-2 focus:ring-accent/20"
                          disabled={submitting || drawerReadOnly}
                        />
                      </label>

                      <div className="grid gap-3 sm:grid-cols-2">
                        <label className="grid gap-1.5 text-[12px] font-medium text-muted">
                          {t('dbConnections.list.form.dbType')}
                          <DropdownSelect
                            ariaLabel={t('dbConnections.list.form.dbType')}
                            value={form.dbType}
                            onChange={(value) => {
                              const nextType = normalizeDBType(value)
                              setForm((current) => ({
                                ...current,
                                dbType: nextType,
                                readonlyPort: current.readonlyPort === DEFAULT_PORT_BY_DB_TYPE[current.dbType] || current.readonlyPort === '' ? DEFAULT_PORT_BY_DB_TYPE[nextType] : current.readonlyPort,
                                readwritePort: current.readwritePort === DEFAULT_PORT_BY_DB_TYPE[current.dbType] || current.readwritePort === '' ? DEFAULT_PORT_BY_DB_TYPE[nextType] : current.readwritePort,
                              }))
                            }}
                            disabled={submitting || drawerReadOnly}
                            options={DB_TYPE_OPTIONS.map((option) => ({ value: option.value, label: option.label }))}
                          />
                        </label>
                        <label className="grid gap-1.5 text-[12px] font-medium text-muted">
                          {t('dbConnections.list.form.sslMode')}
                          <DropdownSelect
                            ariaLabel={t('dbConnections.list.form.sslMode')}
                            value={form.sslMode}
                            onChange={(value) => setForm((current) => ({ ...current, sslMode: normalizeSSLMode(value) }))}
                            disabled={submitting || drawerReadOnly}
                            options={SSL_MODE_OPTIONS.map((option) => ({ value: option.value, label: option.label }))}
                          />
                        </label>
                      </div>

                      <div className="grid gap-3 sm:grid-cols-2">
                        <label className="grid gap-1.5 text-[12px] font-medium text-muted">
                          {t('dbConnections.list.form.readonlyHost')}
                          <input
                            value={form.readonlyHost}
                            onChange={(event) => setForm((current) => ({ ...current, readonlyHost: event.target.value }))}
                            className="h-10 rounded-lg border border-border bg-panel-soft px-3 text-[13px] text-ink outline-none transition focus:border-accent focus:ring-2 focus:ring-accent/20"
                            disabled={submitting || drawerReadOnly}
                          />
                        </label>
                        <label className="grid gap-1.5 text-[12px] font-medium text-muted">
                          {t('dbConnections.list.form.readonlyPort')}
                          <input
                            value={form.readonlyPort}
                            onChange={(event) => setForm((current) => ({ ...current, readonlyPort: event.target.value }))}
                            className="h-10 rounded-lg border border-border bg-panel-soft px-3 text-[13px] text-ink outline-none transition focus:border-accent focus:ring-2 focus:ring-accent/20"
                            disabled={submitting || drawerReadOnly}
                          />
                        </label>
                      </div>

                      <div className="grid gap-3 sm:grid-cols-2">
                        <label className="grid gap-1.5 text-[12px] font-medium text-muted">
                          {t('dbConnections.list.form.readwriteHost')}
                          <input
                            value={form.readwriteHost}
                            onChange={(event) => setForm((current) => ({ ...current, readwriteHost: event.target.value }))}
                            className="h-10 rounded-lg border border-border bg-panel-soft px-3 text-[13px] text-ink outline-none transition focus:border-accent focus:ring-2 focus:ring-accent/20"
                            disabled={submitting || drawerReadOnly}
                          />
                        </label>
                        <label className="grid gap-1.5 text-[12px] font-medium text-muted">
                          {t('dbConnections.list.form.readwritePort')}
                          <input
                            value={form.readwritePort}
                            onChange={(event) => setForm((current) => ({ ...current, readwritePort: event.target.value }))}
                            className="h-10 rounded-lg border border-border bg-panel-soft px-3 text-[13px] text-ink outline-none transition focus:border-accent focus:ring-2 focus:ring-accent/20"
                            disabled={submitting || drawerReadOnly}
                          />
                        </label>
                      </div>

                      <CredentialSourceRow role="readonly" form={form} setForm={setForm} disabled={submitting || drawerReadOnly}>
                          <div className="grid gap-3 sm:grid-cols-2">
                          <label className="grid gap-1.5 text-[12px] font-medium text-muted">
                            {t('dbConnections.list.form.readonlyUsername')}
                            <input
                              value={form.readonlyUsername}
                              onChange={(event) => setForm((current) => ({ ...current, readonlyUsername: event.target.value }))}
                              className="h-10 rounded-lg border border-border bg-panel-soft px-3 text-[13px] text-ink outline-none transition focus:border-accent focus:ring-2 focus:ring-accent/20"
                              disabled={submitting || drawerReadOnly}
                            />
                          </label>
                          <label className="grid gap-1.5 text-[12px] font-medium text-muted">
                            {t('dbConnections.list.form.readonlyPassword')}
                            <input
                              value={form.readonlyPassword}
                              type="password"
                              onChange={(event) => setForm((current) => ({ ...current, readonlyPassword: event.target.value }))}
                              placeholder={drawerState.mode === 'edit' ? t('dbConnections.list.form.readonlyPasswordChanged') : ''}
                              className="h-10 rounded-lg border border-border bg-panel-soft px-3 text-[13px] text-ink outline-none transition focus:border-accent focus:ring-2 focus:ring-accent/20"
                              disabled={submitting || drawerReadOnly}
                            />
                          </label>
                        </div>
                      </CredentialSourceRow>

                      <CredentialSourceRow role="readwrite" form={form} setForm={setForm} disabled={submitting || drawerReadOnly}>
                          <div className="grid gap-3 sm:grid-cols-2">
                          <label className="grid gap-1.5 text-[12px] font-medium text-muted">
                            {t('dbConnections.list.form.readwriteUsername')}
                            <input
                              value={form.readwriteUsername}
                              onChange={(event) => setForm((current) => ({ ...current, readwriteUsername: event.target.value }))}
                              className="h-10 rounded-lg border border-border bg-panel-soft px-3 text-[13px] text-ink outline-none transition focus:border-accent focus:ring-2 focus:ring-accent/20"
                              disabled={submitting || drawerReadOnly}
                            />
                          </label>
                          <label className="grid gap-1.5 text-[12px] font-medium text-muted">
                            {t('dbConnections.list.form.readwritePassword')}
                            <input
                              value={form.readwritePassword}
                              type="password"
                              onChange={(event) => setForm((current) => ({ ...current, readwritePassword: event.target.value }))}
                              placeholder={drawerState.mode === 'edit' ? t('dbConnections.list.form.readwritePasswordChanged') : ''}
                              className="h-10 rounded-lg border border-border bg-panel-soft px-3 text-[13px] text-ink outline-none transition focus:border-accent focus:ring-2 focus:ring-accent/20"
                              disabled={submitting || drawerReadOnly}
                            />
                          </label>
                        </div>
                      </CredentialSourceRow>

                      {form.dbType === 'mysql' ? (
                        <CredentialSourceRow role="rollback" form={form} setForm={setForm} disabled={submitting || drawerReadOnly}>
                            <div className="grid gap-3 sm:grid-cols-2">
                            <label className="grid gap-1.5 text-[12px] font-medium text-muted">
                              {t('dbConnections.list.form.rollbackUsername')}
                              <input
                                value={form.rollbackUsername}
                                onChange={(event) => setForm((current) => ({ ...current, rollbackUsername: event.target.value }))}
                                className="h-10 rounded-lg border border-border bg-panel-soft px-3 text-[13px] text-ink outline-none transition focus:border-accent focus:ring-2 focus:ring-accent/20"
                                disabled={submitting || drawerReadOnly}
                              />
                            </label>
                            <label className="grid gap-1.5 text-[12px] font-medium text-muted">
                              {t('dbConnections.list.form.rollbackPassword')}
                              <input
                                value={form.rollbackPassword}
                                type="password"
                                onChange={(event) => setForm((current) => ({ ...current, rollbackPassword: event.target.value }))}
                                placeholder={drawerState.mode === 'edit' ? t('dbConnections.list.form.keepRollbackPassword') : ''}
                                className="h-10 rounded-lg border border-border bg-panel-soft px-3 text-[13px] text-ink outline-none transition focus:border-accent focus:ring-2 focus:ring-accent/20"
                                disabled={submitting || drawerReadOnly}
                              />
                            </label>
                          </div>
                        </CredentialSourceRow>
                      ) : null}

                      <CredentialSourceRow role="operations" form={form} setForm={setForm} disabled={submitting || drawerReadOnly}>
                          <div className="grid gap-3 sm:grid-cols-2">
                          <label className="grid gap-1.5 text-[12px] font-medium text-muted">
                            {t('dbConnections.list.form.operationsUsername')}
                            <input
                              value={form.operationsUsername}
                              onChange={(event) => setForm((current) => ({ ...current, operationsUsername: event.target.value }))}
                              className="h-10 rounded-lg border border-border bg-panel-soft px-3 text-[13px] text-ink outline-none transition focus:border-accent focus:ring-2 focus:ring-accent/20"
                              disabled={submitting || drawerReadOnly}
                            />
                          </label>
                          <label className="grid gap-1.5 text-[12px] font-medium text-muted">
                            {t('dbConnections.list.form.operationsPassword')}
                            <input
                              value={form.operationsPassword}
                              type="password"
                              onChange={(event) => setForm((current) => ({ ...current, operationsPassword: event.target.value }))}
                              placeholder={drawerState.mode === 'edit' ? t('dbConnections.list.form.keepOperationsPassword') : ''}
                              className="h-10 rounded-lg border border-border bg-panel-soft px-3 text-[13px] text-ink outline-none transition focus:border-accent focus:ring-2 focus:ring-accent/20"
                              disabled={submitting || drawerReadOnly}
                            />
                          </label>
                        </div>
                      </CredentialSourceRow>

                      <div className="rounded-lg border border-border bg-panel-soft px-3 py-3 text-[12px] text-muted">
                        <p className="font-semibold text-ink">{t('dbConnections.list.form.credentialPolicy')}</p>
                        <p className="mt-1">{t('dbConnections.list.form.credentialPolicyDescription')}</p>
                      </div>

                      <div className="rounded-lg border border-border bg-panel-soft px-3 py-3 text-[12px] text-muted">
                        <p className="font-semibold text-ink">{t('dbConnections.list.form.sslNotes')}</p>
                        <p className="mt-1">{t(`dbConnections.list.form.sslDescriptions.${form.sslMode}`)}</p>
                      </div>

                      {endpointPasswordError ? <InlineAlert>{endpointPasswordError}</InlineAlert> : null}

                      {canWrite ? (
                        <button
                          type="submit"
                          disabled={submitting || !isFormSubmittable(form, drawerState.mode === 'edit') || Boolean(endpointPasswordError)}
                          className="inline-flex h-10 items-center justify-center gap-2 rounded-lg bg-brand px-4 text-[13px] font-bold text-white shadow-soft transition hover:bg-brand/90 disabled:cursor-not-allowed disabled:opacity-50"
                        >
                          {submitting ? <Loader2 className="h-4 w-4 animate-spin" /> : drawerState.mode === 'create' ? <Plus className="h-4 w-4" /> : <Pencil className="h-4 w-4" />}
                          {drawerState.mode === 'create' ? t('dbConnections.list.actions.create') : t('dbConnections.list.actions.save')}
                        </button>
                      ) : null}
                    </form>
                  </CardSection>
                  {drawerError ? <InlineAlert>{drawerError}</InlineAlert> : null}
                </div>
              )}
            </div>
          </div>
        </div>,
        document.body,
      ) : null}

      {drawerPanel.discardDialog}

      <ConfirmDialog
        open={pendingDeleteId !== null}
        title={t('dbConnections.list.deleteDialog.title')}
        description={<DeleteConnectionDescription />}
        confirmLabel={t('dbConnections.list.deleteDialog.confirm')}
        tone="danger"
        loading={pendingDeleteId !== null && deletingId === pendingDeleteId}
        onCancel={() => setPendingDeleteId(null)}
        onConfirm={() => {
          if (pendingDeleteId !== null) {
            void handleDelete(pendingDeleteId)
          }
        }}
      />
    </div>
  )
}

function DeleteConnectionDescription() {
  const { t } = useTranslation()
  return (
    <div className="space-y-3">
      <p>{t('dbConnections.list.deleteDialog.description')}</p>
      <div>
        <p className="font-semibold text-ink">{t('dbConnections.list.deleteDialog.cleaned')}</p>
        <p className="mt-1">{t('dbConnections.list.deleteDialog.cleanedDescription')}</p>
      </div>
      <div>
        <p className="font-semibold text-ink">{t('dbConnections.list.deleteDialog.retained')}</p>
        <p className="mt-1">{t('dbConnections.list.deleteDialog.retainedDescription')}</p>
      </div>
    </div>
  )
}

function formatConnectionTestFailure(result: { error?: string; results?: Array<{ credential_role: string; ok: boolean; error?: string }> }, fallback: string) {
  const failures = (result.results ?? [])
    .filter((item) => !item.ok)
    .map((item) => `${item.credential_role}: ${item.error || fallback}`)
  if (failures.length > 0) {
    return failures.join('; ')
  }
  return result.error ?? fallback
}

function toPayload(form: ConnectionForm) {
  const databaseName = form.dbType === 'postgres' ? 'postgres' : null
  return {
    name: form.name.trim(),
    db_type: form.dbType,
    host: form.readonlyHost.trim(),
    port: Number(form.readonlyPort),
    readonly_host: form.readonlyHost.trim(),
    readonly_port: Number(form.readonlyPort),
    readwrite_host: form.readwriteHost.trim(),
    readwrite_port: Number(form.readwritePort),
    database_name: databaseName,
    username: usesSecret(form, 'readonly') ? '' : form.readonlyUsername.trim(),
    password: usesSecret(form, 'readonly') ? '' : form.readonlyPassword,
    ssl_mode: form.sslMode,
    credentials: CREDENTIAL_ROLES.map((role) => {
      if (usesSecret(form, role)) {
        return { credential_role: role, username: '', password: '', secret_ref: form.secretRefs[role].trim() }
      }
      const [username, password] = manualCredential(form, role)
      return { credential_role: role, username: username.trim(), password }
    }).filter((item) => ('secret_ref' in item && item.secret_ref) || item.username || item.password),
  }
}

function usesSecret(form: ConnectionForm, role: CredentialRole) {
  return form.credentialSources[role] === 'secret'
}

function manualCredential(form: ConnectionForm, role: CredentialRole): [string, string] {
  switch (role) {
    case 'readonly':
      return [form.readonlyUsername, form.readonlyPassword]
    case 'readwrite':
      return [form.readwriteUsername, form.readwritePassword]
    case 'rollback':
      return [form.rollbackUsername, form.rollbackPassword]
    case 'operations':
      return [form.operationsUsername, form.operationsPassword]
  }
}

function normalizeDBType(value: string): ConnectionForm['dbType'] {
  if (value === 'postgres' || value === 'redis') {
    return value
  }
  return 'mysql'
}

function normalizeSSLMode(value: string): ConnectionForm['sslMode'] {
  if (value === 'disable' || value === 'require') {
    return value
  }
  return 'prefer'
}

function isFormSubmittable(form: ConnectionForm, isEdit = false) {
  if (!form.name.trim() || !form.readonlyHost.trim() || !form.readonlyPort.trim()) {
    return false
  }
  if (CREDENTIAL_ROLES.some((role) => usesSecret(form, role) && !form.secretRefs[role].trim())) {
    return false
  }
  if (!usesSecret(form, 'readonly') && !form.readonlyUsername.trim() && form.dbType !== 'redis') {
    return false
  }
  if (!isEdit && !usesSecret(form, 'readonly') && !form.readonlyPassword) {
    return false
  }
  return Number(form.readonlyPort) > 0 && Number(form.readwritePort || form.readonlyPort) > 0
}

function getEndpointPasswordError(connection: DBConnection, form: ConnectionForm, t: TFunction) {
  // 使用 secret 期間 Maestro 沒有存密碼，切回手動時必須輸入，否則該角色沒有可用的密碼。
  for (const role of CREDENTIAL_ROLES) {
    const [username, password] = manualCredential(form, role)
    if (findCredentialSecretRef(connection, role) && !usesSecret(form, role) && username.trim() && !password) {
      return t('dbConnections.list.errors.secretToManualPassword', { role: t(`dbConnections.list.form.credentialRoles.${role}`) })
    }
  }
  // 帳密由 secret 提供的角色，換 endpoint 不需要重新輸入密碼。
  if (readonlyEndpointChanged(connection, form) && !usesSecret(form, 'readonly') && !form.readonlyPassword) {
    return t('dbConnections.list.errors.readonlyPassword')
  }
  if (readwriteEndpointChanged(connection, form) && !usesSecret(form, 'readwrite') && form.readwriteUsername.trim() && !form.readwritePassword) {
    return t('dbConnections.list.errors.readwritePassword')
  }
  if (readwriteEndpointChanged(connection, form) && !usesSecret(form, 'readwrite') && !form.readwriteUsername.trim() && !usesSecret(form, 'readonly') && !form.readonlyPassword) {
    return t('dbConnections.list.errors.connectionPassword')
  }
  return ''
}

function readonlyEndpointChanged(connection: DBConnection, form: ConnectionForm) {
  return endpointChanged(
    connection.readonly_host || connection.host,
    connection.readonly_port || connection.port,
    form.readonlyHost,
    form.readonlyPort,
  )
}

function readwriteEndpointChanged(connection: DBConnection, form: ConnectionForm) {
  return endpointChanged(
    connection.readwrite_host || connection.readonly_host || connection.host,
    connection.readwrite_port || connection.readonly_port || connection.port,
    form.readwriteHost || form.readonlyHost,
    form.readwritePort || form.readonlyPort,
  )
}

function endpointChanged(currentHost: string, currentPort: number, nextHost: string, nextPort: string) {
  return currentHost.trim() !== nextHost.trim() || currentPort !== Number(nextPort)
}

function formatDBType(dbType: string) {
  if (dbType === 'postgres') {
    return 'PostgreSQL'
  }
  if (dbType === 'redis') {
    return 'Redis'
  }
  return 'MySQL'
}

function findCredentialUsername(connection: DBConnection, role: 'readonly' | 'readwrite' | 'rollback' | 'operations') {
  return connection.credentials?.find((item) => item.credential_role === role)?.username
}

function findCredentialSecretRef(connection: DBConnection, role: CredentialRole) {
  return connection.credentials?.find((item) => item.credential_role === role)?.secret_ref || undefined
}

function formatCredentialSource(connection: DBConnection, t: TFunction) {
  const credentials = connection.credentials ?? []
  const fromSecret = credentials.filter((item) => item.secret_ref).length
  if (credentials.length === 0 || fromSecret === 0) {
    return t('dbConnections.list.credentialSource.manual')
  }
  return t('dbConnections.list.credentialSource.secret', { configured: fromSecret, total: credentials.length })
}

type SecretCheck = { status: 'idle' } | { status: 'loading' } | { status: 'ok'; username: string } | { status: 'error'; message: string }

/** 每組帳號各自選擇「手動」或「AWS SM」；AWS SM 時以 secret 名稱或 ARN 取代帳號密碼欄位。 */
function CredentialSourceRow({
  role,
  form,
  setForm,
  disabled,
  children,
}: {
  role: CredentialRole
  form: ConnectionForm
  setForm: (update: (current: ConnectionForm) => ConnectionForm) => void
  disabled: boolean
  children: ReactNode
}) {
  const { t } = useTranslation()
  const [check, setCheck] = useState<SecretCheck>({ status: 'idle' })
  const source = form.credentialSources[role]
  const secretRef = form.secretRefs[role]
  const inputId = `credential-secret-${role}`

  async function handleCheck() {
    setCheck({ status: 'loading' })
    try {
      const result = await testCredentialSecret(secretRef.trim())
      setCheck({ status: 'ok', username: result.username })
    } catch (checkError) {
      setCheck({ status: 'error', message: checkError instanceof ApiError ? checkError.message : t('dbConnections.list.form.secretCheckFailed') })
    }
  }

  return (
    <div className="grid gap-2">
      <div className="flex items-center justify-between gap-3">
        <span className="text-[12px] font-semibold text-ink">{t(`dbConnections.list.form.credentialRoles.${role}`)}</span>
        <div role="radiogroup" aria-label={t('dbConnections.list.form.credentialSourceAria', { role: t(`dbConnections.list.form.credentialRoles.${role}`) })} className="inline-flex rounded-lg border border-border bg-panel-soft p-0.5 text-[11px]">
          {(['manual', 'secret'] as const).map((value) => (
            <button
              key={value}
              type="button"
              role="radio"
              aria-checked={source === value}
              disabled={disabled}
              onClick={() => {
                setCheck({ status: 'idle' })
                setForm((current) => ({ ...current, credentialSources: { ...current.credentialSources, [role]: value } }))
              }}
              className={cn('rounded-md px-2.5 py-1 font-semibold transition disabled:opacity-50', source === value ? 'bg-panel text-ink shadow-sm' : 'text-muted hover:text-ink')}
            >
              {t(`dbConnections.list.form.credentialSource.${value}`)}
            </button>
          ))}
        </div>
      </div>
      {source === 'manual' ? children : (
        <div className="grid gap-1.5">
          <label htmlFor={inputId} className="text-[12px] font-medium text-muted">{t('dbConnections.list.form.secretRef')}</label>
          <div className="flex gap-2">
            <input
              id={inputId}
              value={secretRef}
              onChange={(event) => {
                setCheck({ status: 'idle' })
                setForm((current) => ({ ...current, secretRefs: { ...current.secretRefs, [role]: event.target.value } }))
              }}
              placeholder={t('dbConnections.list.form.secretRefPlaceholder')}
              className="h-10 rounded-lg border border-border bg-panel-soft px-3 text-[13px] text-ink outline-none transition focus:border-accent focus:ring-2 focus:ring-accent/20 min-w-0 flex-1"
              disabled={disabled}
            />
            <button
              type="button"
              onClick={() => void handleCheck()}
              disabled={disabled || !secretRef.trim() || check.status === 'loading'}
              className="inline-flex h-10 shrink-0 items-center gap-1 rounded-lg border border-border bg-panel-soft px-3 text-[12px] font-semibold text-ink transition hover:bg-page disabled:opacity-50"
            >
              {check.status === 'loading' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : null}
              {t('dbConnections.list.form.testSecret')}
            </button>
          </div>
          {check.status === 'ok' ? <p className="text-[12px] text-success">{t('dbConnections.list.form.secretResolved', { username: check.username })}</p> : null}
          {check.status === 'error' ? <p role="alert" className="text-[12px] text-danger">{check.message}</p> : null}
        </div>
      )}
    </div>
  )
}

function formatTestedCredentialRoles(result: { results?: Array<{ credential_role: string }> }, t: TFunction) {
  const roles = result.results?.map((item) => item.credential_role).filter(Boolean) ?? []
  if (roles.length === 2) {
    return t('dbConnections.list.messages.twoRoles', { first: roles[0], second: roles[1] })
  }
  if (roles.length > 2) {
    return t('dbConnections.list.messages.manyRoles', { roles: roles.slice(0, -1).join(', '), last: roles[roles.length - 1] })
  }
  return roles[0] ?? t('dbConnections.list.messages.configuredCredentials')
}

function formatReadonlyConnectionTarget(connection: DBConnection) {
  return `${connection.readonly_host || connection.host}:${connection.readonly_port || connection.port}`
}

function formatReadwriteConnectionTarget(connection: DBConnection) {
  return `${connection.readwrite_host || connection.readonly_host || connection.host}:${connection.readwrite_port || connection.readonly_port || connection.port}`
}

function ExpandableEndpointValue({ value, className }: { value: string; className?: string }) {
  const [expanded, setExpanded] = useState(false)

  return (
    <button
      type="button"
      aria-expanded={expanded}
      onClick={() => setExpanded((current) => !current)}
      className={cn(
        'block max-w-[360px] bg-transparent p-0 text-left text-[12px] outline-none transition hover:text-ink focus-visible:rounded focus-visible:ring-2 focus-visible:ring-slate-300',
        expanded ? 'whitespace-normal break-all' : 'truncate whitespace-nowrap',
        className,
      )}
      title={value}
    >
      {value}
    </button>
  )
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
