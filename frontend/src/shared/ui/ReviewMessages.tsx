import { useLayoutEffect, useRef, useState } from 'react'
import { ChevronDown } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { reviewIssueLine, type ReviewIssue } from '@/shared/review/reviewIssues'

type ReviewMessagesProps = {
  value?: string | null
  // issues, when present, are rendered in the current language instead of the raw value text.
  issues?: ReviewIssue[] | null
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

// scrollWidth is rounded to whole pixels, so text only a fraction of a pixel wider than the line (common
// with CJK text) is cut off with an ellipsis yet reports no overflow; compare the fractional text width too.
function isLineTruncated(line: Element) {
  if (line.scrollWidth > line.clientWidth) {
    return true
  }
  const range = document.createRange()
  if (typeof range.getBoundingClientRect !== 'function') {
    return false
  }
  range.selectNodeContents(line)
  return range.getBoundingClientRect().width > line.getBoundingClientRect().width
}

// The block keeps one fixed width in both states so expanding never reflows the table
// column. The toggle only appears when something is actually hidden: lines beyond the
// collapsed limit, or a line cut off by the width.
export function ReviewMessages({ value, issues, empty = '—' }: ReviewMessagesProps) {
  const { t, i18n } = useTranslation()
  const [expanded, setExpanded] = useState(false)
  const [lineTruncated, setLineTruncated] = useState(false)
  const listRef = useRef<HTMLDivElement | null>(null)
  const lines = issues && issues.length > 0
    ? issues.map(reviewIssueLine)
    : (value ?? '')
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
      setLineTruncated(Array.from(list?.children ?? []).some(isLineTruncated))
    }
    measure()
    if (typeof ResizeObserver === 'undefined') {
      return
    }
    const observer = new ResizeObserver(measure)
    observer.observe(list)
    return () => observer.disconnect()
  }, [expanded, value, issues, i18n.language])

  if (lines.length === 0) {
    return <span>{empty}</span>
  }

  const canToggle = expanded || hasHiddenLines || lineTruncated
  const hiddenLines = lines.length - COLLAPSED_LINE_LIMIT
  return (
    // The control sits beside the first line instead of on a line of its own, which made every row taller.
    <div className="flex w-[400px] max-w-full min-w-0 items-start gap-1">
      <div ref={listRef} className={`min-w-0 flex-1 text-[13px] leading-6 ${expanded ? 'max-h-80 overflow-auto' : ''}`}>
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
          className="inline-flex h-6 shrink-0 items-center gap-0.5 rounded px-0.5 text-[11px] font-medium text-muted transition hover:text-ink focus:outline-none focus:ring-2 focus:ring-primary/20"
          aria-expanded={expanded}
          aria-label={t(expanded ? 'reviewMessages.collapseAria' : 'reviewMessages.expandAria')}
        >
          {/* How many lines are not shown, when whole lines are hidden and not just a cut-off one. */}
          {!expanded && hasHiddenLines ? <span>+{hiddenLines}</span> : null}
          <ChevronDown className={`h-3.5 w-3.5 transition-transform ${expanded ? 'rotate-180' : ''}`} />
        </button>
      ) : null}
    </div>
  )
}
