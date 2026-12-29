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
