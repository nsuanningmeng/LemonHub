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
import { render, screen } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'

import { PerformanceOverview } from '@/features/dashboard/components/models/performance-overview'
import { PerformanceHealthPanel } from '@/features/dashboard/components/overview/performance-health-panel'
import { api } from '@/lib/api'

afterEach(() => {
  vi.restoreAllMocks()
})

test.each([
  ['models', PerformanceOverview],
  ['overview', PerformanceHealthPanel],
] as const)(
  '%s loads administrator metrics without reading or replacing the public model cache',
  async (_section, Panel) => {
    const client = new QueryClient()
    const key = ['perf-metrics-summary', 24]
    const visible = { success: true, data: { models: [] } }
    client.setQueryData(key, visible)
    const request = vi.spyOn(api, 'get').mockResolvedValue({
      data: {
        success: true,
        data: {
          models: [
            {
              model_name: 'private-model',
              avg_latency_ms: 100,
              avg_tps: 20,
              success_rate: 0.97,
            },
          ],
        },
      },
    })
    render(
      <QueryClientProvider client={client}>
        <Panel />
      </QueryClientProvider>
    )
    expect(await screen.findByText('private-model')).toBeVisible()
    expect(request).toHaveBeenCalledWith('/api/data/perf-metrics/summary', {
      params: { hours: 24 },
    })
    expect(client.getQueryData(key)).toEqual(visible)
    client.clear()
  }
)
