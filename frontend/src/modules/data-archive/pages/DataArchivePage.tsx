import { useCallback, useEffect, useState } from 'react'
import { Archive } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useAuth } from '@/shared/auth/AuthContext'
import { InlineAlert } from '@/shared/ui/InlineAlert'
import { LoadingBlock } from '@/shared/ui/LoadingBlock'
import { PageTabs } from '@/shared/ui/PageTabs'
import { i18n } from '@/shared/i18n/i18n'
import { ArchiveTaskForm, message } from '@/modules/data-archive/components/ArchiveTaskForm'
import { ArchiveTasksPanel } from '@/modules/data-archive/components/ArchiveTasksPanel'
import { getArchiveReadiness, type ArchiveReadiness, type ArchiveTask } from '@/modules/data-archive/api'

type Tab = 'tasks' | 'editor'

export function DataArchivePage() {
  const { t } = useTranslation()
  const { user } = useAuth()
  const canExecute = user?.permissions.includes('data_archive.execute') ?? false
  const [tab, setTab] = useState<Tab>('tasks')
  const [readiness, setReadiness] = useState<ArchiveReadiness | null>(null)
  const [loading, setLoading] = useState(true)
  const [editing, setEditing] = useState<ArchiveTask | null>(null)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [refreshKey, setRefreshKey] = useState(0)
  const handleError = useCallback((next: string) => { setError(next); setNotice('') }, [])
  const handleNotice = useCallback((next: string) => { setNotice(next); setError('') }, [])

  useEffect(() => {
    const controller = new AbortController()
    getArchiveReadiness(controller.signal).then(setReadiness).catch((cause) => !controller.signal.aborted && setError(message(cause, i18n.t('dataArchivePage.errors.readiness')))).finally(() => !controller.signal.aborted && setLoading(false))
    return () => controller.abort()
  }, [])

  function openEditor(task: ArchiveTask | null) { setEditing(task); setTab('editor'); setError(''); setNotice('') }
  function saved(task: ArchiveTask, created: boolean) {
    setEditing(null); setTab('tasks'); setRefreshKey((value) => value + 1)
    handleNotice(t(created ? 'dataArchivePage.notices.created' : 'dataArchivePage.notices.updated', { name: task.name }))
  }

  if (loading) return <div className="p-3 sm:p-4"><LoadingBlock message={t('dataArchivePage.loading')} className="min-h-[360px] rounded-lg border-border bg-panel" /></div>
  const usable = Boolean(readiness?.enabled && readiness.tool.available)
  return <div className="space-y-4 p-3 sm:p-4 lg:p-6">
    {readiness && !readiness.enabled ? <InlineAlert tone="warning">{t('dataArchivePage.readiness.disabled')}</InlineAlert> : null}
    {readiness && !readiness.tool.available ? <InlineAlert tone="warning">{t('dataArchivePage.readiness.toolMissing')}</InlineAlert> : null}
    <InlineAlert tone="info">{t('dataArchivePage.readiness.noLagProtection')}</InlineAlert>
    {error ? <InlineAlert tone="error">{error}</InlineAlert> : null}{notice ? <InlineAlert tone="success">{notice}</InlineAlert> : null}
    <section className="rounded-lg border border-border bg-panel">
      <header className="flex items-center gap-3 border-b border-border px-4 py-3"><span className="grid h-9 w-9 place-items-center rounded-lg border border-border bg-panel-soft text-muted"><Archive className="h-4 w-4" /></span><div><h1 className="text-lg font-semibold text-ink">{t('dataArchivePage.title')}</h1>{readiness?.tool.version ? <p className="text-[12px] text-muted">pt-archiver {readiness.tool.version}</p> : null}</div></header>
      <PageTabs className="px-4" items={[
        { key: 'tasks', label: t('dataArchivePage.tabs.tasks'), active: tab === 'tasks', onClick: () => setTab('tasks') },
        { key: 'editor', label: editing ? t('dataArchivePage.tabs.edit', { name: editing.name }) : t('dataArchivePage.tabs.new'), active: tab === 'editor', onClick: () => openEditor(editing) },
      ]} />
      {tab === 'editor' ? <ArchiveTaskForm key={editing?.id ?? 'new'} task={editing} canExecute={canExecute && usable} onSaved={saved} onCancelEdit={() => { setEditing(null); setTab('tasks') }} /> : null}
    </section>
    {tab === 'tasks' ? <ArchiveTasksPanel canExecute={canExecute} refreshKey={refreshKey} onEdit={(task) => openEditor(task)} onError={handleError} onNotice={handleNotice} /> : null}
  </div>
}
