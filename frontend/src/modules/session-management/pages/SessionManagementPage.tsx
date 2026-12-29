import type { TFunction } from 'i18next'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { CircleStop, Power, RefreshCw, Search, ShieldCheck, TimerOff } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import {
  cancelPrefix, cancelSession, createLoopJob, getAWSTopology, listAWSClusters, listLoopJobs, listSessionConnections,
  listSessions, previewPrefix, stopLoopJob, terminateSession, type DBSession, type PrefixPreview, type SessionCluster,
  type SessionLoopJob, type SessionTarget,
} from '@/modules/session-management/api'
import { ApiError } from '@/shared/api/client'
import { useAuth } from '@/shared/auth/AuthContext'
import { ConfirmDialog } from '@/shared/ui/ConfirmDialog'
import { DropdownSelect } from '@/shared/ui/DropdownSelect'
import { InlineAlert } from '@/shared/ui/InlineAlert'
import { LoadingBlock } from '@/shared/ui/LoadingBlock'
import { Pagination } from '@/shared/ui/Pagination'
import { i18n } from '@/shared/i18n/i18n'
import { DataTable, DataTableBody, DataTableCell, DataTableHead, DataTableHeaderCell, DataTableRow } from '@/shared/ui/DataTable'

const inputClass = 'h-10 w-full rounded-lg border border-border bg-panel px-3 text-[13px] text-ink outline-none focus:border-border-strong disabled:opacity-60'
const SESSION_PAGE_SIZE = 25
const JOB_PAGE_SIZE = 20
const terminalStatuses = new Set(['completed', 'stopped', 'expired', 'limit_reached', 'failed', 'interrupted'])

