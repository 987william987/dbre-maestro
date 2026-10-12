import '@testing-library/jest-dom/vitest'
import { beforeEach } from 'vitest'
import { DEFAULT_LOCALE, i18n } from '@/shared/i18n/i18n'

beforeEach(async () => {
  await i18n.changeLanguage(DEFAULT_LOCALE)
})
