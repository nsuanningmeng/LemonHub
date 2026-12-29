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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { Toaster, toast } from 'sonner'
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { AuthLayout } from '../auth-layout'
import { TermsFooter } from '../components/terms-footer'
import { UserAuthForm } from '../sign-in/components/user-auth-form'
import { SignUpForm } from '../sign-up/components/sign-up-form'
import type { SystemStatus } from '../types'

const clients: QueryClient[] = []
afterEach(() => {
  clients.splice(0).forEach((client) => client.clear())
  toast.dismiss()
  localStorage.clear()
  vi.unstubAllGlobals()
})

async function renderConfiguration(
  status: SystemStatus,
  mode: 'sign-in' | 'sign-up' = 'sign-in'
) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  })
  clients.push(client)
  client.setQueryData(['status'], status)
  const root = createRootRoute({
    component: () => (
      <AuthLayout>
        {mode === 'sign-up' ? <SignUpForm /> : <UserAuthForm />}
        <Toaster />
        <TermsFooter status={status} variant={mode} />
      </AuthLayout>
    ),
  })
  const router = createRouter({
    routeTree: root,
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  await router.load()
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  await screen.findByRole('region', { name: 'Authentication' })
  return userEvent.setup()
}

test.each([{ enabled: false }, { enabled: true, requireAuth: true }])(
  'restricted pricing %j removes the catalog link from the authentication header',
  async (pricing) => {
    await renderConfiguration({
      HeaderNavModules: JSON.stringify({ pricing }),
    })
    expect(
      screen.queryByRole('link', { name: 'Explore models' })
    ).not.toBeInTheDocument()
  }
)

test('OAuth-only login hides password and recovery controls while consent gates the enabled provider', async () => {
  const user = await renderConfiguration({
    password_login_enabled: false,
    github_oauth: true,
    user_agreement_enabled: true,
  })
  expect(screen.queryByLabelText('Username or Email')).not.toBeInTheDocument()
  expect(
    screen.queryByRole('link', { name: 'Forgot password?' })
  ).not.toBeInTheDocument()
  expect(
    screen.getByRole('button', { name: /Continue with GitHub/ })
  ).toBeDisabled()
  await user.click(screen.getByRole('checkbox'))
  expect(
    screen.getByRole('button', { name: /Continue with GitHub/ })
  ).toBeEnabled()
})

test('disabled legal policies and login providers do not leave inactive controls on the password form', async () => {
  await renderConfiguration({
    password_login_enabled: true,
    passkey_login: false,
    github_oauth: false,
    user_agreement_enabled: false,
    privacy_policy_enabled: false,
  })
  expect(screen.getByLabelText('Username or Email')).toBeVisible()
  expect(screen.queryByRole('checkbox')).not.toBeInTheDocument()
  expect(
    screen.queryByRole('link', { name: 'Privacy Policy' })
  ).not.toBeInTheDocument()
  expect(
    screen.queryByRole('button', { name: 'Sign in with Passkey' })
  ).not.toBeInTheDocument()
  expect(
    screen.queryByRole('button', { name: /Continue with GitHub/ })
  ).not.toBeInTheDocument()
})

test('enabled passkey on an unsupported device explains why its action is unavailable', async () => {
  vi.stubGlobal('PublicKeyCredential', undefined)
  await renderConfiguration({
    password_login_enabled: false,
    passkey_login: true,
  })
  await waitFor(() =>
    expect(
      screen.getByRole('button', { name: 'Sign in with Passkey' })
    ).toBeDisabled()
  )
  expect(
    screen.getByText('Passkey is not supported on this device.')
  ).toBeVisible()
})

test.each([{ register_enabled: false }, { self_use_mode_enabled: true }])(
  'unavailable public registration %j removes credential and OAuth registration actions',
  async (configuration) => {
    await renderConfiguration(
      { ...configuration, github_oauth: true },
      'sign-up'
    )
    expect(screen.queryByLabelText('Username')).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'Create account' })
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: /Continue with GitHub/ })
    ).not.toBeInTheDocument()
    expect(
      screen.getByText('Registration is currently unavailable.')
    ).toBeVisible()
  }
)

test('OAuth-only registration hides password controls while retaining consent and the enabled provider', async () => {
  const user = await renderConfiguration(
    {
      register_enabled: true,
      password_register_enabled: false,
      github_oauth: true,
      privacy_policy_enabled: true,
    },
    'sign-up'
  )
  expect(screen.queryByLabelText('Username')).not.toBeInTheDocument()
  expect(
    screen.queryByRole('button', { name: 'Create account' })
  ).not.toBeInTheDocument()
  expect(
    screen.getByRole('button', { name: /Continue with GitHub/ })
  ).toBeDisabled()
  await user.click(screen.getByRole('checkbox'))
  expect(
    screen.getByRole('button', { name: /Continue with GitHub/ })
  ).toBeEnabled()
})

