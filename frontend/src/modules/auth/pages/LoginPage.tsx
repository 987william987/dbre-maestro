import { useEffect, useState } from 'react'
import { Eye, EyeOff, Loader2 } from 'lucide-react'
import { Navigate, useLocation, useNavigate } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/utils'
import { apiClient } from '@/shared/api/client'
import { useAuth } from '@/shared/auth/AuthContext'
import { defaultRouteForPermissions } from '@/shared/auth/permissions'
import larkLogoUrl from '@/assets/lark-share-logo.png'
import { getSetupStatus } from '@/shared/setup/api'
import { InlineAlert } from '@/shared/ui/InlineAlert'
import { LoadingBlock } from '@/shared/ui/LoadingBlock'

type SSOProvider = { display_name: string; start_url: string }

export function LoginPage() {
  const { t } = useTranslation()
  const { isAuthenticated, login, consumeLarkLogin, consumeSSOLogin, status, user, verifyMFA } = useAuth()
  const navigate = useNavigate()
  const location = useLocation()
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [mfaCode, setMFACode] = useState('')
  const [mfaChallenge, setMFAChallenge] = useState<{
    token: string
    setupRequired: boolean
    otpAuthURL?: string
    mfaSecret?: string
    qrDataURL?: string
  } | null>(null)
  const [showPassword, setShowPassword] = useState(false)
  const [loading, setLoading] = useState(false)
  const [larkLoading, setLarkLoading] = useState(false)
  const [ssoLoadingURL, setSSOLoadingURL] = useState('')
  const [ssoProviders, setSSOProviders] = useState<SSOProvider[]>([])
  const [error, setError] = useState('')
  const [setupCompleted, setSetupCompleted] = useState<boolean | null>(null)

  useEffect(() => {
    let active = true

    void getSetupStatus()
      .then((result) => {
        if (active) {
          setSetupCompleted(result.setup_completed)
        }
      })
      .catch(() => {
        if (active) {
          setSetupCompleted(null)
        }
      })

    return () => {
      active = false
    }
  }, [])

  useEffect(() => {
    let active = true
    void apiClient.get<{ providers?: Array<{ display_name?: string; start_url?: string }> }>('/auth/sso/providers')
      .then((result) => {
        if (!active) {
          return
        }
        const providers = Array.isArray(result.providers) ? result.providers : []
        setSSOProviders(providers.flatMap((item) => (
          typeof item.start_url === 'string' && item.start_url !== ''
            ? [{ display_name: item.display_name || 'SSO', start_url: item.start_url }]
            : []
        )))
      })
      .catch(() => {
        if (active) {
          setSSOProviders([])
        }
      })
    return () => {
      active = false
    }
  }, [])

  useEffect(() => {
    const params = new URLSearchParams(location.search)
    const ticket = params.get('lark_ticket')?.trim() ?? ''
    const larkError = params.get('lark_error')?.trim() ?? ''
    const ssoTicket = params.get('sso_ticket')?.trim() ?? ''
    const ssoError = params.get('sso_error')?.trim() ?? ''
    if (ssoError) {
      setError(ssoLoginErrorMessage(ssoError, t))
      navigate('/login', { replace: true })
      return
    }
    if (larkError) {
      setError(larkLoginErrorMessage(larkError, t))
      navigate('/login', { replace: true })
      return
    }
    if (ssoTicket) {
      let active = true
      setLoading(true)
      setError('')
      if (!consumeSSOLogin) {
        setError(t('login.errors.ssoUnavailable'))
        setLoading(false)
        navigate('/login', { replace: true })
        return
      }
      void consumeSSOLogin(ssoTicket)
        .then((result) => {
          if (!active) {
            return
          }
          navigate('/login', { replace: true })
          if (result.status === 'mfa_required') {
            setMFAChallenge({
              token: result.mfaToken,
              setupRequired: result.setupRequired,
              otpAuthURL: result.otpAuthURL,
              mfaSecret: result.mfaSecret,
              qrDataURL: result.qrDataURL,
            })
            setMFACode('')
            return
          }
          navigate(result.returnTo ?? '/', { replace: true })
        })
        .catch((consumeError: unknown) => {
          if (active) {
            setError(consumeError instanceof Error ? consumeError.message : t('login.errors.ssoFailed'))
            navigate('/login', { replace: true })
          }
        })
        .finally(() => {
          if (active) {
            setLoading(false)
          }
        })
      return () => {
        active = false
      }
    }
    if (!ticket) {
      return
    }

    let active = true
    setLoading(true)
    setError('')
    if (!consumeLarkLogin) {
      setError(t('login.errors.larkUnavailable'))
      setLoading(false)
      navigate('/login', { replace: true })
      return
    }
    void consumeLarkLogin(ticket)
      .then((result) => {
        if (!active) {
          return
        }
        navigate('/login', { replace: true })
        if (result.status === 'mfa_required') {
          setMFAChallenge({
            token: result.mfaToken,
            setupRequired: result.setupRequired,
            otpAuthURL: result.otpAuthURL,
            mfaSecret: result.mfaSecret,
            qrDataURL: result.qrDataURL,
          })
          setMFACode('')
          return
        }
        navigate(result.returnTo ?? '/', { replace: true })
      })
      .catch((consumeError: unknown) => {
        if (active) {
          setError(consumeError instanceof Error ? consumeError.message : t('login.errors.larkFailed'))
          navigate('/login', { replace: true })
        }
      })
      .finally(() => {
        if (active) {
          setLoading(false)
        }
      })

    return () => {
      active = false
    }
  }, [consumeLarkLogin, consumeSSOLogin, location.search, location.state, navigate, t])

  if (status === 'loading') {
    return (
      <div className="flex min-h-screen items-center justify-center bg-page px-6">
        <LoadingBlock className="min-h-[160px] w-full max-w-sm rounded-card border-border bg-panel" />
      </div>
    )
  }

  const hasLoginTicket = new URLSearchParams(location.search).has('lark_ticket') || new URLSearchParams(location.search).has('sso_ticket')
  if (isAuthenticated && !hasLoginTicket) {
    const nextPath = (location.state as { from?: { pathname?: string } } | null)?.from?.pathname
    return <Navigate to={nextPath ?? defaultRouteForPermissions(user?.permissions ?? [])} replace />
  }

  const setupRequired = setupCompleted === false
  const loginDisabled = setupRequired || loading || (mfaChallenge ? mfaCode.length !== 6 : username.trim() === '' || password.trim() === '')
  const ssoLoading = ssoLoadingURL !== ''
  const larkDisabled = setupRequired || loading || larkLoading || ssoLoading
  const ssoDisabled = setupRequired || loading || larkLoading || ssoLoading

  const handleSubmit = async (event: React.FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    if (setupRequired) {
      return
    }
    setError('')
    setLoading(true)

    try {
      if (mfaChallenge) {
        if (!verifyMFA) {
          throw new Error(t('login.errors.mfaUnavailable'))
        }
        await verifyMFA({ mfaToken: mfaChallenge.token, code: mfaCode })
        const nextPath = (location.state as { from?: { pathname?: string } } | null)?.from?.pathname
        navigate(nextPath ?? '/', { replace: true })
        return
      }
      const result = await login({ username, password })
      if (result.status === 'mfa_required') {
        setMFAChallenge({
          token: result.mfaToken,
          setupRequired: result.setupRequired,
          otpAuthURL: result.otpAuthURL,
          mfaSecret: result.mfaSecret,
          qrDataURL: result.qrDataURL,
        })
        setMFACode('')
        return
      }
      const nextPath = (location.state as { from?: { pathname?: string } } | null)?.from?.pathname
      navigate(nextPath ?? '/', { replace: true })
    } catch (submitError) {
      setError(submitError instanceof Error ? submitError.message : t('login.errors.loginFailed'))
    } finally {
      setLoading(false)
    }
  }

  const handleLarkLogin = async () => {
    if (setupRequired) {
      return
    }
    setError('')
    setLarkLoading(true)
    try {
      const nextPath = (location.state as { from?: { pathname?: string } } | null)?.from?.pathname
      const returnTo = nextPath && nextPath.startsWith('/') ? nextPath : '/'
      const result = await apiClient.get<{ url: string }>(`/auth/lark/login/start?returnTo=${encodeURIComponent(returnTo)}`)
      window.location.assign(result.url)
    } catch (startError) {
      setError(startError instanceof Error ? startError.message : t('login.errors.larkStartFailed'))
      setLarkLoading(false)
    }
  }

  const handleSSOLogin = (startURL: string) => {
    if (setupRequired) {
      return
    }
    setError('')
    setSSOLoadingURL(startURL)
    const nextPath = (location.state as { from?: { pathname?: string } } | null)?.from?.pathname
    const returnTo = nextPath && nextPath.startsWith('/') ? nextPath : '/'
    const separator = startURL.includes('?') ? '&' : '?'
    window.location.assign(`${startURL}${separator}returnTo=${encodeURIComponent(returnTo)}`)
  }

  return (
    <div className="flex min-h-screen flex-col items-center justify-center bg-page px-4 py-12">
      <div className="mb-6 text-center">
        <h1 className="font-display text-2xl font-black tracking-tight text-ink">DBRE Maestro</h1>
      </div>

      <div className="w-full max-w-sm rounded-card border border-border bg-panel p-8 shadow-card">
        <div className="mb-6">
          <h2 className="font-display text-2xl font-black tracking-tight text-ink">{t('login.title')}</h2>
          <p className="mt-1.5 text-sm text-muted">{t('login.subtitle')}</p>
        </div>

        <form
          className="flex flex-col gap-4"
          onSubmit={(event) => {
            void handleSubmit(event)
          }}
        >
          <label className="flex flex-col gap-1.5">
            <span className="text-sm font-semibold text-ink">{t('login.username')}</span>
            <input
              className="h-10 rounded-control border border-border bg-panel px-3 text-sm text-ink outline-none transition focus:border-accent focus:ring-2 focus:ring-accent/20 disabled:cursor-not-allowed disabled:opacity-60"
              value={username}
              onChange={(event) => setUsername(event.target.value)}
              placeholder={t('login.usernamePlaceholder')}
              autoComplete="username"
              disabled={setupRequired || loading || mfaChallenge !== null}
            />
          </label>

          <label className="flex flex-col gap-1.5">
            <span className="text-sm font-semibold text-ink">{t('login.password')}</span>
            <div className="relative">
              <input
                className="h-10 w-full rounded-control border border-border bg-panel px-3 pr-10 text-sm text-ink outline-none transition focus:border-accent focus:ring-2 focus:ring-accent/20 disabled:cursor-not-allowed disabled:opacity-60"
                value={password}
                onChange={(event) => setPassword(event.target.value)}
                placeholder={t('login.passwordPlaceholder')}
                type={showPassword ? 'text' : 'password'}
                autoComplete="current-password"
                disabled={setupRequired || loading || mfaChallenge !== null}
              />
              <button
                type="button"
                className="absolute right-3 top-1/2 -translate-y-1/2 text-faint transition hover:text-muted disabled:cursor-not-allowed disabled:opacity-50"
                onClick={() => setShowPassword((value) => !value)}
                disabled={setupRequired || loading || mfaChallenge !== null}
                aria-label={showPassword ? t('login.hidePassword') : t('login.showPassword')}
              >
                {showPassword ? <EyeOff className="h-4 w-4" /> : <Eye className="h-4 w-4" />}
              </button>
            </div>
          </label>

          {mfaChallenge ? (
            <div className="grid gap-4 rounded-card border border-border bg-panel-soft px-4 py-4">
              <div>
                <p className="text-sm font-semibold text-ink">
                  {mfaChallenge.setupRequired ? t('login.mfa.setupTitle') : t('login.mfa.enterTitle')}
                </p>
                <p className="mt-1 text-xs leading-5 text-muted">
                  {mfaChallenge.setupRequired
                    ? t('login.mfa.setupDescription')
                    : t('login.mfa.enterDescription')}
                </p>
              </div>
              {mfaChallenge.setupRequired && mfaChallenge.qrDataURL ? (
                <div className="flex justify-center">
                  <img src={mfaChallenge.qrDataURL} alt={t('login.mfa.qrAlt')} className="h-44 w-44 rounded-lg border border-border bg-white p-2" />
                </div>
              ) : null}
              {mfaChallenge.setupRequired && mfaChallenge.mfaSecret ? (
                <div className="rounded-lg border border-border bg-panel px-3 py-2">
                  <p className="text-[10px] font-bold uppercase tracking-[0.16em] text-faint">{t('login.mfa.setupKey')}</p>
                  <p className="mt-1 break-all font-mono text-[12px] text-ink">{mfaChallenge.mfaSecret}</p>
                </div>
              ) : null}
              <label className="flex flex-col gap-1.5">
                <span className="text-sm font-semibold text-ink">{t('login.mfa.code')}</span>
                <input
                  className="h-10 rounded-control border border-border bg-panel px-3 text-sm text-ink outline-none transition focus:border-accent focus:ring-2 focus:ring-accent/20"
                  value={mfaCode}
                  onChange={(event) => setMFACode(event.target.value.replace(/\D/g, '').slice(0, 6))}
                  placeholder="000000"
                  inputMode="numeric"
                  autoComplete="one-time-code"
                  disabled={loading}
                />
              </label>
              <button
                type="button"
                onClick={() => {
                  setMFAChallenge(null)
                  setMFACode('')
                  setError('')
                }}
                className="justify-self-start text-xs font-semibold text-muted underline decoration-border underline-offset-4 transition hover:text-ink"
                disabled={loading}
              >
                {t('login.mfa.useAnotherAccount')}
              </button>
            </div>
          ) : null}

          {error ? <InlineAlert>{error}</InlineAlert> : null}

          <button
            type="submit"
            disabled={loginDisabled}
            className={cn(
              'mt-1 inline-flex h-10 items-center justify-center gap-2 rounded-control px-4 text-sm font-bold transition-colors',
              'bg-brand text-white hover:bg-brand/90 disabled:cursor-not-allowed disabled:opacity-50',
            )}
          >
            {loading ? <Loader2 className="h-4 w-4 animate-spin" /> : null}
            {loading ? t('login.signingIn') : mfaChallenge ? t('login.verifyAndSignIn') : t('login.signIn')}
          </button>
        </form>

        {!mfaChallenge ? (
          <>
            {ssoProviders.map((provider) => (
              <button
                key={provider.start_url}
                type="button"
                disabled={ssoDisabled}
                onClick={() => handleSSOLogin(provider.start_url)}
                className={cn(
                  'mt-3 inline-flex h-10 w-full items-center justify-center gap-2 rounded-control border border-border px-4 text-sm font-bold transition-colors',
                  'bg-panel text-ink hover:bg-panel-soft disabled:cursor-not-allowed disabled:opacity-50',
                )}
              >
                {ssoLoadingURL === provider.start_url ? <Loader2 className="h-4 w-4 animate-spin" /> : null}
                {ssoLoadingURL === provider.start_url ? t('login.redirecting') : t('login.signInWith', { provider: provider.display_name })}
              </button>
            ))}
            <button
              type="button"
              disabled={larkDisabled}
              onClick={() => {
                void handleLarkLogin()
              }}
              className={cn(
                'mt-3 inline-flex h-10 w-full items-center justify-center gap-2 rounded-control border border-border px-4 text-sm font-bold transition-colors',
                'bg-panel text-ink hover:bg-panel-soft disabled:cursor-not-allowed disabled:opacity-50',
              )}
            >
              {larkLoading ? <Loader2 className="h-4 w-4 animate-spin" /> : <img src={larkLogoUrl} alt="" className="h-5 w-5 rounded-full" />}
              {larkLoading ? t('login.redirecting') : t('login.signInWith', { provider: 'Lark' })}
            </button>
          </>
        ) : null}

        {setupCompleted === false ? (
          <div className="mt-6 rounded-card border border-border bg-panel-soft px-4 py-4">
            <p className="text-xs font-semibold uppercase tracking-[0.18em] text-faint">{t('login.setup.firstTime')}</p>
            <p className="mt-2 text-sm leading-6 text-muted">
              {t('login.setup.prefix')}{' '}
              <button
                type="button"
                onClick={() => navigate('/setup')}
                className="font-semibold text-ink underline decoration-border underline-offset-4 transition hover:text-accent hover:decoration-accent"
              >
                {t('login.setup.wizard')}
              </button>{' '}
              {' '}{t('login.setup.suffix')}
            </p>
          </div>
        ) : null}
      </div>
    </div>
  )
}

type Translate = (key: string) => string

function larkLoginErrorMessage(code: string, t: Translate) {
  if (code === 'access_denied') {
    return t('login.errors.larkCancelled')
  }
  if (code === 'user_disabled') {
    return t('login.errors.larkUserDisabled')
  }
  if (code === 'setup_required') {
    return t('login.errors.setupRequired')
  }
  return t('login.errors.larkFailed')
}

function ssoLoginErrorMessage(code: string, t: Translate) {
  if (code === 'access_denied') {
    return t('login.errors.ssoCancelled')
  }
  if (code === 'user_disabled') {
    return t('login.errors.ssoUserDisabled')
  }
  if (code === 'setup_required') {
    return t('login.errors.setupRequired')
  }
  if (code === 'account_not_found') {
    return t('login.errors.ssoAccountNotFound')
  }
  return t('login.errors.ssoFailed')
}
