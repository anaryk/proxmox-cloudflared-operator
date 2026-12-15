import { type ReactNode, useEffect, useState } from 'react'

import { ApiError } from '../api/client'
import { useApp, useStore } from '../api/store'
import { About, notAffiliated } from '../app/About'
import { nextOf, ownPath } from '../app/next'
import { navigate } from '../app/router'
import { Button } from '../components/Button'
import { MarkIcon } from '../components/icons'
import { Untrusted } from '../components/Untrusted'
import { PasswordSignIn } from './SignInPassword'
import { refusal, RightsLink, TokenSignIn } from './SignInToken'

// The sentences of the codes pco web sends a browser back to /signin with,
// as /signin?error=<code>, when a sign-in at an identity provider failed.
const callbackErrors: Record<string, { text: string; rights?: boolean }> = {
  state: { text: 'The sign-in took too long or was started in another tab. Try again.' },
  denied: { text: 'The identity provider did not sign you in.' },
  refused: { text: 'Proxmox VE did not accept the sign-in.' },
  forbidden: { text: 'Your account has no access to pco.', rights: true },
  unreachable: { text: 'The identity provider or Proxmox VE could not be reached. Try again.' },
  config: { text: 'This sign-in is not set up correctly on the server; ask the admin of pco.' },
  limited: { text: 'Too many sign-ins from this address. Wait a minute, then try again.' },
}

// The error of the sign-in an identity provider sent back, which only
// /signin carries, as /signin?error=<code>.
function callbackError(): { text: string; rights?: boolean } | undefined {
  const { pathname, search } = window.location
  const code = pathname === '/signin' ? new URLSearchParams(search).get('error') : null
  if (code === null) return undefined
  return Object.hasOwn(callbackErrors, code) ? callbackErrors[code] : { text: 'The sign-in failed. Try again.' }
}

// dropCallbackError takes the code out of the address once it is shown.
function dropCallbackError(): void {
  const { pathname, search, hash } = window.location
  const params = new URLSearchParams(search)
  if (pathname !== '/signin' || !params.has('error')) return
  params.delete('error')
  const rest = params.toString()
  navigate(`${pathname}${rest ? `?${rest}` : ''}${hash ?? ''}`, true)
}

// returnPath is where the browser comes back to after a sign-in at an
// identity provider: the page asked for at /signin, else this page.
function returnPath(): string {
  const { pathname, search } = window.location
  if (pathname === '/signin') return nextOf(search)
  return ownPath(pathname) ? pathname + search : '/'
}

interface CardError {
  text: string
  rights?: boolean
  // a link to Proxmox VE's own page, where a session of it is made
  proxmox?: boolean
}