export function SessionManagementPage() {
  const { t } = useTranslation()
  const { user } = useAuth()
  const [connections, setConnections] = useState<Awaited<ReturnType<typeof listSessionConnections>>>([])
  const [connectionID, setConnectionID] = useState('')
  const [mode, setMode] = useState<'aws' | 'manual'>('aws')
  const [clusters, setClusters] = useState<SessionCluster[]>([])
  const [clusterKey, setClusterKey] = useState('')
  const [nodeID, setNodeID] = useState('')
  const [manualHost, setManualHost] = useState('')
  const [manualPort, setManualPort] = useState('')
  const [sessions, setSessions] = useState<DBSession[]>([])
  const [keyword, setKeyword] = useState('')
  const [userFilter, setUserFilter] = useState('all')
  const [databaseFilter, setDatabaseFilter] = useState('all')
  const [stateFilter, setStateFilter] = useState('all')
  const [protectionFilter, setProtectionFilter] = useState('all')
  const [sessionOffset, setSessionOffset] = useState(0)
  const [refreshSeconds, setRefreshSeconds] = useState('0')
  const [loading, setLoading] = useState(true)
  const [loadingTopology, setLoadingTopology] = useState(false)
  const [loadingSessions, setLoadingSessions] = useState(false)
  const [truncated, setTruncated] = useState(false)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [pendingAction, setPendingAction] = useState<{ session: DBSession; action: 'cancel' | 'terminate' } | null>(null)
  const [actionLoading, setActionLoading] = useState(false)
  const requestRef = useRef<AbortController | null>(null)
  const [prefixDatabase, setPrefixDatabase] = useState('')
  const [prefix, setPrefix] = useState('')
  const [minimumAge, setMinimumAge] = useState('0')
  const [prefixResult, setPrefixResult] = useState<PrefixPreview | null>(null)
  const [prefixLoading, setPrefixLoading] = useState(false)
  const [pendingPrefixAction, setPendingPrefixAction] = useState<'cancel' | 'loop' | null>(null)
  const [intervalSeconds, setIntervalSeconds] = useState('2')
  const [durationSeconds, setDurationSeconds] = useState('600')
  const [maxKills, setMaxKills] = useState('100')
  const [jobs, setJobs] = useState<SessionLoopJob[]>([])
  const [jobOffset, setJobOffset] = useState(0)
  const [jobsLoading, setJobsLoading] = useState(false)

  useEffect(() => {
    let active = true
    listSessionConnections().then((items) => { if (active) setConnections(items) })
      .catch((err) => { if (active) setError(message(err, i18n.t('sessionManagementPage.errors.connections'))) })
      .finally(() => { if (active) setLoading(false) })
    listLoopJobs(JOB_PAGE_SIZE, 0).then((items) => { if (active) setJobs(items) })
      .catch((err) => { if (active) setError(message(err, i18n.t('sessionManagementPage.errors.jobs'))) })
    return () => { active = false }
  }, [])

  const selectedConnection = connections.find((item) => String(item.id) === connectionID)
  const selectedCluster = clusters.find((item) => `${item.region}|${item.id}` === clusterKey)
  const target = useMemo<SessionTarget | null>(() => {
    if (!connectionID) return null
    if (mode === 'aws') return selectedCluster && nodeID ? { connection_id: Number(connectionID), mode, region: selectedCluster.region, cluster_id: selectedCluster.id, node_id: nodeID } : null
    return manualHost.trim() && Number(manualPort) > 0 ? { connection_id: Number(connectionID), mode, host: manualHost.trim(), port: Number(manualPort) } : null
  }, [connectionID, manualHost, manualPort, mode, nodeID, selectedCluster])
  const targetKey = target ? JSON.stringify(target) : ''
  const canRefresh = Boolean(target && selectedConnection?.operations_configured)
  const canKill = user?.permissions.includes('db_sessions.kill') === true
  const canLoop = user?.permissions.includes('db_sessions.loop_kill') === true
  const supportsPrefix = Boolean(selectedConnection && selectedConnection.db_type !== 'redis')

  const refreshSessions = useCallback(async (silent = false) => {
    if (!target) return
    requestRef.current?.abort()
    const controller = new AbortController()
    requestRef.current = controller
    if (!silent) setLoadingSessions(true)
    setError('')
    try {
      const result = await listSessions(target, controller.signal)
      if (!controller.signal.aborted) { setSessions(result.items); setTruncated(result.truncated) }
    } catch (err) {
      if (!controller.signal.aborted) setError(message(err, i18n.t('sessionManagementPage.errors.sessions')))
    } finally {
      if (requestRef.current === controller) { requestRef.current = null; setLoadingSessions(false) }
    }
  }, [target])

  useEffect(() => {
    requestRef.current?.abort()
    setSessions([]); setTruncated(false); setSessionOffset(0); setPrefixResult(null)
  }, [targetKey])

  useEffect(() => {
    if (!canRefresh || refreshSeconds === '0') return
    let timer: number | undefined
    const start = () => { if (!document.hidden) timer = window.setInterval(() => void refreshSessions(true), Number(refreshSeconds) * 1000) }
    const stop = () => { if (timer !== undefined) window.clearInterval(timer); timer = undefined }
    const onVisibility = () => { stop(); if (document.hidden) requestRef.current?.abort(); else { void refreshSessions(true); start() } }
    start(); document.addEventListener('visibilitychange', onVisibility)
    return () => { stop(); document.removeEventListener('visibilitychange', onVisibility); requestRef.current?.abort() }
  }, [canRefresh, refreshSeconds, refreshSessions])
  useEffect(() => () => requestRef.current?.abort(), [])

  useEffect(() => {
    setClusters([]); setClusterKey(''); setNodeID(''); setError('')
    if (!connectionID || mode !== 'aws') return
    setLoadingTopology(true)
    listAWSClusters(Number(connectionID), true).then(setClusters).catch((err) => setError(message(err, i18n.t('sessionManagementPage.errors.topology')))).finally(() => setLoadingTopology(false))
  }, [connectionID, mode])

  async function refreshClusters() {
    if (!connectionID || mode !== 'aws') return
    setLoadingTopology(true); setError(''); setSessions([]); setClusterKey(''); setNodeID('')
    try { setClusters(await listAWSClusters(Number(connectionID), true)) }
    catch (err) { setClusters([]); setError(message(err, t('sessionManagementPage.errors.refreshClusters'))) }
    finally { setLoadingTopology(false) }
  }

  async function selectCluster(value: string) {
    setClusterKey(value); setNodeID(''); setSessions([])
    const [region, clusterID] = value.split('|')
    if (!region || !clusterID || !connectionID) return
    setLoadingTopology(true); setError('')
    try {
      const topology = await getAWSTopology(Number(connectionID), region, clusterID)
      setClusters((current) => current.map((item) => item.region === region && item.id === clusterID ? topology : item))
    } catch (err) { setError(message(err, t('sessionManagementPage.errors.selectedTopology'))) }
    finally { setLoadingTopology(false) }
  }

  const filtered = useMemo(() => {
    const term = keyword.trim().toLowerCase()
    return sessions.filter((item) => {
      const values = [item.id, item.user, item.database, item.client, item.state, item.query, item.command]
      return (!term || values.some((value) => value?.toLowerCase().includes(term))) && (userFilter === 'all' || item.user === userFilter) &&
        (databaseFilter === 'all' || item.database === databaseFilter) && (stateFilter === 'all' || item.state === stateFilter) &&
        (protectionFilter === 'all' || (protectionFilter === 'protected') === item.protected)
    })
  }, [databaseFilter, keyword, protectionFilter, sessions, stateFilter, userFilter])
  const pagedSessions = filtered.slice(sessionOffset, sessionOffset + SESSION_PAGE_SIZE)
  useEffect(() => setSessionOffset(0), [databaseFilter, keyword, protectionFilter, stateFilter, userFilter])

  async function runPendingAction() {
    if (!pendingAction || !target) return
    const expected = { user: pendingAction.session.user ?? '', database: pendingAction.session.database ?? '', client: pendingAction.session.client ?? '', query_hash: pendingAction.session.query_hash, backend_start: pendingAction.session.backend_start ?? '' }
    setActionLoading(true); setError(''); setNotice('')
    try {
      if (pendingAction.action === 'cancel') await cancelSession(pendingAction.session.id, { ...target, expected })
      else await terminateSession(pendingAction.session.id, { ...target, expected })
      setNotice(pendingAction.action === 'cancel' ? t('sessionManagementPage.notices.cancelled') : selectedConnection?.db_type === 'redis' ? t('sessionManagementPage.notices.disconnected') : t('sessionManagementPage.notices.terminated'))
      setPendingAction(null); await refreshSessions()
    } catch (err) { setError(message(err, t('sessionManagementPage.errors.modify'))) }
    finally { setActionLoading(false) }
  }

  function clearPreview() { setPrefixResult(null); setPendingPrefixAction(null) }
  async function runPreview() {
    if (!target) return
    setPrefixLoading(true); setError(''); setNotice(''); clearPreview()
    try { setPrefixResult(await previewPrefix({ ...target, database: prefixDatabase.trim(), prefix, minimum_age_seconds: Number(minimumAge) })) }
    catch (err) { setError(message(err, t('sessionManagementPage.errors.preview'))) }
    finally { setPrefixLoading(false) }
  }
  async function runPrefixAction() {
    if (!target || !prefixResult || !pendingPrefixAction) return
    if (new Date(prefixResult.expires_at).getTime() <= Date.now()) {
      setError(t('sessionManagementPage.errors.previewExpired')); clearPreview(); return
    }
    setPrefixLoading(true); setError(''); setNotice('')
    try {
      if (pendingPrefixAction === 'cancel') {
        const result = await cancelPrefix({ ...target, preview_token: prefixResult.preview_token })
        setNotice(t('sessionManagementPage.notices.prefixFinished', { cancelled: result.cancelled_count, skipped: result.skipped_count, failed: result.failed_count }))
      } else {
        await createLoopJob({ ...target, preview_token: prefixResult.preview_token, interval_seconds: Number(intervalSeconds), duration_seconds: Number(durationSeconds), max_kills: Number(maxKills) })
        setNotice(t('sessionManagementPage.notices.jobCreated')); await refreshJobs(0)
      }
      clearPreview(); await refreshSessions()
    } catch (err) { setError(message(err, t('sessionManagementPage.errors.prefixAction'))) }
    finally { setPrefixLoading(false) }
  }
  async function refreshJobs(offset = jobOffset) {
    setJobsLoading(true); setError('')
    try { setJobs(await listLoopJobs(JOB_PAGE_SIZE, offset)); setJobOffset(offset) }
    catch (err) { setError(message(err, t('sessionManagementPage.errors.jobs'))) }
    finally { setJobsLoading(false) }
  }
  async function stopJob(id: number) {
    setJobsLoading(true); setError(''); setNotice('')
    try { await stopLoopJob(id); setNotice(t('sessionManagementPage.notices.jobStopped')); await refreshJobs() }
    catch (err) { setError(message(err, t('sessionManagementPage.errors.stopJob'))) }
    finally { setJobsLoading(false) }
  }

  if (loading) return <LoadingBlock message={t('sessionManagementPage.loading')} />
  const uniqueOptions = (values: Array<string | undefined>) => Array.from(new Set(values.filter(Boolean) as string[])).sort().map((value) => ({ value, label: value }))
  const prefixValid = Boolean(target && canKill && prefixDatabase.trim() && prefix.trim().length >= 16 && Number(minimumAge) >= 0)

  return <div className="flex min-h-full flex-col gap-3 p-3 sm:p-4">
    {error ? <InlineAlert tone="error">{error}</InlineAlert> : null}{notice ? <InlineAlert tone="success">{notice}</InlineAlert> : null}
    <section className="rounded-lg border border-border bg-panel">
      <div className="grid gap-3 p-4 md:grid-cols-2 xl:grid-cols-4"><label className="grid gap-1.5 text-[12px] font-medium text-muted">{t('sessionManagementPage.target.connection')}<DropdownSelect ariaLabel={t('sessionManagementPage.target.connection')} value={connectionID} onChange={setConnectionID} options={[{ value: '', label: t('sessionManagementPage.target.selectConnection') }, ...connections.map((item) => ({ value: String(item.id), label: `${item.name} (${item.db_type})` }))]} /></label><div className="grid gap-1.5 text-[12px] font-medium text-muted"><span>{t('sessionManagementPage.target.source')}</span><div className="flex h-10 rounded-lg border border-border bg-panel-soft p-1">{(['aws', 'manual'] as const).map((item) => <button key={item} type="button" onClick={() => setMode(item)} className={`flex-1 rounded-md text-[12px] ${mode === item ? 'bg-panel font-semibold text-ink' : 'text-muted'}`}>{item === 'aws' ? t('sessionManagementPage.target.awsLive') : t('sessionManagementPage.target.manual')}</button>)}</div></div>{mode === 'aws' ? <><label className="grid gap-1.5 text-[12px] font-medium text-muted"><span className="flex items-center justify-between">{t('sessionManagementPage.target.cluster')}<button type="button" aria-label={t('sessionManagementPage.target.refreshClusters')} title={t('sessionManagementPage.target.refreshClusters')} onClick={() => void refreshClusters()} disabled={!connectionID || loadingTopology} className="inline-flex h-5 w-5 items-center justify-center text-muted hover:text-ink disabled:opacity-50"><RefreshCw className={loadingTopology ? 'h-3.5 w-3.5 animate-spin' : 'h-3.5 w-3.5'} /></button></span><DropdownSelect ariaLabel={t('sessionManagementPage.target.cluster')} value={clusterKey} onChange={(value) => void selectCluster(value)} disabled={!connectionID || loadingTopology} options={[{ value: '', label: loadingTopology ? t('sessionManagementPage.target.loadingTopology') : t('sessionManagementPage.target.selectCluster') }, ...clusters.map((item) => ({ value: `${item.region}|${item.id}`, label: `${item.id} (${item.region})` }))]} /></label><label className="grid gap-1.5 text-[12px] font-medium text-muted">{t('sessionManagementPage.target.node')}<DropdownSelect ariaLabel={t('sessionManagementPage.target.node')} value={nodeID} onChange={setNodeID} disabled={!selectedCluster} options={[{ value: '', label: t('sessionManagementPage.target.selectNode') }, ...(selectedCluster?.nodes ?? []).map((item) => ({ value: item.id, label: `${item.id} · ${item.role}` }))]} /></label></> : <><label className="grid gap-1.5 text-[12px] font-medium text-muted">{t('sessionManagementPage.target.host')}<input aria-label={t('sessionManagementPage.target.host')} className={inputClass} value={manualHost} onChange={(event) => setManualHost(event.target.value)} placeholder="db.internal" /></label><label className="grid gap-1.5 text-[12px] font-medium text-muted">{t('sessionManagementPage.target.port')}<input aria-label={t('sessionManagementPage.target.port')} className={inputClass} value={manualPort} onChange={(event) => setManualPort(event.target.value)} inputMode="numeric" placeholder={selectedConnection?.db_type === 'redis' ? '6379' : selectedConnection?.db_type?.startsWith('post') ? '5432' : '3306'} /></label></>}</div>
      {selectedConnection && !selectedConnection.operations_configured ? <div className="px-4 pb-4"><InlineAlert tone="warning">{t('sessionManagementPage.credentialsRequired')}</InlineAlert></div> : null}
    </section>
    <section className="rounded-lg border border-border bg-panel">
      <div className="flex flex-wrap items-center justify-between gap-3 border-b border-border px-4 py-3"><div className="flex items-center gap-2"><ShieldCheck className="h-4 w-4 text-muted" /><h2 className="text-[14px] font-semibold text-ink">{t('sessionManagementPage.sessions.title')}</h2><span className="text-[12px] text-muted">{t('sessionManagementPage.sessions.shown', { count: filtered.length })}</span></div><div className="flex flex-wrap items-center gap-2"><label className="relative block"><Search className="absolute left-3 top-2.5 h-4 w-4 text-muted" /><input aria-label={t('sessionManagementPage.sessions.filter')} className={`${inputClass} w-64 pl-9`} value={keyword} onChange={(event) => setKeyword(event.target.value)} placeholder={t('sessionManagementPage.sessions.searchPlaceholder')} /></label><DropdownSelect ariaLabel={t('sessionManagementPage.refresh.auto')} value={refreshSeconds} onChange={setRefreshSeconds} options={[{ value: '0', label: t('sessionManagementPage.refresh.manual') }, ...[2, 5, 10, 30].map((value) => ({ value: String(value), label: t('sessionManagementPage.refresh.every', { value }) }))]} className="w-36" /><button type="button" onClick={() => void refreshSessions()} disabled={!canRefresh || loadingSessions} className="inline-flex h-9 items-center gap-2 rounded-lg bg-brand px-3 text-[12px] font-semibold text-brand-fg transition hover:bg-brand/90 disabled:opacity-50"><RefreshCw className={loadingSessions ? 'h-4 w-4 animate-spin' : 'h-4 w-4'} />{t('sessionManagementPage.refresh.sessions')}</button></div></div>
      <div className="grid gap-2 border-b border-border p-3 sm:grid-cols-2 lg:grid-cols-4"><DropdownSelect ariaLabel={t('sessionManagementPage.filters.user')} value={userFilter} onChange={setUserFilter} options={[{ value: 'all', label: t('sessionManagementPage.filters.allUsers') }, ...uniqueOptions(sessions.map((item) => item.user))]} /><DropdownSelect ariaLabel={t('sessionManagementPage.filters.database')} value={databaseFilter} onChange={setDatabaseFilter} options={[{ value: 'all', label: t('sessionManagementPage.filters.allDatabases') }, ...uniqueOptions(sessions.map((item) => item.database))]} /><DropdownSelect ariaLabel={t('sessionManagementPage.filters.state')} value={stateFilter} onChange={setStateFilter} options={[{ value: 'all', label: t('sessionManagementPage.filters.allStates') }, ...uniqueOptions(sessions.map((item) => item.state))]} /><DropdownSelect ariaLabel={t('sessionManagementPage.filters.protection')} value={protectionFilter} onChange={setProtectionFilter} options={[{ value: 'all', label: t('sessionManagementPage.filters.allSessions') }, { value: 'operable', label: t('sessionManagementPage.filters.operable') }, { value: 'protected', label: t('sessionManagementPage.filters.protected') }]} /></div>
      {truncated ? <div className="p-4 pb-0"><InlineAlert tone="warning">{t('sessionManagementPage.sessions.truncated')}</InlineAlert></div> : null}
      <SessionTable items={pagedSessions} loading={loadingSessions} hasSessions={sessions.length > 0} engine={selectedConnection?.db_type} canKill={canKill} onAction={(session, action) => setPendingAction({ session, action })} />
      <div className="border-t border-border px-4 py-3"><Pagination offset={sessionOffset} pageSize={SESSION_PAGE_SIZE} count={pagedSessions.length} total={filtered.length} onChange={setSessionOffset} /></div>
    </section>
    {supportsPrefix ? <section className="rounded-lg border border-border bg-panel"><div className="border-b border-border px-4 py-3"><h2 className="text-[14px] font-semibold text-ink">{t('sessionManagementPage.prefix.title')}</h2><p className="text-[12px] text-muted">{t('sessionManagementPage.prefix.description')}</p></div><div className="grid gap-3 p-4 lg:grid-cols-[minmax(160px,0.7fr)_minmax(280px,2fr)_120px_auto]"><label className="grid gap-1.5 text-[12px] font-medium text-muted">{t('sessionManagementPage.prefix.database')}<input aria-label={t('sessionManagementPage.prefix.databaseAria')} className={inputClass} value={prefixDatabase} onChange={(event) => { setPrefixDatabase(event.target.value); clearPreview() }} /></label><label className="grid gap-1.5 text-[12px] font-medium text-muted">{t('sessionManagementPage.prefix.sqlPrefix')}<input aria-label={t('sessionManagementPage.prefix.sqlPrefix')} className={inputClass} value={prefix} onChange={(event) => { setPrefix(event.target.value); clearPreview() }} placeholder={t('sessionManagementPage.prefix.placeholder')} /></label><label className="grid gap-1.5 text-[12px] font-medium text-muted">{t('sessionManagementPage.prefix.minimumAge')}<input aria-label={t('sessionManagementPage.prefix.minimumAgeAria')} className={inputClass} type="number" min="0" value={minimumAge} onChange={(event) => { setMinimumAge(event.target.value); clearPreview() }} /></label><button type="button" onClick={() => void runPreview()} disabled={!prefixValid || prefixLoading} className="mt-auto h-10 rounded-lg bg-brand px-4 text-[12px] font-semibold text-brand-fg transition hover:bg-brand/90 disabled:opacity-50">{t('sessionManagementPage.prefix.preview')}</button></div>{!canKill ? <div className="px-4 pb-4"><InlineAlert tone="info">{t('sessionManagementPage.prefix.readOnly')}</InlineAlert></div> : null}{prefixResult ? <PrefixResultView result={prefixResult} canLoop={canLoop} onAction={setPendingPrefixAction} /> : null}</section> : null}
    <LoopJobs jobs={jobs} loading={jobsLoading} offset={jobOffset} canLoop={canLoop} onRefresh={() => void refreshJobs()} onPage={(next) => void refreshJobs(next)} onStop={(id) => void stopJob(id)} />
    <ConfirmDialog open={pendingAction !== null} title={pendingAction?.action === 'cancel' ? t('sessionManagementPage.dialog.cancelTitle') : selectedConnection?.db_type === 'redis' ? t('sessionManagementPage.dialog.disconnectTitle') : t('sessionManagementPage.dialog.terminateTitle')} description={pendingAction ? <>{t('sessionManagementPage.dialog.sessionDescription', { action: pendingAction.action === 'cancel' ? t('sessionManagementPage.dialog.cancelAction') : t('sessionManagementPage.dialog.terminateAction') })} <span className="font-mono font-semibold text-ink">{pendingAction.session.id}</span>{t('sessionManagementPage.dialog.identityGuard')}</> : null} confirmLabel={pendingAction?.action === 'cancel' ? t('sessionManagementPage.actions.cancelQuery') : selectedConnection?.db_type === 'redis' ? t('sessionManagementPage.actions.disconnect') : t('sessionManagementPage.actions.terminateSession')} tone="danger" loading={actionLoading} onCancel={() => setPendingAction(null)} onConfirm={() => void runPendingAction()} />
    <ConfirmDialog open={pendingPrefixAction !== null} title={pendingPrefixAction === 'loop' ? t('sessionManagementPage.loop.createTitle') : t('sessionManagementPage.loop.cancelTitle')} description={pendingPrefixAction === 'loop' ? <div className="grid gap-3"><p>{t('sessionManagementPage.loop.description')}</p><label>{t('sessionManagementPage.loop.interval')}<input aria-label={t('sessionManagementPage.loop.intervalAria')} className={inputClass} type="number" min="1" max="30" value={intervalSeconds} onChange={(event) => setIntervalSeconds(event.target.value)} /></label><label>{t('sessionManagementPage.loop.duration')}<input aria-label={t('sessionManagementPage.loop.durationAria')} className={inputClass} type="number" min="1" max="3600" value={durationSeconds} onChange={(event) => setDurationSeconds(event.target.value)} /></label><label>{t('sessionManagementPage.loop.maximum')}<input aria-label={t('sessionManagementPage.loop.maximumAria')} className={inputClass} type="number" min="1" max="1000" value={maxKills} onChange={(event) => setMaxKills(event.target.value)} /></label></div> : <>{t('sessionManagementPage.loop.cancelDescription', { count: prefixResult?.items.length ?? 0 })}</>} confirmLabel={pendingPrefixAction === 'loop' ? t('sessionManagementPage.loop.create') : t('sessionManagementPage.loop.cancel')} confirmDisabled={pendingPrefixAction === 'loop' && !(Number(intervalSeconds) >= 1 && Number(intervalSeconds) <= 30 && Number(durationSeconds) >= 1 && Number(durationSeconds) <= 3600 && Number(maxKills) >= 1 && Number(maxKills) <= 1000)} tone="danger" loading={prefixLoading} onCancel={() => setPendingPrefixAction(null)} onConfirm={() => void runPrefixAction()} />
  </div>
}

