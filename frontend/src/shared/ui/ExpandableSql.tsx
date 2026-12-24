import { useState } from 'react'
import { ChevronDown } from 'lucide-react'
import { useTranslation } from 'react-i18next'

type ExpandableSqlProps = {
  value: string
  label?: string
  expanded?: boolean
  onExpandedChange?: (expanded: boolean) => void
  showToggle?: boolean
  expandedMaxHeight?: boolean
  hideWhenCollapsed?: boolean
}

export function isExpandableSql(value: string) {
  return value.length > 120 || value.includes('\n')
}

export function ExpandableSql({ value, label = 'SQL', expanded: controlledExpanded, onExpandedChange, showToggle = true, expandedMaxHeight = true, hideWhenCollapsed = false }: ExpandableSqlProps) {
  const { t } = useTranslation()
  const [uncontrolledExpanded, setUncontrolledExpanded] = useState(false)
  const expanded = controlledExpanded ?? uncontrolledExpanded
  const shouldCollapse = hideWhenCollapsed || value.length > 120 || value.includes('\n')
  const toggleExpanded = () => {
    const next = !expanded
    if (onExpandedChange) {
      onExpandedChange(next)
      return
    }
    setUncontrolledExpanded(next)
  }

  return (
    <div className="w-full min-w-0 max-w-full">
      {!hideWhenCollapsed || expanded ? <pre translate="no" className={`m-0 block w-full min-w-0 max-w-full font-mono text-[12px] leading-6 text-ink ${
        shouldCollapse && !expanded
          ? 'truncate whitespace-nowrap'
          : `${expandedMaxHeight ? 'max-h-80 overflow-auto' : 'overflow-visible'} whitespace-pre-wrap break-all`
      }`}>
        {value}
      </pre> : null}
      {shouldCollapse && showToggle ? (
        <button
          type="button"
          onClick={toggleExpanded}
          className={`${hideWhenCollapsed && !expanded ? '' : 'mt-2'} inline-flex items-center gap-1 text-[11px] font-semibold text-primary`}
          aria-expanded={expanded}
          aria-label={`${expanded ? 'Collapse' : hideWhenCollapsed ? 'Show' : 'Show full'} ${label}`}
        >
          {expanded ? t('common.collapseSql') : hideWhenCollapsed ? t('common.showSql') : t('common.showFullSql')}
          <ChevronDown className={`h-3.5 w-3.5 transition-transform ${expanded ? 'rotate-180' : ''}`} />
        </button>
      ) : null}
    </div>
  )
}
