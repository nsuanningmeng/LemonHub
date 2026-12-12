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
import { expect, test } from 'vitest'

import { hourlyUsage, usageWindow } from '../hourly-usage'

test('the usage window includes the current partial hour and 23 complete UTC hours', () => {
  const range = usageWindow(Date.parse('2026-01-08T12:45:00Z') / 1000)
  expect(range).toEqual({
    start_timestamp: Date.parse('2026-01-07T13:00:00Z') / 1000,
    end_timestamp: Date.parse('2026-01-08T12:59:59Z') / 1000,
  })
})

test('usage groups multiple models per hour and excludes out-of-range records from both totals', () => {
  const start = 3600
  const usage = hourlyUsage(
    [
      { created_at: 0, count: 1, quota: 200 },
      { created_at: start, count: 2, quota: 10 },
      { created_at: start, count: 3, quota: 12 },
      { created_at: start + 86399, count: 6, quota: 18 },
      { created_at: start + 86400, count: 1, quota: 200 },
    ],
    start
  )
  expect(usage.hours).toHaveLength(24)
  expect(usage.hours[0]).toMatchObject({ requests: 5, quota: 22 })
  expect(usage.hours[1]).toMatchObject({ requests: 0, quota: 0 })
  expect(usage.hours.at(-1)).toMatchObject({ requests: 6, quota: 18 })
  expect(usage.quota).toBe(40)
  expect(usage.requests).toBe(11)
})
