import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter, useLocation } from 'react-router-dom'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError, apiClient } from '@/shared/api/client'
import { useAuth } from '@/shared/auth/AuthContext'
import { DEFAULT_LOCALE, i18n } from '@/shared/i18n/i18n'
import { ToastProvider } from '@/shared/ui/ToastContext'
import type { SlowQueryPattern, SlowQueryPatternDetail } from '@/modules/slow-queries/api'
import { SlowQueriesPage } from '@/modules/slow-queries/pages/SlowQueriesPage'

vi.mock('@/shared/auth/AuthContext', () => ({ useAuth: vi.fn() }))
vi.mock('@/shared/api/client', async () => {
  const actual = await vi.importActual<typeof import('@/shared/api/client')>('@/shared/api/client')
  return { ...actual, apiClient: { ...actual.apiClient, get: vi.fn(), patch: vi.fn() } }
})

const mockedAuth = vi.mocked(useAuth)
const mockedGet = vi.mocked(apiClient.get)
const mockedPatch = vi.mocked(apiClient.patch)

const HASH = '44c48623c8fc2a41bf642668cf010878'
const OTHER_HASH = '0123456789abcdef0123456789abcdef'

function pattern(overrides: Partial<SlowQueryPattern> = {}): SlowQueryPattern {
  return {
    pattern_hash: HASH, engine: 'aurora-mysql', status: 'new', display_status: 'untriaged',
    owner: '', ticket_url: '', note: '', mute_until: null, resolved_at: null,
    first_seen: '2026-11-16T06:30:00Z', last_seen: '2026-11-17T01:10:00Z',
    clusters: ['aws-tyo-v2-history-mysql-prod'], users: ['jphistoryserverv2rw'],
    cnt: 3, total_sec: 19.3, avg_sec: 6.43, max_sec: 10, active_hours: 2, persistence_pct: 8,
    query_preview: 'select id, user_id from history where user_id = ?',
    ...overrides,
  }
}

function detail(overrides: Partial<SlowQueryPatternDetail> = {}): SlowQueryPatternDetail {
  return {
    ...pattern(),
    query_pattern: 'select id, user_id from history where user_id = ? order by id desc',
    sample_query: 'select id, user_id from history where user_id = 42 order by id desc',
    status_updated_at: null, status_updated_by: '',
    ...overrides,
  }
}

type Overrides = Partial<Record<'status' | 'summary' | 'patterns' | 'detail', unknown>>

function routeGet(overrides: Overrides = {}) {
  mockedGet.mockImplementation(async (path: string) => {
    const pathname = new URL(path, 'http://maestro').pathname.replace('/dba-tools/slow-queries', '')
    const pick = (key: keyof Overrides, fallback: unknown) => {
      const value = key in overrides ? overrides[key] : fallback
      if (value instanceof Error) throw value
      return value
    }
    if (pathname === '/status') return pick('status', { enabled: true })
    if (pathname === '/summary') return pick('summary', { counts: { new: 3, untriaged: 8, optimizing: 1, known: 2, mute_expired: 0, resolved: 5, regressed: 0 }, total_cnt: 1429, total_sec: 1505.55 })
    if (pathname === '/trend') return { items: [{ bucket_hour: '2026-11-17T01:00:00Z', display_status: 'untriaged', cnt: 30, total_sec: 18.46 }] }
    if (pathname === '/daily-new') return { items: [{ day: '2026-11-16', count: 10 }] }
    if (pathname === '/clusters') return { items: ['aws-tyo-v2-history-mysql-prod'] }
    if (pathname === '/patterns') return pick('patterns', { total: 2, items: [pattern(), pattern({ pattern_hash: OTHER_HASH, display_status: 'optimizing', status: 'optimizing', owner: 'william', ticket_url: 'https://tickets.example/1' })] })
    if (pathname.endsWith('/trend')) return { items: [{ bucket_hour: '2026-11-17T01:00:00Z', cnt: 3, total_sec: 19.3, max_sec: 10 }] }
    if (pathname.startsWith('/patterns/')) return pick('detail', detail())
    throw new Error(`unexpected GET ${path}`)
  })
}

function getCalls(pathname: string) {
  return mockedGet.mock.calls
    .map(([path]) => new URL(path, 'http://maestro'))
    .filter((url) => url.pathname === `/dba-tools/slow-queries${pathname}`)
}

