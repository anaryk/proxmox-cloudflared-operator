import { expect, test } from './fixtures'

// The sign-ins at a provider: an OpenID realm of Proxmox VE, whose ticket pco
// web obtains at the node, and pco's own single sign-on. The fake Proxmox VE
// is both providers, and signs in at once whoever comes.

test.use({ sso: true })

const signInPage = (page: import('@playwright/test').Page) => page.getByRole('heading', { level: 1, name: 'Sign in to pco' })

test('the buttons of the methods, and the token behind a disclosure', async ({ page }) => {
  await page.goto('/routes')
  await expect(signInPage(page)).toBeVisible()
  const methods = page.locator('.signin-methods button')
  await expect(methods).toHaveText(['Sign in with Proxmox VE', 'Sign in with Company SSO', 'Sign in with Example ID'])
  await expect(page.getByLabel('API token', { exact: true })).toBeHidden()
})

test('an OpenID realm of Proxmox VE signs in and comes back to the page asked for', async ({ page }) => {
  await page.goto('/routes')
  await page.getByRole('button', { name: 'Sign in with Company SSO' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Routes' })).toBeVisible()
  await expect(page).toHaveURL(/\/routes$/)
  await page.getByRole('button', { name: /user menu$/ }).click()
  await expect(page.locator('.menu-who')).toContainText('olga@sso')
})

test('single sign-on signs in and comes back to the page asked for, with nothing of the provider in the address', async ({ page }) => {
  await page.goto('/guests')
  await page.getByRole('button', { name: 'Sign in with Example ID' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Guests' })).toBeVisible()
  await expect(page).toHaveURL(/\/guests$/)
})

test('a callback with a state of no sign-in is refused, and the page says so', async ({ page, watch }) => {
  watch.allow(/^console error on \S+: Failed to load resource: the server responded with a status of 401\b/)
  await page.goto('/api/session/oidc/callback?code=forged&state=forged')
  await expect(signInPage(page)).toBeVisible()
  await expect(page.getByRole('alert')).toHaveText('The sign-in took too long or was started in another tab. Try again.')
  await expect(page).not.toHaveURL(/error=/)
})
