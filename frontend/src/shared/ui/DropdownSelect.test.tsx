import { fireEvent, render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { DropdownSelect } from './DropdownSelect'

describe('DropdownSelect', () => {
  // Tables wrap rows in overflow containers; a portal menu must escape them and still behave like the inline menu.
  it('menuPortal renders the menu outside the clipping container and still selects options', () => {
    const onChange = vi.fn()
    render(
      <div data-testid="clip" style={{ overflow: 'auto' }}>
        <DropdownSelect
          ariaLabel="Mode"
          value="native"
          onChange={onChange}
          options={[{ value: 'native', label: 'Native' }, { value: 'gh-ost', label: 'gh-ost' }, { value: 'pt-osc', label: 'pt-osc', disabled: true }]}
          menuPortal
        />
      </div>,
    )

    fireEvent.click(screen.getByRole('button', { name: 'Mode' }))
    const listbox = screen.getByRole('listbox')
    expect(screen.getByTestId('clip')).not.toContainElement(listbox)
    expect(screen.getByRole('option', { name: 'pt-osc' })).toBeDisabled()

    fireEvent.mouseDown(screen.getByRole('option', { name: 'gh-ost' }))
    fireEvent.click(screen.getByRole('option', { name: 'gh-ost' }))
    expect(onChange).toHaveBeenCalledWith('gh-ost')
    expect(screen.queryByRole('listbox')).not.toBeInTheDocument()
  })

  // Menus, panels and dialogs used to pop in with no transition, which is most of why the interface felt
  // abrupt next to its reference design. Each has an entrance animation now; the class is what carries it.
  it('opens its menu with the shared entrance animation', () => {
    render(<DropdownSelect ariaLabel="Mode" value="native" onChange={vi.fn()} options={[{ value: 'native', label: 'Native' }]} />)
    fireEvent.click(screen.getByRole('button', { name: 'Mode' }))
    expect(screen.getByRole('listbox').parentElement?.className).toMatch(/\bmotion-pop\b/)
  })

  // Connection pickers show the engine as a group heading with a count (not as a suffix on every name), and
  // a heading folds its group. A list too long to scan opens as headings only, with the selected option's
  // group open; a search unfolds whatever it matches. Nothing is ever dropped from the list.
  describe('grouped options', () => {
    const engines = (perGroup: number) => ['MySQL', 'PgSQL', 'Redis'].map((engine, e) => ({
      label: engine,
      options: Array.from({ length: perGroup }, (_, i) => ({ value: String(e * 1000 + i), label: `${engine.toLowerCase()}-${String(i).padStart(3, '0')}` })),
    }))

    it('shows each group under a heading with its count, and folds it on request', () => {
      render(<DropdownSelect ariaLabel="Connection" value="" onChange={vi.fn()} options={engines(3)} />)
      fireEvent.click(screen.getByRole('button', { name: 'Connection' }))

      const mysql = screen.getByRole('button', { name: /MySQL\s*3/ })
      expect(mysql).toHaveAttribute('aria-expanded', 'true')
      expect(screen.getAllByRole('option')).toHaveLength(9)

      fireEvent.click(mysql)
      expect(mysql).toHaveAttribute('aria-expanded', 'false')
      expect(screen.queryByRole('option', { name: 'mysql-000' })).not.toBeInTheDocument()
      expect(screen.getAllByRole('option')).toHaveLength(6)
    })

    it('opens a long list folded except for the selected option, and a search unfolds its matches', () => {
      const onChange = vi.fn()
      render(<DropdownSelect ariaLabel="Connection" value="1005" onChange={onChange} options={engines(40)} />)
      fireEvent.click(screen.getByRole('button', { name: 'Connection' }))

      expect(screen.getByRole('button', { name: /MySQL\s*40/ })).toHaveAttribute('aria-expanded', 'false')
      expect(screen.getByRole('button', { name: /PgSQL\s*40/ })).toHaveAttribute('aria-expanded', 'true')
      expect(screen.getByRole('option', { name: 'pgsql-005' })).toHaveAttribute('aria-selected', 'true')
      expect(screen.getAllByRole('option')).toHaveLength(40)

      fireEvent.change(screen.getByRole('textbox'), { target: { value: 'redis-03' } })
      expect(screen.getAllByRole('option').map((option) => option.textContent)).toEqual(Array.from({ length: 10 }, (_, i) => `redis-03${i}`))
      fireEvent.mouseDown(screen.getByRole('option', { name: 'redis-031' }))
      fireEvent.click(screen.getByRole('option', { name: 'redis-031' }))
      expect(onChange).toHaveBeenCalledWith('2031')
    })
  })
})
