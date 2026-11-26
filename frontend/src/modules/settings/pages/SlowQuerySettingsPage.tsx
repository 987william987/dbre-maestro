import { useCallback, useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { RefreshCw, Save } from 'lucide-react'
import { SettingsSectionTabs } from '@/modules/settings/components/SettingsSectionTabs'
import {
  getSlowQueryJobSettings,
  listSlowQueryJobRuns,
  triggerSlowQueryRollup,
  updateSlowQueryJobSettings,
} from '@/modules/slow-queries/api'
import type { SlowQueryJobRun, SlowQueryJobSettings } from '@/modules/slow-queries/api'
import { useAuth } from '@/shared/auth/AuthContext'
import { formatDateTime } from '@/shared/lib/format'
import { InlineAlert } from '@/shared/ui/InlineAlert'
import { LoadingBlock } from '@/shared/ui/LoadingBlock'
import { Switch } from '@/shared/ui/Switch'
import { useToast } from '@/shared/ui/ToastContext'

const RUN_STATUS_CLASS: Record<SlowQueryJobRun['status'], string> = {
  running: 'border-sky-200 bg-sky-50 text-sky-700',
  success: 'border-emerald-200 bg-emerald-50 text-emerald-700',
  failed: 'border-rose-200 bg-rose-50 text-rose-700',
}

// Settings > 慢查詢治理: the job toggles moved from the aurora_monitor Lambda
// (docs/specs/active/20261126-slow-query-governance-migration-spec.md).
export function SlowQuerySettingsPage() {
  const { t } = useTranslation()
  const { user } = useAuth()
  const { pushToast } = useToast()
  const permissions = user?.permissions ?? []
  const canWrite = permissions.includes('settings.write')
  const canReadRuns = permissions.includes('slow_query.read') || permissions.includes('slow_query.write')
  const canTrigger = permissions.includes('slow_query.write')

  const [settings, setSettings] = useState<SlowQueryJobSettings | null>(null)
  const [rollupEnabled, setRollupEnabled] = useState(false)
  const [runs, setRuns] = useState<SlowQueryJobRun[]>([])
  const [error, setError] = useState('')
  const [saving, setSaving] = useState(false)
  const [triggering, setTriggering] = useState(false)

  const loadRuns = useCallback(async (signal?: AbortSignal) => {
    if (!canReadRuns) return
    try {
      setRuns(await listSlowQueryJobRuns(signal))
    } catch {
      if (!signal?.aborted) setError(t('settingsPage.slowQuery.errors.runs'))
    }
  }, [canReadRuns, t])

  useEffect(() => {
    const controller = new AbortController()
    getSlowQueryJobSettings(controller.signal)
      .then((value) => {
        setSettings(value)
        setRollupEnabled(value.rollup_enabled)
        if (value.enabled) void loadRuns(controller.signal)
      })
      .catch(() => {
        if (!controller.signal.aborted) setError(t('settingsPage.slowQuery.errors.load'))
      })
    return () => controller.abort()
  }, [loadRuns, t])

  async function handleSave() {
    setSaving(true)
    setError('')
    try {
      const saved = await updateSlowQueryJobSettings({ rollup_enabled: rollupEnabled })
      setSettings(saved)
      pushToast(t('settingsPage.slowQuery.messages.saved'), 'success')
    } catch {
      setError(t('settingsPage.slowQuery.errors.save'))
    } finally {
      setSaving(false)
    }
  }

  async function handleTrigger() {
    setTriggering(true)
    setError('')
    try {
      await triggerSlowQueryRollup()
      pushToast(t('settingsPage.slowQuery.messages.triggered'), 'success')
      await loadRuns()
    } catch {
      setError(t('settingsPage.slowQuery.errors.trigger'))
    } finally {
      setTriggering(false)
    }
  }

  return (
    <div className="flex min-h-full flex-col gap-3 p-3 sm:p-4">
      {error ? <InlineAlert>{error}</InlineAlert> : null}
      <SettingsSectionTabs />
      {!settings ? (
        <LoadingBlock message={t('settingsPage.loading')} className="min-h-[240px] rounded-xl border-border bg-panel" />
      ) : (
        <>
          {!settings.enabled ? <InlineAlert tone="info">{t('settingsPage.slowQuery.notConfigured')}</InlineAlert> : null}
          <section className="rounded-xl border border-border bg-panel shadow-soft">
            <div className="border-b border-border/80 px-4 py-3">
              <p className="text-[14px] font-semibold text-ink">{t('settingsPage.slowQuery.jobsTitle')}</p>
              <p className="mt-1 text-[12px] leading-5 text-muted">{t('settingsPage.slowQuery.jobsHelp')}</p>
            </div>
            <div className="grid gap-4 px-4 py-4 md:grid-cols-2">
              <div className="rounded-lg border border-border bg-panel-soft px-4 py-3">
                <label className="flex items-center gap-2 text-[13px] font-medium text-ink">
                  <Switch
                    ariaLabel={t('settingsPage.slowQuery.rollupEnabled')}
                    checked={rollupEnabled}
                    disabled={!canWrite || saving}
                    onChange={setRollupEnabled}
                  />
                  {t('settingsPage.slowQuery.rollupEnabled')}
                </label>
                <p className="mt-2 text-[12px] leading-5 text-muted">{t('settingsPage.slowQuery.rollupHelp')}</p>
              </div>
            </div>
            {canWrite ? (
              <div className="flex justify-end border-t border-border/80 px-4 py-3">
                <button
                  type="button"
                  onClick={() => void handleSave()}
                  disabled={saving || rollupEnabled === settings.rollup_enabled}
                  className="inline-flex h-10 items-center gap-2 rounded-lg bg-brand px-4 text-[13px] font-bold text-white shadow-soft transition hover:bg-brand/90 disabled:cursor-not-allowed disabled:opacity-60"
                >
                  <Save className="h-4 w-4" />
                  {saving ? t('settingsPage.saving') : t('settingsPage.save')}
                </button>
              </div>
            ) : null}
          </section>

          {settings.enabled && canReadRuns ? (
            <section className="rounded-xl border border-border bg-panel shadow-soft">
              <div className="flex items-start justify-between gap-3 border-b border-border/80 px-4 py-3">
                <div>
                  <p className="text-[14px] font-semibold text-ink">{t('settingsPage.slowQuery.runsTitle')}</p>
                  <p className="mt-1 text-[12px] leading-5 text-muted">{t('settingsPage.slowQuery.runsHelp')}</p>
                </div>
                <div className="flex shrink-0 gap-2">
                  <button
                    type="button"
                    onClick={() => void loadRuns()}
                    className="inline-flex h-9 items-center gap-2 rounded-lg border border-border bg-panel px-3 text-[12px] font-semibold text-ink transition hover:bg-panel-soft"
                  >
                    <RefreshCw className="h-4 w-4" />
                    {t('settingsPage.slowQuery.refresh')}
                  </button>
                  {canTrigger ? (
                    <button
                      type="button"
                      onClick={() => void handleTrigger()}
                      disabled={triggering}
                      className="inline-flex h-9 items-center gap-2 rounded-lg bg-brand px-3 text-[12px] font-bold text-white shadow-soft transition hover:bg-brand/90 disabled:cursor-not-allowed disabled:opacity-60"
                    >
                      {t('settingsPage.slowQuery.runRollupNow')}
                    </button>
                  ) : null}
                </div>
              </div>
              {runs.length === 0 ? (
                <p className="px-4 py-6 text-center text-[12px] text-muted">{t('settingsPage.slowQuery.noRuns')}</p>
              ) : (
                <div className="overflow-x-auto">
                  <table className="w-full text-left text-[12px]">
                    <thead className="border-b border-border/80 text-muted">
                      <tr>
                        <th className="px-4 py-2 font-semibold">{t('settingsPage.slowQuery.columns.startedAt')}</th>
                        <th className="px-4 py-2 font-semibold">{t('settingsPage.slowQuery.columns.job')}</th>
                        <th className="px-4 py-2 font-semibold">{t('settingsPage.slowQuery.columns.status')}</th>
                        <th className="px-4 py-2 font-semibold">{t('settingsPage.slowQuery.columns.triggeredBy')}</th>
                        <th className="px-4 py-2 font-semibold">{t('settingsPage.slowQuery.columns.result')}</th>
                      </tr>
                    </thead>
                    <tbody>
                      {runs.map((run) => (
                        <tr key={run.id} className="border-b border-border/60 last:border-0">
                          <td className="whitespace-nowrap px-4 py-2 text-ink">{formatDateTime(run.started_at, true)}</td>
                          <td className="px-4 py-2 text-ink">{t(`settingsPage.slowQuery.jobs.${run.job}`, { defaultValue: run.job })}</td>
                          <td className="px-4 py-2">
                            <span className={`inline-flex rounded-full border px-2 py-0.5 text-[11px] font-semibold ${RUN_STATUS_CLASS[run.status] ?? ''}`}>
                              {t(`settingsPage.slowQuery.status.${run.status}`, { defaultValue: run.status })}
                            </span>
                          </td>
                          <td className="px-4 py-2 text-ink">{run.triggered_by}</td>
                          <td className="px-4 py-2 text-muted">
                            {run.error_message
                              ? <span className="text-rose-700">{run.error_message}</span>
                              : run.result
                                ? t('settingsPage.slowQuery.rollupResult', {
                                    from: formatDateTime(run.result.from),
                                    to: formatDateTime(run.result.to),
                                    hourly: run.result.hourly_affected,
                                    regressed: run.result.regressed?.length ?? 0,
                                  })
                                : null}
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
            </section>
          ) : null}
        </>
      )}
    </div>
  )
}
