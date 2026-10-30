import { useLayoutEffect, useRef, useState } from 'react'

type ReviewMessagesProps = {
  value?: string | null
  empty?: string
}

const COLLAPSED_LINE_LIMIT = 3

function reviewMessageTone(message: string) {
  if (message.toLowerCase().startsWith('[error]')) {
    return 'text-danger'
  }
  if (message.toLowerCase().startsWith('[warn]')) {
    return 'text-amber-700 dark:text-amber-300'
  }
  return 'text-muted'
}

// The block keeps one fixed width in both states so expanding never reflows the table
// column. The toggle only appears when something is actually hidden: lines beyond the
// collapsed limit, or a line cut off by the width.
export function ReviewMessages({ value, empty = '—' }: ReviewMessagesProps) {
  const [expanded, setExpanded] = useState(false)
  const [lineTruncated, setLineTruncated] = useState(false)
  const listRef = useRef<HTMLDivElement | null>(null)
  const lines = (value ?? '')
    .split(/\n|\s\|\s/)
    .map((item) => item.trim())
    .filter(Boolean)
  const hasHiddenLines = lines.length > COLLAPSED_LINE_LIMIT
  const visibleLines = expanded ? lines : lines.slice(0, COLLAPSED_LINE_LIMIT)

  useLayoutEffect(() => {
    const list = listRef.current
    if (!list || expanded) {
      return
    }
    function measure() {
      setLineTruncated(Array.from(list?.children ?? []).some((line) => line.scrollWidth > line.clientWidth))
    }
    measure()
    if (typeof ResizeObserver === 'undefined') {
      return
    }
    const observer = new ResizeObserver(measure)
    observer.observe(list)
    return () => observer.disconnect()
  }, [expanded, value])

  if (lines.length === 0) {
    return <span>{empty}</span>
  }

  const canToggle = expanded || hasHiddenLines || lineTruncated
  return (
    <div className="w-[400px] max-w-full min-w-0">
      <div ref={listRef} className={`text-[13px] leading-6 ${expanded ? 'max-h-80 overflow-auto' : ''}`}>
        {visibleLines.map((line, index) => (
          <span
            key={`${line}-${index}`}
            title={expanded ? undefined : line}
            className={`block ${expanded ? 'whitespace-pre-wrap break-words' : 'truncate'} ${reviewMessageTone(line)}`}
          >
            {line}
          </span>
        ))}
      </div>
      {canToggle ? (
        <button
          type="button"
          onClick={() => setExpanded((current) => !current)}
          className="mt-2 inline-flex items-center gap-1 text-[11px] font-semibold text-primary"
          aria-expanded={expanded}
          aria-label={`${expanded ? 'Collapse' : 'Show full'} review messages`}
        >
          {expanded ? 'Collapse message' : hasHiddenLines ? `Show full message (+${lines.length - COLLAPSED_LINE_LIMIT})` : 'Show full message'}
        </button>
      ) : null}
    </div>
  )
}
