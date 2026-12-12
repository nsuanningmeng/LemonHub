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
import {
  act,
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { OverviewDashboard } from '../overview-dashboard'

let client: QueryClient
const getAnimationsDescriptor = Object.getOwnPropertyDescriptor(
  HTMLElement.prototype,
  'getAnimations'
)

beforeEach(() => {
  Object.defineProperty(HTMLElement.prototype, 'getAnimations', {
    configurable: true,
    value: () => [],
  })
  vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({
    matches: query === '(prefers-reduced-motion)',
    media: query,
    onchange: null,
    addListener: () => undefined,
    removeListener: () => undefined,
    addEventListener: () => undefined,
    removeEventListener: () => undefined,
    dispatchEvent: () => false,
  }))
  localStorage.clear()
  useAuthStore.getState().auth.setUser({
    id: 1,
    username: 'member',
    role: 1,
    quota: 500000,
    request_count: 1,
  })
  client = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  })
  client.setQueryData(['status'], {
    api_info_enabled: false,
    announcements_enabled: true,
    announcements: [{ id: 1, content: 'Local tenant announcement' }],
    faq_enabled: false,
    uptime_kuma_enabled: false,
  })
  client.setQueryData(
    ['dashboard', 'overview', 'api-keys', 1],
    [{ id: 1, name: 'App', key: 'masked', status: 1 }]
  )
  client.setQueryData(
    ['dashboard', 'overview', 'user-models', 1],
    ['test-model']
  )
  vi.spyOn(api, 'get').mockResolvedValue({ data: { success: true, data: [] } })
})

afterEach(() => {
  cleanup()
  if (getAnimationsDescriptor) {
    Object.defineProperty(
      HTMLElement.prototype,
      'getAnimations',
      getAnimationsDescriptor
    )
  } else {
    Reflect.deleteProperty(HTMLElement.prototype, 'getAnimations')
  }
  client.clear()
  useAuthStore.getState().auth.reset()
  localStorage.clear()
})

