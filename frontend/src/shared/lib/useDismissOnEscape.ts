import { useEffect, useRef } from 'react'

// Layers that close on Escape (side panels, confirmation dialogs) register here. Only the one opened last
// answers a key press, so Escape on a confirmation closes the confirmation and leaves the panel under it open.
const layers: Array<{ current: () => void }> = []

function handleKeyDown(event: KeyboardEvent) {
  if (event.key !== 'Escape' || event.defaultPrevented || layers.length === 0) {
    return
  }
  event.preventDefault()
  layers[layers.length - 1].current()
}

/** Calls onDismiss when Escape is pressed while this layer is the top-most open one. */
export function useDismissOnEscape(open: boolean, onDismiss: () => void) {
  const handler = useRef(onDismiss)
  useEffect(() => {
    handler.current = onDismiss
  })
  useEffect(() => {
    if (!open) {
      return
    }
    if (layers.length === 0) {
      document.addEventListener('keydown', handleKeyDown)
    }
    layers.push(handler)
    return () => {
      layers.splice(layers.indexOf(handler), 1)
      if (layers.length === 0) {
        document.removeEventListener('keydown', handleKeyDown)
      }
    }
  }, [open])
}

/** Props for a panel's backdrop: a press that starts and ends on the backdrop itself dismisses the panel. */
export function dismissOnBackdrop(onDismiss: () => void) {
  return {
    onMouseDown: (event: { target: EventTarget; currentTarget: EventTarget }) => {
      if (event.target === event.currentTarget) {
        onDismiss()
      }
    },
  }
}
