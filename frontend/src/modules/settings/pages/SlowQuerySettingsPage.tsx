import { useCallback, useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Eye, RefreshCw, Save, Send } from 'lucide-react'
import { SettingsSectionTabs } from '@/modules/settings/components/SettingsSectionTabs'
import {
  getSlowQueryJobSettings,
  listSlowQueryJobRuns,
  previewSlowQueryDigest,
  sendSlowQueryDigest,
  triggerSlowQueryRollup,
  updateSlowQueryJobSettings,
} from '@/modules/slow-queries/api'
import type {
  SlowQueryDigestKind,
  SlowQueryDigestResult,
  SlowQueryJobRun,
  SlowQueryJobSettings,
  SlowQueryJobSettingsInput,
  SlowQueryRollupResult,
} from '@/modules/slow-queries/api'
import { ApiError } from '@/shared/api/client'
import { useAuth } from '@/shared/auth/AuthContext'
import { formatDateTime } from '@/shared/lib/format'
import { ConfirmDialog } from '@/shared/ui/ConfirmDialog'
import { InlineAlert } from '@/shared/ui/InlineAlert'
import { LoadingBlock } from '@/shared/ui/LoadingBlock'
import { Switch } from '@/shared/ui/Switch'
import { useToast } from '@/shared/ui/ToastContext'
import { DataTable, DataTableBody, DataTableCell, DataTableHead, DataTableHeaderCell, DataTableRow } from '@/shared/ui/DataTable'

const RUN_STATUS_CLASS: Record<SlowQueryJobRun['status'], string> = {
  running: 'border-sky-200 bg-sky-50 text-sky-700',
  success: 'border-emerald-200 bg-emerald-50 text-emerald-700',
  failed: 'border-rose-200 bg-rose-50 text-rose-700',
}

const DIGEST_KINDS: SlowQueryDigestKind[] = ['daily', 'weekly']
const DIGEST_JOBS = ['daily_digest', 'weekly_digest']
const ROLLUP_JOBS = ['rollup']
const DIGEST_RUNS_LIMIT = 10
const ROLLUP_RUNS_LIMIT = 20

const INPUT_CLASS = 'h-10 min-w-0 w-full rounded-lg border border-border bg-panel px-3 text-[13px] text-ink outline-none transition focus:border-border-strong disabled:opacity-60'

type Form = Omit<SlowQueryJobSettingsInput, 'excluded_users' | 'excluded_clusters'> & {
  excluded_users: string
  excluded_clusters: string
}

function toForm(settings: SlowQueryJobSettings): Form {
  return {
    rollup_enabled: settings.rollup_enabled,
    daily_digest_enabled: settings.daily_digest_enabled,
    weekly_digest_enabled: settings.weekly_digest_enabled,
    daily_chat_id: settings.daily_chat_id ?? '',
    weekly_chat_id: settings.weekly_chat_id ?? '',
    excluded_users: (settings.excluded_users ?? []).join(', '),
    excluded_clusters: (settings.excluded_clusters ?? []).join(', '),
    grafana_datasource_uid: settings.grafana_datasource_uid ?? '',
  }
}

function splitList(value: string) {
  return value.split(/[\s,]+/).filter(Boolean)
}

function toInput(form: Form): SlowQueryJobSettingsInput {
  return {
    ...form,
    daily_chat_id: form.daily_chat_id.trim(),
    weekly_chat_id: form.weekly_chat_id.trim(),
    grafana_datasource_uid: form.grafana_datasource_uid.trim(),
    excluded_users: splitList(form.excluded_users),
    excluded_clusters: splitList(form.excluded_clusters),
  }
}

