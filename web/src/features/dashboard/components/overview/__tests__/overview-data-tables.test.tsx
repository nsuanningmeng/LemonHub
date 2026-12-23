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
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import { OverviewDataTables } from '../overview-data-tables'

let client: QueryClient

beforeEach(() => {
  client = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  })
  client.setQueryData(['status'], {})
  useSystemConfigStore
    .getState()
    .setConfig({ currency: { ...DEFAULT_CURRENCY_CONFIG } })
  useAuthStore.getState().auth.setUser({
    id: 1,
    username: 'member',
    role: 1,
    quota: 500000,
    request_count: 8,
  })
})

afterEach(() => {
  cleanup()
  client.clear()
  vi.restoreAllMocks()
  useAuthStore.getState().auth.reset()
  useSystemConfigStore
    .getState()
    .setConfig({ currency: { ...DEFAULT_CURRENCY_CONFIG } })
})

function renderTables() {
  const router = createRouter({
    routeTree: createRootRoute({ component: OverviewDataTables }),
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  return render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
}

test('aggregates 24h model breakdown with totals and lists recent API requests', async () => {
  const nowSec = Math.floor(Date.now() / 1000)
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/data/self') {
      return {
        data: {
          success: true,
          data: [
            {
              created_at: nowSec - 120,
              model_name: 'claude-sonnet-4-6',
              count: 5,
              token_used: 12000,
              quota: 150000,
            },
            {
              created_at: nowSec - 60,
              model_name: 'claude-sonnet-4-6',
              count: 3,
              token_used: 8000,
              quota: 100000,
            },
            {
              created_at: nowSec - 30,
              model_name: 'gpt-5.4',
              count: 2,
              token_used: 5000,
              quota: 250000,
            },
          ],
        },
      }
    }
    if (url === '/api/log/self') {
      return {
        data: {
          success: true,
          data: {
            items: [
              {
                id: 901,
                user_id: 1,
                created_at: nowSec - 15,
                type: 2,
                content: '',
                model_name: 'claude-sonnet-4-6',
                token_name: 'Prod App',
                prompt_tokens: 1500,
                completion_tokens: 400,
                use_time: 2.4,
                quota: 25000,
              },
            ],
            total: 1,
          },
        },
      }
    }
    return { data: { success: true, data: [] } }
  })

  renderTables()

  const modelRegion = await screen.findByRole('region', {
    name: '24h Model Usage',
  })
  expect(
    await within(modelRegion).findByText('claude-sonnet-4-6')
  ).toBeVisible()
  expect(within(modelRegion).getByText('gpt-5.4')).toBeVisible()
  expect(within(modelRegion).getByText('Total')).toBeVisible()
  expect(within(modelRegion).getByText('25.0K')).toBeVisible()

  const recentRegion = await screen.findByRole('region', {
    name: 'Recent Requests',
  })
  expect(await within(recentRegion).findByText('Prod App')).toBeVisible()
  expect(within(recentRegion).getByText('1.5K / 400')).toBeVisible()
  expect(within(recentRegion).getByText('2.4s')).toBeVisible()
})

test('hides the recent requests table and skips /api/log/self when usage logs module is disabled', async () => {
  const nowSec = Math.floor(Date.now() / 1000)
  client.setQueryData(['status'], {
    SidebarModulesAdmin: JSON.stringify({
      console: { enabled: true, log: false },
    }),
  })
  const getSpy = vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: [
        {
          created_at: nowSec,
          model_name: 'gpt-5.4',
          count: 1,
          token_used: 500,
          quota: 10000,
        },
      ],
    },
  })

  renderTables()

  const modelRegion = await screen.findByRole('region', {
    name: '24h Model Usage',
  })
  expect(await within(modelRegion).findByText('gpt-5.4')).toBeVisible()
  expect(
    screen.queryByRole('region', { name: 'Recent Requests' })
  ).not.toBeInTheDocument()
  expect(getSpy.mock.calls.some(([url]) => url === '/api/log/self')).toBe(false)
})
