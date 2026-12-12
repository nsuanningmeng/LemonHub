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
import type { QuotaDataItem } from '../types'

const HOUR = 3600
const HOURS = 24

// Quota records are keyed by the UTC hour at which the bucket begins.
// Include the current (partial) hour, and never count the next hour twice.
export function usageWindow(now: number) {
  const end = (Math.floor(now / HOUR) + 1) * HOUR
  return { start_timestamp: end - HOURS * HOUR, end_timestamp: end - 1 }
}

export function hourlyUsage(data: QuotaDataItem[], start: number) {
  const hours = Array.from({ length: HOURS }, (_, index) => ({
    timestamp: start + index * HOUR,
    quota: 0,
    requests: 0,
  }))
  let quota = 0
  let requests = 0
  for (const item of data) {
    const hour = hours[Math.floor((item.created_at - start) / HOUR)]
    if (!hour) continue
    const used = Number(item.quota) || 0
    const count = Number(item.count) || 0
    hour.quota += used
    hour.requests += count
    quota += used
    requests += count
  }
  return { hours, quota, requests }
}
