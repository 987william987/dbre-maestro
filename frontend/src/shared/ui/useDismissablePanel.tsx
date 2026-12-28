import { useEffect, useRef, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { dismissOnBackdrop, useDismissOnEscape } from '@/shared/lib/useDismissOnEscape'
import { ConfirmDialog } from '@/shared/ui/ConfirmDialog'

/**
 * Closing behaviour shared by the side panels: Escape, a press on the backdrop and the close button all go
 * through requestClose, which asks before throwing away edits.
 *
 * Pass `dirty` when the page knows whether the form differs from what is saved. Without it the panel counts
 * as edited once something was typed or picked in it.
 */
export function useDismissablePanel({ open, onClose, busy = false, dirty }: { open: boolean; onClose: () => void; busy?: boolean; dirty?: boolean }) {
  const { t } = useTranslation()
  const touched = useRef(false)
  const [asking, setAsking] = useState(false)

  useEffect(() => {
    touched.current = false
    setAsking(false)
  }, [open])

  function requestClose() {
    if (busy) {
      return
    }
    if (dirty ?? touched.current) {
      setAsking(true)
      return
    }
    onClose()
  }

  useDismissOnEscape(open && !asking, requestClose)

  function markTouched(event: { target: EventTarget }) {
    const target = event.target as HTMLElement
    if (target.closest?.('input, textarea, select, [role="option"], [role="switch"], [role="checkbox"], [role="radio"]')) {
      touched.current = true
    }
  }

  const discardDialog: ReactNode = (
    <ConfirmDialog
      open={asking}
      title={t('common.discardChanges.title')}
      description={t('common.discardChanges.description')}
      confirmLabel={t('common.discardChanges.discard')}
      cancelLabel={t('common.discardChanges.keepEditing')}
      tone="danger"
      onCancel={() => setAsking(false)}
      onConfirm={() => {
        setAsking(false)
        onClose()
      }}
    />
  )

  return {
    requestClose,
    backdropProps: dismissOnBackdrop(requestClose),
    panelProps: { onInputCapture: markTouched, onClickCapture: markTouched },
    discardDialog,
  }
}
