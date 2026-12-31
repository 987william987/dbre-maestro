import type { HTMLAttributes, TableHTMLAttributes, TdHTMLAttributes, ThHTMLAttributes } from 'react'
import { ArrowDown, ArrowUp } from 'lucide-react'
import { cn } from '@/lib/utils'

export type DataTableSortDirection = 'asc' | 'desc'

/**
 * For the scroll wrapper of a table that sits directly in a card: the card is the frame, so the table has no
 * border or padding of its own and its first and last columns line up with the card's title (px-4). A
 * bordered, rounded table inside a padded card draws a box within a box.
 */
export const CARD_TABLE_CLASS = 'overflow-x-auto [&_td:first-child]:pl-4 [&_td:last-child]:pr-4 [&_th:first-child]:pl-4 [&_th:last-child]:pr-4'

export function DataTableSurface({ className, ...props }: HTMLAttributes<HTMLElement>) {
  return (
    <section
      className={cn('overflow-hidden rounded-xl border border-border bg-panel shadow-soft', className)}
      {...props}
    />
  )
}

export function DataTableContent({ className, ...props }: HTMLAttributes<HTMLDivElement>) {
  return <div className={cn('grid gap-3 px-3 pb-3', className)} {...props} />
}

export function DataTableScroll({ className, ...props }: HTMLAttributes<HTMLDivElement>) {
  return <div className={cn('overflow-x-auto', className)} {...props} />
}

export function DataTable({ className, ...props }: TableHTMLAttributes<HTMLTableElement>) {
  return <table translate="no" className={cn('min-w-full border-collapse', className)} {...props} />
}

export function DataTableHead({ className, ...props }: HTMLAttributes<HTMLTableSectionElement>) {
  return (
    <thead
      // An opaque background, so a sticky head covers the rows scrolling under it. `bg-editor-toolbar`, used
      // here before, is not a colour Tailwind knows, so heads had no background at all and a sticky one
      // showed the rows through its text.
      className={cn('bg-panel text-left text-[12px] font-medium text-muted', className)}
      {...props}
    />
  )
}

export function DataTableHeaderCell({ className, ...props }: ThHTMLAttributes<HTMLTableCellElement>) {
  return <th className={cn('whitespace-nowrap align-middle px-3 py-3 leading-4', className)} {...props} />
}

export function SortableDataTableHeaderCell<TSortKey extends string>({
  label,
  sortKey,
  sortState,
  onSort,
  className,
}: {
  label: string
  sortKey: TSortKey
  sortState: { key: TSortKey; direction: DataTableSortDirection }
  onSort: (key: TSortKey) => void
  className?: string
}) {
  const active = sortState.key === sortKey
  return (
    <DataTableHeaderCell className={className}>
      <button
        type="button"
        aria-label={active ? `${label} ${sortState.direction.toUpperCase()}` : label}
        onClick={() => onSort(sortKey)}
        // Same type as a column that cannot be sorted: only the arrow and the darker colour mark the sort.
        // Upper-casing with wide tracking here made sortable columns look like a different kind of heading
        // and wider than their content.
        className={cn('inline-flex items-center gap-1 text-left transition hover:text-ink', active && 'text-ink')}
      >
        {label}
        {active ? sortState.direction === 'desc' ? <ArrowDown className="h-3 w-3" aria-hidden="true" /> : <ArrowUp className="h-3 w-3" aria-hidden="true" /> : null}
      </button>
    </DataTableHeaderCell>
  )
}

export function DataTableBody({ className, ...props }: HTMLAttributes<HTMLTableSectionElement>) {
  return <tbody className={className} {...props} />
}

export function DataTableRow({ className, ...props }: HTMLAttributes<HTMLTableRowElement>) {
  return (
    <tr
      className={cn('border-t border-border text-[12px] font-normal text-ink hover:bg-panel-soft/70', className)}
      {...props}
    />
  )
}

export function DataTableCell({ className, ...props }: TdHTMLAttributes<HTMLTableCellElement>) {
  return <td className={cn('px-3 py-2 align-middle', className)} {...props} />
}
