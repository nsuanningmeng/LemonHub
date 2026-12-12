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
import { act, cleanup, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { usageLogSchema } from '../../data/schema'
import { UsageLogs } from '../../index'

let client: QueryClient

afterEach(() => {
  cleanup()
  client.clear()
  useAuthStore.getState().auth.reset()
  vi.restoreAllMocks()
})

it.each(['Only Mine', 'another account'])(
  'clears previous rows and totals while loading logs for %s',
  async (destination) => {
    const user = userEvent.setup()
    client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const auth = useAuthStore.getState().auth
    auth.setUser({
      id: 1,
      username: 'first',
      role: destination === 'Only Mine' ? 100 : 1,
    })

    let release!: () => void
    const pending = new Promise<void>((resolve) => {
      release = resolve
    })
    let switching = false
    vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
    const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
      if (!url.startsWith('/api/log')) {
        return { data: { success: true, data: {} } }
      }
      const original = !switching
      if (!original) await pending
      const log = usageLogSchema.parse({
        id: 1,
        user_id: 1,
        created_at: 1736000000,
        type: 2,
        content: '',
        token_name: original ? 'previous-key' : 'current-key',
      })
      const data = url.includes('/stat?')
        ? { rpm: original ? 713 : 917, tpm: 0, quota: 0 }
        : { items: [log], total: 1 }
      return { data: { success: true, data } }
    })
    const root = createRootRoute()
    const authRoute = createRoute({
      getParentRoute: () => root,
      id: '_authenticated',
    })
    const logs = createRoute({
      getParentRoute: () => authRoute,
      path: 'usage-logs/$section',
      component: UsageLogs,
    })
    const router = createRouter({
      routeTree: root.addChildren([authRoute.addChildren([logs])]),
      history: createMemoryHistory({ initialEntries: ['/usage-logs/common'] }),
    })
    await router.load()
    render(
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    )
    const responseWait = { timeout: 10_000 }
    await screen.findByText('previous-key', {}, responseWait)
    await screen.findByText('713', {}, responseWait)
    switching = true
    try {
      if (destination === 'Only Mine') {
        await user.click(screen.getByRole('tab', { name: 'Only Mine' }))
      } else {
        act(() => auth.setUser({ id: 2, username: 'second', role: 1 }))
      }
      expect.soft(screen.queryByText('previous-key')).not.toBeInTheDocument()
      expect.soft(screen.queryByText('713')).not.toBeInTheDocument()
    } finally {
      release()
    }
    expect(
      await screen.findByText('current-key', {}, responseWait)
    ).toBeVisible()
    expect(await screen.findByText('917', {}, responseWait)).toBeVisible()
    expect(get).toHaveBeenCalledWith(
      expect.stringMatching(/^\/api\/log\/self\?/)
    )
    expect(get).toHaveBeenCalledWith(
      expect.stringMatching(/^\/api\/log\/self\/stat\?/)
    )
  }
)
