import { useTranslation } from 'react-i18next'

type LoadingBlockProps = {
  message?: string
  className?: string
}

export function LoadingBlock({ message, className }: LoadingBlockProps) {
  const { t } = useTranslation()
  return (
    <div className={`flex items-center justify-center rounded-card border border-border bg-panel ${className ?? 'min-h-[240px]'}`}>
      <p className="text-sm font-semibold text-muted">{message ?? t('common.loading')}</p>
    </div>
  )
}
