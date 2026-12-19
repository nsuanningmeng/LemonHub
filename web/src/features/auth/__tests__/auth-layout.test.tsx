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
  type RouteComponent,
} from '@tanstack/react-router'
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { DEFAULT_DOCS_URL } from '@/lib/constants'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { AuthLayout } from '../auth-layout'
import { OAuthProviders } from '../components/oauth-providers'
import { ForgotPasswordForm } from '../forgot-password/components/forgot-password-form'
import { OtpForm } from '../otp/components/otp-form'
import { ResetPasswordConfirm } from '../reset-password-confirm'
import { UserAuthForm } from '../sign-in/components/user-auth-form'
import { SignUp } from '../sign-up'

const systemName =
  'LemonHub Enterprise International Research and Engineering Platform'
const providerName =
  'ExtremelyLongOrganizationIdentityProviderNameWithoutAnySpaces'
const originalConfig = useSystemConfigStore.getState()
let queryClient: QueryClient

function AuthLayoutFixture() {
  return (
    <AuthLayout>
      <section aria-label='Account access'>
        <h2>Sign in</h2>
        <OAuthProviders
          status={{ oidc_enabled: true, oidc_display_name: providerName }}
        />
      </section>
    </AuthLayout>
  )
}

function PasswordFormFixture() {
  return (
    <AuthLayout>
      <UserAuthForm />
    </AuthLayout>
  )
}

function ForgotPasswordFixture() {
  return (
    <AuthLayout>
      <ForgotPasswordForm />
    </AuthLayout>
  )
}

beforeEach(() => {
  localStorage.clear()
  queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  queryClient.setQueryData(['status'], { password_login_enabled: true })
  useSystemConfigStore.getState().setConfig({ systemName })
  useSystemConfigStore.getState().setLoading(false)
})

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  queryClient.clear()
  useSystemConfigStore.setState(originalConfig, true)
  localStorage.clear()
})

