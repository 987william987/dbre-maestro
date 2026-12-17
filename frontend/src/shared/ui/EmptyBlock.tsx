import type { ReactNode } from 'react'
import { cn } from '@/lib/utils'

type EmptyBlockProps = {
  children: ReactNode
  /** `table`: fills in for an empty table. `compact`: inside a small card. */
  size?: 'table' | 'compact'
  className?: string
}

// The one "nothing here" look: a dashed box with a line of muted text. The
// tickets list keeps its own illustrated empty state.
export function EmptyBlock({ children, size = 'table', className }: EmptyBlockProps) {
  return (
    <div
      className={cn(
        'flex items-center justify-center rounded-lg border border-dashed border-border bg-panel-soft text-center text-muted',
        size === 'table' ? 'm-4 min-h-[240px] p-6 text-sm' : 'p-5 text-[12px]',
        className,
      )}
    >
      {children}
    </div>
  )
}
