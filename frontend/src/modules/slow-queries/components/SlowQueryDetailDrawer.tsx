import { useEffect, useState, type FormEvent } from 'react'
import { createPortal } from 'react-dom'
import { Copy, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { ApiError } from '@/shared/api/client'
import { i18n } from '@/shared/i18n/i18n'
import { formatDateTime, formatNumber } from '@/shared/lib/format'
import { DropdownSelect } from '@/shared/ui/DropdownSelect'
import { InlineAlert } from '@/shared/ui/InlineAlert'
import { LoadingBlock } from '@/shared/ui/LoadingBlock'
import { useToast } from '@/shared/ui/ToastContext'
import {
  getSlowQueryPattern,
  getSlowQueryPatternTrend,
  SLOW_QUERY_EDITABLE_STATUSES,
  updateSlowQueryPattern,
  type SlowQueryEditableStatus,
  type SlowQueryPatternDetail,
  type SlowQueryPatternTrendPoint,
  type SlowQueryWindow,
} from '@/modules/slow-queries/api'
import { PatternTrendChart } from '@/modules/slow-queries/components/SlowQueryCharts'
import { SlowQueryStatusBadge, useSlowQueryStatusLabel } from '@/modules/slow-queries/components/SlowQueryStatusBadge'

const inputClass = 'h-10 w-full rounded-lg border border-border bg-panel px-3 text-[13px] text-ink outline-none focus:border-border-strong disabled:opacity-60'
const KNOWN_MUTE_DAYS = 30

export function isSafeTicketURL(value: string) {
  return /^https?:\/\//i.test(value)
}

function errorMessage(cause: unknown, fallback: string) {
  return cause instanceof Error && cause.message ? cause.message : fallback
}

function dateAfterDays(days: number) {
  return new Date(Date.now() + days * 24 * 60 * 60 * 1000).toISOString().slice(0, 10)
}

type FormState = { status: SlowQueryEditableStatus | ''; owner: string; ticketURL: string; note: string; muteUntil: string }

function formFromDetail(detail: SlowQueryPatternDetail): FormState {
  return {
    status: detail.status === 'regressed' ? '' : detail.status,
    owner: detail.owner ?? '',
    ticketURL: detail.ticket_url ?? '',
    note: detail.note ?? '',
    muteUntil: detail.mute_until ? detail.mute_until.slice(0, 10) : '',
  }
}

export function SlowQueryDetailDrawer({ hash, timeWindow, canWrite, onClose, onSaved }: {
  hash: string
  timeWindow: SlowQueryWindow
  canWrite: boolean
  onClose: () => void
  onSaved: (detail: SlowQueryPatternDetail) => void
}) {
  const { t } = useTranslation()
  const [detail, setDetail] = useState<SlowQueryPatternDetail | null>(null)
  const [trend, setTrend] = useState<SlowQueryPatternTrendPoint[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')

  useEffect(() => {
    const controller = new AbortController()
    setLoading(true)
    setError('')
    setDetail(null)
    Promise.all([getSlowQueryPattern(hash, timeWindow, controller.signal), getSlowQueryPatternTrend(hash, timeWindow, controller.signal)])
      .then(([nextDetail, nextTrend]) => { setDetail(nextDetail); setTrend(nextTrend) })
      .catch((cause) => {
        if (controller.signal.aborted) return
        if (cause instanceof ApiError && cause.status === 404) setError(i18n.t('slowQueriesPage.detail.notFound', { hash }))
        else setError(errorMessage(cause, i18n.t('slowQueriesPage.errors.detail')))
      })
      .finally(() => { if (!controller.signal.aborted) setLoading(false) })
    return () => controller.abort()
  }, [hash, timeWindow])

  useEffect(() => {
    function handleKeyDown(event: KeyboardEvent) { if (event.key === 'Escape') onClose() }
    document.addEventListener('keydown', handleKeyDown)
    return () => document.removeEventListener('keydown', handleKeyDown)
  }, [onClose])

  return createPortal(
    <div className="fixed inset-0 z-[110] flex justify-end bg-slate-950/28 px-3 py-3 sm:px-4 sm:py-4" onClick={(event) => { if (event.target === event.currentTarget) onClose() }}>
      <div role="dialog" aria-modal="true" aria-labelledby="slow-query-drawer-title" className="flex h-full w-full max-w-[760px] flex-col overflow-hidden rounded-xl border border-border bg-panel shadow-[0_22px_60px_rgba(15,23,42,0.18)]">
        <div className="flex items-start justify-between gap-3 border-b border-border/80 px-5 py-4">
          <div className="min-w-0">
            <p className="text-[10px] font-bold uppercase tracking-[0.16em] text-faint">{t('slowQueriesPage.detail.title')}</p>
            <h3 id="slow-query-drawer-title" className="mt-1 break-all font-mono text-[15px] font-semibold text-ink">{hash}</h3>
            {detail ? <div className="mt-2 flex flex-wrap items-center gap-2 text-[11px] text-muted"><SlowQueryStatusBadge status={detail.display_status} /><span>{detail.engine}</span></div> : null}
          </div>
          <button type="button" onClick={onClose} aria-label={t('slowQueriesPage.detail.close')} className="inline-flex h-9 w-9 shrink-0 items-center justify-center rounded-lg border border-border bg-panel-soft text-muted transition hover:bg-page hover:text-ink">
            <X className="h-4 w-4" />
          </button>
        </div>
        <div className="min-h-0 flex-1 overflow-y-auto px-5 py-4">
          {loading ? <LoadingBlock message={t('slowQueriesPage.detail.loading')} className="min-h-[240px] rounded-xl border-border bg-panel" /> : null}
          {error ? <InlineAlert>{error}</InlineAlert> : null}
          {detail ? (
            <div className="grid gap-4">
              <SQLBlock label={t('slowQueriesPage.detail.queryPattern')} value={detail.query_pattern} />
              {detail.sample_query ? <SQLBlock label={t('slowQueriesPage.detail.sampleQuery')} value={detail.sample_query} /> : null}
              <PatternStats detail={detail} />
              <PatternTrendChart items={trend} />
              <GovernanceForm key={`${detail.pattern_hash}-${detail.status_updated_at ?? ''}`} detail={detail} canWrite={canWrite} onSaved={(next) => { setDetail(next); onSaved(next) }} />
            </div>
          ) : null}
        </div>
      </div>
    </div>,
    document.body,
  )
}

function SQLBlock({ label, value }: { label: string; value: string }) {
  const { t } = useTranslation()
  const { pushToast } = useToast()
  async function copy() {
    if (!navigator.clipboard?.writeText) return
    await navigator.clipboard.writeText(value)
    pushToast(t('slowQueriesPage.detail.copied'), 'success')
  }
  return (
    <section className="grid gap-2">
      <div className="flex items-center justify-between gap-2">
        <h4 className="text-[12px] font-semibold text-ink">{label}</h4>
        <button type="button" onClick={() => void copy()} aria-label={t('slowQueriesPage.detail.copy', { label })} className="inline-flex h-8 items-center gap-1.5 rounded-md border border-border bg-panel px-2.5 text-[11px] font-semibold text-ink transition hover:bg-page">
          <Copy className="h-3.5 w-3.5" />{t('slowQueriesPage.detail.copyShort')}
        </button>
      </div>
      <pre translate="no" className="m-0 max-h-72 overflow-auto whitespace-pre-wrap break-all rounded-lg border border-border bg-panel-soft p-3 font-mono text-[12px] leading-6 text-ink">{value}</pre>
    </section>
  )
}

function PatternStats({ detail }: { detail: SlowQueryPatternDetail }) {
  const { t } = useTranslation()
  const sec = (value: number) => `${formatNumber(value, { maximumFractionDigits: 2 })} s`
  const rows: Array<[string, string]> = [
    [t('slowQueriesPage.columns.cnt'), formatNumber(detail.cnt)],
    [t('slowQueriesPage.columns.totalSec'), sec(detail.total_sec)],
    [t('slowQueriesPage.columns.avgSec'), sec(detail.avg_sec)],
    [t('slowQueriesPage.columns.maxSec'), sec(detail.max_sec)],
    [t('slowQueriesPage.columns.persistence'), `${detail.persistence_pct}% (${t('slowQueriesPage.detail.activeHours', { hours: detail.active_hours })})`],
    [t('slowQueriesPage.detail.firstSeen'), formatDateTime(detail.first_seen)],
    [t('slowQueriesPage.columns.lastSeen'), formatDateTime(detail.last_seen)],
    [t('slowQueriesPage.columns.clusters'), detail.clusters?.join(', ') || '—'],
    [t('slowQueriesPage.detail.users'), detail.users?.join(', ') || '—'],
    [t('slowQueriesPage.detail.statusUpdated'), detail.status_updated_at ? `${formatDateTime(detail.status_updated_at)} · ${detail.status_updated_by || '—'}` : '—'],
    [t('slowQueriesPage.detail.resolvedAt'), formatDateTime(detail.resolved_at)],
  ]
  return (
    <dl className="grid gap-x-4 gap-y-2 rounded-lg border border-border p-3 text-[12px] sm:grid-cols-2">
      {rows.map(([label, value]) => (
        <div key={label} className="flex min-w-0 justify-between gap-3">
          <dt className="shrink-0 text-muted">{label}</dt>
          <dd className="min-w-0 break-all text-right text-ink">{value}</dd>
        </div>
      ))}
    </dl>
  )
}

function GovernanceForm({ detail, canWrite, onSaved }: { detail: SlowQueryPatternDetail; canWrite: boolean; onSaved: (detail: SlowQueryPatternDetail) => void }) {
  const { t } = useTranslation()
  const { pushToast } = useToast()
  const statusLabel = useSlowQueryStatusLabel()
  const initial = formFromDetail(detail)
  const [form, setForm] = useState<FormState>(initial)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  const disabled = !canWrite || saving

  function changeStatus(value: string) {
    const status = value as SlowQueryEditableStatus
    // known silences the Lark alert, so it always carries an expiry; default to the backend's +30 days.
    setForm((current) => ({ ...current, status, muteUntil: status === 'known' && !current.muteUntil ? dateAfterDays(KNOWN_MUTE_DAYS) : current.muteUntil }))
  }

  async function submit(event: FormEvent) {
    event.preventDefault()
    if (!form.status) { setError(t('slowQueriesPage.form.statusRequired')); return }
    const ticketURL = form.ticketURL.trim()
    if (ticketURL && !isSafeTicketURL(ticketURL)) { setError(t('slowQueriesPage.form.invalidTicketURL')); return }
    let muteUntil: string | null = null
    if (form.status === 'known' && form.muteUntil) {
      muteUntil = form.muteUntil === initial.muteUntil && detail.mute_until ? detail.mute_until : `${form.muteUntil}T00:00:00Z`
    }
    setSaving(true)
    setError('')
    try {
      const updated = await updateSlowQueryPattern(detail.pattern_hash, { status: form.status, owner: form.owner.trim(), ticket_url: ticketURL, note: form.note.trim(), mute_until: muteUntil })
      pushToast(t('slowQueriesPage.form.saved', { hash: detail.pattern_hash.slice(0, 12) }), 'success')
      onSaved(updated)
    } catch (cause) {
      setError(errorMessage(cause, t('slowQueriesPage.errors.save')))
    } finally {
      setSaving(false)
    }
  }

  return (
    <form onSubmit={(event) => void submit(event)} className="grid gap-3 rounded-lg border border-border p-4">
      <h4 className="text-[13px] font-semibold text-ink">{t('slowQueriesPage.form.title')}</h4>
      {!canWrite ? <InlineAlert tone="info">{t('slowQueriesPage.form.readOnly')}</InlineAlert> : null}
      {detail.status === 'regressed' && canWrite ? <InlineAlert tone="warning">{t('slowQueriesPage.form.regressedHint')}</InlineAlert> : null}
      {error ? <InlineAlert>{error}</InlineAlert> : null}
      <div className="grid gap-3 sm:grid-cols-2">
        <div className="grid gap-1.5 text-[12px] font-medium text-muted">
          <span>{t('slowQueriesPage.form.status')}</span>
          <DropdownSelect
            ariaLabel={t('slowQueriesPage.form.status')}
            value={form.status}
            disabled={disabled}
            placeholder={t('slowQueriesPage.form.statusPlaceholder')}
            onChange={changeStatus}
            options={SLOW_QUERY_EDITABLE_STATUSES.map((status) => ({ value: status, label: statusLabel(status) }))}
          />
        </div>
        <label className="grid gap-1.5 text-[12px] font-medium text-muted">
          {t('slowQueriesPage.form.owner')}
          <input className={inputClass} value={form.owner} maxLength={64} disabled={disabled} onChange={(event) => setForm({ ...form, owner: event.target.value })} />
        </label>
        <label className="grid gap-1.5 text-[12px] font-medium text-muted">
          {t('slowQueriesPage.form.ticketURL')}
          <input className={inputClass} value={form.ticketURL} maxLength={512} disabled={disabled} placeholder="https://" onChange={(event) => setForm({ ...form, ticketURL: event.target.value })} />
        </label>
        <label className="grid gap-1.5 text-[12px] font-medium text-muted">
          {t('slowQueriesPage.form.muteUntil')}
          <input type="date" className={inputClass} value={form.muteUntil} disabled={disabled || form.status !== 'known'} onChange={(event) => setForm({ ...form, muteUntil: event.target.value })} />
        </label>
      </div>
      <label className="grid gap-1.5 text-[12px] font-medium text-muted">
        {t('slowQueriesPage.form.note')}
        <textarea className="min-h-[80px] w-full rounded-lg border border-border bg-panel px-3 py-2 text-[13px] text-ink outline-none focus:border-border-strong disabled:opacity-60" value={form.note} maxLength={1024} disabled={disabled} onChange={(event) => setForm({ ...form, note: event.target.value })} />
      </label>
      {canWrite ? (
        <div className="flex justify-end">
          <button type="submit" disabled={saving} className="h-10 rounded-lg bg-brand px-4 text-[12px] font-semibold text-white transition hover:bg-brand/90 disabled:opacity-50">
            {saving ? t('slowQueriesPage.form.saving') : t('slowQueriesPage.form.save')}
          </button>
        </div>
      ) : null}
    </form>
  )
}
