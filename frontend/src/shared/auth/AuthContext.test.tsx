import { useEffect } from 'react'
import { render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { apiClient } from '@/shared/api/client'
import { readPageCache, writePageCache } from '@/shared/lib/pageCache'
import { AuthProvider, useAuth } from './AuthContext'

// A second tab (e.g. one opened from a Lark ticket link) can race an
// already-open tab to rotate the shared refresh cookie. The loser gets a
// benign "stale refresh token" 401 and should retry once, picking up the
// winner's now-current cookie, instead of forcing a real logout.

function Probe() {
  const { status, accessToken, user } = useAuth()
  return (
    <div>
      <span data-testid="status">{status}</span>
      <span data-testid="token">{accessToken ?? ''}</span>
      <span data-testid="username">{user?.username ?? ''}</span>
      <span data-testid="permissions">{(user?.permissions ?? []).join(',')}</span>
    </div>
  )
}

function jsonResponse(status: number, body: unknown) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

describe('AuthContext refreshAccessToken — 多分頁 refresh token 競態', () => {
  beforeEach(() => {
    vi.useFakeTimers()
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.unstubAllGlobals()
  })

  it('收到 stale refresh token 時會重試一次，成功後正常登入，不會被登出', async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const path = String(input)
      if (path.endsWith('/api/auth/refresh')) {
        if (fetchMock.mock.calls.length === 1) {
          return jsonResponse(401, { error: 'stale refresh token' })
        }
        return jsonResponse(200, { access_token: 'fresh-token-from-other-tab' })
      }
      if (path.endsWith('/api/auth/me')) {
        return jsonResponse(200, { id: 1, username: 'alice', auth_groups: [], permissions: [] })
      }
      return jsonResponse(404, { error: 'not found' })
    })
    vi.stubGlobal('fetch', fetchMock)

    render(
      <AuthProvider>
        <Probe />
      </AuthProvider>,
    )

    // Let the first (failing) refresh attempt resolve, then advance past
    // the retry delay so the second attempt fires.
    await vi.waitFor(() => {
      expect(fetchMock.mock.calls.filter((c) => String(c[0]).endsWith('/api/auth/refresh')).length).toBe(1)
    })
    await vi.advanceTimersByTimeAsync(500)

    await vi.waitFor(() => {
      expect(screen.getByTestId('status').textContent).toBe('authenticated')
    })
    expect(screen.getByTestId('token').textContent).toBe('fresh-token-from-other-tab')

    const refreshCalls = fetchMock.mock.calls.filter((c) => String(c[0]).endsWith('/api/auth/refresh'))
    expect(refreshCalls).toHaveLength(2)
  })

  it('收到其他原因的 401（例如真的偵測到 reuse）不會重試，直接登出', async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const path = String(input)
      if (path.endsWith('/api/auth/refresh')) {
        return jsonResponse(401, { error: 'refresh token reuse detected' })
      }
      return jsonResponse(404, { error: 'not found' })
    })
    vi.stubGlobal('fetch', fetchMock)

    render(
      <AuthProvider>
        <Probe />
      </AuthProvider>,
    )

    await vi.waitFor(() => {
      expect(screen.getByTestId('status').textContent).toBe('anonymous')
    })

    // Give any (incorrect) retry a chance to fire before asserting it didn't.
    await vi.advanceTimersByTimeAsync(1000)

    const refreshCalls = fetchMock.mock.calls.filter((c) => String(c[0]).endsWith('/api/auth/refresh'))
    expect(refreshCalls).toHaveLength(1)
  })
})