function renderOverview() {
  const router = createRouter({
    routeTree: createRootRoute({ component: OverviewDashboard }),
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  return render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
}

test('a long display name stays readable by wrapping within the overview greeting', async () => {
  const displayName = 'WWWWWWWWWWWWWWWWWWWW'
  useAuthStore.getState().auth.setUser({
    id: 1,
    username: 'member',
    display_name: displayName,
    role: 1,
  })
  renderOverview()

  const greeting = await screen.findByText(new RegExp(displayName))
  expect(greeting).toBeVisible()
  expect(greeting).toHaveClass('wrap-anywhere')
})

test('completed setup uses a compact toggle, restores focus after hiding, and preserves announcements', async () => {
  const user = userEvent.setup()
  renderOverview()
  const toggle = await screen.findByRole('button', { name: 'Setup guide' })
  expect(toggle).toHaveAttribute('aria-expanded', 'false')
  expect(screen.queryByText('Setup guide complete')).not.toBeInTheDocument()
  expect(
    screen.getByRole('button', { name: /Local tenant announcement/ })
  ).toBeVisible()
  toggle.focus()
  await user.keyboard('{Enter}')
  expect(toggle).toHaveAttribute('aria-expanded', 'true')
  expect(
    screen.getByRole('heading', {
      name: 'Build on your API gateway in minutes',
    })
  ).toBeVisible()
  screen.getByRole('button', { name: 'Hide setup guide' }).focus()
  await user.keyboard(' ')
  expect(toggle).toHaveFocus()
  expect(toggle).toHaveAttribute('aria-expanded', 'false')
  expect(
    screen.queryByRole('heading', {
      name: 'Build on your API gateway in minutes',
    })
  ).not.toBeInTheDocument()
  expect(localStorage.getItem('dashboard_overview_setup_guide_expanded')).toBe(
    'collapsed'
  )
  await user.click(
    screen.getByRole('button', { name: /Local tenant announcement/ })
  )
  expect(await screen.findByRole('dialog')).toBeVisible()
})

test('an unfinished manually collapsed setup retains its progress and expand action', async () => {
  useAuthStore.getState().auth.setUser({
    id: 1,
    username: 'member',
    role: 1,
    quota: 0,
    request_count: 0,
  })
  client.setQueryData(['dashboard', 'overview', 'api-keys', 1], [])
  localStorage.setItem('dashboard_overview_setup_guide_expanded', 'collapsed')
  const user = userEvent.setup()
  renderOverview()
  const showGuide = await screen.findByRole('button', {
    name: 'Show setup guide',
  })
  expect(screen.getByText('Setup progress: 0/3')).toBeVisible()
  await user.click(showGuide)
  expect(
    await screen.findByRole('button', { name: 'Hide setup guide' })
  ).toHaveAttribute('aria-expanded', 'true')
})

test('completed onboarding keeps workspace shortcuts reachable and hides administrator routes for members', async () => {
  renderOverview()
  const shortcuts = await screen.findByRole('region', {
    name: 'Workspace shortcuts',
  })
  expect(
    within(shortcuts).getByRole('link', { name: 'API Keys' })
  ).toHaveAttribute('href', '/keys')
  expect(
    within(shortcuts).getByRole('link', { name: /Usage Logs/ })
  ).toHaveAttribute('href', '/usage-logs')
  expect(
    within(shortcuts).getByRole('link', { name: /Pricing/ })
  ).toHaveAttribute('href', '/pricing')
  expect(
    within(shortcuts).queryByRole('link', { name: /Channels/ })
  ).not.toBeInTheDocument()
  expect(screen.getByRole('button', { name: 'Setup guide' })).toHaveAttribute(
    'aria-expanded',
    'false'
  )
  expect(screen.getByRole('link', { name: 'Open playground' })).toHaveAttribute(
    'href',
    '/playground'
  )
  expect(
    screen.getByRole('region', { name: 'Usage at a glance' })
  ).toBeVisible()
})

test('an administrator can reach channel management from persistent workspace shortcuts', async () => {
  useAuthStore.getState().auth.setUser({
    id: 1,
    username: 'admin',
    role: 10,
    quota: 500000,
    request_count: 1,
  })
  client.setQueryData(['dashboard-perf-metrics-summary', 24], {
    data: { models: [] },
  })
  renderOverview()
  const shortcuts = await screen.findByRole('region', {
    name: 'Workspace shortcuts',
  })
  expect(
    within(shortcuts).getByRole('link', { name: /Channels/ })
  ).toHaveAttribute('href', '/channels')
})

test('disabled navigation modules are removed from overview links and onboarding while account data stays visible', async () => {
  localStorage.setItem('dashboard_overview_setup_guide_expanded', 'expanded')
  client.setQueryData(['status'], {
    api_info_enabled: false,
    announcements_enabled: false,
    faq_enabled: false,
    uptime_kuma_enabled: false,
    SidebarModulesAdmin: JSON.stringify({
      console: { enabled: true, token: false, log: false },
      personal: { enabled: true, topup: false },
      chat: { enabled: true, playground: false },
    }),
  })
  renderOverview()
  await screen.findByRole('region', { name: 'Usage at a glance' })
  expect(
    screen
      .queryAllByRole('link')
      .filter((link) =>
        ['/keys', '/wallet', '/usage-logs', '/playground'].includes(
          link.getAttribute('href') ?? ''
        )
      )
  ).toHaveLength(0)
  expect(
    screen.queryByRole('button', { name: 'Setup guide' })
  ).not.toBeInTheDocument()
  expect(
    screen.queryByRole('region', { name: 'Setup guide' })
  ).not.toBeInTheDocument()
  expect(screen.getByRole('link', { name: 'Pricing' })).toBeVisible()
})

test('status content changes replace visible dashboard panels without reloading the page', async () => {
  renderOverview()
  expect(
    await screen.findByRole('region', { name: 'Announcements' })
  ).toBeVisible()
  await act(async () => {
    client.setQueryData(['status'], {
      announcements_enabled: false,
      api_info_enabled: true,
      api_info: [
        {
          route: 'Regional endpoint',
          url: 'https://example.test/v1',
          description: 'Tenant route',
          color: 'blue',
        },
      ],
      faq_enabled: true,
      faq: [
        {
          id: 1,
          question: 'How do I connect?',
          answer: 'Use your regional endpoint.',
        },
      ],
      uptime_kuma_enabled: false,
    })
  })
  expect(
    screen.queryByRole('region', { name: 'Announcements' })
  ).not.toBeInTheDocument()
  expect(screen.getByRole('region', { name: 'API Info' })).toBeVisible()
  expect(screen.getByText('Regional endpoint')).toBeVisible()
  expect(
    screen.getByRole('button', { name: 'How do I connect?' })
  ).toBeVisible()
})

test('the open setup guide keeps long request details readable and copies the complete authorized request', async () => {
  const endpoint = 'https://regional-endpoint-with-a-long-name.example.test/v1'
  const model = 'provider/production-reasoning-model-with-a-long-name'
  localStorage.setItem('dashboard_overview_setup_guide_expanded', 'expanded')
  client.setQueryData(['status'], {
    api_info_enabled: true,
    api_info: [{ route: 'Production', url: endpoint }],
    announcements_enabled: false,
    faq_enabled: false,
    uptime_kuma_enabled: false,
  })
  client.setQueryData(['dashboard', 'overview', 'user-models', 1], [model])
  const user = userEvent.setup()
  const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
  vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: { key: 'actual-authorized-key' } },
  })
  renderOverview()
  const preview = await screen.findByRole('region', {
    name: 'First API request',
  })
  const request = within(preview).getByText(
    (_, element) =>
      element?.tagName === 'CODE' &&
      element.textContent?.includes(model) === true
  )
  expect(request).toHaveTextContent(`${endpoint}/chat/completions`)
  expect(request.closest('pre')).toHaveClass('overflow-x-auto')
  expect(request).not.toHaveTextContent('actual-authorized-key')
  await user.click(
    within(preview).getByRole('button', { name: 'Copy curl with full API key' })
  )
  const confirm = await screen.findByRole('alertdialog')
  expect(confirm).toHaveTextContent(new URL(endpoint).origin)
  expect(api.post).not.toHaveBeenCalled()
  expect(copy).not.toHaveBeenCalled()
  await user.click(within(confirm).getByRole('button', { name: 'Continue' }))
  expect(copy).toHaveBeenCalledWith(
    expect.stringContaining('Bearer sk-actual-authorized-key')
  )
  expect(copy).toHaveBeenCalledWith(expect.stringContaining(model))
})

