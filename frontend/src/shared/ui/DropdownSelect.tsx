import { useEffect, useLayoutEffect, useMemo, useRef, useState, type CSSProperties } from 'react'
import { createPortal } from 'react-dom'
import { Check, ChevronDown, ChevronRight, Search } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/utils'

export type DropdownOption = {
  value: string
  label: string
  disabled?: boolean
}

export type DropdownOptionGroup = {
  label: string
  options: ReadonlyArray<DropdownOption>
}

type DropdownSelectItem = DropdownOption | DropdownOptionGroup

function isOptionGroup(item: DropdownSelectItem): item is DropdownOptionGroup {
  return 'options' in item
}

function optionMatchesQuery(option: DropdownOption, query: string) {
  const normalizedQuery = query.trim().toLowerCase()
  if (normalizedQuery === '') {
    return true
  }
  return option.label.toLowerCase().includes(normalizedQuery) || option.value.toLowerCase().includes(normalizedQuery)
}

function filterDropdownOptions(options: ReadonlyArray<DropdownSelectItem>, query: string): DropdownSelectItem[] {
  if (query.trim() === '') {
    return [...options]
  }
  return options.flatMap<DropdownSelectItem>((item) => {
    if (!isOptionGroup(item)) {
      return optionMatchesQuery(item, query) ? [item] : []
    }
    const nextOptions = item.options.filter((option) => optionMatchesQuery(option, query))
    return nextOptions.length > 0 ? [{ ...item, options: nextOptions }] : []
  })
}

// More options than this in a grouped list and its groups open folded, except the one holding the selection.
const GROUP_COLLAPSE_THRESHOLD = 30

function countDropdownOptions(options: ReadonlyArray<DropdownSelectItem>) {
  return options.reduce((total, item) => total + (isOptionGroup(item) ? item.options.length : 1), 0)
}

