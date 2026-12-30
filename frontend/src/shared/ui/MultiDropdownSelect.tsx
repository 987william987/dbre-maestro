import { useEffect, useRef, useState } from 'react'
import { Check, ChevronDown } from 'lucide-react'
import { cn } from '@/lib/utils'

/**
 * A dropdown that picks several options, drawn like DropdownSelect so the two sit side by side in a filter
 * row. The menu stays open while options are ticked. The trigger shows the placeholder for none, the label
 * for one, and `summary(count)` for more.
 */
export function MultiDropdownSelect({
  values,
  onChange,
  options,
  ariaLabel,
  placeholder,
  summary,
  className,
}: {
  values: string[]
  onChange: (values: string[]) => void
  options: ReadonlyArray<{ value: string; label: string }>
  ariaLabel: string
  /** Shown when nothing is picked, e.g. "All Status". */
  placeholder: string
  /** The trigger text when more than one option is picked, e.g. "3 statuses". */
  summary: (count: number) => string
  className?: string
}) {
  const [open, setOpen] = useState(false)
  const containerRef = useRef<HTMLDivElement | null>(null)

  useEffect(() => {
    function closeOnOutsideClick(event: MouseEvent) {
      if (!containerRef.current?.contains(event.target as Node)) setOpen(false)
    }
    function closeOnEscape(event: KeyboardEvent) {
      if (event.key === 'Escape') setOpen(false)
    }
    document.addEventListener('mousedown', closeOnOutsideClick)
    document.addEventListener('keydown', closeOnEscape)
    return () => {
      document.removeEventListener('mousedown', closeOnOutsideClick)
      document.removeEventListener('keydown', closeOnEscape)
    }
  }, [])

  const picked = options.filter((option) => values.includes(option.value))
  const label = picked.length === 0 ? placeholder : picked.length === 1 ? picked[0].label : summary(picked.length)
  // Options keep the order they are listed in, whatever order they were ticked in.
  const toggle = (value: string) => onChange(options.map((option) => option.value).filter((item) => (item === value ? !values.includes(value) : values.includes(item))))

  return (
    <div ref={containerRef} className={cn('relative min-w-0 max-w-full', className)}>
      <button
        type="button"
        aria-label={ariaLabel}
        aria-haspopup="listbox"
        aria-expanded={open}
        onClick={() => setOpen((current) => !current)}
        className={cn(
          'flex h-9 w-full min-w-0 max-w-full items-center justify-between overflow-hidden rounded-lg border border-border bg-panel px-3 text-left text-[12px] font-medium transition',
          open ? 'border-border-strong' : 'hover:border-border-strong',
        )}
      >
        <span title={picked.map((option) => option.label).join(', ') || undefined} className={cn('min-w-0 flex-1 truncate pr-3', picked.length === 0 ? 'text-muted' : 'text-ink')}>{label}</span>
        <ChevronDown className={cn('h-4 w-4 shrink-0 text-faint transition-transform', open && 'rotate-180')} />
      </button>
      {open ? (
        <div className="motion-pop absolute left-0 top-[calc(100%+8px)] z-30 w-full min-w-[200px] overflow-hidden rounded-xl border border-border bg-panel p-2 shadow-card">
          <div role="listbox" aria-label={ariaLabel} aria-multiselectable="true" className="grid max-h-[360px] gap-0.5 overflow-y-auto">
            {values.length > 0 ? (
              <button type="button" onClick={() => onChange([])} className="rounded-lg px-3 py-1.5 text-left text-[12px] font-medium text-muted transition hover:bg-panel-soft/70 hover:text-ink">
                {placeholder}
              </button>
            ) : null}
            {options.map((option) => {
              const selected = values.includes(option.value)
              return (
                <button
                  key={option.value}
                  type="button"
                  role="option"
                  aria-selected={selected}
                  onClick={() => toggle(option.value)}
                  className={cn('flex items-center justify-between rounded-lg px-3 py-1.5 text-left text-[12px] font-medium text-ink transition', selected ? 'bg-panel-soft' : 'hover:bg-panel-soft/70')}
                >
                  <span className="break-words pr-3">{option.label}</span>
                  {selected ? <Check className="h-4 w-4 shrink-0" /> : null}
                </button>
              )
            })}
          </div>
        </div>
      ) : null}
    </div>
  )
}
