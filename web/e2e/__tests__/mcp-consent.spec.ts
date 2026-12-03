/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { expect, test } from '@playwright/test'

test('returns from site SSO to a new consent document before granting the selected tools', async ({
  page,
  baseURL,
}) => {
  if (!baseURL) throw new Error('Missing browser test base URL')
  const site = new URL(baseURL).origin
  const handle = 'A'.repeat(43)
  const path = `/mcp-consent?request=${handle}`
  const callback = 'https://agent.example/return'
  const resource = `${site}/mcp`
  const expires = Math.floor(Date.now() / 1000) + 3600
  const session = {
    access_token: 'fixture',
    token_type: 'Bearer',
    access_expires_at: expires,
    user: { id: 3, role: 10, username: 'operator' },
    session: {
      sid: 'browser-fixture',
      current: true,
      login_method: 'oidc',
      ip: '127.0.0.1',
      user_agent: 'browser',
      created_at: 1,
      last_active_at: 1,
      expires_at: expires,
    },
  }
  const firstRevision = 'a'.repeat(64)
  const nextRevision = 'b'.repeat(64)
  const credentials = [
    {
      id: 7,
      name: 'Support',
      revision: firstRevision,
      oauth_enabled: true,
      scopes: ['ticket_detail'],
      expires_at: expires,
    },
  ]
  let signedIn = false
  let consentDocuments = 0
  let callbackReferrer: string | undefined
  const decisions: unknown[] = []

  await page.route('**/mcp-consent?*', async (route) => {
    // The production Go route serves the app shell with consent-specific headers.
    const response = await route.fetch({ url: `${site}/` })
    consentDocuments++
    await route.fulfill({
      response,
      headers: { ...response.headers(), 'referrer-policy': 'no-referrer' },
    })
  })
  await page.route('https://identity.example/**', async (route) => {
    expect(new URL(route.request().url()).searchParams.get('state')).toBe(
      'site-login-state'
    )
    await route.fulfill({
      status: 302,
      headers: {
        location: `${site}/oauth/oidc?state=site-login-state&code=site-login-code`,
      },
    })
  })
  await page.route('https://agent.example/**', async (route) => {
    callbackReferrer = route.request().headers().referer
    await route.fulfill({ body: 'Returned to the agent' })
  })
  await page.route('**/api/**', async (route) => {
    const req = route.request()
    let data: unknown = {}
    switch (new URL(req.url()).pathname) {
      case '/api/setup':
        data = { status: true }
        break
      case '/api/status':
        data = {
          system_name: 'Test',
          oidc_enabled: true,
          oidc_client_id: 'website',
          oidc_authorization_endpoint: 'https://identity.example/auth',
        }
        break
      case '/api/user/auth/refresh':
        if (!signedIn) {
          await route.fulfill({ status: 401, json: { success: false } })
          return
        }
        data = session
        break
      case '/api/oauth/state':
        data = 'site-login-state'
        break
      case '/api/oauth/oidc':
        signedIn = true
        data = session
        break
      case '/api/mcp/oauth/preview':
        data = {
          client_id: 'grok',
          scope: 'mcp',
          resource,
          redirect_uri: callback,
        }
        break
      case '/api/mcp-credentials/':
        data = {
          credentials,
          available_tools: ['ticket_detail', 'ticket_list'],
          oauth_client_id: 'grok',
          oauth_resource: resource,
        }
        break
      case '/api/mcp/oauth/consent':
        decisions.push(req.postDataJSON())
        if (decisions.length === 1) {
          credentials[0].revision = nextRevision
          credentials[0].scopes = ['ticket_list']
          await route.fulfill({
            status: 409,
            json: { error: 'credential_changed' },
          })
          return
        }
        data = { redirect_uri: `${callback}?code=issued&state=agent-state` }
        break
    }
    await route.fulfill({ json: { success: true, data } })
  })

  await page.goto(path)
  await page.getByRole('button', { name: 'Continue with OIDC' }).click()
  await page.waitForURL(`${site}${path}`, { waitUntil: 'domcontentloaded' })
  await expect(page.getByText('Signed in as operator')).toBeVisible({
    timeout: 15_000,
  })
  const approve = page.getByRole('button', { name: 'Authorize' })
  await expect(approve).toBeDisabled()
  await page.getByRole('radio', { name: 'Support' }).check()
  await expect(page.getByText('Read ticket messages')).toBeVisible()
  expect(consentDocuments).toBe(2)
  expect(decisions).toEqual([])
  await approve.click()
  await expect(
    page.getByText(
      'This connection changed. Select it again to review its current permissions.'
    )
  ).toBeVisible()
  await expect(approve).toBeDisabled()
  const connection = page.getByRole('radio', { name: 'Support' })
  await expect(connection).not.toBeChecked()
  expect(decisions).toEqual([
    {
      request: handle,
      approve: true,
      credential_id: 7,
      credential_revision: firstRevision,
    },
  ])
  await connection.check()
  await expect(page.getByText('List support tickets')).toBeVisible()
  await approve.click()
  await expect(page).toHaveURL(`${callback}?code=issued&state=agent-state`)
  expect(decisions).toEqual([
    {
      request: handle,
      approve: true,
      credential_id: 7,
      credential_revision: firstRevision,
    },
    {
      request: handle,
      approve: true,
      credential_id: 7,
      credential_revision: nextRevision,
    },
  ])
  expect(callbackReferrer).toBeUndefined()
})

test('loads a fresh sign-in document from the public site and preserves the same document between login steps', async ({
  page,
}) => {
  await page.route('**/api/**', async (route) => {
    const path = new URL(route.request().url()).pathname
    if (path === '/api/user/auth/refresh') {
      await route.fulfill({ status: 401, json: { success: false } })
      return
    }
    let data: unknown = ''
    if (path === '/api/setup') data = { status: true }
    if (path === '/api/status') {
      data = { password_login_enabled: true, system_name: 'Test' }
    }
    await route.fulfill({ json: { success: true, data } })
  })
  await page.goto('/')
  const signIn = page
    .getByRole('link', { name: 'Sign in', exact: true })
    .first()
  await expect(signIn).toBeVisible({ timeout: 15_000 })
  // A script loaded in the public document must lose access to sign-in inputs.
  await page.evaluate(() =>
    document.documentElement.setAttribute('data-public-document', 'true')
  )
  await signIn.click()
  await page.waitForURL('**/sign-in', { waitUntil: 'domcontentloaded' })
  await expect(page.getByLabel('Username or Email')).toBeVisible()
  await expect(page.locator('html')).not.toHaveAttribute(
    'data-public-document',
    'true'
  )
  await page.evaluate(() =>
    document.documentElement.setAttribute('data-login-document', 'true')
  )
  await page.getByRole('link', { name: 'Forgot password?' }).click()
  await expect(
    page.getByRole('button', { name: 'Send reset email' })
  ).toBeVisible()
  await expect(page.locator('html')).toHaveAttribute(
    'data-login-document',
    'true'
  )
})