// Collects the markdown text of a Lark card, including collapsible panels, for a plain-text preview.
function cardText(elements: unknown[] | undefined): string[] {
  const lines: string[] = []
  for (const element of elements ?? []) {
    if (!element || typeof element !== 'object') continue
    const item = element as { tag?: string; content?: string; elements?: unknown[] }
    if (item.tag === 'markdown' && item.content) lines.push(item.content)
    if (item.tag === 'hr') lines.push('────────')
    if (item.elements) lines.push(...cardText(item.elements))
  }
  return lines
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
  const [form, setForm] = useState<Form | null>(null)
  const [digestRuns, setDigestRuns] = useState<SlowQueryJobRun[]>([])
  const [rollupRuns, setRollupRuns] = useState<SlowQueryJobRun[]>([])
  const [error, setError] = useState('')
  const [saving, setSaving] = useState(false)
  const [triggering, setTriggering] = useState(false)
  const [preview, setPreview] = useState<{ kind: SlowQueryDigestKind; result: SlowQueryDigestResult; lines: string[] } | null>(null)
  const [busyDigest, setBusyDigest] = useState<SlowQueryDigestKind | null>(null)
  const [resendKind, setResendKind] = useState<SlowQueryDigestKind | null>(null)

  const loadRuns = useCallback(async (signal?: AbortSignal) => {
    if (!canReadRuns) return
    try {
      const [digests, rollups] = await Promise.all([
        listSlowQueryJobRuns(DIGEST_JOBS, DIGEST_RUNS_LIMIT, signal),
        listSlowQueryJobRuns(ROLLUP_JOBS, ROLLUP_RUNS_LIMIT, signal),
      ])
      setDigestRuns(digests)
      setRollupRuns(rollups)
    } catch {
      if (!signal?.aborted) setError(t('settingsPage.slowQuery.errors.runs'))
    }
  }, [canReadRuns, t])

  useEffect(() => {
    const controller = new AbortController()
    getSlowQueryJobSettings(controller.signal)
      .then((value) => {
        setSettings(value)
        setForm(toForm(value))
        if (value.enabled) void loadRuns(controller.signal)
      })
      .catch(() => {
        if (!controller.signal.aborted) setError(t('settingsPage.slowQuery.errors.load'))
      })
    return () => controller.abort()
  }, [loadRuns, t])

  function update<K extends keyof Form>(key: K, value: Form[K]) {
    setForm((current) => (current ? { ...current, [key]: value } : current))
  }

  async function handleSave() {
    if (!form) return
    setSaving(true)
    setError('')
    try {
      const saved = await updateSlowQueryJobSettings(toInput(form))
      setSettings(saved)
      setForm(toForm(saved))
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

  async function handlePreview(kind: SlowQueryDigestKind) {
    setBusyDigest(kind)
    setError('')
    try {
      const value = await previewSlowQueryDigest(kind)
      setPreview({ kind, result: value.result, lines: cardText(value.card.body?.elements) })
    } catch {
      setError(t('settingsPage.slowQuery.errors.preview'))
    } finally {
      setBusyDigest(null)
    }
  }

  async function handleSend(kind: SlowQueryDigestKind, force: boolean) {
    setBusyDigest(kind)
    setError('')
    try {
      await sendSlowQueryDigest(kind, force)
      setResendKind(null)
      pushToast(t('settingsPage.slowQuery.messages.digestSending'), 'success')
      await loadRuns()
    } catch (sendError) {
      // Already sent this period: ask before sending the same digest to the chat again.
      if (!force && sendError instanceof ApiError && sendError.status === 409) setResendKind(kind)
      else setError(t('settingsPage.slowQuery.errors.send'))
    } finally {
      setBusyDigest(null)
    }
  }

  const dirty = settings && form ? JSON.stringify(toInput(form)) !== JSON.stringify(toInput(toForm(settings))) : false

  return (
    <div className="flex min-h-full flex-col gap-3 p-3 sm:p-4">
      {error ? <InlineAlert>{error}</InlineAlert> : null}
      <SettingsSectionTabs />
      {!settings || !form ? (
        <LoadingBlock message={t('settingsPage.loading')} className="min-h-[240px] rounded-xl border-border bg-panel" />
      ) : (
        <>
          {!settings.enabled ? <InlineAlert tone="info">{t('settingsPage.slowQuery.notConfigured')}</InlineAlert> : null}
          <section className="rounded-xl border border-border bg-panel shadow-soft">
            <div className="border-b border-border/80 px-4 py-3">
              <p className="text-[14px] font-semibold text-ink">{t('settingsPage.slowQuery.jobsTitle')}</p>
              <p className="mt-1 text-[12px] leading-5 text-muted">{t('settingsPage.slowQuery.jobsHelp')}</p>
            </div>
            <div className="grid gap-4 px-4 py-4 md:grid-cols-3">
              <div className="rounded-lg border border-border bg-panel-soft px-4 py-3">
                <label className="flex items-center gap-2 text-[13px] font-medium text-ink">
                  <Switch
                    ariaLabel={t('settingsPage.slowQuery.rollupEnabled')}
                    checked={form.rollup_enabled}
                    disabled={!canWrite || saving}
                    onChange={(value) => update('rollup_enabled', value)}
                  />
                  {t('settingsPage.slowQuery.rollupEnabled')}
                </label>
                <p className="mt-2 text-[12px] leading-5 text-muted">{t('settingsPage.slowQuery.rollupHelp')}</p>
              </div>
              {DIGEST_KINDS.map((kind) => {
                const enabledKey = kind === 'daily' ? 'daily_digest_enabled' : 'weekly_digest_enabled'
                const chatKey = kind === 'daily' ? 'daily_chat_id' : 'weekly_chat_id'
                return (
                  <div key={kind} className="grid content-start gap-3 rounded-lg border border-border bg-panel-soft px-4 py-3">
                    <label className="flex items-center gap-2 text-[13px] font-medium text-ink">
                      <Switch
                        ariaLabel={t(`settingsPage.slowQuery.${kind}Enabled`)}
                        checked={form[enabledKey]}
                        disabled={!canWrite || saving}
                        onChange={(value) => update(enabledKey, value)}
                      />
                      {t(`settingsPage.slowQuery.${kind}Enabled`)}
                    </label>
                    <p className="text-[12px] leading-5 text-muted">{t(`settingsPage.slowQuery.${kind}Help`)}</p>
                    <label className="grid gap-1.5 text-[12px] font-semibold text-muted">
                      <span>{t(`settingsPage.slowQuery.${kind}ChatID`)}</span>
                      <input
                        value={form[chatKey]}
                        onChange={(event) => update(chatKey, event.target.value)}
                        disabled={!canWrite || saving}
                        placeholder="oc_..."
                        className={INPUT_CLASS}
                      />
                    </label>
                  </div>
                )
              })}
            </div>
            <div className="grid gap-4 border-t border-border/80 px-4 py-4 md:grid-cols-3">
              {(['excluded_users', 'excluded_clusters', 'grafana_datasource_uid'] as const).map((key) => (
                <label key={key} className="grid content-start gap-1.5 text-[12px] font-semibold text-muted">
                  <span>{t(`settingsPage.slowQuery.fields.${key}`)}</span>
                  <input
                    aria-label={t(`settingsPage.slowQuery.fields.${key}`)}
                    value={form[key]}
                    onChange={(event) => update(key, event.target.value)}
                    disabled={!canWrite || saving}
                    className={INPUT_CLASS}
                  />
                  <span className="font-normal leading-5">{t(`settingsPage.slowQuery.fieldHelp.${key}`)}</span>
                </label>
              ))}
            </div>
            {canWrite ? (
              <div className="flex justify-end border-t border-border/80 px-4 py-3">
                <button
                  type="button"
                  onClick={() => void handleSave()}
                  disabled={saving || !dirty}
                  className="inline-flex h-10 items-center gap-2 rounded-lg bg-brand px-4 text-[13px] font-bold text-brand-fg shadow-soft transition hover:bg-brand/90 disabled:cursor-not-allowed disabled:opacity-60"
                >
                  <Save className="h-4 w-4" />
                  {saving ? t('settingsPage.saving') : t('settingsPage.save')}
                </button>
              </div>
            ) : null}
          </section>

          {settings.enabled && canReadRuns ? (
            <section className="rounded-xl border border-border bg-panel shadow-soft">
              <div className="border-b border-border/80 px-4 py-3">
                <p className="text-[14px] font-semibold text-ink">{t('settingsPage.slowQuery.digestTitle')}</p>
                <p className="mt-1 text-[12px] leading-5 text-muted">{t('settingsPage.slowQuery.digestHelp')}</p>
              </div>
              <div className="flex flex-wrap gap-2 px-4 py-3">
                {DIGEST_KINDS.map((kind) => (
                  <div key={kind} className="flex gap-2">
                    <button
                      type="button"
                      onClick={() => void handlePreview(kind)}
                      disabled={busyDigest !== null}
                      className="inline-flex h-9 items-center gap-2 rounded-lg border border-border bg-panel px-3 text-[12px] font-semibold text-ink transition hover:bg-panel-soft disabled:opacity-60"
                    >
                      <Eye className="h-4 w-4" />
                      {t(`settingsPage.slowQuery.preview.${kind}`)}
                    </button>
                    {canTrigger ? (
                      <button
                        type="button"
                        onClick={() => void handleSend(kind, false)}
                        disabled={busyDigest !== null}
                        className="inline-flex h-9 items-center gap-2 rounded-lg bg-brand px-3 text-[12px] font-bold text-brand-fg shadow-soft transition hover:bg-brand/90 disabled:cursor-not-allowed disabled:opacity-60"
                      >
                        <Send className="h-4 w-4" />
                        {t(`settingsPage.slowQuery.send.${kind}`)}
                      </button>
                    ) : null}
                  </div>
                ))}
              </div>
              {preview ? (
                <div className="border-t border-border/80 px-4 py-3">
                  <p className="text-[12px] font-semibold text-ink">
                    {t(`settingsPage.slowQuery.preview.${preview.kind}`)}・{t('settingsPage.slowQuery.digestResult', digestResultValues(preview.result))}
                  </p>
                  <pre className="mt-2 max-h-[420px] overflow-auto whitespace-pre-wrap rounded-lg border border-border bg-panel-soft p-3 text-[12px] leading-5 text-ink">
                    {preview.lines.join('\n')}
                  </pre>
                </div>
              ) : null}
              <div className="border-t border-border/80">
                <p className="px-4 pt-3 text-[12px] font-semibold text-ink">{t('settingsPage.slowQuery.digestRunsTitle')}</p>
                <RunsTable runs={digestRuns} />
              </div>
            </section>
          ) : null}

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
                      className="inline-flex h-9 items-center gap-2 rounded-lg bg-brand px-3 text-[12px] font-bold text-brand-fg shadow-soft transition hover:bg-brand/90 disabled:cursor-not-allowed disabled:opacity-60"
                    >
                      {t('settingsPage.slowQuery.runRollupNow')}
                    </button>
                  ) : null}
                </div>
              </div>
              <RunsTable runs={rollupRuns} />
            </section>
          ) : null}
        </>
      )}
      <ConfirmDialog
        open={resendKind !== null}
        title={t('settingsPage.slowQuery.resendTitle')}
        description={t('settingsPage.slowQuery.resendDescription')}
        confirmLabel={t('settingsPage.slowQuery.resendConfirm')}
        loading={busyDigest !== null}
        onConfirm={() => resendKind && void handleSend(resendKind, true)}
        onCancel={() => setResendKind(null)}
      />
    </div>
  )
}

