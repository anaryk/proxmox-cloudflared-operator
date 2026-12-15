import { type FormEvent, useState } from 'react'

import { ApiError } from '../api/client'
import { explain } from '../api/errors'
import { useStore } from '../api/store'
import { Button } from '../components/Button'
import { Field } from '../components/Field'
import { Untrusted } from '../components/Untrusted'
import { docsUrl } from '../app/docs'

// RightsLink is where the documentation says which privileges pco asks for,
// shown beside a refusal for missing rights only.
export function RightsLink() {
  return (
    <a href={docsUrl('web-ui.md#who-may-do-what')} target="_blank" rel="noopener noreferrer">
      Which rights does pco need?
    </a>
  )
}

// The refusals of a sign-in the web process words best itself: which
// address or account was refused, and for how long.
const ownWords = new Set(['ticket_invalid', 'forbidden', 'invalid', 'rate_limited', 'second_factor', 'second_factor_key'])

// refusal is the sentence for a refused sign-in: the web process's own
// words, but for what the page says better.
export function refusal(e: ApiError): string {
  if (e.code === 'forbidden' && e.missing === 'Sys.Audit') return 'This user has no Sys.Audit on /: pco cannot show it anything.'
  if (e.code === 'invalid' && e.field === 'token') return 'This is not an API token of the form user@realm!tokenid=secret.'
  if (ownWords.has(e.code)) return e.message.charAt(0).toUpperCase() + e.message.slice(1)
  return explain(e).text
}

// TokenSignIn is the sign-in with a pasted API token, in both profiles. The
// rights a token needs are in the documentation, which the refusal of a
// token without them links.
export function TokenSignIn({ onSignedIn, onTry }: { onSignedIn?: () => void; onTry?: () => void }) {
  const store = useStore()
  const [token, setToken] = useState('')
  const [shown, setShown] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<{ text: string; rights: boolean }>()

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    onTry?.()
    setBusy(true)
    setError(undefined)
    try {
      await store.signInToken(token.trim())
      setToken('')
      onSignedIn?.()
    } catch (err) {
      setError(err instanceof ApiError ? { text: refusal(err), rights: err.code === 'forbidden' } : { text: String(err), rights: false })
    } finally {
      setBusy(false)
    }
  }

  return (
    <form className="signin-form" onSubmit={(e) => void submit(e)} aria-label="Sign in with an API token">
      <Field
        label="API token"
        hint={
          <>
            A token of Proxmox VE, <span className="mono">user@realm!tokenid=secret</span>.
          </>
        }
        error={
          error !== undefined ? (
            <>
              <Untrusted text={error.text} />
              {error.rights && (
                <>
                  {' '}
                  <RightsLink />
                </>
              )}
            </>
          ) : undefined
        }
      >
        {(control) => (
          <span className="secret">
            <input
              {...control}
              type={shown ? 'text' : 'password'}
              autoComplete="off"
              spellCheck={false}
              value={token}
              onChange={(e) => setToken(e.target.value)}
            />
            <Button small aria-pressed={shown} onClick={() => setShown(!shown)}>
              {shown ? 'Hide' : 'Show'}
            </Button>
          </span>
        )}
      </Field>
      <Button type="submit" variant="primary" disabled={busy || token.trim() === ''}>
        {busy ? 'Signing in…' : 'Sign in'}
      </Button>
    </form>
  )
}
