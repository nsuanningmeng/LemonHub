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
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, vi } from 'vitest'

import { api } from '@/lib/api'

import { ToolCompatibility } from '../index'
import type { ToolOverview } from '../types'

export const path = '/api/channel/tool-compatibility'
export let data: ToolOverview
export let client: QueryClient

export function setupToolPage() {
  beforeEach(() => {
    client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    data = {
      history: [
        {
          id: 1,
          channel_id: 5,
          result: 'repair',
          upstream_protocol: 'gemini',
          reserved_tokens: 1024,
          tokens: 600,
          started_at: 1780000000,
          finished_at: 1780000012,
          timeout_seconds: 12,
        },
      ],
      used_tokens: 5000,
      channel_usage: { 5: 1500 },
      settings: {
        enabled: true,
        probes_enabled: true,
        daily_tokens: 70000,
        channel_daily_tokens: 30000,
        cooldown_hours: 24,
        gemini_only: true,
      },
    }
    vi.spyOn(api, 'get').mockImplementation(async (url) => {
      if (url === path) return { data: { success: true, data } }
      throw new Error('Unexpected request')
    })
    vi.spyOn(api, 'post').mockImplementation(async () => ({
      data: { success: true },
    }))
    vi.spyOn(api, 'put').mockImplementation(async () => ({
      data: { success: true },
    }))
  })
  afterEach(() => client.clear())
}

export function renderPage() {
  const router = createRouter({
    routeTree: createRootRoute({ component: ToolCompatibility }),
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
}

export async function openPage() {
  renderPage()
  await screen.findByText('Used or reserved today (UTC)', undefined, {
    timeout: 10000,
  })
  return userEvent.setup()
}