test('the overview keeps the balance visible and can retry unavailable usage', async () => {
  let usageAvailable = false
  vi.mocked(api.get).mockImplementation(async (url) => ({
    data: {
      success: url !== '/api/data/self' || usageAvailable,
      data: [],
    },
  }))
  renderOverview()
  const retry = await screen.findByRole('button', { name: 'Retry' })
  expect(screen.getByText('Credit remaining')).toBeVisible()
  expect(screen.getByText('--')).toBeVisible()
  expect(screen.queryByText('No recent usage')).not.toBeInTheDocument()

  usageAvailable = true
  await userEvent.click(retry)
  expect(await screen.findByText('No recent usage')).toBeVisible()
  expect(
    screen.queryByRole('button', { name: 'Retry' })
  ).not.toBeInTheDocument()
})

test('usage and request cards open their 24-hour trend with the keyboard and restore focus without fetching again', async () => {
  const get = vi.mocked(api.get).mockResolvedValue({
    data: {
      success: true,
      data: [
        { created_at: Math.floor(Date.now() / 1000), quota: 500000, count: 3 },
      ],
    },
  })
  const user = userEvent.setup()
  renderOverview()
  const usage = await screen.findByRole('button', {
    name: /Usage by time of day/,
  })
  const requests = screen.getByRole('button', {
    name: /Requests by time of day/,
  })

  for (const [trigger, label] of [
    [usage, 'Usage by time of day'],
    [requests, 'Requests by time of day'],
  ] as const) {
    trigger.focus()
    await user.keyboard('{Enter}')
    const dialog = await screen.findByRole('dialog', {
      name: 'Workspace activity',
    })
    expect(
      await within(dialog).findByRole('img', { name: label })
    ).toBeVisible()
    await user.keyboard('{Escape}')
    await waitFor(() => expect(trigger).toHaveFocus())
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  }

  expect(
    get.mock.calls.filter(([url]) => url === '/api/data/self')
  ).toHaveLength(1)
})

test('collapsing an unfinished setup returns keyboard focus to its expand button', async () => {
  client.setQueryData(['dashboard', 'overview', 'api-keys', 1], [])
  const user = userEvent.setup()
  renderOverview()
  const hide = await screen.findByRole('button', { name: 'Hide setup guide' })
  hide.focus()
  await user.keyboard('{Enter}')
  const show = screen.getByRole('button', { name: 'Show setup guide' })
  expect(show).toHaveFocus()
  expect(show).toHaveAttribute('aria-expanded', 'false')
  await user.keyboard('{Enter}')
  expect(
    await screen.findByRole('button', { name: 'Hide setup guide' })
  ).toHaveFocus()
})

test('a key that is enabled but expired does not unlock real request copying', async () => {
  client.setQueryData(
    ['dashboard', 'overview', 'api-keys', 1],
    [{ id: 4, key: 'masked', name: 'Expired', status: 1, effective_status: 3 }]
  )
  localStorage.setItem('dashboard_overview_setup_guide_expanded', 'expanded')
  renderOverview()
  await screen.findByRole('heading', { name: 'First API request' })
  expect(screen.queryByText('Secured')).not.toBeInTheDocument()
  expect(screen.getByText('Needs API key')).toBeVisible()
})

