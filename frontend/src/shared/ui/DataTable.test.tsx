import { fireEvent, render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { DataTable, DataTableHead, DataTableHeaderCell, SortableDataTableHeaderCell } from '@/shared/ui/DataTable'

describe('SortableDataTableHeaderCell', () => {
  // Sortable and plain columns sit in the same header row. A sortable one used to be upper-cased with wide
  // letter spacing, so one table showed "ROWS" next to "Table" and the sortable columns grew wider than
  // their content. The heading is the same type either way; the arrow is what marks the sort.
  it('writes a sortable heading like any other heading, and marks the sort with an arrow only', () => {
    const onSort = vi.fn()
    render(
      <DataTable>
        <DataTableHead>
          <tr>
            <DataTableHeaderCell>Table</DataTableHeaderCell>
            <SortableDataTableHeaderCell label="Instant versions" sortKey="versions" sortState={{ key: 'rows', direction: 'desc' }} onSort={onSort} />
            <SortableDataTableHeaderCell label="Rows" sortKey="rows" sortState={{ key: 'rows', direction: 'desc' }} onSort={onSort} />
          </tr>
        </DataTableHead>
      </DataTable>,
    )
    const idle = screen.getByRole('button', { name: 'Instant versions' })
    const active = screen.getByRole('button', { name: 'Rows DESC' })
    for (const button of [idle, active]) {
      expect(button).toHaveTextContent(/^(Instant versions|Rows)$/)
      expect(button.className).not.toMatch(/uppercase|tracking-/)
    }
    expect(idle.querySelector('svg')).toBeNull()
    expect(active.querySelector('svg')).not.toBeNull()

    fireEvent.click(idle)
    expect(onSort).toHaveBeenCalledWith('versions')
  })
})

// Column headings are text people read to understand a table. They were 11px in the faintest gray (2.6:1 on
// white, 3.7:1 in dark), the least readable text on almost every page. They use the muted colour now, which
// passes 4.5:1 on the table head's gray surface in both modes, and an idle sortable heading inherits it.
describe('DataTableHead', () => {
  it('writes headings in the readable muted colour, never the faint one', () => {
    const { container } = render(
      <DataTable>
        <DataTableHead>
          <tr>
            <DataTableHeaderCell>Table</DataTableHeaderCell>
            <SortableDataTableHeaderCell label="Rows" sortKey="rows" sortState={{ key: 'size', direction: 'desc' }} onSort={vi.fn()} />
          </tr>
        </DataTableHead>
      </DataTable>,
    )
    const head = container.querySelector('thead') as HTMLElement
    expect(head.className).toMatch(/text-muted/)
    expect(head.className).toMatch(/text-\[12px\]/)
    expect(head.className).not.toMatch(/text-faint|text-\[1[01]px\]/)
    expect(screen.getByRole('button', { name: 'Rows' }).className).not.toMatch(/text-faint/)
  })
})