function renderAuthLayout(component: RouteComponent = AuthLayoutFixture) {
  const root = createRootRoute({ component })
  const router = createRouter({
    routeTree: root,
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  return render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
}

test('long provider names wrap inside an expanding button without widening the authentication form', async () => {
  renderAuthLayout()

  const label = await screen.findByText(`Continue with ${providerName}`)
  const provider = screen.getByRole('button', {
    name: `Continue with ${providerName}`,
  })
  expect(provider).toHaveClass(
    'h-auto',
    'min-h-11',
    'min-w-0',
    'whitespace-normal'
  )
  expect(label).toHaveClass('min-w-0', '[overflow-wrap:anywhere]')
})

test('long tenant branding stays bounded and the header stays in flow on short screens', async () => {
  renderAuthLayout()

  const home = await screen.findByRole('link', { name: 'Go to home' })
  expect(home).toHaveAttribute('title', systemName)
  expect(home).toHaveClass('min-w-0', 'max-w-full')
  expect(screen.getByText(systemName)).toHaveClass(
    'truncate',
    'md:[overflow-wrap:anywhere]'
  )
  expect(screen.getByRole('main')).toContainElement(
    screen.getByRole('region', { name: 'Account access' })
  )
  expect(home).toHaveAttribute('href', '/')
  const header = screen.getByRole('banner')
  expect(header).toContainElement(home)
  expect(header).not.toHaveClass('absolute')
  expect(screen.getByRole('main')).toHaveClass('min-w-0')
  expect(screen.getByRole('button', { name: 'Change language' })).toBeEnabled()
  expect(screen.getByRole('button', { name: 'Toggle theme' })).toBeEnabled()
})

test('the decorative illustration leaves short phones clear and switches to a separate column on desktop', async () => {
  const { container } = renderAuthLayout()
  await screen.findByRole('main')
  const illustration = container.querySelector(
    '[data-slot="auth-illustration"]'
  )
  expect(illustration).toHaveAttribute('aria-hidden', 'true')
  expect(illustration).toHaveClass(
    'hidden',
    '[@media(min-height:48rem)]:block',
    'lg:block',
    'lg:col-start-2'
  )
})

test('provider-only sign in shows the available method without a divider or password fields', async () => {
  queryClient.setQueryData(['status'], {
    password_login_enabled: false,
    oidc_enabled: true,
    oidc_display_name: providerName,
  })
  renderAuthLayout(PasswordFormFixture)

  expect(
    await screen.findByRole('button', { name: `Continue with ${providerName}` })
  ).toBeEnabled()
  expect(screen.queryByLabelText('Password')).not.toBeInTheDocument()
  expect(screen.queryByText('Or continue with')).not.toBeInTheDocument()
})

test('registration keeps password length guidance visible while the user types', async () => {
  const user = userEvent.setup()
  renderAuthLayout(SignUp)
  const password = await screen.findByLabelText('Password')
  await user.type(password, 'abc')
  expect(password).toHaveAccessibleDescription(
    expect.stringContaining('Characters needed: 5')
  )
})

test('when email verification is required the registration code field is labelled and controls can wrap', async () => {
  queryClient.setQueryData(['status'], { email_verification: true })
  renderAuthLayout(SignUp)
  const code = await screen.findByLabelText('Verification code')
  expect(code).toHaveAttribute('autocomplete', 'one-time-code')
  expect(screen.getByRole('button', { name: 'Send code' })).toBeDisabled()
  expect(screen.getByRole('button', { name: 'Send code' })).toHaveClass(
    'whitespace-normal'
  )
})

test('when password and external sign in coexist, consent gates external providers and policy links appear once', async () => {
  queryClient.setQueryData(['status'], {
    password_login_enabled: true,
    user_agreement_enabled: true,
    privacy_policy_enabled: true,
    oidc_enabled: true,
    oidc_display_name: providerName,
  })
  const user = userEvent.setup()
  renderAuthLayout(PasswordFormFixture)
  const external = await screen.findByRole('button', {
    name: `Continue with ${providerName}`,
  })
  expect(external).toBeDisabled()
  expect(screen.getByRole('link', { name: 'User Agreement' })).toHaveAttribute(
    'href',
    '/user-agreement'
  )
  expect(screen.getByRole('link', { name: 'Privacy Policy' })).toHaveAttribute(
    'href',
    '/privacy-policy'
  )

  const consent = screen.getByRole('checkbox')
  consent.focus()
  await user.keyboard(' ')
  expect(external).toBeEnabled()
  await user.tab()
  expect(screen.getByRole('link', { name: 'User Agreement' })).toHaveFocus()
})

const captchaForms = [
  ['sign-in', PasswordFormFixture],
  ['sign-up', SignUp],
  ['password recovery', ForgotPasswordFixture],
] as const

test.each(captchaForms)(
  'GeeTest on %s opens in a popup without a scrolling trigger row',
  async (_, Form) => {
    const initGeetest4 = vi.fn()
    vi.stubGlobal('initGeetest4', initGeetest4)
    queryClient.setQueryData(['status'], {
      turnstile_check: true,
      captcha_provider: 'geetest',
      geetest_captcha_id: 'auth-captcha',
    })

    const { container } = renderAuthLayout(Form)

    await waitFor(() =>
      expect(initGeetest4).toHaveBeenCalledWith(
        expect.objectContaining({ product: 'popup' }),
        expect.any(Function)
      )
    )
    const trigger = container.querySelector('[id^="geetest-"]')
    expect(trigger).toBeInTheDocument()
    expect(trigger?.closest('.overflow-x-auto')).toBeNull()
  }
)

test.each(captchaForms)(
  'Turnstile on %s remains horizontally scrollable on narrow screens',
  async (_, Form) => {
    vi.stubGlobal('turnstile', {
      render: (container: HTMLElement) => {
        const frame = document.createElement('iframe')
        frame.title = 'Turnstile'
        container.append(frame)
      },
    })
    queryClient.setQueryData(['status'], {
      turnstile_check: true,
      captcha_provider: 'turnstile',
      turnstile_site_key: 'auth-site-key',
    })

    renderAuthLayout(Form)

    const frame = await screen.findByTitle('Turnstile')
    expect(frame.closest('.overflow-x-auto')).toHaveClass('min-w-0')
  }
)

test('password recovery links can wrap beneath translated password labels without overlap', async () => {
  renderAuthLayout(PasswordFormFixture)

  const recovery = await screen.findByRole('link', { name: 'Forgot password?' })
  const label = screen.getByText('Password', { selector: 'label' })
  expect(recovery.parentElement).toContainElement(label)
  expect(recovery.parentElement).toHaveClass(
    'flex',
    'flex-wrap',
    'gap-x-3',
    'gap-y-1'
  )
  expect(recovery).not.toHaveClass('absolute')
})

test('translated password reset actions wrap and grow instead of forcing a wider form', async () => {
  renderAuthLayout(ForgotPasswordFixture)

  const submit = await screen.findByRole('button', { name: 'Send reset email' })
  expect(submit).toHaveClass(
    'h-auto',
    'min-h-11',
    'whitespace-normal',
    '[overflow-wrap:anywhere]'
  )
})

test('backup code entry permits switching back to the authenticator without keeping an incompatible code', async () => {
  const user = userEvent.setup()
  renderAuthLayout(OtpForm)
  await user.click(
    await screen.findByRole('button', { name: 'Use backup code' })
  )
  const backup = screen.getByLabelText('Backup Code')
  await user.type(backup, 'ABCD-EFGH')
  expect(
    screen.getByRole('button', { name: 'Verify and Sign In' })
  ).toBeEnabled()
  await user.click(
    screen.getByRole('button', { name: 'Use authenticator code' })
  )
  expect(screen.getByLabelText('Verification Code')).toHaveValue('')
  expect(
    screen.getByRole('button', { name: 'Verify and Sign In' })
  ).toBeDisabled()
})

test('a missing reset token shows an error and prevents confirmation while keeping the way back to sign in', async () => {
  renderAuthLayout(() => <ResetPasswordConfirm email='account@example.org' />)
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Invalid reset link'
  )
  expect(
    screen.getByRole('button', { name: 'auth.resetPasswordConfirm.confirm' })
  ).toBeDisabled()
  expect(screen.getByRole('button', { name: 'Back to login' })).toBeEnabled()
})

test('authentication keeps long forms in normal page flow and labels the form region', async () => {
  renderAuthLayout()
  const region = await screen.findByRole('region', { name: 'Authentication' })
  expect(region).toHaveClass('w-full', 'min-w-0')
  expect(region).not.toHaveClass('border', 'shadow-sm')
  expect(screen.getByRole('main')).toContainElement(region)
  const home = screen.getByRole('link', { name: 'Go to home' })
  expect(home).not.toHaveClass('absolute')
  expect(home.closest('.min-h-svh')).toHaveClass('min-w-0')
})

test.each([
  { configured: undefined, expected: DEFAULT_DOCS_URL },
  {
    configured: 'https://docs.example.test/start',
    expected: 'https://docs.example.test/start',
  },
  { configured: '/guide', expected: '/guide' },
  { configured: 'javascript:void(0)', expected: DEFAULT_DOCS_URL },
])(
  'authentication links to safe configured documentation ($configured)',
  async ({ configured, expected }) => {
    queryClient.setQueryData(['status'], { docs_link: configured })
    renderAuthLayout()
    const docs = await screen.findByRole('link', { name: 'Docs' })
    expect(docs).toHaveAttribute('href', expected)
    expect(docs).toHaveAttribute('rel', 'noopener noreferrer')
  }
)

test('disabled support destinations remain hidden even if a custom docs link reuses their path', async () => {
  queryClient.setQueryData(['status'], {
    docs_link: '/pricing',
    HeaderNavModules: JSON.stringify({
      pricing: { enabled: true, requireAuth: true },
      contact: false,
    }),
  })
  renderAuthLayout()
  await screen.findByRole('main')
  expect(
    screen.queryByRole('navigation', { name: 'Resources' })
  ).not.toBeInTheDocument()
})
