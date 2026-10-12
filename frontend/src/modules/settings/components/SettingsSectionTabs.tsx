import { useTranslation } from 'react-i18next'
import { PageTabs } from '@/shared/ui/PageTabs'

export const SETTINGS_SECTIONS = [
  { key: 'workflow', labelKey: 'settingsPage.tabs.workflow', to: '/settings/workflow' },
  { key: 'scans', labelKey: 'settingsPage.tabs.scans', to: '/settings/scans' },
  { key: 'query-execution', labelKey: 'settingsPage.tabs.queryExecution', to: '/settings/query-execution' },
  { key: 'integrations', labelKey: 'settingsPage.tabs.integrations', to: '/settings/integrations' },
] as const

export type SettingsSection = (typeof SETTINGS_SECTIONS)[number]['key']

export function SettingsSectionTabs() {
  const { t } = useTranslation()
  return <PageTabs items={SETTINGS_SECTIONS.map((item) => ({ key: item.key, label: t(item.labelKey), to: item.to }))} />
}