function SessionTable({ items, loading, hasSessions, engine, canKill, onAction }: { items: DBSession[]; loading: boolean; hasSessions: boolean; engine?: string; canKill: boolean; onAction: (session: DBSession, action: 'cancel' | 'terminate') => void }) {
  const { t } = useTranslation()
  const columns = ['id', 'user', 'database', 'client', 'state', 'duration', 'sql', 'protection', 'actions'] as const
  return <div className="overflow-x-auto"><DataTable className="w-full min-w-[1120px]"><DataTableHead><tr>{columns.map((name) => <DataTableHeaderCell key={name}>{t(`sessionManagementPage.columns.${name}`)}</DataTableHeaderCell>)}</tr></DataTableHead><DataTableBody>{items.map((item) => <DataTableRow key={item.id}><DataTableCell className="font-mono text-ink">{item.id}</DataTableCell><DataTableCell className="text-ink">{item.user || '—'}</DataTableCell><DataTableCell className="text-muted">{item.database || '—'}</DataTableCell><DataTableCell className="font-mono text-muted">{item.client || '—'}</DataTableCell><DataTableCell className="text-muted">{item.state || '—'}</DataTableCell><DataTableCell className="text-muted">{formatDuration(item.duration_seconds)}</DataTableCell><DataTableCell className="max-w-[420px] truncate font-mono text-ink" title={item.query || item.command}>{item.query || item.command || '—'}</DataTableCell><DataTableCell>{item.protected ? <span className="rounded bg-warning-soft px-2 py-1 text-warning-strong">{protectedReasonLabel(item.protected_reason, t)}</span> : <span className="text-muted">—</span>}</DataTableCell><DataTableCell><SessionActions engine={engine} session={item} canKill={canKill} onAction={(action) => onAction(item, action)} /></DataTableCell></DataTableRow>)}</DataTableBody></DataTable>{loading ? <LoadingBlock message={t('sessionManagementPage.sessions.refreshing')} /> : items.length === 0 ? <div className="px-4 py-10 text-center text-[13px] text-muted">{hasSessions ? t('sessionManagementPage.sessions.noMatches') : t('sessionManagementPage.sessions.empty')}</div> : null}</div>
}

