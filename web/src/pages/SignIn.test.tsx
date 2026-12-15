import { fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'

import { ApiError } from '../api/client'
import { AppStore, StoreProvider } from '../api/store'
import type { Unauthenticated } from '../api/types.gen'
import session from '../fixtures/session.json'
import unauthenticated from '../fixtures/unauthenticated.json'
import { flush, memoryStorage } from '../test/store'
import { SignIn } from './SignIn'

function storeWith(reply: (method: string, path: string, body: unknown) => unknown, signedOut = false) {
  const sessionStorage = memoryStorage()
  if (signedOut) sessionStorage.setItem('pco.signedOut', '1')
  return new AppStore({
    storages: { session: sessionStorage, local: memoryStorage() },
    request: async (method, path, body) => {
      const got = reply(method, path, body)
      if (got instanceof ApiError) throw got
      return { status: 200, body: got } as never
    },
    share: () => ({ close: () => {}, resume: () => {}, leading: () => true }),
  })
}

// signedOutWith renders the sign-in page of a web process that answers
// without a session with unauth.
async function signedOutWith(unauth: Unauthenticated & Record<string, unknown>) {
  const calls: string[] = []
  const store = storeWith((method, path) => {
    calls.push(`${method} ${path}`)
    return new ApiError(401, unauth)
  })
  await store.loadSession()
  render(
    <StoreProvider store={store}>
      <SignIn onSignedIn={() => {}} />
    </StoreProvider>,
  )
  return calls
}

afterEach(() => {
  vi.restoreAllMocks()
  window.history.replaceState(null, '', '/')
})

test('after a sign-out: still signed in to Proxmox VE, and a button to sign in with it', async () => {
  const calls: string[] = []
  const store = storeWith((method, path) => {
    calls.push(`${method} ${path}`)
    return path === '/api/session' ? new ApiError(401, unauthenticated) : session
  }, true)
  await store.loadSession()
  const signedIn = vi.fn()
  render(
    <StoreProvider store={store}>
      <SignIn onSignedIn={signedIn} />
    </StoreProvider>,
  )
  expect(screen.getByRole('heading', { level: 1, name: 'Sign in to pco' })).toBeTruthy()
  expect(screen.getByText('You are signed out of pco. You are still signed in to Proxmox VE in this browser.')).toBeTruthy()
  expect(calls).toEqual(['GET /api/session'])
  fireEvent.click(screen.getByRole('button', { name: 'Sign in with Proxmox VE' }))
  await flush()
  expect(calls).toEqual(['GET /api/session', 'POST /api/session/ticket'])
  expect(signedIn).toHaveBeenCalled()
})

test('a ticket Proxmox VE refused as the page loaded is said on the page', async () => {
  const refused = 'Proxmox VE did not accept the session of this browser; sign in to Proxmox VE again'
  const store = storeWith((_m, path) => (path === '/api/session' ? new ApiError(401, unauthenticated) : new ApiError(401, { error: refused, code: 'ticket_invalid' })))
  await store.loadSession()
  expect(store.get().auth).toBe('signed-out')
  render(
    <StoreProvider store={store}>
      <SignIn onSignedIn={() => {}} />
    </StoreProvider>,
  )
  expect(screen.getByRole('alert').textContent).toBe(refused)
})

test('without a session of Proxmox VE, the button says where to make one', async () => {
  const store = storeWith((_m, path) =>
    path === '/api/session'
      ? new ApiError(401, { ...unauthenticated, ticket: false })
      : new ApiError(401, { error: 'this browser has no Proxmox VE session for this name', code: 'ticket_invalid' }),
  )
  await store.loadSession()
  render(
    <StoreProvider store={store}>
      <SignIn onSignedIn={() => {}} />
    </StoreProvider>,
  )
  // nothing is said before the user tries
  expect(screen.queryByRole('alert')).toBeNull()
  expect(screen.queryByRole('link', { name: 'Open Proxmox VE' })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Sign in with Proxmox VE' }))
  await flush()
  expect(screen.getByRole('alert').textContent).toContain(`This browser has no Proxmox VE session for ${window.location.hostname}.`)
  expect(screen.getByRole('link', { name: 'Open Proxmox VE' }).getAttribute('href')).toBe(`https://${window.location.hostname}:8006/`)
})

test('a token: behind a disclosure, hidden by default, its refusal at the field with the rights', async () => {
  const store = storeWith((_m, path) =>
    path === '/api/session/token' ? new ApiError(403, { error: 'pco needs Sys.Audit on /', code: 'forbidden', missing: 'Sys.Audit' }) : new ApiError(401, { ...unauthenticated, ticket: false }),
  )
  await store.loadSession()
  render(
    <StoreProvider store={store}>
      <SignIn onSignedIn={() => {}} />
    </StoreProvider>,
  )
  const summary = screen.getByText('Use an API token')
  expect(summary.tagName).toBe('SUMMARY')
  expect(summary.closest('details')?.open).toBe(false)
  fireEvent.click(summary)
  const field = screen.getByLabelText('API token') as HTMLInputElement
  expect(field.type).toBe('password')
  expect(field.autocomplete).toBe('off')
  fireEvent.click(screen.getByRole('button', { name: 'Show' }))
  expect(field.type).toBe('text')
  // no commands before a sign-in: the rights are a link away, shown with a refusal for them
  expect(document.querySelectorAll('pre').length).toBe(0)
  expect(screen.queryByRole('link', { name: 'Which rights does pco need?' })).toBeNull()
  fireEvent.change(field, { target: { value: 'alice@pve!pco=00000000-0000-0000-0000-000000000000' } })
  fireEvent.click(screen.getByRole('button', { name: 'Sign in' }))
  expect(await screen.findByText('This user has no Sys.Audit on /: pco cannot show it anything.')).toBeTruthy()
  expect(field.getAttribute('aria-invalid')).toBe('true')
  expect(screen.getByRole('link', { name: 'Which rights does pco need?' }).getAttribute('href')).toContain('docs/web-ui.md#who-may-do-what')
  expect(screen.getByText(/not affiliated with Proxmox Server Solutions GmbH or Cloudflare, Inc\./)).toBeTruthy()
})

test('the OpenID realms of Proxmox VE and single sign-on are buttons that leave for the provider', async () => {
  window.history.replaceState(null, '', '/signin?next=%2Froutes%3Fzone%3Da')
  const assign = vi.spyOn(window.location, 'assign').mockImplementation(() => {})
  const calls = await signedOutWith({
    code: 'unauthenticated',
    methods: ['ticket', 'openid', 'oidc', 'token'],
    ticket: false,
    openid: [{ realm: 'corp', label: 'Corporate directory' }],
    sso: { label: 'Example ID' },
  })
  const methods = [...document.querySelectorAll('.signin-methods button')].map((b) => b.textContent)
  expect(methods).toEqual(['Sign in with Proxmox VE', 'Sign in with Corporate directory', 'Sign in with Example ID'])
  fireEvent.click(screen.getByRole('button', { name: 'Sign in with Corporate directory' }))
  expect(assign).toHaveBeenLastCalledWith('/api/session/openid/start?realm=corp&return=%2Froutes%3Fzone%3Da')
  // the page is busy until it leaves, and takes clicks again when Back brings it back
  expect((screen.getByRole('button', { name: 'Sign in with Example ID' }) as HTMLButtonElement).disabled).toBe(true)
  window.dispatchEvent(new Event('pageshow'))
  await flush()
  fireEvent.click(screen.getByRole('button', { name: 'Sign in with Example ID' }))
  expect(assign).toHaveBeenLastCalledWith('/api/session/oidc/start?return=%2Froutes%3Fzone%3Da')
  // nothing went to pco web but the question of the session
  expect(calls).toEqual(['GET /api/session'])
})

test('a return path that leaves the page is not handed on', async () => {
  window.history.replaceState(null, '', '/signin?next=%2F%2Fevil.example')
  const assign = vi.spyOn(window.location, 'assign').mockImplementation(() => {})
  await signedOutWith({ code: 'unauthenticated', methods: ['oidc'], ticket: false, sso: { label: 'SSO' } })
  fireEvent.click(screen.getByRole('button', { name: 'Sign in with SSO' }))
  expect(assign).toHaveBeenLastCalledWith('/api/session/oidc/start?return=%2F')
})

test('with single sign-on alone there is one button and nothing to disclose', async () => {
  await signedOutWith({ code: 'unauthenticated', methods: ['oidc'], ticket: false, sso: { label: 'SSO' } })
  expect(screen.getAllByRole('button').map((b) => b.textContent)).toEqual(['Sign in with SSO', 'About pco'])
  expect(document.querySelector('details')).toBeNull()
  expect(screen.queryByLabelText('API token')).toBeNull()
})

test('the error a provider sent the browser back with is said once, and leaves the address', async () => {
  window.history.replaceState(null, '', '/signin?next=%2Froutes&error=forbidden')
  await signedOutWith({ code: 'unauthenticated', methods: ['oidc', 'token'], ticket: false, sso: { label: 'SSO' } })
  expect(screen.getByRole('alert').textContent).toBe('Your account has no access to pco. Which rights does pco need?')
  expect(window.location.search).toBe('?next=%2Froutes')
})

test('an error code pco web does not send is said as a failure, not echoed', async () => {
  window.history.replaceState(null, '', '/signin?error=%3Cb%3Eyou+were+hacked%3C%2Fb%3E')
  await signedOutWith({ code: 'unauthenticated', methods: ['oidc'], ticket: false, sso: { label: 'SSO' } })
  expect(screen.getByRole('alert').textContent).toBe('The sign-in failed. Try again.')
  expect(window.location.search).toBe('')
})

test('a password and a token with a button too: both behind one disclosure', async () => {
  await signedOutWith({
    code: 'unauthenticated',
    methods: ['password', 'openid', 'token'],
    ticket: false,
    realms: ['pve'],
    openid: [{ realm: 'corp', label: '' }],
  })
  expect(screen.getByRole('button', { name: 'Sign in with corp' })).toBeTruthy()
  expect(screen.getByText('Use a Proxmox VE password or API token').tagName).toBe('SUMMARY')
  expect(screen.getByLabelText('User')).toBeTruthy()
})

test('too many sign-ins started is said as a wait', async () => {
  window.history.replaceState(null, '', '/signin?error=limited')
  await signedOutWith({ code: 'unauthenticated', methods: ['oidc'], ticket: false, sso: { label: 'SSO' } })
  expect(screen.getByRole('alert').textContent).toBe('Too many sign-ins from this address. Wait a minute, then try again.')
})

test('an error in the address of another page is not the sign-in’s, and stays', async () => {
  window.history.replaceState(null, '', '/routes?error=forbidden')
  await signedOutWith({ code: 'unauthenticated', methods: ['oidc'], ticket: false, sso: { label: 'SSO' } })
  expect(screen.queryByRole('alert')).toBeNull()
  expect(window.location.search).toBe('?error=forbidden')
})
