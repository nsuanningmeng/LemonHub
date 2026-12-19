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
import { expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { loadProfileTargets } from '../api'
import { capabilityRefreshInterval } from '../policy'

test('empty snapshots do not poll and the last expired probe returns the page to idle refresh', () => {
  const profiles = [{ running_until: 0 }, { running_until: 1030 }]
  expect(capabilityRefreshInterval(undefined, 1000)).toBe(false)
  expect(capabilityRefreshInterval([], 1000)).toBe(false)
  expect(capabilityRefreshInterval([], 1000, true)).toBe(120000)
  expect(capabilityRefreshInterval(profiles, 1000)).toBe(10000)
  expect(capabilityRefreshInterval(profiles, 1030)).toBe(120000)
})

test('larger active snapshots refresh less frequently while remaining visible within a minute', () => {
  const profiles = Array.from({ length: 300 }, () => ({ running_until: 1030 }))
  expect(capabilityRefreshInterval(profiles, 1000)).toBe(30000)
  expect(
    capabilityRefreshInterval([...profiles, ...profiles, ...profiles], 1000)
  ).toBe(60000)
})

test('channel lookup retains only selectable metadata and forwards cancellation to the search request', async () => {
  const controller = new AbortController()
  const channel = {
    id: 5,
    name: 'Artemis',
    models: 'test-model',
    channel_info: {
      multi_key_size: 2,
      is_multi_key: true,
      multi_key_status_list: { 1: 2 },
    },
    setting: 'private-prompt',
    param_override: 'private-override',
  }
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { items: [channel] } },
  })
  const targets = await loadProfileTargets('Artemis', controller.signal)
  expect(get).toHaveBeenCalledWith(
    '/api/channel/search',
    expect.objectContaining({
      signal: controller.signal,
      params: expect.objectContaining({ keyword: 'Artemis', page_size: 50 }),
    })
  )
  expect(targets).toEqual([
    {
      id: 5,
      name: 'Artemis',
      models: 'test-model',
      channel_info: { multi_key_size: 2, multi_key_status_list: { 1: 2 } },
    },
  ])
})
