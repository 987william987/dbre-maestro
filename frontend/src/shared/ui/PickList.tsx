import { useMemo, useState } from 'react'
import { Lock } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { SearchInput } from '@/shared/ui/SearchInput'

export type PickListGroup = { label: string; items: Array<{ id: string; label: string }> }

/**
 * A checklist for picking many of many (auth groups, connections, members), built to stay usable with a
 * thousand entries: a search box, a "selected only" switch, and a list of fixed height that scrolls inside the
 * panel instead of stretching it.
 *
 * Like PermissionMatrix, an entry that comes from elsewhere (`inherited`) is shown ticked and locked with its
 * source, `allFrom` names a source that covers every entry, and `locked` holds entries this viewer may not
 * change, with the reason.
 */
export function PickList({
  label,
  groups,
  selected,
  inherited = {},
  locked = {},
  allFrom,
  disabled = false,
  mono = false,
  searchPlaceholder,
  onToggle,
  onToggleMany,
}: {
  /** What is being picked, e.g. "DB connections": names the list and its search box for assistive technology. */
  label: string
  groups: PickListGroup[]
  selected: string[]
  inherited?: Record<string, string[]>
  locked?: Record<string, string>
  allFrom?: string
  disabled?: boolean
  mono?: boolean
  searchPlaceholder: string
  onToggle: (id: string, checked: boolean) => void
  /**
   * When given, the list offers "select all shown" and "clear shown", which act on what the search and the
   * "selected only" switch currently leave in view. With a thousand entries nobody ticks them one by one:
   * search for a prefix, then take the lot.
   */
  onToggleMany?: (ids: string[], checked: boolean) => void
}) {
  const { t } = useTranslation()
  const [search, setSearch] = useState('')
  const [selectedOnly, setSelectedOnly] = useState(false)
  const direct = useMemo(() => new Set(selected), [selected])
  // What was already chosen when the list opened is listed first, so it is in view without searching through
  // hundreds of entries. The order is fixed at that moment: ticking a box must not make rows jump.
  const [openedWith] = useState(() => new Set([...selected, ...Object.keys(inherited)]))
  const total = useMemo(() => groups.reduce((sum, group) => sum + group.items.length, 0), [groups])
  const inheritedCount = useMemo(() => Object.keys(inherited).filter((id) => !direct.has(id)).length, [direct, inherited])
  const visible = useMemo(() => {
    const keyword = search.trim().toLowerCase()
    return groups
      .map((group) => ({
        label: group.label,
        items: group.items
          .filter((item) => {
            if (keyword && !item.label.toLowerCase().includes(keyword)) return false
            return !selectedOnly || Boolean(allFrom) || direct.has(item.id) || Boolean(inherited[item.id])
          })
          .sort((left, right) => Number(openedWith.has(right.id)) - Number(openedWith.has(left.id))),
      }))
      .filter((group) => group.items.length > 0)
  }, [allFrom, direct, groups, inherited, openedWith, search, selectedOnly])
  const visibleCount = visible.reduce((sum, group) => sum + group.items.length, 0)
  // What a bulk action may change: shown entries that are neither locked nor held by another source.
  const changeable = useMemo(
    () => (allFrom ? [] : visible.flatMap((group) => group.items).filter((item) => !locked[item.id] && !(inherited[item.id] && !direct.has(item.id))).map((item) => item.id)),
    [allFrom, direct, inherited, locked, visible],
  )
  const changeableSelected = changeable.filter((id) => direct.has(id)).length
  const labelled = groups.some((group) => group.label !== '')

  return (
    <div className="grid gap-2">
      <div className="flex flex-wrap items-center gap-2">
        <SearchInput aria-label={t('usersPage.pick.search', { name: label })} wrapperClassName="h-8 min-w-[200px] flex-1" value={search} onChange={(event) => setSearch(event.target.value)} placeholder={searchPlaceholder} />
        <label className="inline-flex shrink-0 cursor-pointer items-center gap-1.5 whitespace-nowrap text-[12px] text-ink">
          <input type="checkbox" className="h-3.5 w-3.5 accent-[rgb(var(--accent))]" checked={selectedOnly} onChange={(event) => setSelectedOnly(event.target.checked)} />
          {t('usersPage.pick.selectedOnly')}
        </label>
        <p className="shrink-0 whitespace-nowrap text-[12px] text-muted" aria-live="polite">
          {allFrom
            ? t('usersPage.pick.allFrom', { source: allFrom })
            : inheritedCount > 0
              ? t('usersPage.pick.summaryWithInherited', { direct: direct.size, inherited: inheritedCount, total })
              : t('usersPage.pick.summary', { direct: direct.size, total })}
        </p>
      </div>
      {onToggleMany && changeable.length > 0 ? (
        <div className="flex flex-wrap items-center gap-2">
          <button
            type="button"
            disabled={disabled || changeableSelected === changeable.length}
            onClick={() => onToggleMany(changeable.filter((id) => !direct.has(id)), true)}
            className="inline-flex h-7 items-center rounded-md border border-border bg-panel px-2 text-[12px] font-medium text-ink hover:bg-panel-soft disabled:cursor-not-allowed disabled:opacity-50"
          >
            {t('usersPage.pick.selectShown', { count: changeable.length })}
          </button>
          <button
            type="button"
            disabled={disabled || changeableSelected === 0}
            onClick={() => onToggleMany(changeable.filter((id) => direct.has(id)), false)}
            className="inline-flex h-7 items-center rounded-md border border-border bg-panel px-2 text-[12px] font-medium text-ink hover:bg-panel-soft disabled:cursor-not-allowed disabled:opacity-50"
          >
            {t('usersPage.pick.clearShown', { count: changeableSelected })}
          </button>
        </div>
      ) : null}
      {visibleCount === 0 ? (
        <p className="rounded-lg border border-dashed border-border bg-panel-soft px-3 py-4 text-center text-[12px] text-muted">
          {selectedOnly && !search.trim() ? t('usersPage.pick.noneSelected') : t('usersPage.pick.noMatch')}
        </p>
      ) : (
        <div role="group" aria-label={label} className="max-h-[300px] overflow-y-auto rounded-lg border border-border">
          {visible.map((group, index) => (
            <div key={group.label} className={`${labelled ? 'grid grid-cols-[120px_minmax(0,1fr)] items-start gap-3' : ''} px-3 py-2 ${index % 2 === 1 ? 'bg-panel-soft/60' : 'bg-panel'}`}>
              {labelled ? <p className="sticky top-2 pt-0.5 text-[12px] font-medium text-ink">{group.label} <span className="font-normal text-faint">{group.items.length}</span></p> : null}
              <div className={`grid grid-cols-1 gap-x-4 gap-y-1.5 ${labelled ? 'sm:grid-cols-2' : 'sm:grid-cols-3'}`}>
                {group.items.map((item) => {
                  const sources = inherited[item.id]
                  const isDirect = direct.has(item.id)
                  const fromElsewhere = Boolean(allFrom) || (Boolean(sources) && !isDirect)
                  const lockReason = locked[item.id]
                  const frozen = fromElsewhere || Boolean(lockReason)
                  const title = allFrom
                    ? t('usersPage.pick.allFrom', { source: allFrom })
                    : fromElsewhere
                      ? t('usersPage.matrix.inheritedFrom', { groups: sources.join(', ') })
                      : lockReason ?? item.label
                  return (
                    <label key={item.id} title={title} className={`flex min-w-0 items-center gap-1.5 text-[12px] ${frozen ? 'text-muted' : 'text-ink'} ${disabled || frozen ? '' : 'cursor-pointer'}`}>
                      <input
                        type="checkbox"
                        aria-label={item.label}
                        className="h-3.5 w-3.5 shrink-0 accent-[rgb(var(--accent))]"
                        checked={fromElsewhere || isDirect}
                        disabled={disabled || frozen}
                        onChange={(event) => onToggle(item.id, event.target.checked)}
                      />
                      <span className={`truncate ${mono ? 'font-mono' : ''}`}>{item.label}</span>
                      {frozen ? <Lock className="h-3 w-3 shrink-0 text-faint" aria-hidden="true" /> : null}
                    </label>
                  )
                })}
              </div>
            </div>
          ))}
        </div>
      )}
    </div>
  )
}
