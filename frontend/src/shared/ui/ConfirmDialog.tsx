import type { ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/utils'
import { useDismissOnEscape } from '@/shared/lib/useDismissOnEscape'

type ConfirmDialogProps = {
  open: boolean
  title: string
  description: ReactNode
  confirmLabel?: string
  cancelLabel?: string
  tone?: 'default' | 'danger'
  loading?: boolean
  confirmDisabled?: boolean
  panelClassName?: string
  onConfirm: () => void
  onCancel: () => void
}

export function ConfirmDialog({
  open,
  title,
  description,
  confirmLabel,
  cancelLabel,
  tone = 'default',
  loading = false,
  confirmDisabled = false,
  panelClassName,
  onConfirm,
  onCancel,
}: ConfirmDialogProps) {
  const { t } = useTranslation()
  // Escape cancels, the same as the Cancel button; not while the confirmed action is running.
  useDismissOnEscape(open && !loading, onCancel)
  if (!open) {
    return null
  }

  return createPortal(
    <div className="motion-overlay fixed inset-0 z-[130] flex items-center justify-center bg-slate-950/30 px-4">
      <div role="alertdialog" aria-modal="true" aria-label={title} className={cn('w-full max-w-md rounded-card border border-border bg-panel p-5 shadow-card', panelClassName)}>
        <h3 className="font-display text-xl font-black tracking-tight text-ink">{title}</h3>
        <div className="mt-2 text-sm text-muted">{description}</div>
        <div className="mt-5 flex justify-end gap-2">
          <button
            type="button"
            onClick={onCancel}
            disabled={loading}
            className="inline-flex h-10 items-center justify-center rounded-control border border-border bg-panel px-4 text-sm font-semibold text-ink transition hover:bg-page disabled:opacity-50"
          >
            {cancelLabel ?? t('common.actions.cancel')}
          </button>
          <button
            type="button"
            onClick={onConfirm}
            disabled={loading || confirmDisabled}
            className={`inline-flex h-10 items-center justify-center rounded-control px-4 text-sm font-bold transition disabled:opacity-50 ${
              tone === 'danger' ? 'bg-danger text-white hover:bg-danger/90 dark:text-zinc-950' : 'bg-brand text-brand-fg hover:bg-brand/90'
            }`}
          >
            {loading ? t('common.actions.processing') : confirmLabel ?? t('common.actions.confirm')}
          </button>
        </div>
      </div>
    </div>,
    document.body,
  )
}
