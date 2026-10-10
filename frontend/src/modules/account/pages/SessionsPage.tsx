import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { RefreshCw, ShieldCheck, Trash2 } from 'lucide-react'
import { listAccountSessions, revokeAccountSession, revokeAllAccountSessions, type AccountSession } from '@/modules/account/api'
import { ApiError } from '@/shared/api/client'
import { formatDateTime } from '@/shared/lib/format'
import { InlineAlert } from '@/shared/ui/InlineAlert'
import { LoadingBlock } from '@/shared/ui/LoadingBlock'
import { Pagination } from '@/shared/ui/Pagination'
import { useToast } from '@/shared/ui/ToastContext'
import { i18n } from '@/shared/i18n/i18n'
import {
  DataTable,
  DataTableBody,
  DataTableCell,
  DataTableHead,
  DataTableHeaderCell,
  DataTableRow,
  DataTableScroll,
} from '@/shared/ui/DataTable'

const SESSION_PAGE_SIZE = 20

export function SessionsPage() {
  const { t } = useTranslation()
  const { pushToast } = useToast()
  const [sessions, setSessions] = useState<AccountSession[]>([])
  const [loading, setLoading] = useState(true)
  const [acting, setActing] = useState<number | 'all' | null>(null)
  const [error, setError] = useState('')
  const [sessionOffset, setSessionOffset] = useState(0)
  const sortedSessions = useMemo(() => [...sessions].sort(compareAccountSessions), [sessions])
  const pagedSessions = useMemo(() => sortedSessions.slice(sessionOffset, sessionOffset + SESSION_PAGE_SIZE), [sessionOffset, sortedSessions])

  async function loadSessions(options?: { background?: boolean }) {
    if (!options?.background) {
      setLoading(true)
    }
    setError('')
    try {
      const response = await listAccountSessions()
      setSessions(response.sessions)
      setSessionOffset((current) => Math.min(current, Math.max(0, Math.floor(Math.max(response.sessions.length - 1, 0) / SESSION_PAGE_SIZE) * SESSION_PAGE_SIZE)))
    } catch (loadError) {
      setError(loadError instanceof ApiError ? loadError.message : i18n.t('accountSessionsPage.errors.load'))
    } finally {
      if (!options?.background) {
        setLoading(false)
      }
    }
  }

  useEffect(() => {
    void loadSessions()
  }, [])

  async function handleRevoke(sessionID: number) {
    setActing(sessionID)
    setError('')
    try {
      await revokeAccountSession(sessionID)
      await loadSessions({ background: true })
      pushToast(t('accountSessionsPage.messages.revoked'), 'success')
    } catch (revokeError) {
      setError(revokeError instanceof ApiError ? revokeError.message : t('accountSessionsPage.errors.revoke'))
    } finally {
      setActing(null)
    }
  }

  async function handleRevokeAll() {
    setActing('all')
    setError('')
    try {
      await revokeAllAccountSessions()
      pushToast(t('accountSessionsPage.messages.revokedAll'), 'success')
      window.location.assign('/login')
    } catch (revokeError) {
      setError(revokeError instanceof ApiError ? revokeError.message : t('accountSessionsPage.errors.revokeAll'))
      setActing(null)
    }
  }

  return (
    <div className="flex min-h-full flex-col gap-3 p-3 sm:p-4">
      {error ? <InlineAlert>{error}</InlineAlert> : null}

      {loading ? (
        <LoadingBlock message={t('accountSessionsPage.loading')} className="min-h-[320px] rounded-xl border-border bg-panel" />
      ) : (
        <section className="rounded-xl border border-border bg-panel shadow-soft">
          <div className="flex flex-wrap items-center justify-between gap-3 border-b border-border/80 px-4 py-3">
            <div>
              <p className="text-[14px] font-semibold text-ink">{t('accountSessionsPage.title')}</p>
              <p className="mt-1 text-[12px] leading-5 text-muted">{t('accountSessionsPage.description')}</p>
            </div>
            <div className="flex items-center gap-2">
              <button
                type="button"
                onClick={() => void loadSessions({ background: true })}
                className="inline-flex h-9 items-center gap-2 rounded-md border border-border bg-panel px-3 text-[12px] font-semibold text-ink transition hover:bg-panel-soft"
              >
                <RefreshCw className="h-4 w-4" />
                {t('accountSessionsPage.refresh')}
              </button>
              <button
                type="button"
                disabled={acting !== null || sessions.length === 0}
                onClick={() => void handleRevokeAll()}
                className="inline-flex h-9 items-center gap-2 rounded-md border border-danger/20 bg-red-50 px-3 text-[12px] font-semibold text-danger transition hover:bg-red-100 disabled:cursor-not-allowed disabled:opacity-50 dark:bg-red-950/40 dark:hover:bg-red-950/60"
              >
                <Trash2 className="h-4 w-4" />
                {t('accountSessionsPage.revokeAll')}
              </button>
            </div>
          </div>

          {sessions.length === 0 ? (
            <div className="px-4 py-6 text-[13px] text-muted">{t('accountSessionsPage.empty')}</div>
          ) : (
            <>
              <DataTableScroll>
                <DataTable>
                  <DataTableHead>
                    <tr>
                      <DataTableHeaderCell>{t('accountSessionsPage.columns.session')}</DataTableHeaderCell>
                      <DataTableHeaderCell>IP</DataTableHeaderCell>
                      <DataTableHeaderCell>{t('accountSessionsPage.columns.created')}</DataTableHeaderCell>
                      <DataTableHeaderCell>{t('accountSessionsPage.columns.expires')}</DataTableHeaderCell>
                      <DataTableHeaderCell>{t('accountSessionsPage.columns.status')}</DataTableHeaderCell>
                      <DataTableHeaderCell className="text-right">{t('accountSessionsPage.columns.actions')}</DataTableHeaderCell>
                    </tr>
                  </DataTableHead>
                  <DataTableBody>
                    {pagedSessions.map((session) => {
                      const revoked = session.revoked_at != null
                      return (
                        <DataTableRow key={session.id}>
                          <DataTableCell className="max-w-[460px]">
                            <div className="flex items-start gap-2">
                              <ShieldCheck className="mt-0.5 h-4 w-4 shrink-0 text-accent" />
                              <div className="min-w-0">
                                <div className="flex flex-wrap items-center gap-2">
                                  <p>{t('accountSessionsPage.sessionNumber', { id: session.id })}</p>
                                  {session.is_current ? (
                                    <span className="inline-flex rounded-full border border-accent/20 bg-accent/10 px-2 py-0.5 text-[10px] font-semibold text-accent">
                                      {t('accountSessionsPage.current')}
                                    </span>
                                  ) : null}
                                </div>
                                <p className="mt-1 truncate text-[12px] text-muted" title={session.user_agent ?? ''}>
                                  {session.user_agent || t('accountSessionsPage.unknownAgent')}
                                </p>
                              </div>
                            </div>
                          </DataTableCell>
                          <DataTableCell className="whitespace-nowrap">{session.ip_address || '-'}</DataTableCell>
                          <DataTableCell className="whitespace-nowrap">{formatDateTime(session.created_at)}</DataTableCell>
                          <DataTableCell className="whitespace-nowrap">{formatDateTime(session.expires_at)}</DataTableCell>
                          <DataTableCell className="whitespace-nowrap">
                            <span className={`inline-flex rounded-full border px-2.5 py-1 text-[10px] font-semibold tracking-[0.04em] ${revoked ? 'border-border bg-panel-soft text-muted' : 'border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-800 dark:bg-emerald-950/40 dark:text-emerald-300'}`}>
                              {t(revoked ? 'accountSessionsPage.status.revoked' : 'accountSessionsPage.status.active')}
                            </span>
                          </DataTableCell>
                          <DataTableCell className="whitespace-nowrap text-right">
                            <button
                              type="button"
                              disabled={acting !== null || revoked || session.is_current}
                              onClick={() => void handleRevoke(session.id)}
                              className="inline-flex h-8 items-center gap-2 rounded-md border border-border bg-panel px-2.5 text-[12px] font-semibold text-ink transition hover:bg-panel-soft disabled:cursor-not-allowed disabled:opacity-50"
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                              {t('accountSessionsPage.revoke')}
                            </button>
                          </DataTableCell>
                        </DataTableRow>
                      )
                    })}
                  </DataTableBody>
                </DataTable>
              </DataTableScroll>
              <Pagination
                total={sessions.length}
                pageSize={SESSION_PAGE_SIZE}
                offset={sessionOffset}
                count={pagedSessions.length}
                onChange={setSessionOffset}
              />
            </>
          )}
        </section>
      )}
    </div>
  )
}

function compareAccountSessions(left: AccountSession, right: AccountSession) {
  if (left.is_current !== right.is_current) {
    return left.is_current ? -1 : 1
  }
  const leftActive = isActiveSession(left)
  const rightActive = isActiveSession(right)
  if (leftActive !== rightActive) {
    return leftActive ? -1 : 1
  }
  return new Date(right.created_at).getTime() - new Date(left.created_at).getTime()
}

function isActiveSession(session: AccountSession) {
  return session.revoked_at == null && new Date(session.expires_at).getTime() > Date.now()
}
