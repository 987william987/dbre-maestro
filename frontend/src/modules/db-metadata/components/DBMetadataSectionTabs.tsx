import { useTranslation } from 'react-i18next'
import { PageTabs } from '@/shared/ui/PageTabs'

const ITEMS = [
  { to: '/db-metadata/inventory', labelKey: 'navigation.inventory' },
  { to: '/db-metadata/objects', labelKey: 'navigation.objects' },
  { to: '/db-metadata/partitions', labelKey: 'navigation.partitions' },
]

export function DBMetadataSectionTabs() {
  const { t } = useTranslation()
  return (
    <PageTabs items={ITEMS.map((item) => ({ key: item.to, label: t(item.labelKey), to: item.to }))} />
  )
}
