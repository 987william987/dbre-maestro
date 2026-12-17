import { useTranslation } from 'react-i18next'

type LoadingBlockProps = {
  message?: string
  className?: string
}

const SKELETON_BAR_WIDTHS = ['38%', '100%', '94%', '97%', '72%']

// Placeholder shown while content loads: grey bars shaped like the rows that
// are about to appear. The message stays in the DOM for screen readers.
export function LoadingBlock({ message, className }: LoadingBlockProps) {
  const { t } = useTranslation()
  return (
    <div role="status" className={`relative flex flex-col gap-3 overflow-hidden rounded-card border border-border bg-panel px-4 py-5 ${className ?? 'min-h-[240px]'}`}>
      <span className="sr-only">{message ?? t('common.loading')}</span>
      {SKELETON_BAR_WIDTHS.map((width) => (
        <span key={width} aria-hidden="true" className="h-3 shrink-0 animate-pulse rounded bg-panel-soft motion-reduce:animate-none" style={{ width }} />
      ))}
    </div>
  )
}
