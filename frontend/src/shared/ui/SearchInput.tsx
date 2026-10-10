import type { InputHTMLAttributes } from 'react'
import { Search } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/utils'

export function SearchInput({
  className,
  wrapperClassName,
  iconClassName,
  placeholder,
  'aria-label': ariaLabel,
  ...props
}: InputHTMLAttributes<HTMLInputElement> & {
  wrapperClassName?: string
  iconClassName?: string
}) {
  const { t } = useTranslation()
  return (
    <div className={cn('flex h-9 items-center gap-2 rounded-lg border border-border bg-panel px-3 transition focus-within:border-border-strong', wrapperClassName)}>
      <Search className={cn('h-4 w-4 text-faint', iconClassName)} />
      <input
        aria-label={ariaLabel ?? t('common.search.label')}
        className={cn('h-full w-full bg-transparent text-[13px] text-ink outline-none placeholder:text-muted', className)}
        placeholder={placeholder ?? t('common.search.placeholder')}
        {...props}
      />
    </div>
  )
}