function RunsTable({ runs }: { runs: SlowQueryJobRun[] }) {
  const { t } = useTranslation()
  const rollupResultText = (result: SlowQueryRollupResult) => t('settingsPage.slowQuery.rollupResult', {
    from: formatDateTime(result.from),
    to: formatDateTime(result.to),
    hourly: result.hourly_affected ?? 0,
    regressed: result.regressed?.length ?? 0,
  })
  if (runs.length === 0) {
    return <p className="px-4 py-6 text-center text-[12px] text-muted">{t('settingsPage.slowQuery.noRuns')}</p>
  }
  return (
    <div className="overflow-x-auto">
      <DataTable>
        <DataTableHead>
          <tr>
            <DataTableHeaderCell>{t('settingsPage.slowQuery.columns.startedAt')}</DataTableHeaderCell>
            <DataTableHeaderCell>{t('settingsPage.slowQuery.columns.job')}</DataTableHeaderCell>
            <DataTableHeaderCell>{t('settingsPage.slowQuery.columns.status')}</DataTableHeaderCell>
            <DataTableHeaderCell>{t('settingsPage.slowQuery.columns.triggeredBy')}</DataTableHeaderCell>
            <DataTableHeaderCell>{t('settingsPage.slowQuery.columns.result')}</DataTableHeaderCell>
          </tr>
        </DataTableHead>
        <DataTableBody>
          {runs.map((run) => (
            <DataTableRow key={run.id}>
              <DataTableCell className="whitespace-nowrap text-ink">{formatDateTime(run.started_at, true)}</DataTableCell>
              <DataTableCell className="text-ink">{t(`settingsPage.slowQuery.jobs.${run.job}`, { defaultValue: run.job })}</DataTableCell>
              <DataTableCell>
                <span className={`inline-flex rounded-full border px-2 py-0.5 text-[11px] font-semibold ${RUN_STATUS_CLASS[run.status] ?? ''}`}>
                  {t(`settingsPage.slowQuery.status.${run.status}`, { defaultValue: run.status })}
                </span>
              </DataTableCell>
              <DataTableCell className="text-ink">{run.triggered_by}</DataTableCell>
              <DataTableCell className="text-muted">
                {run.error_message
                  ? <span className="text-rose-700">{run.error_message}</span>
                  : run.result
                    ? run.job === 'rollup'
                      ? rollupResultText(run.result as SlowQueryRollupResult)
                      : t('settingsPage.slowQuery.digestResult', digestResultValues(run.result as SlowQueryDigestResult))
                    : null}
              </DataTableCell>
            </DataTableRow>
          ))}
        </DataTableBody>
      </DataTable>
    </div>
  )
}

function digestResultValues(result: Partial<SlowQueryDigestResult>) {
  return {
    chat: result.chat_id || '-',
    total: result.total_count ?? 0,
    regressed: result.regressed ?? 0,
    new: result.new ?? 0,
    untriaged: result.untriaged ?? 0,
    muteExpired: result.mute_expired ?? 0,
  }
}
