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
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { riskPost } from '../api'

afterEach(() => {
  vi.restoreAllMocks()
})

test('failed policy requests never propagate the Axios config with credentials to mutation error handlers', async () => {
  const body = { keys: ['synthetic-secret'] }
  vi.spyOn(api, 'post').mockRejectedValue({
    message: 'network failure',
    config: { data: body },
  })
  await expect(riskPost('/config', body)).rejects.toEqual(
    new Error('Request failed')
  )
})

test('a rejected policy still returns the validation message to the form', async () => {
  vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: false, message: 'Unknown category' },
  })
  await expect(riskPost('/config', {})).rejects.toThrow('Unknown category')
})
