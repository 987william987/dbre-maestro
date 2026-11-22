import { fireEvent, render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { ReviewMessages } from './ReviewMessages'

describe('ReviewMessages', () => {
  // A toggle that changes nothing but the column width is noise; short messages show in full.
  it('訊息在收合行數內且未被截斷時不顯示展開按鈕', () => {
    render(<ReviewMessages value={'[warn] missing COMMENT\n[warn] must use utf8mb4\n[warn] must use InnoDB'} />)
    expect(screen.getByText('[warn] must use InnoDB')).toBeInTheDocument()
    expect(screen.queryByRole('button')).not.toBeInTheDocument()
  })

  it('超過收合行數時只顯示前幾行，展開後顯示全部', () => {
    render(<ReviewMessages value={'line 1\nline 2\nline 3\nline 4\nline 5'} />)
    expect(screen.queryByText('line 4')).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Show full review messages' }))
    expect(screen.getByText('line 5')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Collapse review messages' })).toHaveAttribute('aria-expanded', 'true')
  })

  it('單行被欄寬截斷時才提供展開', () => {
    const scrollSpy = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'scrollWidth')
    Object.defineProperty(HTMLElement.prototype, 'scrollWidth', { configurable: true, get() { return 900 } })
    try {
      render(<ReviewMessages value={'[warn] a very long review message'} />)
      expect(screen.getByRole('button', { name: 'Show full review messages' })).toBeInTheDocument()
    } finally {
      if (scrollSpy) Object.defineProperty(HTMLElement.prototype, 'scrollWidth', scrollSpy)
    }
  })

  // scrollWidth rounds to whole pixels: a CJK line 0.3px wider than the column showed an ellipsis with no
  // way to read the rest.
  it('文字只超出欄寬不到 1px 而被截斷時也提供展開', () => {
    const rangeRect = Object.getOwnPropertyDescriptor(Range.prototype, 'getBoundingClientRect')
    const elementRect = HTMLElement.prototype.getBoundingClientRect
    Object.defineProperty(Range.prototype, 'getBoundingClientRect', { configurable: true, value: () => ({ width: 400.3 }) as DOMRect })
    HTMLElement.prototype.getBoundingClientRect = () => ({ width: 400 }) as DOMRect
    try {
      render(<ReviewMessages value={'[warn] 原生預計執行方式：INPLACE（LOCK=NONE，重建整張表）'} />)
      expect(screen.getByRole('button', { name: 'Show full review messages' })).toBeInTheDocument()
    } finally {
      HTMLElement.prototype.getBoundingClientRect = elementRect
      if (rangeRect) Object.defineProperty(Range.prototype, 'getBoundingClientRect', rangeRect)
      else delete (Range.prototype as { getBoundingClientRect?: unknown }).getBoundingClientRect
    }
  })
})

describe('ReviewMessages issues', () => {
  it('有 issues 時依語系顯示，切換語系即時更新，按鈕文字也跟著語系', async () => {
    const { i18n } = await import('@/shared/i18n/i18n')
    const { act } = await import('@testing-library/react')
    const issues = [1, 2, 3, 4].map((index) => ({ level: 'warn' as const, code: 'require_column_comment', params: { column: `c${index}` }, text: `欄位 c${index} 缺少 COMMENT` }))
    render(<ReviewMessages value="ignored" issues={issues} />)
    expect(screen.getByText('[warn] Column c1 is missing a COMMENT')).toBeInTheDocument()
    await act(async () => { await i18n.changeLanguage('zh-TW') })
    try {
      expect(screen.getByText('[warn] 欄位 c1 缺少 COMMENT')).toBeInTheDocument()
      expect(screen.getByRole('button', { name: '顯示完整審查訊息' })).toHaveTextContent('顯示完整訊息（+1）')
    } finally {
      await act(async () => { await i18n.changeLanguage('en') })
    }
  })
})
