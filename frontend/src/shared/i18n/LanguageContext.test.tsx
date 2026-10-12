import { act, renderHook, waitFor } from '@testing-library/react'
import { useTranslation } from 'react-i18next'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { LanguageProvider, useLanguage } from '@/shared/i18n/LanguageContext'
import { DEFAULT_LOCALE, i18n, LANGUAGE_STORAGE_KEY } from '@/shared/i18n/i18n'
import { en } from '@/shared/i18n/resources/en'
import { zhCN } from '@/shared/i18n/resources/zh-CN'
import { zhTW } from '@/shared/i18n/resources/zh-TW'

function mockLocalStorage() {
  const values = new Map<string, string>()
  const storage = {
    getItem: (key: string) => values.get(key) ?? null,
    setItem: (key: string, value: string) => values.set(key, value),
    removeItem: (key: string) => values.delete(key),
    clear: () => values.clear(),
    key: (index: number) => Array.from(values.keys())[index] ?? null,
    get length() { return values.size },
  } satisfies Storage
  Object.defineProperty(window, 'localStorage', { configurable: true, value: storage })
  return storage
}

function resourceKeys(value: object, prefix = ''): string[] {
  return Object.entries(value).flatMap(([key, item]) => {
    const path = prefix ? `${prefix}.${key}` : key
    return typeof item === 'object' && item !== null ? resourceKeys(item, path) : [path]
  }).sort()
}

describe('LanguageProvider', () => {
  beforeEach(async () => {
    mockLocalStorage()
    document.documentElement.lang = ''
    await i18n.changeLanguage(DEFAULT_LOCALE)
  })

  afterEach(() => {
    Object.defineProperty(window, 'localStorage', { configurable: true, value: undefined })
  })

  it('defaults to English without changing route or reloading the page', () => {
    window.history.replaceState(null, '', '/tickets/new?mode=dml')
    const { result } = renderHook(() => useLanguage(), { wrapper: LanguageProvider })

    expect(result.current.locale).toBe('en')
    expect(document.documentElement).toHaveAttribute('lang', 'en')
    expect(window.location.pathname).toBe('/tickets/new')
    expect(window.location.search).toBe('?mode=dml')
  })

  it('switches bundled resources in place and persists the preference', async () => {
    const { result } = renderHook(() => ({ ...useLanguage(), translation: useTranslation() }), { wrapper: LanguageProvider })

    act(() => result.current.setLocale('zh-TW'))

    expect(result.current.locale).toBe('zh-TW')
    await waitFor(() => expect(result.current.translation.t('language.traditionalChinese')).toBe('繁體中文'))
    expect(window.localStorage.getItem(LANGUAGE_STORAGE_KEY)).toBe('zh-TW')
    expect(document.documentElement).toHaveAttribute('lang', 'zh-TW')
  })

  it('falls back to English when the stored locale is invalid', () => {
    window.localStorage.setItem(LANGUAGE_STORAGE_KEY, 'unknown')
    const { result } = renderHook(() => useLanguage(), { wrapper: LanguageProvider })
    expect(result.current.locale).toBe('en')
  })
})

describe('locale resources', () => {
  it('keeps all locale keys aligned so fallback does not hide missing translations', () => {
    expect(resourceKeys(zhTW)).toEqual(resourceKeys(en))
    expect(resourceKeys(zhCN)).toEqual(resourceKeys(en))
  })
})
