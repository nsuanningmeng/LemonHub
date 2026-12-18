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
import { configure, getConfig, render } from '@testing-library/react'
import type { ReactElement } from 'react'
import { afterAll, beforeAll } from 'vitest'

import { useAuthStore } from '@/stores/auth-store'

import type { EventDetails, RiskEvent, RiskStatus } from '../types'

// DOM role calculation under concurrent builds can exceed the one-second
// default before the query's first update. Keep the timeout local to this suite.
const initialTimeout = getConfig().asyncUtilTimeout
beforeAll(() => {
  configure({ asyncUtilTimeout: 10_000 })
})
afterAll(() => {
  configure({ asyncUtilTimeout: initialTimeout })
})

export const event: RiskEvent = {
  id: 231,
  site_id: 3,
  user_id: 14,
  username: 'example',
  request_id: 'req-1',
  channel_id: 38,
  model: 'example-model',
  path: '/v1/messages',
  mode: 'block',
  policy: 'default',
  version: 2,
  exemption_version: 0,
  result: 'block',
  reason: 'threshold',
  node: 'primary',
  direction: 'custom',
  duration_ms: 52,
  created_at: 1750000000,
  admitted_at: 1750000000000,
  started_at: 1750000000001,
  deadline: 1750000003001,
  decided_at: 1750000000053,
  sent_at: 0,
  details: {
    result: 'block',
    reason: 'threshold',
    direction: 'custom',
    hits: ['custom'],
    penalties: [],
    missing: [],
    duration_ms: 52,
    scores: [
      {
        direction: 'custom',
        node: 'primary',
        model: 'omni-moderation-latest',
        provider: 'omni',
        category: 'sexual',
        value: 0.999,
        start: 0,
        end: 450,
      },
    ],
  },
  count: 0,
  status: 'pending',
  evidence_status: 'saved',
  evidence_reason: '',
  evidence_bytes: 32,
  mail_status: 'none',
  confirmed_at: 0,
  level_before: 'normal',
  level_after: 'normal',
  disabled: false,
}

export const details: EventDetails = {
  can_act: true,
  event,
  history: [],
  mail: [],
  account: {
    site_id: 3,
    user_id: 14,
    count: 0,
    level: 'normal',
    level_since: 0,
    level_until: 0,
    disabled_event_id: 0,
    review_unban: false,
    version: 0,
  },
}

export const status: RiskStatus = {
  site_id: 3,
  permissions: ['list'],
  enabled: true,
  mode: 'block',
  configured: true,
  legacy: false,
  version: 4,
  engine: {
    workers: 3,
    worker_capacity: 24,
    queued: 20,
    queue_capacity: 200,
    queue_bytes: 1024,
    queue_byte_capacity: 2048,
    processed: 60,
    rejected: 2,
    nodes: [],
  },
  metrics: {
    pass: 20,
    block: 5,
    timeout: 7,
    fault: 3,
    total: 100,
    cache_hits: 12,
  },
  storage: null,
}

export function response(data: unknown) {
  return { data: { success: true, data } }
}

export function renderWithAdmin(element: ReactElement, role = 100) {
  useAuthStore.getState().auth.setUser({ id: 12, role, username: 'staff' })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 } },
  })
  return {
    ...render(
      <QueryClientProvider client={client}>{element}</QueryClientProvider>
    ),
    client,
  }
}
