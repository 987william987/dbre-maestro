import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { AuditLogsPage } from '@/modules/audit/pages/AuditLogsPage'
import { DEFAULT_LOCALE, i18n } from '@/shared/i18n/i18n'
import { ToastProvider } from '@/shared/ui/ToastContext'

vi.mock('@/modules/audit/api', () => ({
  listAuditLogs: vi.fn(),
  exportAuditLogs: vi.fn(),
}))

vi.mock('@/shared/auth/AuthContext', () => ({
  useAuth: () => ({
    user: { permissions: ['audit_logs.write'] },
  }),
}))

import { exportAuditLogs, listAuditLogs } from '@/modules/audit/api'

const mockedListAuditLogs = vi.mocked(listAuditLogs)
const mockedExportAuditLogs = vi.mocked(exportAuditLogs)

describe('AuditLogsPage', () => {
  beforeEach(async () => {
    await i18n.changeLanguage(DEFAULT_LOCALE)
    mockedListAuditLogs.mockReset()
    mockedExportAuditLogs.mockReset()
  })

  it('renders audit logs with english labels and details', async () => {
    mockedListAuditLogs.mockResolvedValue({
      logs: [
        {
          id: 1,
          actor_name: '',
          actor_id: null,
          action_type: 'setting_change',
          resource_type: null,
          resource_id: 18,
          ip_address: null,
          details: { changed: 'db_metadata_inventory_enabled' },
          created_at: '2026-06-13T00:17:55Z',
        },
      ],
      total: 1,
      limit: 20,
      offset: 0,
    })

    render(
      <MemoryRouter>
        <ToastProvider>
          <AuditLogsPage />
        </ToastProvider>
      </MemoryRouter>,
    )

    expect(await screen.findByPlaceholderText('Actor')).toBeInTheDocument()
    expect(screen.getByText('Unspecified Resource · 18')).toBeInTheDocument()
    expect(screen.getByText('System Event')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'View' })).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'View' }))

    await waitFor(() => {
      expect(screen.getByText('Raw Details')).toBeInTheDocument()
      expect(screen.getByText('Summary')).toBeInTheDocument()
      expect(screen.getByText('Timestamp')).toBeInTheDocument()
      expect(screen.getByText('Source IP')).toBeInTheDocument()
    })
  })

  // An agent's query is recorded under the agent account. Without the asker next to it, the log would say
  // the bot read the data and hide the person it was read for.
  it('shows who an agent account acted for, in the row and in the details', async () => {
    mockedListAuditLogs.mockResolvedValue({
      logs: [
        {
          id: 7,
          actor_name: 'andy-the-bot',
          actor_id: 50,
          action_type: 'query_execute',
          resource_type: 'db_connection',
          resource_id: 4,
          ip_address: null,
          details: {
            sql: 'SELECT id FROM orders',
            agent: { mode: 'observe', requester_given: true, requester_id: 7, requester_name: 'ben', chat_type: 'group', chat_id: 'oc_1', message_id: 'om_1', requester_access: false, requester_missing: ['shop.orders'], masked_sensitive_columns: 2 },
          },
          created_at: '2026-06-13T00:17:55Z',
        },
        {
          id: 8,
          actor_name: 'andy-the-bot',
          actor_id: 50,
          action_type: 'query_execute',
          resource_type: 'db_connection',
          resource_id: 4,
          ip_address: null,
          details: { sql: 'SELECT 1', agent: { mode: 'enforce', requester_given: false, requester_id: 0, requester_name: '', requester_missing: ['shop.stores'] } },
          created_at: '2026-06-13T00:18:55Z',
        },
        {
          // A ticket the agent filed in ben's name: recorded under ben, with the agent alongside.
          id: 9,
          actor_name: 'ben',
          actor_id: 7,
          action_type: 'ticket_create',
          resource_type: 'ticket',
          resource_id: 42,
          ip_address: null,
          details: { ticket_no: 'TK-1', via_agent: { agent_id: 50, agent_name: 'andy-the-bot', chat_type: 'p2p', chat_id: 'oc_1', message_id: 'om_9' } },
          created_at: '2026-06-13T00:19:55Z',
        },
      ],
      total: 3,
      limit: 20,
      offset: 0,
    })

    render(
      <MemoryRouter>
        <ToastProvider>
          <AuditLogsPage />
        </ToastProvider>
      </MemoryRouter>,
    )

    expect(await screen.findByText('for ben')).toBeInTheDocument()
    expect(screen.getByText('via andy-the-bot')).toBeInTheDocument()
    expect(screen.getByText('asker not given')).toBeInTheDocument()

    fireEvent.click(screen.getAllByRole('button', { name: 'View' })[0])
    await waitFor(() => expect(screen.getByText('Agent Request')).toBeInTheDocument())
    const summary = screen.getByText(/Asker: ben/)
    expect(summary).toHaveTextContent('Chat: group · oc_1 · om_1')
    expect(summary).toHaveTextContent('Asker has own access: no')
    expect(summary).toHaveTextContent('Asker lacks: shop.orders')
    expect(summary).toHaveTextContent('Masked sensitive columns: 2')
    expect(summary).toHaveTextContent('Mode: observe')

    // With no asker there is nobody who could lack access, even if an older entry recorded a list.
    fireEvent.keyDown(document, { key: 'Escape' })
    fireEvent.click(screen.getAllByRole('button', { name: 'View' })[1])
    const unnamed = await screen.findByText(/Asker: not given/)
    expect(unnamed).not.toHaveTextContent('Asker lacks')
    expect(unnamed).not.toHaveTextContent('Asker has own access')

    fireEvent.keyDown(document, { key: 'Escape' })
    fireEvent.click(screen.getAllByRole('button', { name: 'View' })[2])
    expect(await screen.findByText('Via Agent')).toBeInTheDocument()
    expect(screen.getByText(/Agent: andy-the-bot/)).toHaveTextContent('Chat: private · oc_1 · om_9')
    fireEvent.keyDown(document, { key: 'Escape' })
    fireEvent.click(screen.getAllByRole('button', { name: 'View' })[1])

    // The summary follows the interface language like the rest of the dialog.
    await i18n.changeLanguage('zh-TW')
    expect(await screen.findByText('Agent 代查')).toBeInTheDocument()
    expect(screen.getByText(/提問者：未指明/)).toHaveTextContent('模式：強制')
    await i18n.changeLanguage('en')
  })

  it('maps visible resource labels to resource_type filters', async () => {
    mockedListAuditLogs.mockResolvedValue({
      logs: [],
      total: 0,
      limit: 20,
      offset: 0,
    })

    render(
      <MemoryRouter>
        <ToastProvider>
          <AuditLogsPage />
        </ToastProvider>
      </MemoryRouter>,
    )

    expect(await screen.findByPlaceholderText('Resource')).toBeInTheDocument()

    fireEvent.change(screen.getByPlaceholderText('Resource'), { target: { value: 'DB Connection' } })

    await waitFor(() => expect(mockedListAuditLogs).toHaveBeenLastCalledWith(expect.objectContaining({
      resourceType: 'db_connection',
      resourceName: '',
    })))
  })

  it('顯示 audit log 載入失敗', async () => {
    mockedListAuditLogs.mockRejectedValue(new Error('offline'))
    render(<MemoryRouter><ToastProvider><AuditLogsPage /></ToastProvider></MemoryRouter>)
    expect(await screen.findByText('Failed to load audit logs.')).toBeInTheDocument()
  })

  it('export 會下載後端回傳的 CSV 檔名', async () => {
    mockedListAuditLogs.mockResolvedValue({ logs: [], total: 0, limit: 20, offset: 0 })
    mockedExportAuditLogs.mockResolvedValue(new Response('id,action', { headers: { 'content-disposition': 'attachment; filename="audit.csv"' } }))
    const createObjectURL = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:audit')
    const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => undefined)
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => undefined)
    render(<MemoryRouter><ToastProvider><AuditLogsPage /></ToastProvider></MemoryRouter>)
    fireEvent.click(await screen.findByRole('button', { name: 'Export' }))
    await waitFor(() => expect(mockedExportAuditLogs).toHaveBeenCalled())
    expect(createObjectURL).toHaveBeenCalled()
    expect(click).toHaveBeenCalled()
  })

  it('繁中顯示不改寫 resource、actor 與 export filter payload', async () => {
    await i18n.changeLanguage('zh-TW')
    mockedListAuditLogs.mockResolvedValue({ logs: [], total: 0, limit: 20, offset: 0 })
    mockedExportAuditLogs.mockResolvedValue(new Response('id,action'))
    vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:audit-zh')
    vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => undefined)
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => undefined)

    render(<MemoryRouter><ToastProvider><AuditLogsPage /></ToastProvider></MemoryRouter>)

    const actor = await screen.findByPlaceholderText('操作者')
    fireEvent.change(actor, { target: { value: 'william' } })
    fireEvent.click(screen.getByRole('button', { name: '所有資源' }))
    fireEvent.click(screen.getByRole('option', { name: '資料庫連線' }))

    await waitFor(() => expect(mockedListAuditLogs).toHaveBeenLastCalledWith(expect.objectContaining({
      actorName: 'william',
      resourceType: 'db_connection',
      resourceName: '',
    })))

    fireEvent.click(screen.getByRole('button', { name: '匯出' }))
    await waitFor(() => expect(mockedExportAuditLogs).toHaveBeenCalledWith(expect.objectContaining({
      actorName: 'william',
      resourceType: 'db_connection',
      resourceName: '',
    })))
  })
})