function PrefixResultView({ result, canLoop, onAction }: { result: PrefixPreview; canLoop: boolean; onAction: (action: 'cancel' | 'loop') => void }) {
  const { t } = useTranslation()
  return <div className="border-t border-border p-4"><div className="flex flex-wrap items-center justify-between gap-3"><div><p className="text-[13px] font-semibold text-ink">{t('sessionManagementPage.prefix.matches', { count: result.items.length })}</p><p className="text-[12px] text-muted">{t('sessionManagementPage.prefix.expires', { time: new Date(result.expires_at).toLocaleTimeString() })} · {result.prefix_shape}</p></div><div className="flex gap-2"><button type="button" disabled={!result.items.length} onClick={() => onAction('cancel')} className="h-9 rounded-lg border border-danger/30 px-3 text-[12px] font-semibold text-danger disabled:opacity-50">{t('sessionManagementPage.prefix.cancelOnce')}</button>{canLoop ? <button type="button" onClick={() => onAction('loop')} className="h-9 rounded-lg bg-brand px-3 text-[12px] font-semibold text-brand-fg transition hover:bg-brand/90">{t('sessionManagementPage.prefix.createLoop')}</button> : null}</div></div><div className="mt-3 overflow-x-auto"><DataTable className="w-full min-w-[720px]"><DataTableHead><tr><DataTableHeaderCell>ID</DataTableHeaderCell><DataTableHeaderCell>{t('sessionManagementPage.columns.user')}</DataTableHeaderCell><DataTableHeaderCell>{t('sessionManagementPage.columns.database')}</DataTableHeaderCell><DataTableHeaderCell>{t('sessionManagementPage.columns.duration')}</DataTableHeaderCell><DataTableHeaderCell>{t('sessionManagementPage.columns.queryShape')}</DataTableHeaderCell></tr></DataTableHead><DataTableBody>{result.items.map((item) => <DataTableRow key={item.id}><DataTableCell className="font-mono">{item.id}</DataTableCell><DataTableCell>{item.user || '—'}</DataTableCell><DataTableCell>{item.database || '—'}</DataTableCell><DataTableCell>{formatDuration(item.duration_seconds)}</DataTableCell><DataTableCell className="max-w-[420px] truncate font-mono" title={item.query_shape}>{item.query_shape}</DataTableCell></DataTableRow>)}</DataTableBody></DataTable></div></div>
}

