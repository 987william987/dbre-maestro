import type { ReactNode } from 'react'
import i18next from 'i18next'
import { render, screen } from '@testing-library/react'
import { I18nextProvider } from 'react-i18next'
import { describe, expect, it } from 'vitest'
import { zhTW } from '@/shared/i18n/resources/zh-TW'
import { StatusBadge, changePlanStatusClass } from '@/shared/ui/StatusBadge'

const zhTWI18n = i18next.createInstance()
void zhTWI18n.init({
  resources: { 'zh-TW': { translation: zhTW } },
  lng: 'zh-TW',
  fallbackLng: 'zh-TW',
  initAsync: false,
  interpolation: { escapeValue: false },
})

function TraditionalChineseProvider({ children }: { children: ReactNode }) {
  return <I18nextProvider i18n={zhTWI18n}>{children}</I18nextProvider>
}

describe('StatusBadge', () => {
  it('legacy interrupted 對外應顯示為 Failed，並沿用失敗色系', () => {
    const { rerender } = render(<StatusBadge status="failed" />)
    expect(screen.getByText('Failed')).toHaveClass('border-rose-200', 'bg-rose-50', 'text-rose-700')

    rerender(<StatusBadge status="stopped" />)
    expect(screen.getByText('Stopped')).toHaveClass('border-rose-200', 'bg-rose-50', 'text-rose-700')

    rerender(<StatusBadge status="interrupted" />)
    expect(screen.getByText('Failed')).toHaveClass('border-rose-200', 'bg-rose-50', 'text-rose-700')
  })

  it('翻譯平台狀態，但仍以 status enum 決定語意與樣式', () => {
    const { container, rerender } = render(<StatusBadge status="executing" />, { wrapper: TraditionalChineseProvider })
    expect(screen.getByText('執行中')).toBeInTheDocument()
    expect(container.firstElementChild).toHaveClass('border-slate-200', 'bg-slate-100', 'text-slate-700')

    rerender(<StatusBadge status="interrupted" />)
    expect(screen.getByText('失敗')).toBeInTheDocument()
    expect(container.firstElementChild).toHaveClass('border-rose-200', 'bg-rose-50', 'text-rose-700')
  })
})

// Tickets and change plans are listed side by side, and a plan's stages are tickets. "Completed" was one
// green on a ticket and another on a plan, because the plan pages each carried their own copy of the colours.
describe('changePlanStatusClass', () => {
  it.each([
    ['completed', 'completed'],
    ['failed', 'failed'],
    ['needs_admin_attention', 'needs_admin_attention'],
  ] as const)('a %s plan is coloured exactly like a %s ticket', (planStatus, ticketStatus) => {
    const { container } = render(<StatusBadge status={ticketStatus} />)
    const badge = container.querySelector('span') as HTMLElement
    for (const cls of changePlanStatusClass(planStatus).split(' ')) {
      expect(badge).toHaveClass(cls)
    }
  })

  it('an unknown status is neutral, not styled as success or failure', () => {
    expect(changePlanStatusClass('something_new')).not.toMatch(/emerald|rose|orange|amber/)
  })
})
