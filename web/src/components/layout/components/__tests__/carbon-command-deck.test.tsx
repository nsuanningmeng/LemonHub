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
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { cleanup, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, test } from 'vitest'

import { DirectionProvider } from '@/context/direction-provider'
import { ThemeCustomizationProvider } from '@/context/theme-customization-provider'
import { ThemeProvider } from '@/context/theme-provider'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { AuthenticatedLayout } from '../authenticated-layout'

const originalConfig = useSystemConfigStore.getState()
let client: QueryClient

beforeEach(() => {
  Object.defineProperty(window, 'innerWidth', {
    configurable: true,
    value: 1440,
  })
  Object.defineProperty(HTMLElement.prototype, 'getAnimations', {
    configurable: true,
    value: () => [],
  })
  localStorage.clear()
  document.cookie = 'sidebar_state=; max-age=0; path=/'
  client = new QueryClient({
    defaultOptions: { queries: { enabled: false, retry: false } },
  })
  client.setQueryData(['status'], {
    system_name: 'LemonHub',
    site_id: 0,
    chats: [],
  })
})

afterEach(() => {
  cleanup()
  client.clear()
  localStorage.clear()
  document.cookie = 'sidebar_state=; max-age=0; path=/'
  useAuthStore.getState().auth.reset()
  useSystemConfigStore.setState(originalConfig, true)
})

async function renderDeck(path: string, role: number, siteId = 0) {
  client.setQueryData(['status'], {
    system_name: siteId > 0 ? 'Citrus Sub-Site' : 'LemonHub',
    site_id: siteId,
    chats: [],
  })
  client.setQueryData(['rewards', 1, 'summary'], { pending_count: 2 })
  useAuthStore.getState().auth.setUser({
    id: 1,
    username: 'operator',
    role,
    quota: 5000000,
  })

  const root = createRootRoute({
    component: () => (
      <AuthenticatedLayout>
        <div>Active workspace body</div>
      </AuthenticatedLayout>
    ),
  })
  const routeTree = root.addChildren([
    createRoute({ getParentRoute: () => root, path: '/keys' }),
    createRoute({ getParentRoute: () => root, path: '/usage-logs/common' }),
    createRoute({ getParentRoute: () => root, path: '/site-admin' }),
    createRoute({ getParentRoute: () => root, path: '/channels' }),
  ])
  const router = createRouter({
    routeTree,
    history: createMemoryHistory({ initialEntries: [path] }),
  })
  await router.load()
  render(
    <QueryClientProvider client={client}>
      <ThemeProvider>
        <ThemeCustomizationProvider>
          <DirectionProvider>
            <RouterProvider router={router} />
          </DirectionProvider>
        </ThemeCustomizationProvider>
      </ThemeProvider>
    </QueryClientProvider>
  )
  return router
}

test('standard user sees task domains without operator or agent consoles', async () => {
  await renderDeck('/keys', ROLE.USER)
  const domainNav = await screen.findByRole('navigation', {
    name: 'Domain navigation',
  })
  expect(
    within(domainNav).getByRole('link', { name: /Build/ })
  ).toHaveAttribute('aria-current', 'page')
  expect(
    within(domainNav).queryByRole('link', { name: /Operations/ })
  ).toBeNull()
  expect(
    within(domainNav).queryByRole('link', { name: /Agent Console/ })
  ).toBeNull()

  const subRail = screen.getByRole('navigation', {
    name: 'Workspace navigation',
  })
  expect(
    within(subRail).getByRole('link', { name: 'API Keys' })
  ).toHaveAttribute('aria-current', 'page')
})

test('sub-site agent owner gets the dedicated Agent Console domain and reseller badge', async () => {
  await renderDeck('/site-admin', ROLE.SITE_ADMIN, 8)
  const domainNav = await screen.findByRole('navigation', {
    name: 'Domain navigation',
  })
  expect(
    within(domainNav).getByRole('link', { name: /Agent Console/ })
  ).toHaveAttribute('aria-current', 'page')
  expect(screen.getByText('Reseller')).toBeVisible()
})

test('platform super admin sees categorized Operations sub-rail on /channels and can switch domains', async () => {
  const user = userEvent.setup()
  await renderDeck('/channels', ROLE.SUPER_ADMIN)
  const subRail = await screen.findByRole('navigation', {
    name: 'Workspace navigation',
  })
  expect(
    within(subRail).getByRole('link', { name: 'Channels' })
  ).toHaveAttribute('aria-current', 'page')
  expect(
    within(subRail).getByRole('link', { name: 'System Settings' })
  ).toBeInTheDocument()

  const domainNav = screen.getByRole('navigation', {
    name: 'Domain navigation',
  })
  await user.click(
    within(domainNav).getByRole('link', { name: /Wallet & Logs/ })
  )
  expect(
    await within(subRail).findByRole('link', { name: /My Rewards/ })
  ).toHaveTextContent('2')
})
