import { fireEvent, render, screen, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { PickList, type PickListGroup } from '@/shared/ui/PickList'

// A thousand connections over three engines: the size this list has to stay usable at.
const engines = ['MySQL', 'PgSQL', 'Redis']
const MANY: PickListGroup[] = engines.map((engine, e) => ({
  label: engine,
  items: Array.from({ length: 334 }, (_, i) => ({ id: String(e * 1000 + i), label: `${engine.toLowerCase()}-${String(i).padStart(4, '0')}` })),
}))

function renderList(props: Partial<Parameters<typeof PickList>[0]> = {}) {
  const onToggle = vi.fn()
  render(<PickList label="DB connections" groups={MANY} selected={[]} searchPlaceholder="Search connection name" onToggle={onToggle} {...props} />)
  return onToggle
}

const boxes = () => within(screen.getByRole('group', { name: 'DB connections' })).getAllByRole('checkbox')

describe('PickList', () => {
  // With a thousand entries nobody scrolls to find one: search has to narrow the list to what was typed.
  it('narrows a thousand entries to the ones that match the search', () => {
    renderList()
    expect(boxes()).toHaveLength(1002)
    fireEvent.change(screen.getByLabelText('Search DB connections'), { target: { value: 'pgsql-033' } })
    expect(boxes().map((box) => box.getAttribute('aria-label'))).toEqual(['pgsql-0330', 'pgsql-0331', 'pgsql-0332', 'pgsql-0333'])
  })

  // The other half of staying usable: seeing what is already chosen without hunting for it.
  it('shows only what is selected or inherited on request, and lists it first otherwise', () => {
    renderList({ selected: ['2100'], inherited: { '1005': ['Developer'] } })
    expect(screen.getByText('1 selected, 1 more from auth groups, of 1002')).toBeInTheDocument()
    // Listed first within its engine, although redis-0100 is far down alphabetically.
    expect(within(screen.getByRole('group', { name: 'DB connections' })).getAllByRole('checkbox').find((box) => box.getAttribute('aria-label')?.startsWith('redis'))).toHaveAccessibleName('redis-0100')

    fireEvent.click(screen.getByRole('checkbox', { name: 'Selected only' }))
    expect(boxes().map((box) => box.getAttribute('aria-label'))).toEqual(['pgsql-0005', 'redis-0100'])
  })

  it('reports a tick with the entry id and keeps inherited and protected entries locked', () => {
    const onToggle = renderList({ selected: ['3'], inherited: { '4': ['Developer'] }, locked: { '5': 'Protected' } })
    fireEvent.click(screen.getByRole('checkbox', { name: 'mysql-0007' }))
    expect(onToggle).toHaveBeenCalledWith('7', true)
    fireEvent.click(screen.getByRole('checkbox', { name: 'mysql-0003' }))
    expect(onToggle).toHaveBeenCalledWith('3', false)

    const inherited = screen.getByRole('checkbox', { name: 'mysql-0004' })
    expect(inherited).toBeChecked()
    expect(inherited).toBeDisabled()
    expect(inherited.closest('label')).toHaveAttribute('title', 'From auth group: Developer')
    const locked = screen.getByRole('checkbox', { name: 'mysql-0005' })
    expect(locked).not.toBeChecked()
    expect(locked).toBeDisabled()
    expect(locked.closest('label')).toHaveAttribute('title', 'Protected')
  })

  it('locks everything when one source already covers every entry', () => {
    renderList({ allFrom: 'Admin' })
    expect(screen.getByText('Admin covers everything; nothing needs to be set here')).toBeInTheDocument()
    expect(boxes().every((box) => (box as HTMLInputElement).checked && (box as HTMLInputElement).disabled)).toBe(true)
  })

  it('says so when nothing matches, and when nothing is selected yet', () => {
    renderList()
    fireEvent.change(screen.getByLabelText('Search DB connections'), { target: { value: 'no-such-name' } })
    expect(screen.getByText('Nothing matches.')).toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('Search DB connections'), { target: { value: '' } })
    fireEvent.click(screen.getByRole('checkbox', { name: 'Selected only' }))
    expect(screen.getByText('Nothing is selected yet.')).toBeInTheDocument()
  })

  // A thousand connections cannot be ticked one at a time. The bulk actions work on what is in view, so a
  // search for a prefix followed by "select all shown" takes exactly that batch, and never a locked entry.
  it('selects and clears everything in view at once, leaving locked entries alone', () => {
    const onToggleMany = vi.fn()
    renderList({ selected: ['1'], locked: { '2': 'Protected' }, onToggleMany })
    fireEvent.change(screen.getByLabelText('Search DB connections'), { target: { value: 'mysql-000' } })

    // mysql-0000 .. mysql-0009 are shown: one is already selected, one is locked.
    fireEvent.click(screen.getByRole('button', { name: 'Select all shown (9)' }))
    expect(onToggleMany).toHaveBeenLastCalledWith(['0', '3', '4', '5', '6', '7', '8', '9'], true)
    fireEvent.click(screen.getByRole('button', { name: 'Clear shown (1)' }))
    expect(onToggleMany).toHaveBeenLastCalledWith(['1'], false)
  })

  it('offers no bulk actions unless the caller handles them', () => {
    renderList()
    expect(screen.queryByRole('button', { name: /Select all shown/ })).not.toBeInTheDocument()
  })
})
