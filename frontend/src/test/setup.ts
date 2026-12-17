import '@testing-library/jest-dom/vitest'
import { beforeEach } from 'vitest'
import { DEFAULT_LOCALE, i18n } from '@/shared/i18n/i18n'
import { clearPageCache } from '@/shared/lib/pageCache'

beforeEach(async () => {
  // Remembered page data must not leak from one test into the next.
  clearPageCache()
  await i18n.changeLanguage(DEFAULT_LOCALE)
})
