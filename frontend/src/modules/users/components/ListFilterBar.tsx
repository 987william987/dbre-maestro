import { X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { DropdownSelect } from '@/shared/ui/DropdownSelect'
import type { DropdownOptionGroup } from '@/shared/ui/DropdownSelect'
import { SearchInput } from '@/shared/ui/SearchInput'

export type ListFilterSelect = {
  key: string
  /** What the filter is about, e.g. "Status": used in its accessible name and in its "any" option. */
  label: string
  options: Array<{ value: string; label: string } | DropdownOptionGroup>
  searchable?: boolean
}

/**
 * The search box and dropdown filters above a Users table, with how many rows match and a way to clear them.
 * Values are strings; an empty string means the filter is not set.
 */
export function ListFilterBar({
  searchLabel,
  searchPlaceholder,
  values,
  selects,
  shown,
  total,
  onChange,
  onClear,
}: {
  searchLabel: string
  searchPlaceholder: string
  values: Record<string, string>
  selects: ListFilterSelect[]
  shown: number
  total: number
  onChange: (key: string, value: string) => void
  onClear: () => void
}) {
  const { t } = useTranslation()
  const active = Object.values(values).some((value) => value.trim() !== '')
  return (
    <section className="flex flex-wrap items-center gap-2" aria-label={t('usersPage.filters.label')}>
      <SearchInput
        aria-label={searchLabel}
        wrapperClassName="min-w-[220px] flex-1"
        value={values.q ?? ''}
        onChange={(event) => onChange('q', event.target.value)}
        placeholder={searchPlaceholder}
      />
      {selects.map((select) => (
        <DropdownSelect
          key={select.key}
          ariaLabel={t('usersPage.filters.filterBy', { name: select.label })}
          className="w-[172px] shrink-0"
          value={values[select.key] ?? ''}
          onChange={(value) => onChange(select.key, value)}
          searchable={select.searchable}
          options={[{ value: '', label: t('usersPage.filters.any', { name: select.label }) }, ...select.options]}
        />
      ))}
      <p className="shrink-0 whitespace-nowrap px-1 text-[12px] text-muted" aria-live="polite">
        {active ? t('usersPage.filters.matching', { shown, total }) : t('usersPage.filters.total', { total })}
      </p>
      {active ? (
        <button
          type="button"
          onClick={onClear}
          className="inline-flex h-9 shrink-0 items-center gap-1.5 whitespace-nowrap rounded-lg border border-border bg-panel px-3 text-[12px] font-medium text-ink transition hover:bg-panel-soft"
        >
          <X className="h-3.5 w-3.5" />
          {t('usersPage.filters.clear')}
        </button>
      ) : null}
    </section>
  )
}
