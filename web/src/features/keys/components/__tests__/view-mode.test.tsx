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
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { ApiKeysProvider } from '../api-keys-provider'
import { ApiKeysTable } from '../api-keys-table'

const key = {
  id: 1,
  name: 'deployment'.repeat(8),
  key: '••••test',
  status: 1,
  remain_quota: 100,
  used_quota: 300,
  unlimited_quota: false,
  expired_time: -1,
  created_time: 1,
  accessed_time: 0,
  model_limits_enabled: false,
  group: 'default',
}
let client: QueryClient

afterEach(() => {
  cleanup()
  client.clear()
  localStorage.clear()
  vi.restoreAllMocks()
})

async function renderKeys() {
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
  vi.spyOn(api, 'get').mockImplementation(async (url) => ({
    data: {
      success: true,
      data: url.startsWith('/api/token/?')
        ? {
            total: 2,
            items: [
              key,
              { ...key, id: 2, name: 'local', unlimited_quota: true },
            ],
          }
        : {},
    },
  }))
  const reveal = vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: { key: 'fixture-only' } },
  })
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const root = createRootRoute()
  const auth = createRoute({ getParentRoute: () => root, id: '_authenticated' })
  const keys = createRoute({
    getParentRoute: () => auth,
    path: 'keys/',
    component: () => (
      <ApiKeysProvider>
        <ApiKeysTable />
      </ApiKeysProvider>
    ),
  })
  const router = createRouter({
    routeTree: root.addChildren([auth.addChildren([keys])]),
    history: createMemoryHistory({ initialEntries: ['/keys/'] }),
  })
  await router.load()
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  await screen.findByText(key.name)
  return reveal
}

it('opens key details by keyboard without fetching the secret and displays remaining quota for limited keys only', async () => {
  const user = userEvent.setup()
  const reveal = await renderKeys()
  const card = within(screen.getByRole('article', { name: key.name }))
  expect(card.getByRole('heading')).toHaveClass('wrap-anywhere')
  expect(
    card.getByRole('progressbar', { name: 'Remaining quota' })
  ).toHaveAttribute('aria-valuenow', '25')
  expect(
    within(screen.getByRole('article', { name: 'local' })).queryByRole(
      'progressbar'
    )
  ).toBeNull()
  const details = card.getByRole('button', { name: 'Details', expanded: false })
  details.focus()
  await user.keyboard('{Enter}')
  expect(details).toHaveAttribute('aria-expanded', 'true')
  expect(card.getByText('IP Restriction')).toBeVisible()
  expect(card.getByRole('button', { name: 'Copy API key' })).toBeEnabled()
  expect(reveal).not.toHaveBeenCalled()
  await user.click(card.getByRole('button', { name: 'sk-••••test' }))
  expect(await screen.findByDisplayValue('sk-fixture-only')).toBeVisible()
})

it('keeps the selected key and masked value when switching cards to table and back', async () => {
  const user = userEvent.setup()
  await renderKeys()
  const card = within(screen.getByRole('article', { name: key.name }))
  await user.click(card.getByRole('checkbox'))
  expect(
    screen.getByRole('button', { name: 'Copy selected keys' })
  ).toBeEnabled()
  await user.click(screen.getByRole('button', { name: 'Table view' }))
  expect(screen.getByRole('button', { name: 'Table view' })).toHaveAttribute(
    'aria-pressed',
    'true'
  )
  expect(
    within(screen.getByRole('row', { name: /deployment/ })).getByRole(
      'checkbox'
    )
  ).toBeChecked()
  await user.click(screen.getByRole('button', { name: 'Card view' }))
  const selected = within(screen.getByRole('article', { name: key.name }))
  expect(selected.getByRole('checkbox')).toBeChecked()
  expect(selected.getByRole('button', { name: 'sk-••••test' })).toBeVisible()
})
