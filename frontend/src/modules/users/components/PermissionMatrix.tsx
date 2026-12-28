import { Lock } from 'lucide-react'
import { useTranslation } from 'react-i18next'

export type PermissionMatrixRow = { module: string; items: Array<{ key: string; action: string }> }

/**
 * Every permission on one screen: a row per feature, a checkbox per action.
 *
 * A permission that comes from an auth group is shown ticked and locked, with the groups that grant it, so the
 * same table answers "what can this account do" and "which of it is granted here". `allFrom` names a source
 * that grants everything (an all-permissions group, a protected account): then the whole table is locked.
 */
export function PermissionMatrix({
  rows,
  selected,
  inherited = {},
  allFrom,
  disabled = false,
  onToggle,
}: {
  rows: PermissionMatrixRow[]
  selected: string[]
  inherited?: Record<string, string[]>
  allFrom?: string
  disabled?: boolean
  onToggle: (key: string, checked: boolean) => void
}) {
  const { t } = useTranslation()
  const direct = new Set(selected)
  const inheritedCount = Object.keys(inherited).filter((key) => !direct.has(key)).length

  return (
    <div className="grid gap-2">
      <p className="text-[12px] text-muted">
        {allFrom
          ? t('usersPage.matrix.allFrom', { source: allFrom })
          : Object.keys(inherited).length > 0
            ? t('usersPage.matrix.summaryWithInherited', { direct: direct.size, inherited: inheritedCount })
            : t('usersPage.matrix.summary', { direct: direct.size })}
      </p>
      <div role="table" aria-label={t('usersPage.matrix.label')} className="overflow-hidden rounded-lg border border-border">
        {rows.map((row, index) => (
          <div key={row.module} role="row" className={`grid grid-cols-[168px_minmax(0,1fr)] items-start gap-3 px-3 py-2 ${index % 2 === 1 ? 'bg-panel-soft/60' : 'bg-panel'}`}>
            <p role="rowheader" className="pt-0.5 text-[12px] font-semibold text-ink">{row.module}</p>
            <div role="cell" className="flex flex-wrap gap-x-4 gap-y-1.5">
              {row.items.map((item) => {
                const sources = inherited[item.key]
                const isDirect = direct.has(item.key)
                // Locked: granted by a group and not also granted here, so there is nothing here to take away.
                const locked = Boolean(allFrom) || (Boolean(sources) && !isDirect)
                const title = allFrom
                  ? t('usersPage.matrix.allFrom', { source: allFrom })
                  : sources
                    ? t('usersPage.matrix.inheritedFrom', { groups: sources.join(', ') })
                    : undefined
                return (
                  <label
                    key={item.key}
                    title={title}
                    className={`inline-flex items-center gap-1.5 whitespace-nowrap text-[12px] ${locked ? 'text-muted' : 'text-ink'} ${disabled || locked ? '' : 'cursor-pointer'}`}
                  >
                    <input
                      type="checkbox"
                      aria-label={`${row.module} · ${item.action}`}
                      className="h-3.5 w-3.5 accent-[rgb(var(--accent))]"
                      checked={locked || isDirect}
                      disabled={disabled || locked}
                      onChange={(event) => onToggle(item.key, event.target.checked)}
                    />
                    {item.action}
                    {locked ? <Lock className="h-3 w-3 text-faint" aria-hidden="true" /> : null}
                  </label>
                )
              })}
            </div>
          </div>
        ))}
      </div>
      {!allFrom && Object.keys(inherited).length > 0 ? (
        <p className="flex items-center gap-1.5 text-[11px] text-muted">
          <Lock className="h-3 w-3 text-faint" aria-hidden="true" />
          {t('usersPage.matrix.legend')}
        </p>
      ) : null}
    </div>
  )
}