export function DropdownSelect({
  value,
  onChange,
  options,
  disabled = false,
  ariaLabel,
  placeholder,
  align = 'left',
  size = 'md',
  className,
  triggerClassName,
  menuClassName,
  optionClassName,
  searchable,
  menuPortal = false,
}: {
  value: string
  onChange: (value: string) => void
  options: ReadonlyArray<DropdownSelectItem>
  disabled?: boolean
  ariaLabel: string
  placeholder?: string
  align?: 'left' | 'right'
  size?: 'md' | 'sm'
  className?: string
  triggerClassName?: string
  menuClassName?: string
  optionClassName?: string
  searchable?: boolean
  /** Render the menu in document.body so it is not clipped by an overflow container such as a scrollable table. */
  menuPortal?: boolean
}) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const [query, setQuery] = useState('')
  const containerRef = useRef<HTMLDivElement | null>(null)
  const searchInputRef = useRef<HTMLInputElement | null>(null)
  const menuRef = useRef<HTMLDivElement | null>(null)
  const [menuStyle, setMenuStyle] = useState<CSSProperties>()

  const selectedOption = useMemo(
    () => {
      for (const item of options) {
        if (isOptionGroup(item)) {
          const selected = item.options.find((option) => option.value === value)
          if (selected) {
            return selected
          }
        } else if (item.value === value) {
          return item
        }
      }
      return null
    },
    [options, value],
  )
  const displayAsPlaceholder = !selectedOption || selectedOption.value === '' || selectedOption.value === 'all'
  const optionCount = useMemo(() => countDropdownOptions(options), [options])
  const showSearch = searchable ?? optionCount > 8
  const filteredOptions = useMemo(() => filterDropdownOptions(options, query), [options, query])
  // Groups the person folded or unfolded by hand. Otherwise: a long list opens as its headings (with the
  // selected option's group open, so the selection is in view), and a search unfolds everything it matches.
  const [groupToggles, setGroupToggles] = useState<Record<string, boolean>>({})
  const isGroupCollapsed = (group: DropdownOptionGroup) =>
    groupToggles[group.label] ?? (optionCount > GROUP_COLLAPSE_THRESHOLD && query.trim() === '' && !group.options.some((option) => option.value === value))

  useEffect(() => {
    function handlePointerDown(event: MouseEvent) {
      const target = event.target as Node
      if (!containerRef.current?.contains(target) && !menuRef.current?.contains(target)) {
        setOpen(false)
      }
    }

    function handleKeyDown(event: KeyboardEvent) {
      if (event.key === 'Escape') {
        setOpen(false)
      }
    }

    document.addEventListener('mousedown', handlePointerDown)
    document.addEventListener('keydown', handleKeyDown)
    return () => {
      document.removeEventListener('mousedown', handlePointerDown)
      document.removeEventListener('keydown', handleKeyDown)
    }
  }, [])

  // Layout effect positions the portal menu before paint so it never flashes at the viewport origin.
  useLayoutEffect(() => {
    if (!open || !menuPortal) {
      return
    }
    const rect = containerRef.current?.getBoundingClientRect()
    if (rect) {
      setMenuStyle(align === 'right'
        ? { top: rect.bottom + 8, right: window.innerWidth - rect.right, minWidth: rect.width }
        : { top: rect.bottom + 8, left: rect.left, minWidth: rect.width })
    }
    // A fixed-position menu would drift away from its trigger, so close it like a native select does.
    function close(event: Event) {
      if (!menuRef.current?.contains(event.target as Node)) {
        setOpen(false)
      }
    }
    window.addEventListener('scroll', close, true)
    window.addEventListener('resize', close)
    return () => {
      window.removeEventListener('scroll', close, true)
      window.removeEventListener('resize', close)
    }
  }, [open, menuPortal, align])

  useEffect(() => {
    if (!open) {
      setQuery('')
      return
    }
    if (showSearch) {
      window.requestAnimationFrame(() => searchInputRef.current?.focus())
    }
  }, [open, showSearch])

  const menu = (
    <div
      ref={menuRef}
      style={menuPortal ? menuStyle : undefined}
      className={cn(
        'motion-pop overflow-hidden rounded-xl border border-border bg-panel p-2 shadow-card',
        menuPortal ? 'fixed z-50' : cn('absolute top-[calc(100%+8px)] z-30 w-full', align === 'right' ? 'right-0' : 'left-0'),
        menuClassName,
      )}
    >
      {showSearch ? (
        <div className="relative mb-2 flex h-9 items-center rounded-lg border border-border bg-panel-soft transition focus-within:border-border-strong focus-within:bg-panel">
          <Search className="pointer-events-none absolute left-3 h-3.5 w-3.5 text-faint" />
          <input
            ref={searchInputRef}
            value={query}
            onChange={(event) => setQuery(event.target.value)}
            aria-label={t('common.select.searchLabel', { label: ariaLabel })}
            className="h-full w-full rounded-lg border-0 bg-transparent pl-8 pr-3 text-[12px] font-medium text-ink outline-none placeholder:text-muted"
            placeholder={t('common.search.placeholder')}
          />
        </div>
      ) : null}
      <div role="listbox" aria-label={t('common.select.optionsLabel', { label: ariaLabel })} className="grid max-h-[360px] gap-0.5 overflow-y-auto">
        {filteredOptions.length === 0 ? (
          <p className="px-3 py-2 text-[12px] font-medium text-muted">{t('common.search.noResults')}</p>
        ) : null}
        {filteredOptions.map((item) => {
          if (isOptionGroup(item)) {
            return (
              <div key={item.label} className="border-t border-border first:border-t-0">
                <button
                  type="button"
                  aria-expanded={!isGroupCollapsed(item)}
                  onClick={() => setGroupToggles((current) => ({ ...current, [item.label]: !isGroupCollapsed(item) }))}
                  className="flex w-full items-center gap-1.5 rounded-lg px-2 py-1.5 text-left text-[12px] font-medium text-muted hover:bg-panel-soft/70 hover:text-ink"
                >
                  {isGroupCollapsed(item) ? <ChevronRight className="h-3.5 w-3.5 shrink-0" /> : <ChevronDown className="h-3.5 w-3.5 shrink-0" />}
                  <span className="min-w-0 flex-1 truncate">{item.label}</span>
                  <span className="tabular-nums text-faint">{item.options.length}</span>
                </button>
                {isGroupCollapsed(item) ? null : (
                <div className="grid gap-0.5 pb-1.5">
                  {item.options.map((option) => {
                    const selected = option.value === value
                    return (
                      <button
                        key={option.value}
                        type="button"
                        role="option"
                        aria-selected={selected}
                        aria-disabled={option.disabled || undefined}
                        disabled={option.disabled}
                        onClick={() => {
                          onChange(option.value)
                          setOpen(false)
                        }}
                        className={cn(
                          'flex items-center justify-between rounded-lg px-3 py-1.5 text-left text-[12px] font-medium transition',
                          selected ? 'bg-panel-soft text-ink' : 'text-ink hover:bg-panel-soft/70',
                          option.disabled && 'cursor-not-allowed text-muted opacity-60 hover:bg-transparent',
                          optionClassName,
                        )}
                      >
                        <span className="break-words pr-3">{option.label}</span>
                        {selected ? <Check className="h-4 w-4 shrink-0" /> : null}
                      </button>
                    )
                  })}
                </div>
                )}
              </div>
            )
          }
          const option = item
          const selected = option.value === value
          return (
            <button
              key={option.value}
              type="button"
              role="option"
              aria-selected={selected}
              aria-disabled={option.disabled || undefined}
              disabled={option.disabled}
              onClick={() => {
                onChange(option.value)
                setOpen(false)
              }}
              className={cn(
                'flex items-center justify-between rounded-lg px-3 py-1.5 text-left text-[12px] font-medium transition',
                selected ? 'bg-panel-soft text-ink' : 'text-ink hover:bg-panel-soft/70',
                option.disabled && 'cursor-not-allowed text-muted opacity-60 hover:bg-transparent',
                optionClassName,
              )}
            >
              <span className="break-words pr-3">{option.label}</span>
              {selected ? <Check className="h-4 w-4 shrink-0" /> : null}
            </button>
          )
        })}
      </div>
    </div>
  )

  return (
    <div ref={containerRef} className={cn('relative min-w-0 max-w-full', className)}>
      <button
        type="button"
        aria-label={ariaLabel}
        aria-haspopup="listbox"
        aria-expanded={open}
        disabled={disabled}
        onClick={() => setOpen((current) => !current)}
        className={cn(
          'flex min-w-0 w-full max-w-full items-center justify-between overflow-hidden rounded-lg border border-border bg-panel text-left transition disabled:cursor-not-allowed disabled:opacity-60',
          size === 'md'
            ? 'h-9 px-3 text-[12px] font-medium'
            : 'h-9 px-3 text-[12px] font-medium',
          open ? 'border-border-strong' : 'hover:border-border-strong',
          triggerClassName,
        )}
      >
        <span title={selectedOption?.label} className={cn('min-w-0 flex-1 truncate pr-3', displayAsPlaceholder ? 'text-muted' : 'text-ink')}>{selectedOption?.label ?? placeholder ?? t('common.select.placeholder')}</span>
        <ChevronDown className={cn('h-4 w-4 shrink-0 text-faint transition-transform', open && 'rotate-180')} />
      </button>

      {open ? (menuPortal ? createPortal(menu, document.body) : menu) : null}
    </div>
  )
}