function lastCall(pathname: string) {
  const calls = getCalls(pathname)
  return calls[calls.length - 1]
}

function LocationProbe() {
  const location = useLocation()
  return <output data-testid="location">{location.pathname}{location.search}</output>
}

function renderPage(path = '/dba-tools/slow-queries', permissions = ['slow_query.read', 'slow_query.write']) {
  mockedAuth.mockReturnValue({ user: { permissions } } as ReturnType<typeof useAuth>)
  return render(
    <MemoryRouter initialEntries={[path]}>
      <ToastProvider>
        <SlowQueriesPage />
        <LocationProbe />
      </ToastProvider>
    </MemoryRouter>,
  )
}

describe('SlowQueriesPage', () => {
  beforeEach(async () => {
    await i18n.changeLanguage(DEFAULT_LOCALE)
    vi.clearAllMocks()
    routeGet()
  })

  it('shows status counts and the pattern list for the last 24 hours', async () => {
    // DBAs triage from this overview, so counts and rows must reflect the API for the selected window.
    renderPage()
    expect(await screen.findByRole('button', { name: '🟡 Untriaged: 8' })).toBeInTheDocument()
    expect(screen.getByText('1,429 slow executions · 1,505.55 s total in this range')).toBeInTheDocument()
    const table = screen.getByRole('table')
    expect(await within(table).findByText('44c48623c8fc')).toBeInTheDocument()
    expect(within(table).getByText('🔧 Optimizing')).toBeInTheDocument()
    expect(within(table).getByRole('link', { name: 'Open' })).toHaveAttribute('href', 'https://tickets.example/1')

    const [request] = getCalls('/patterns')
    const hours = (Date.parse(request.searchParams.get('to')!) - Date.parse(request.searchParams.get('from')!)) / 3_600_000
    expect(hours).toBe(24)
    expect(request.searchParams.get('sort')).toBe('total_sec')
    expect(request.searchParams.get('limit')).toBe('50')
  })

  it('filters the list when a status card is clicked and toggles back off', async () => {
    // The summary cards are the main entry into triage; clicking one must actually narrow the server query.
    renderPage()
    fireEvent.click(await screen.findByRole('button', { name: '🔧 Optimizing: 1' }))
    await waitFor(() => expect(lastCall('/patterns')?.searchParams.get('status')).toBe('optimizing'))
    expect(screen.getByRole('button', { name: '🔧 Optimizing: 1' })).toHaveAttribute('aria-pressed', 'true')

    fireEvent.click(screen.getByRole('button', { name: '🔧 Optimizing: 1' }))
    await waitFor(() => expect(lastCall('/patterns')?.searchParams.has('status')).toBe(false))
  })

  it('sends the search box as q and switching range widens the window', async () => {
    renderPage()
    await screen.findByText('44c48623c8fc')
    fireEvent.change(screen.getByRole('textbox', { name: 'Search patterns' }), { target: { value: '44c4' } })
    await waitFor(() => expect(lastCall('/patterns')?.searchParams.get('q')).toBe('44c4'))

    fireEvent.click(screen.getByRole('button', { name: '7d' }))
    await waitFor(() => {
      const summary = lastCall('/summary')
      expect((Date.parse(summary.searchParams.get('to')!) - Date.parse(summary.searchParams.get('from')!)) / 3_600_000).toBe(168)
    })
  })

  it('opens the pattern from ?pattern= and keeps the URL in sync when closed', async () => {
    // Lark cards link straight to /dba-tools/slow-queries?pattern=<hash>; that link must land on the detail.
    renderPage(`/dba-tools/slow-queries?pattern=${HASH}`)
    const dialog = await screen.findByRole('dialog')
    expect(await within(dialog).findByText('select id, user_id from history where user_id = ? order by id desc')).toBeInTheDocument()
    expect(within(dialog).getByText('select id, user_id from history where user_id = 42 order by id desc')).toBeInTheDocument()
    expect(getCalls(`/patterns/${HASH}/trend`)).toHaveLength(1)

    fireEvent.click(within(dialog).getByRole('button', { name: 'Close pattern details' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(screen.getByTestId('location')).toHaveTextContent(/^\/dba-tools\/slow-queries$/)

    fireEvent.click(await screen.findByRole('button', { name: `Open pattern ${OTHER_HASH}` }))
    expect(screen.getByTestId('location')).toHaveTextContent(`?pattern=${OTHER_HASH}`)
  })

  it('saves governance changes in zh-TW with stable codes and refreshes the overview', async () => {
    // Marking a pattern known silences its Lark alerts, so the payload must carry the raw status code and a mute expiry.
    await i18n.changeLanguage('zh-TW')
    mockedPatch.mockResolvedValue(detail({ status: 'known', display_status: 'known', owner: 'william', status_updated_at: '2026-11-17T02:00:00Z', status_updated_by: 'william' }))
    renderPage(`/dba-tools/slow-queries?pattern=${HASH}`)
    const dialog = await screen.findByRole('dialog')
    await within(dialog).findByText('治理')
    const summaryLoads = getCalls('/summary').length

    fireEvent.click(within(dialog).getByRole('button', { name: '狀態' }))
    fireEvent.click(screen.getByRole('option', { name: '✅ 已知可忽略' }))
    const expectedMute = new Date(Date.now() + 30 * 24 * 60 * 60 * 1000).toISOString().slice(0, 10)
    expect(within(dialog).getByLabelText('靜音到（僅限已知）')).toHaveValue(expectedMute)
    fireEvent.change(within(dialog).getByLabelText('負責人'), { target: { value: 'william' } })
    fireEvent.click(within(dialog).getByRole('button', { name: '儲存' }))

    await waitFor(() => expect(mockedPatch).toHaveBeenCalledWith(`/dba-tools/slow-queries/patterns/${HASH}`, {
      status: 'known', owner: 'william', ticket_url: '', note: '', mute_until: `${expectedMute}T00:00:00Z`,
    }))
    expect(await screen.findByText('已更新 pattern 44c48623c8fc。')).toBeInTheDocument()
    await waitFor(() => expect(getCalls('/summary').length).toBeGreaterThan(summaryLoads))
  })

  it('keeps the form and shows the error when saving fails', async () => {
    mockedPatch.mockRejectedValue(new ApiError(400, 'ticket_url must be http or https', null))
    renderPage(`/dba-tools/slow-queries?pattern=${HASH}`)
    const dialog = await screen.findByRole('dialog')
    await within(dialog).findByText('Governance')
    fireEvent.change(within(dialog).getByLabelText('Note'), { target: { value: 'add index on user_id' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
    expect(await within(dialog).findByText('ticket_url must be http or https')).toBeInTheDocument()
    expect(within(dialog).getByLabelText('Note')).toHaveValue('add index on user_id')
  })

  it('shows the governance form read-only without slow_query.write', async () => {
    // Read-only users (e.g. developers) may inspect patterns but must not be offered a way to change their status.
    renderPage(`/dba-tools/slow-queries?pattern=${HASH}`, ['slow_query.read'])
    const dialog = await screen.findByRole('dialog')
    expect(await within(dialog).findByText('You can view this pattern but need the slow_query.write permission to change it.')).toBeInTheDocument()
    expect(within(dialog).getByLabelText('Owner')).toBeDisabled()
    expect(within(dialog).getByRole('button', { name: 'Status' })).toBeDisabled()
    expect(within(dialog).queryByRole('button', { name: 'Save' })).not.toBeInTheDocument()
  })

  it('shows a neutral notice and calls no data API when governance is not enabled', async () => {
    // A disabled feature is a deployment choice, not an outage: the page must not hit the data APIs
    // (no error toasts or alerts) and must not expose internal setting names to end users.
    routeGet({ status: { enabled: false } })
    renderPage(`/dba-tools/slow-queries?pattern=${HASH}`)
    expect(await screen.findByText('Slow query governance is not enabled. Please contact an administrator.')).toBeInTheDocument()
    expect(screen.queryByRole('table')).not.toBeInTheDocument()
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(mockedGet.mock.calls.map(([path]) => path)).toEqual(['/dba-tools/slow-queries/status'])
  })

  it('shows other API failures inline', async () => {
    routeGet({ patterns: new ApiError(500, 'Error 1142: SELECT command denied', null) })
    renderPage()
    expect(await screen.findByText('Error 1142: SELECT command denied')).toBeInTheDocument()
    expect(await screen.findByRole('button', { name: '🟡 Untriaged: 8' })).toBeInTheDocument()
  })
})