// Every page load (F5, new tab) starts with a refresh. When the refresh
// response already carries the current user, asking /auth/me again only adds
// a network round trip before any page data can load.
describe('AuthContext bootstrap — 換憑證回應已帶使用者資料', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('回應帶 user 時直接使用，不再呼叫 /auth/me', async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const path = String(input)
      if (path.endsWith('/api/auth/refresh')) {
        return jsonResponse(200, {
          access_token: 'token-1',
          user: { id: 1, username: 'alice', auth_groups: [{ id: 3, group_key: 'dba', name: 'DBA' }], permissions: ['tickets.read'] },
        })
      }
      return jsonResponse(404, { error: 'not found' })
    })
    vi.stubGlobal('fetch', fetchMock)

    render(
      <AuthProvider>
        <Probe />
      </AuthProvider>,
    )

    await vi.waitFor(() => {
      expect(screen.getByTestId('status').textContent).toBe('authenticated')
    })
    expect(screen.getByTestId('username').textContent).toBe('alice')
    expect(screen.getByTestId('permissions').textContent).toBe('tickets.read')
    expect(fetchMock.mock.calls.filter((c) => String(c[0]).endsWith('/api/auth/me'))).toHaveLength(0)
  })

  // Without the /auth/me wait, the page mounts in the same render that marks
  // the session authenticated. Its first request must already carry the new
  // token; otherwise it gets a 401, triggers a second refresh and every
  // request on the page is sent twice.
  it('頁面一出現就發出的請求已帶新憑證，不會多換一次憑證', async () => {
    function PageThatLoadsOnMount() {
      const { status } = useAuth()
      useEffect(() => {
        if (status === 'authenticated') {
          void apiClient.get('/tickets').catch(() => undefined)
        }
      }, [status])
      return <span data-testid="status">{status}</span>
    }

    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const path = String(input)
      if (path.endsWith('/api/auth/refresh')) {
        return jsonResponse(200, { access_token: 'token-1', user: { id: 1, username: 'alice', auth_groups: [], permissions: [] } })
      }
      if (path.endsWith('/api/tickets')) {
        const authorized = new Headers(init?.headers).get('Authorization') === 'Bearer token-1'
        return authorized ? jsonResponse(200, { tickets: [] }) : jsonResponse(401, { error: 'unauthorized' })
      }
      return jsonResponse(404, { error: 'not found' })
    })
    vi.stubGlobal('fetch', fetchMock)

    render(
      <AuthProvider>
        <PageThatLoadsOnMount />
      </AuthProvider>,
    )

    await vi.waitFor(() => {
      expect(fetchMock.mock.calls.filter((c) => String(c[0]).endsWith('/api/tickets')).length).toBeGreaterThan(0)
    })
    await new Promise((resolve) => setTimeout(resolve, 50))

    expect(fetchMock.mock.calls.filter((c) => String(c[0]).endsWith('/api/tickets'))).toHaveLength(1)
    expect(fetchMock.mock.calls.filter((c) => String(c[0]).endsWith('/api/auth/refresh'))).toHaveLength(1)
  })

  it('舊版後端回應不帶 user 時，退回呼叫 /auth/me', async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const path = String(input)
      if (path.endsWith('/api/auth/refresh')) {
        return jsonResponse(200, { access_token: 'token-1' })
      }
      if (path.endsWith('/api/auth/me')) {
        return jsonResponse(200, { id: 1, username: 'bob', auth_groups: [], permissions: [] })
      }
      return jsonResponse(404, { error: 'not found' })
    })
    vi.stubGlobal('fetch', fetchMock)

    render(
      <AuthProvider>
        <Probe />
      </AuthProvider>,
    )

    await vi.waitFor(() => {
      expect(screen.getByTestId('status').textContent).toBe('authenticated')
    })
    expect(screen.getByTestId('username').textContent).toBe('bob')
    expect(fetchMock.mock.calls.filter((c) => String(c[0]).endsWith('/api/auth/me'))).toHaveLength(1)
  })
})

// Remembered page data belongs to the signed-in user. If it survived the end
// of the session, the next person to sign in on this tab would briefly see it.
describe('AuthContext — 登入狀態結束時清空頁面暫存', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('換憑證失敗（等同被登出）後，先前暫存的頁面資料不再存在', async () => {
    writePageCache('tickets:previous-user', { total: 3 })
    vi.stubGlobal('fetch', vi.fn(async () => jsonResponse(401, { error: 'refresh token expired or revoked' })))

    render(
      <AuthProvider>
        <Probe />
      </AuthProvider>,
    )

    await vi.waitFor(() => {
      expect(screen.getByTestId('status').textContent).toBe('anonymous')
    })
    expect(readPageCache('tickets:previous-user')).toBeUndefined()
  })
})