function LoopJobs({ jobs, loading, offset, canLoop, onRefresh, onPage, onStop }: { jobs: SessionLoopJob[]; loading: boolean; offset: number; canLoop: boolean; onRefresh: () => void; onPage: (offset: number) => void; onStop: (id: number) => void }) {
  const { t } = useTranslation()
  const columns = ['id', 'engine', 'target', 'database', 'prefixShape', 'status', 'kills', 'limits', 'action'] as const
  return <section className="rounded-lg border border-border bg-panel"><div className="flex items-center justify-between border-b border-border px-4 py-3"><div><h2 className="text-[14px] font-semibold text-ink">{t('sessionManagementPage.jobs.title')}</h2><p className="text-[12px] text-muted">{t('sessionManagementPage.jobs.description')}</p></div><button aria-label={t('sessionManagementPage.jobs.refresh')} type="button" onClick={onRefresh} disabled={loading} className="inline-flex h-9 w-9 items-center justify-center rounded-lg border border-border"><RefreshCw className={loading ? 'h-4 w-4 animate-spin' : 'h-4 w-4'} /></button></div><div className="overflow-x-auto"><DataTable className="w-full min-w-[900px]"><DataTableHead><tr>{columns.map((name) => <DataTableHeaderCell key={name}>{t(`sessionManagementPage.jobs.columns.${name}`)}</DataTableHeaderCell>)}</tr></DataTableHead><DataTableBody>{jobs.map((job) => <DataTableRow key={job.id}><DataTableCell className="font-mono">{job.id}</DataTableCell><DataTableCell>{job.engine}</DataTableCell><DataTableCell className="font-mono">{job.node_id || `${job.target_host}:${job.target_port}`}</DataTableCell><DataTableCell>{job.database_name}</DataTableCell><DataTableCell className="max-w-[260px] truncate font-mono" title={job.prefix_shape}>{job.prefix_shape}</DataTableCell><DataTableCell>{job.status}</DataTableCell><DataTableCell>{job.kill_count}/{job.max_kills}</DataTableCell><DataTableCell>{job.interval_seconds}s / {job.duration_seconds}s</DataTableCell><DataTableCell>{!terminalStatuses.has(job.status) && canLoop ? <button type="button" onClick={() => onStop(job.id)} className="inline-flex h-8 shrink-0 items-center gap-1.5 whitespace-nowrap rounded-lg border border-danger/30 px-2 text-danger"><TimerOff className="h-3.5 w-3.5" />{t('sessionManagementPage.jobs.stop')}</button> : <span className="text-muted">—</span>}</DataTableCell></DataTableRow>)}</DataTableBody></DataTable>{!loading && jobs.length === 0 ? <div className="px-4 py-10 text-center text-[13px] text-muted">{t('sessionManagementPage.jobs.empty')}</div> : null}</div><div className="border-t border-border px-4 py-3"><Pagination offset={offset} pageSize={JOB_PAGE_SIZE} count={jobs.length} onChange={onPage} /></div></section>
}

