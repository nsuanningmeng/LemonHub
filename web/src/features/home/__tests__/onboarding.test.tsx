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
import { cleanup, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { Home } from '..'

const originalConfig = useSystemConfigStore.getState()
let client: QueryClient
async function renderHome(status: Record<string, unknown> = {}) {
  client = new QueryClient({
    defaultOptions: { queries: { enabled: false, retry: false } },
  })
  client.setQueryDefaults(['home-page-content'], { enabled: true })
  client.setQueryData(['status'], status)
  useSystemConfigStore.getState().setLoading(false)
  vi.spyOn(api, 'get').mockResolvedValue({ data: { success: true, data: '' } })
  const router = createRouter({
    routeTree: createRootRoute({ component: Home }),
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  await router.load()
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  return screen.findByRole('heading', { level: 1 })
}
afterEach(() => {
  cleanup()
  client.clear()
  useSystemConfigStore.setState(originalConfig, true)
  localStorage.clear()
  vi.restoreAllMocks()
})
test('new visitors can check model prices before creating their account', async () => {
  await renderHome()
  const main = screen.getByRole('main')
  expect(main).toHaveAttribute('id', 'main-content')
  const content = within(main)
  expect(content.getByRole('heading', { level: 1 })).toHaveAttribute(
    'id',
    'home-title'
  )
  expect(
    content.getByRole('link', { name: 'Models & pricing' })
  ).toHaveAttribute('href', '/pricing')
  expect(content.getByRole('link', { name: 'Start building' })).toHaveAttribute(
    'href',
    '/sign-up'
  )
})
test('a branded site keeps long headlines readable and routes closed registrations to sign in', async () => {
  const headline = 'ResearchPlatform'.repeat(10)
  const heading = await renderHome({
    home_title_line1: headline,
    home_title_line2: 'Model hub',
    home_badge: 'Labs',
    register_enabled: false,
  })
  expect(heading).toHaveTextContent(headline)
  expect(heading).toHaveTextContent('Model hub')
  expect(heading).toHaveClass('wrap-anywhere')
  expect(screen.getByText('Labs')).toBeVisible()
  expect(screen.getByRole('link', { name: 'Start building' })).toHaveAttribute(
    'href',
    '/sign-in'
  )
})
test('selecting an API protocol changes the example and copies its tenant endpoint', async () => {
  const user = userEvent.setup()
  await renderHome({ server_address: 'https://api.example.test/tenant/' })
  await user.click(screen.getByRole('tab', { name: 'Claude' }))
  const panel = screen.getByRole('tabpanel')
  expect(panel).toHaveTextContent('/v1/messages')
  await user.click(within(panel).getByRole('button', { name: 'Copy code' }))
  expect(await navigator.clipboard.readText()).toContain(
    'https://api.example.test/tenant/v1/messages'
  )
})
test('a visitor can pause and resume the provider strip and gateway motion together', async () => {
  const user = userEvent.setup()
  await renderHome()
  await user.click(screen.getByRole('button', { name: 'Pause animation' }))
  expect(screen.getByRole('main')).toHaveAttribute('data-paused', 'true')
  await user.click(screen.getByRole('button', { name: 'Resume animation' }))
  expect(screen.getByRole('main')).toHaveAttribute('data-paused', 'false')
})

test('a sub-site with a blank badge keeps its configured site title', async () => {
  await renderHome({ site_id: 7, home_badge: ' ', system_name: 'Lemon Lab' })
  expect(within(screen.getByRole('main')).getByText('Lemon Lab')).toBeVisible()
})

test('a restricted model catalog keeps the destination through sign in', async () => {
  await renderHome({
    HeaderNavModules: JSON.stringify({
      pricing: { enabled: true, requireAuth: true },
    }),
  })
  const href = screen
    .getByRole('link', { name: 'Models & pricing' })
    .getAttribute('href')
  const link = new URL(href ?? '', window.location.origin)
  expect(link.pathname).toBe('/sign-in')
  expect(link.searchParams.get('redirect')).toBe('/pricing')
  const vendor = screen.getByRole('link', { name: 'Browse Claude models' })
  const destination = new URL(
    vendor.getAttribute('href') || '',
    window.location.origin
  )
  expect(destination.pathname).toBe('/sign-in')
  expect(destination.searchParams.get('redirect')).toBe(
    '/pricing?vendor=Anthropic'
  )
})
test('disabling the catalog hides its link on the landing page', async () => {
  await renderHome({
    HeaderNavModules: JSON.stringify({
      pricing: { enabled: false, requireAuth: false },
    }),
  })
  expect(
    screen.queryByRole('link', { name: 'Models & pricing' })
  ).not.toBeInTheDocument()
  expect(
    screen.queryByRole('link', { name: 'Browse Gemini models' })
  ).not.toBeInTheDocument()
})

test('the provider strip exposes one keyboard link for each catalog vendor', async () => {
  await renderHome()
  const link = screen.getByRole('link', { name: 'Browse Gemini models' })
  expect(link).toHaveAttribute('href', '/pricing?vendor=Google')
  expect(link).not.toHaveAttribute('tabindex', '-1')
})

test('reduced motion presents one static provider list without playback controls', async () => {
  const matchMedia = window.matchMedia
  vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({
    ...matchMedia(query),
    matches: query.includes('prefers-reduced-motion'),
  }))
  await renderHome()
  expect(
    screen.queryByRole('button', { name: /animation/i })
  ).not.toBeInTheDocument()
  expect(screen.getAllByText('Gemini', { selector: 'a' })).toHaveLength(1)
})
