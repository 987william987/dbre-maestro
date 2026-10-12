import i18next from 'i18next'
import { initReactI18next } from 'react-i18next'
import { en } from '@/shared/i18n/resources/en'
import { zhCN } from '@/shared/i18n/resources/zh-CN'
import { zhTW } from '@/shared/i18n/resources/zh-TW'

export const SUPPORTED_LOCALES = ['en', 'zh-TW', 'zh-CN'] as const
export type AppLocale = (typeof SUPPORTED_LOCALES)[number]

export const LANGUAGE_STORAGE_KEY = 'dbre-language'
export const DEFAULT_LOCALE: AppLocale = 'en'

export function normalizeLocale(value: string | null | undefined): AppLocale {
  return SUPPORTED_LOCALES.find((locale) => locale === value) ?? DEFAULT_LOCALE
}

export function storedLocale(): AppLocale {
  try {
    return normalizeLocale(window.localStorage.getItem(LANGUAGE_STORAGE_KEY))
  } catch {
    return DEFAULT_LOCALE
  }
}

export const i18n = i18next.createInstance()

void i18n.use(initReactI18next).init({
  resources: {
    en: { translation: en },
    'zh-TW': { translation: zhTW },
    'zh-CN': { translation: zhCN },
  },
  lng: storedLocale(),
  fallbackLng: DEFAULT_LOCALE,
  supportedLngs: [...SUPPORTED_LOCALES],
  interpolation: { escapeValue: false },
  initAsync: false,
  returnNull: false,
})
