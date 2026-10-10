import { createContext, useContext, useEffect, useMemo, useState, type ReactNode } from 'react'
import { I18nextProvider } from 'react-i18next'
import { i18n, LANGUAGE_STORAGE_KEY, normalizeLocale, storedLocale, type AppLocale } from '@/shared/i18n/i18n'

type LanguageContextValue = {
  locale: AppLocale
  setLocale: (locale: AppLocale) => void
}

const LanguageContext = createContext<LanguageContextValue | null>(null)

export function LanguageProvider({ children }: { children: ReactNode }) {
  const [locale, setLocaleState] = useState<AppLocale>(storedLocale)

  useEffect(() => {
    document.documentElement.lang = locale
    if (normalizeLocale(i18n.resolvedLanguage ?? i18n.language) !== locale) {
      void i18n.changeLanguage(locale)
    }
  }, [locale])

  const value = useMemo<LanguageContextValue>(() => ({
    locale,
    setLocale(nextLocale) {
      setLocaleState(nextLocale)
      try {
        window.localStorage.setItem(LANGUAGE_STORAGE_KEY, nextLocale)
      } catch {
        // The selected language remains active for this session when storage is unavailable.
      }
    },
  }), [locale])

  return (
    <I18nextProvider i18n={i18n}>
      <LanguageContext.Provider value={value}>{children}</LanguageContext.Provider>
    </I18nextProvider>
  )
}

export function useLanguage() {
  const context = useContext(LanguageContext)
  if (!context) {
    throw new Error('useLanguage must be used within LanguageProvider')
  }
  return context
}