test('disabling OAuth registration leaves password registration available without provider actions', async () => {
  await renderConfiguration(
    {
      register_enabled: true,
      password_register_enabled: true,
      oauth_register_enabled: false,
      github_oauth: true,
    },
    'sign-up'
  )
  expect(screen.getByLabelText('Username')).toBeVisible()
  expect(screen.getByRole('button', { name: 'Create account' })).toBeEnabled()
  expect(
    screen.queryByRole('button', { name: /Continue with GitHub/ })
  ).not.toBeInTheDocument()
})

test('enabling passkey on a supported browser keeps legal consent required before the action becomes available', async () => {
  vi.stubGlobal('PublicKeyCredential', {
    isConditionalMediationAvailable: async () => true,
  })
  const user = await renderConfiguration({
    password_login_enabled: false,
    passkey_login: true,
    user_agreement_enabled: true,
  })
  const passkey = screen.getByRole('button', { name: 'Sign in with Passkey' })
  expect(passkey).toBeDisabled()
  await user.click(screen.getByRole('checkbox'))
  await waitFor(() => expect(passkey).toBeEnabled())
  expect(
    screen.queryByText('Passkey is not supported on this device.')
  ).not.toBeInTheDocument()
})

test('disabling every sign-in method displays an explanation instead of an empty authentication form', async () => {
  await renderConfiguration({
    password_login_enabled: false,
    passkey_login: false,
  })
  expect(screen.getByRole('status')).toHaveTextContent(
    'Sign-in is currently unavailable. Please contact support.'
  )
  expect(
    within(screen.getByRole('region', { name: 'Authentication' })).queryByRole(
      'button'
    )
  ).not.toBeInTheDocument()
})

test('registration checks confirmation exactly and reports a mismatch once', async () => {
  const user = await renderConfiguration(
    { register_enabled: true, password_register_enabled: true },
    'sign-up'
  )
  await user.type(screen.getByLabelText('Password'), 'Forest7!Lake')
  const confirmation = screen.getByLabelText('Confirm password')
  await user.type(confirmation, 'forest7!Lake')
  expect(confirmation).toHaveAccessibleDescription(
    expect.stringContaining('Passwords do not match')
  )
  await user.click(screen.getByRole('button', { name: 'Create account' }))
  await waitFor(() =>
    expect(confirmation).toHaveAttribute('aria-invalid', 'true')
  )
  expect(screen.getAllByText('Passwords do not match')).toHaveLength(1)
  const password = screen.getByLabelText('Password')
  await user.clear(password)
  await user.type(password, 'forest7!Lake')
  await waitFor(() =>
    expect(confirmation).toHaveAccessibleDescription(
      expect.stringContaining('Passwords match')
    )
  )
})

test('after a registration code request the confirmation is conditional and immediate resend is disabled', async () => {
  let resolve!: (response: { data: { success: boolean } }) => void
  const pending = new Promise<{ data: { success: boolean } }>((done) => {
    resolve = done
  })
  vi.spyOn(api, 'get').mockReturnValue(pending)
  const user = await renderConfiguration(
    { data: { email_verification: true } },
    'sign-up'
  )
  await user.click(screen.getByLabelText('Email (required for verification)'))
  await user.paste('signup@example.test')
  await user.click(screen.getByRole('button', { name: 'Send code' }))
  expect(screen.getByRole('button', { name: 'Create account' })).toBeDisabled()
  resolve({ data: { success: true } })
  expect(
    await screen.findByText(
      'If this email is available for registration, we will send a verification code.'
    )
  ).toBeVisible()
  expect(screen.getByRole('button', { name: /^Resend/ })).toBeDisabled()
})

test.each(['sign-in', 'sign-up'] as const)(
  '%s renders local provider icons without loading external configuration as images',
  async (mode) => {
    const providers = [
      ' GitLab ',
      'https://example.test/image.svg',
      '<i>unsafe</i>',
      'constructor',
    ]
    await renderConfiguration(
      {
        custom_oauth_providers: providers.map((icon, id) => ({
          id,
          name: `Provider ${id}`,
          slug: `provider-${id}`,
          icon,
          client_id: 'id',
          authorization_endpoint: 'https://example.test/oauth',
          scopes: '',
        })),
      },
      mode
    )
    for (const [index, icon] of providers.entries()) {
      const button = screen.getByRole('button', {
        name: new RegExp(`Provider ${index}`),
      })
      expect(
        button.querySelector('svg[aria-hidden="true"]')
      ).toBeInTheDocument()
      expect(button.querySelector('img, i')).toBeNull()
      if (index > 0) expect(button).not.toHaveTextContent(icon.trim())
    }
    expect(
      screen
        .getByRole('button', { name: /Provider 0/ })
        .querySelector('svg title')
    ).toHaveTextContent('GitLab')
  }
)
