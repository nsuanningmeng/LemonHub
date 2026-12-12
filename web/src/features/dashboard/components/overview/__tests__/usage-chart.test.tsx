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
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, test, vi } from 'vitest'

import { hourlyUsage } from '../../../lib/hourly-usage'
import { UsageChart } from '../usage-chart'

afterEach(cleanup)

test('the hourly chart lets keyboard users switch metrics and inspect individual hours', async () => {
  const usage = hourlyUsage(
    [
      { created_at: 0, count: 1, quota: 500000 },
      { created_at: 3600, count: 18, quota: 1000000 },
    ],
    0
  )
  const user = userEvent.setup()
  render(
    <UsageChart
      usage={usage}
      loading={false}
      failed={false}
      onRetry={vi.fn()}
    />
  )
  expect(screen.getByText('$3')).toBeVisible()
  const requests = screen.getByRole('button', { name: 'Requests' })
  requests.focus()
  await user.keyboard('{Enter}')
  expect(requests).toHaveAttribute('aria-pressed', 'true')
  expect(screen.getByText('19')).toBeVisible()
  await user.tab()
  const slider = screen.getByRole('slider', { name: 'Requests' })
  expect(slider).toHaveFocus()
  // jsdom does not translate range navigation keys to native input events.
  fireEvent.change(slider, { target: { value: '1' } })
  expect(slider.getAttribute('aria-valuetext')).toMatch(/· 18$/)
})

test('requests with no charge remain accessible when the usage chart is empty', async () => {
  const usage = hourlyUsage([{ created_at: 0, count: 2, quota: 0 }], 0)
  const user = userEvent.setup()
  render(
    <UsageChart
      usage={usage}
      loading={false}
      failed={false}
      onRetry={vi.fn()}
    />
  )
  expect(screen.getByText('No recent usage')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Requests' }))
  expect(screen.getByRole('slider', { name: 'Requests' })).toBeInTheDocument()
  expect(screen.getByText('2')).toBeVisible()
})

test('a failed hourly request offers a retry without presenting a zero balance or an empty chart', async () => {
  const retry = vi.fn()
  const user = userEvent.setup()
  render(
    <UsageChart
      usage={hourlyUsage([], 0)}
      loading={false}
      failed
      onRetry={retry}
    />
  )
  expect(screen.getByText('Failed to load')).toBeVisible()
  expect(screen.queryByText('No recent usage')).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Retry' }))
  expect(retry).toHaveBeenCalledTimes(1)
})