// The server names why a session is protected in English; the page shows it in the viewer's language.
function protectedReasonLabel(reason: string | undefined, t: TFunction) {
  if (!reason) return t('sessionManagementPage.actions.protected')
  return t(`sessionManagementPage.protectedReasons.${reason.trim().toLowerCase().replace(/[^a-z0-9]+/g, '_')}`, { defaultValue: reason })
}

function SessionActions({ engine, session, canKill, onAction }: { engine?: string; session: DBSession; canKill: boolean; onAction: (action: 'cancel' | 'terminate') => void }) {
  const { t } = useTranslation()
  if (session.protected) return <span className="text-muted">{t('sessionManagementPage.actions.protected')}</span>
  if (!canKill) return <span className="text-muted">{t('sessionManagementPage.actions.readOnly')}</span>
  if (engine === 'redis') return <button type="button" onClick={() => onAction('terminate')} className="inline-flex h-8 shrink-0 items-center gap-1.5 whitespace-nowrap rounded-lg border border-danger/30 px-2 text-danger"><Power className="h-3.5 w-3.5" />{t('sessionManagementPage.actions.disconnect')}</button>
  return <div className="flex items-center gap-1.5 whitespace-nowrap"><button type="button" onClick={() => onAction('cancel')} className="inline-flex h-8 shrink-0 items-center gap-1.5 whitespace-nowrap rounded-lg border border-border px-2 text-ink"><CircleStop className="h-3.5 w-3.5" />{t('sessionManagementPage.actions.cancelQuery')}</button><button type="button" onClick={() => onAction('terminate')} className="inline-flex h-8 shrink-0 items-center gap-1.5 whitespace-nowrap rounded-lg border border-danger/30 px-2 text-danger"><Power className="h-3.5 w-3.5" />{t('sessionManagementPage.actions.terminate')}</button></div>
}

function formatDuration(seconds: number) { if (seconds < 60) return `${Math.round(seconds)}s`; if (seconds < 3600) return `${Math.floor(seconds / 60)}m ${Math.round(seconds % 60)}s`; return `${Math.floor(seconds / 3600)}h ${Math.floor((seconds % 3600) / 60)}m` }
function message(error: unknown, fallback: string) { return error instanceof ApiError ? error.message : fallback }