// SignInCard is the sign-in of the methods pco web offers: the buttons of
// the session of Proxmox VE, of its OpenID realms and of single sign-on
// first; the password of Proxmox VE and the API token behind a disclosure
// when a button is there too. It is the page at /signin and the dialog that
// opens over a page whose session ended.
export function SignInCard({ onSignedIn }: { onSignedIn?: () => void }) {
  const store = useStore()
  const unauth = useApp((s) => s.unauthenticated)
  const profile = useApp((s) => s.session?.profile)
  // why the page could not sign in by itself, as it loaded
  const authError = useApp((s) => s.authError)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<CardError | undefined>(callbackError)
  // once the user tried a sign-in here, its own outcome is said instead
  const [tried, setTried] = useState(false)
  const signedOut = store.signedOutHere()
  // The code is read as the card is made and leaves the address after.
  useEffect(dropCallbackError, [])
  // A page the browser brings back from its cache, with Back from the
  // provider, takes clicks again.
  useEffect(() => {
    const back = () => setBusy(false)
    window.addEventListener('pageshow', back)
    return () => window.removeEventListener('pageshow', back)
  }, [])

  // Without an answer yet, the methods of the profile the page last knew.
  const methods = unauth?.methods ?? (profile === 'appliance' ? ['password', 'token'] : ['ticket', 'token'])
  const ticket = methods.includes('ticket')
  const openid = methods.includes('openid') ? (unauth?.openid ?? []) : []
  const sso = methods.includes('oidc') ? (unauth?.sso ?? { label: 'SSO' }) : undefined
  const password = methods.includes('password')
  const token = methods.includes('token')
  const buttons = ticket || openid.length > 0 || sso !== undefined
  const host = window.location.hostname
  const proxmox = `https://${host.includes(':') ? `[${host}]` : host}:8006/`

  const signInTicket = async () => {
    setTried(true)
    setBusy(true)
    setError(undefined)
    try {
      await store.signInTicket()
      onSignedIn?.()
    } catch (e) {
      if (e instanceof ApiError && e.code === 'ticket_invalid' && !unauth?.ticket) {
        setError({ text: `This browser has no Proxmox VE session for ${host}. Sign in to Proxmox VE first, then try again.`, proxmox: true })
      } else {
        setError({ text: e instanceof ApiError ? refusal(e) : String(e), rights: e instanceof ApiError && e.code === 'forbidden' })
      }
    } finally {
      setBusy(false)
    }
  }

  // The sign-ins at an identity provider leave the page: the browser comes
  // back to returnPath once it is through.
  const leave = (start: string) => {
    setTried(true)
    setBusy(true)
    window.location.assign(`${start}return=${encodeURIComponent(returnPath())}`)
  }

  const shown: CardError | undefined =
    error ?? (!tried && authError ? { text: refusal(authError), rights: authError.code === 'forbidden' } : undefined)

  const local: ReactNode = (password || token) && (
    <>
      {password && <PasswordSignIn onSignedIn={onSignedIn} onTry={() => setTried(true)} />}
      {token &&
        (password ? (
          <details className="signin-more">
            <summary>Use an API token instead</summary>
            <TokenSignIn onSignedIn={onSignedIn} onTry={() => setTried(true)} />
          </details>
        ) : (
          <TokenSignIn onSignedIn={onSignedIn} onTry={() => setTried(true)} />
        ))}
    </>
  )
  const localLabel = password && token ? 'Use a Proxmox VE password or API token' : password ? 'Use a Proxmox VE password' : 'Use an API token'

  return (
    <div className="signin">
      {buttons && (
        <div className="signin-methods">
          {ticket && unauth?.ticket && (
            <p className="muted signin-note">
              {signedOut
                ? 'You are signed out of pco. You are still signed in to Proxmox VE in this browser.'
                : 'This browser is signed in to Proxmox VE.'}
            </p>
          )}
          {ticket && (
            <Button variant="primary" disabled={busy} onClick={() => void signInTicket()}>
              Sign in with Proxmox VE
            </Button>
          )}
          {openid.map((r) => (
            <Button
              key={r.realm}
              variant={ticket ? 'default' : 'primary'}
              disabled={busy}
              onClick={() => leave(`/api/session/openid/start?realm=${encodeURIComponent(r.realm)}&`)}
            >
              Sign in with {r.label || r.realm}
            </Button>
          ))}
          {sso !== undefined && (
            <Button variant={ticket || openid.length > 0 ? 'default' : 'primary'} disabled={busy} onClick={() => leave('/api/session/oidc/start?')}>
              Sign in with {sso.label || 'SSO'}
            </Button>
          )}
        </div>
      )}
      {shown !== undefined && (
        <p className="form-error signin-error" role="alert">
          <Untrusted text={shown.text} />
          {shown.proxmox && (
            <>
              {' '}
              <a href={proxmox} target="_blank" rel="noopener noreferrer">
                Open Proxmox VE
              </a>
            </>
          )}
          {shown.rights && (
            <>
              {' '}
              <RightsLink />
            </>
          )}
        </p>
      )}
      {local &&
        (buttons ? (
          <details className="signin-more">
            <summary>{localLabel}</summary>
            <div className="signin-local">{local}</div>
          </details>
        ) : (
          <div className="signin-local">{local}</div>
        ))}
    </div>
  )
}

// SignInHead is the mark and the name of pco above a sign-in.
export function SignInHead({ title = 'Sign in to pco' }: { title?: string }) {
  return (
    <div className="signin-head">
      <span className="signin-mark">
        <MarkIcon />
      </span>
      <h1>{title}</h1>
      <p className="muted">Cloudflare Tunnels for the guests of Proxmox VE</p>
    </div>
  )
}

// SignIn is the page at /signin.
export function SignIn({ onSignedIn }: { onSignedIn: () => void }) {
  const [about, setAbout] = useState(false)
  useEffect(() => {
    document.title = 'Sign in · pco'
  }, [])
  return (
    <main id="main" className="signin-page">
      <div className="card signin-card">
        <SignInHead />
        <SignInCard onSignedIn={onSignedIn} />
      </div>
      <footer className="signin-foot muted">
        {notAffiliated}{' '}
        <button type="button" className="linkbtn" onClick={() => setAbout(true)}>
          About pco
        </button>
      </footer>
      <About open={about} onClose={() => setAbout(false)} />
    </main>
  )
}
