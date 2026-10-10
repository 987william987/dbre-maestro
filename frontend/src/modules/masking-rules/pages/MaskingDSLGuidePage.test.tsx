import { render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { beforeEach, describe, expect, it } from 'vitest'
import { MaskingDSLGuidePage } from '@/modules/masking-rules/pages/MaskingDSLGuidePage'
import { DEFAULT_LOCALE, i18n } from '@/shared/i18n/i18n'

function renderPage() {
  render(
    <MemoryRouter>
      <MaskingDSLGuidePage />
    </MemoryRouter>,
  )
}

describe('MaskingDSLGuidePage', () => {
  beforeEach(async () => {
    await i18n.changeLanguage(DEFAULT_LOCALE)
  })

  it('renders the DSL guide with practical examples', () => {
    renderPage()

    expect(screen.queryByRole('link', { name: 'Back To Rules' })).not.toBeInTheDocument()
    expect(screen.getByText('Basic Structure')).toBeInTheDocument()
    expect(screen.getByText('Mask Modes')).toBeInTheDocument()
    expect(screen.getByText('How Masking Rules Work With Unmask Whitelist')).toBeInTheDocument()
    expect(screen.getByText('Recommended Workflow')).toBeInTheDocument()
    expect(screen.getByText('Complete Rule Payload Example')).toBeInTheDocument()
    expect(screen.getByText('Step 3. Final result')).toBeInTheDocument()
    expect(screen.getByText('If `analytics.crm_contacts.email` is a false positive, add an exact exemption to `Unmask Whitelist`:')).toBeInTheDocument()
  })

  it('繁中介面保留原始 DSL 範例', async () => {
    await i18n.changeLanguage('zh-TW')
    renderPage()

    expect(screen.getByText('基本結構')).toBeInTheDocument()
    expect(screen.getByText('遮罩模式')).toBeInTheDocument()
    expect(screen.getByText('遮罩規則與取消遮罩白名單如何配合')).toBeInTheDocument()
    expect(screen.getAllByText(/\^\(email\|contact_email\|backup_email\)\$/).length).toBeGreaterThan(0)
    expect(screen.getAllByText(/"match_type": "regex"/).length).toBeGreaterThan(0)
  })
})
