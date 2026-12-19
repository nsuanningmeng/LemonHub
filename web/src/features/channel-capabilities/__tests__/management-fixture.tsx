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

import { ChannelCapabilities } from '../index'
import type { Capabilities, Profile } from '../types'

export const path = '/api/channel/capabilities'
export const passiveDefaults = {
  behavior_mode: 'auto',
  require_json: false,
  required_text: '',
  forbidden_text: '',
  reply_language: '',
  required_tool: '',
  behavior_retest: false,
} as const
export const profile: Profile = {
  ...passiveDefaults,
  id: 4,
  channel_id: 5,
  channel_name: 'Artemis',
  model: 'unit-chat',
  upstream_model: 'unit-chat-v1',
  protocol: 'chat',
  strategy: 'monitor',
  key_fingerprint: '',
  config_version: 3,
  context_limit: 0,
  reserve_tokens: 0,
  reinforce_at: 0,
  reminder: '',
  probe_target: 8192,
  auto_probe: false,
  initial_probe_mode: 'on_demand',
  locked: false,
  state: 'unknown',
  verified_tokens: 0,
  failed_tokens: 0,
  instruction_tokens: 0,
  observed_tokens: 0,
  samples: 0,
  anomalies: 0,
  unknown_samples: 0,
  consecutive: 0,
  last_observed_at: 0,
  last_probe_at: 0,
  running_until: 0,
  probe_count: 0,
  probe_tokens: 0,
  last_result: '',
}
export let data: Capabilities
let client: QueryClient

export function setupCapabilityPage() {
  beforeEach(() => {
    client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    data = {
      profiles: [{ ...profile }],
      history: [],
      used_today: 5000,
      channel_usage: { 5: 1500 },
      settings: {
        enabled: true,
        probes_enabled: true,
        daily_tokens: 70000,
        channel_daily_tokens: 30000,
        cooldown_hours: 24,
        anomaly_threshold: 3,
      },
    }
    vi.spyOn(api, 'get').mockImplementation(async (url) => {
      if (url === path) return { data: { success: true, data } }
      if (url === '/api/channel') {
        return {
          data: {
            success: true,
            data: {
              items: [
                {
                  id: 5,
                  name: 'Artemis',
                  models: 'unit-chat,unit-chat-v2',
                  channel_info: {
                    is_multi_key: true,
                    multi_key_size: 102,
                    multi_key_status_list: { 100: 2 },
                  },
                },
              ],
            },
          },
        }
      }
      throw new Error('Unexpected request')
    })
    vi.spyOn(api, 'post').mockImplementation(async () => ({
      data: { success: true },
    }))
    vi.spyOn(api, 'put').mockImplementation(async () => ({
      data: { success: true },
    }))
    vi.spyOn(api, 'delete').mockImplementation(async () => ({
      data: { success: true },
    }))
  })
  afterEach(() => client.clear())
}

export function renderPage() {
  const router = createRouter({
    routeTree: createRootRoute({ component: ChannelCapabilities }),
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
