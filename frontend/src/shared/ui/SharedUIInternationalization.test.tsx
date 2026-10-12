import type { ReactNode } from 'react'
import i18next from 'i18next'
import { fireEvent, render, screen } from '@testing-library/react'
import { I18nextProvider } from 'react-i18next'
import { describe, expect, it, vi } from 'vitest'
import { zhTW } from '@/shared/i18n/resources/zh-TW'
import { ConfirmDialog } from '@/shared/ui/ConfirmDialog'
import { DropdownSelect } from '@/shared/ui/DropdownSelect'
import { LoadingBlock } from '@/shared/ui/LoadingBlock'
import { Pagination } from '@/shared/ui/Pagination'
import { SearchInput } from '@/shared/ui/SearchInput'

const testI18n = i18next.createInstance()
void testI18n.init({
  resources: { 'zh-TW': { translation: zhTW } },
  lng: 'zh-TW',
  fallbackLng: 'zh-TW',
  initAsync: false,
  interpolation: { escapeValue: false },
})

function TestProvider({ children }: { children: ReactNode }) {
  return <I18nextProvider i18n={testI18n}>{children}</I18nextProvider>
}

describe('shared UI internationalization', () => {
  it('translates pagination without changing paging behavior', () => {
    const onChange = vi.fn()
    render(
      <TestProvider>
        <Pagination offset={10} pageSize={10} count={10} total={25} onChange={onChange} />
      </TestProvider>,
    )

    expect(screen.getByText('顯示第 11–20 筆，共 25 筆')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '下一頁' }))
    expect(onChange).toHaveBeenCalledWith(20)
  })

  it('translates dialog defaults but preserves caller labels', () => {
    const view = render(
      <TestProvider>
        <ConfirmDialog open title="Raw title" description="Raw description" onCancel={vi.fn()} onConfirm={vi.fn()} />
      </TestProvider>,
    )

    expect(screen.getByRole('button', { name: '取消' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '確認' })).toBeInTheDocument()

    view.rerender(
      <TestProvider>
        <ConfirmDialog open title="Raw title" description="Raw description" confirmLabel="Execute SQL" onCancel={vi.fn()} onConfirm={vi.fn()} />
      </TestProvider>,
    )
    expect(screen.getByRole('button', { name: 'Execute SQL' })).toBeInTheDocument()
  })

  it('translates dropdown fallback, search, and empty state', () => {
    render(
      <TestProvider>
        <DropdownSelect
          value=""
          onChange={vi.fn()}
          options={Array.from({ length: 9 }, (_, index) => ({ value: String(index), label: `Option ${index}` }))}
          ariaLabel="Engine"
        />
      </TestProvider>,
    )

    fireEvent.click(screen.getByRole('button', { name: 'Engine' }))
    const search = screen.getByRole('textbox', { name: '搜尋Engine' })
    expect(search).toHaveAttribute('placeholder', '搜尋...')
    fireEvent.change(search, { target: { value: 'missing' } })
    expect(screen.getByText('沒有符合的結果')).toBeInTheDocument()
  })

  it('translates loading and search fallbacks while preserving caller text', () => {
    const view = render(
      <TestProvider>
        <LoadingBlock />
        <SearchInput />
      </TestProvider>,
    )
    expect(screen.getByText('載入中...')).toBeInTheDocument()
    expect(screen.getByRole('textbox', { name: '搜尋' })).toHaveAttribute('placeholder', '搜尋...')

    view.rerender(
      <TestProvider>
        <LoadingBlock message="Loading raw records..." />
        <SearchInput aria-label="Raw search" placeholder="Search raw values" />
      </TestProvider>,
    )
    expect(screen.getByText('Loading raw records...')).toBeInTheDocument()
    expect(screen.getByRole('textbox', { name: 'Raw search' })).toHaveAttribute('placeholder', 'Search raw values')
  })
})
