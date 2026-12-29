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
})