test('an account without an available model cannot copy a request with an invented model', async () => {
  client.setQueryData(['dashboard', 'overview', 'user-models', 1], [])
  localStorage.setItem('dashboard_overview_setup_guide_expanded', 'expanded')
  renderOverview()
  await screen.findByRole('heading', { name: 'First API request' })
  expect(
    screen.queryByRole('button', { name: /Copy.*curl/i })
  ).not.toBeInTheDocument()
  expect(screen.getByText('No models available')).toBeVisible()
})

test('copying a runnable request identifies the secret before any credentials are retrieved', async () => {
  localStorage.setItem('dashboard_overview_setup_guide_expanded', 'expanded')
  const reveal = vi.spyOn(api, 'post')
  renderOverview()
  await screen.findByRole('heading', { name: 'First API request' })
  expect(
    screen.getByRole('button', { name: 'Copy curl with full API key' })
  ).toBeVisible()
  expect(reveal).not.toHaveBeenCalled()
})

test('request copying preserves quotes in a model ID and leaves the preview masked', async () => {
  const user = userEvent.setup()
  client.setQueryData(
    ['dashboard', 'overview', 'user-models', 1],
    ["creator's-model"]
  )
  localStorage.setItem('dashboard_overview_setup_guide_expanded', 'expanded')
  const reveal = vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: { key: 'testing-value' } },
  })
  renderOverview()
  const button = await screen.findByRole('button', {
    name: 'Copy curl with full API key',
  })
  await user.click(button)
  expect(reveal).toHaveBeenCalledWith('/api/token/1/key')
  const request = await navigator.clipboard.readText()
  expect(request).toContain('sk-testing-value')
  expect(request).toContain("creator'\\''s-model")
  expect(screen.queryByText(/sk-testing-value/)).not.toBeInTheDocument()
})

test('switching accounts removes the previous key and model from the open guide', async () => {
  localStorage.setItem('dashboard_overview_setup_guide_expanded', 'expanded')
  renderOverview()
  await screen.findByText('App')
  expect(screen.getByText('test-model')).toBeVisible()
  await act(async () => {
    useAuthStore.getState().auth.setUser({ id: 2, username: 'other', role: 1 })
  })
  expect(screen.queryByText('App')).not.toBeInTheDocument()
  expect(screen.queryByText('test-model')).not.toBeInTheDocument()
  expect(
    screen.queryByRole('button', { name: 'Copy curl with full API key' })
  ).not.toBeInTheDocument()
})

test('a credential-bearing or insecure external endpoint falls back to the current site', async () => {
  localStorage.setItem('dashboard_overview_setup_guide_expanded', 'expanded')
  client.setQueryData(['status'], {
    api_info_enabled: true,
    api_info: [
      { route: 'Production', url: 'http://name:password@external.example/v1' },
    ],
    announcements_enabled: false,
    faq_enabled: false,
    uptime_kuma_enabled: false,
  })
  renderOverview()
  const preview = await screen.findByRole('region', {
    name: 'First API request',
  })
  expect(preview).toHaveTextContent(
    `${window.location.origin}/v1/chat/completions`
  )
  expect(preview).not.toHaveTextContent('external.example')
  expect(preview).not.toHaveTextContent('password')
})

test('restricted channel reads, hidden keys and disabled pricing do not expose shortcuts or request tokens', async () => {
  useAuthStore.getState().auth.setUser({
    id: 2,
    username: 'operator',
    role: 10,
    permissions: { admin_permissions: { channel: { read: false } } },
  })
  client.setQueryData(['dashboard-perf-metrics-summary', 24], {
    data: { models: [] },
  })
  client.setQueryData(['status'], {
    api_info_enabled: false,
    announcements_enabled: false,
    faq_enabled: false,
    uptime_kuma_enabled: false,
    SidebarModulesAdmin: JSON.stringify({
      console: { enabled: true, token: false },
    }),
    HeaderNavModules: JSON.stringify({ pricing: { enabled: false } }),
  })
  renderOverview()
  const shortcuts = await screen.findByRole('region', {
    name: 'Workspace shortcuts',
  })
  expect(
    within(shortcuts).queryByRole('link', { name: /Channels|API Keys|Pricing/ })
  ).not.toBeInTheDocument()
  expect(
    vi.mocked(api.get).mock.calls.some(([url]) => url.startsWith('/api/token/'))
  ).toBe(false)
})
