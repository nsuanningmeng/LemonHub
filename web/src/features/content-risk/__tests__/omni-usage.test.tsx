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
import { focusManager, QueryClientProvider } from '@tanstack/react-query'
import { act, cleanup, fireEvent, screen, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { Overview } from '../components/overview'
import { renderWithAdmin, response, status } from './fixtures'

const manager = {
  ...status,
  engine_visible: true,
  permissions: ['list', 'policy'],
}
const counts = {
  tokens: 925000,
  reported_tokens: 900000,
  estimated_tokens: 25000,
  calls: 100,
  reported_calls: 75,
  failed_calls: 8,
  failed_tokens: 1642,
  uncounted_calls: 2,
}
const row = {
  ...counts,
  key_id: 'dcaf23456789abcd',
  key_label: '****9rQ_',
  nodes: ['Omni #1'],
  active: true,
}
const today = new Date().toISOString().slice(0, 10)
const daily = {
  total: counts,
  keys: [row],
  date: today,
}
const usagePath = '/api/content-risk/omni-usage'
const refresh = () => screen.getByRole('button', { name: 'Refresh Omni usage' })
const details = () => screen.getByRole('button', { name: /Usage by key/ })

afterEach(() => {
  cleanup()
  focusManager.setFocused(undefined)
  vi.useRealTimers()
  vi.restoreAllMocks()
  useAuthStore.getState().auth.reset()
})

test.each([
  { ...status, engine_visible: true },
  { ...manager, engine_visible: false },
  { ...manager, engine_visible: undefined },
  { ...manager, site_id: -1 },
])(
  'usage is not fetched or displayed without a valid site, engine visibility and policy access ($site_id, $engine_visible, $permissions)',
  (scope) => {
    const get = vi.spyOn(api, 'get')
    renderWithAdmin(<Overview status={scope} />)
    expect(get).not.toHaveBeenCalled()
    expect(
      screen.queryByRole('heading', { name: 'Daily Omni usage' })
    ).toBeNull()
  }
)

test('local pool totals distinguish reported, estimated, failed and unmetered requests', async () => {
  const get = vi.spyOn(api, 'get').mockResolvedValue(response(daily))
  renderWithAdmin(<Overview status={manager} />)
  expect(refresh()).toBeDisabled()
  expect(await screen.findByText('925,000')).toBeVisible()
  expect(get).toHaveBeenCalledWith(
    usagePath,
    expect.objectContaining({
      params: { site_id: 3 },
      signal: expect.any(AbortSignal),
    })
  )
  expect(screen.getByText('900,000 / 25,000')).toBeVisible()
  expect(screen.getByText('100 / 8')).toBeVisible()
  expect(screen.getByText('1,642')).toBeVisible()
  expect(screen.getByText('Unmetered successes')).toBeVisible()
  expect(screen.getByText(/cl100k_base/)).toHaveTextContent(
    'the exact text sent'
  )
  expect(details()).toHaveAttribute('aria-expanded', 'false')
  fireEvent.click(details())
  expect(details()).toHaveAttribute('aria-expanded', 'true')
  const table = screen.getByRole('table', { name: 'Usage by key' })
  const first = within(table).getByRole('row', { name: /Omni #1/ })
  expect(first).toHaveTextContent('****9rQ_')
  expect(first).toHaveTextContent('dcaf23456789abcd')
  expect(first).toHaveTextContent('92.5%')
  expect(first).toHaveTextContent('100 / 8')
  expect(first).toHaveTextContent('1,642')
  expect(first).toHaveTextContent('925,000')
  expect(
    within(first).getByRole('button', { name: 'Copy key ID' })
  ).toBeVisible()
})

test('the reference TPD changes percentages only and rejects an invalid denominator', async () => {
  const get = vi.spyOn(api, 'get').mockResolvedValue(response(daily))
  renderWithAdmin(<Overview status={manager} />)
  fireEvent.click(await screen.findByRole('button', { name: /Usage by key/ }))
  const reference = screen.getByRole('spinbutton', {
    name: 'Reference TPD per key',
  })
  expect(reference).toHaveValue(1000000)
  fireEvent.change(reference, { target: { value: '0' } })
  expect(reference).toHaveAttribute('aria-invalid', 'true')
  expect(screen.getByRole('alert')).toHaveTextContent(
    'Enter a positive whole number'
  )
  expect(screen.queryByText('92.5%')).toBeNull()
  fireEvent.change(reference, { target: { value: '500000' } })
  expect(screen.getByText('185%')).toBeVisible()
  expect(get).toHaveBeenCalledTimes(1)
})

test('switching UTC dates fetches the selected day, rejects future dates and returns to the current day', async () => {
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValueOnce(response(daily))
    .mockResolvedValueOnce(
      response({
        ...daily,
        date: '2024-01-03',
        keys: [],
        total: { ...counts, tokens: 0 },
      })
    )
    .mockResolvedValue(response(daily))
  renderWithAdmin(<Overview status={manager} />)
  await screen.findByText('925,000')
  const date = screen.getByLabelText('Date (UTC)')
  expect(date).toHaveValue(today)
  expect(date).toHaveAttribute('min', '1970-01-01')
  expect(date).toHaveAttribute('max', today)
  fireEvent.change(date, { target: { value: '2024-01-03' } })
  expect(
    await screen.findByText('No Omni keys or usage for this date')
  ).toBeVisible()
  expect(get).toHaveBeenLastCalledWith(
    usagePath,
    expect.objectContaining({ params: { site_id: 3, date: '2024-01-03' } })
  )
  expect(screen.queryByText('925,000')).toBeNull()
  fireEvent.change(date, { target: { value: '2999-01-01' } })
  expect(date).toHaveAttribute('aria-invalid', 'true')
  expect(refresh()).toBeDisabled()
  fireEvent.change(date, { target: { value: '1969-12-30' } })
  expect(refresh()).toBeDisabled()
  expect(get).toHaveBeenCalledTimes(2)
  fireEvent.click(screen.getByRole('button', { name: 'Today' }))
  expect(await screen.findByText('925,000')).toBeVisible()
  expect(date).toHaveValue(today)
})

test('denied refresh clears the previous usage and key details, then allows a successful retry', async () => {
  vi.spyOn(api, 'get')
    .mockResolvedValueOnce(response(daily))
    .mockRejectedValueOnce(new Error('private provider error'))
    .mockResolvedValue(response(daily))
  const { client } = renderWithAdmin(<Overview status={manager} />)
  fireEvent.click(await screen.findByRole('button', { name: /Usage by key/ }))
  fireEvent.click(refresh())
  expect(await screen.findByRole('alert')).toHaveTextContent(
    /Unable to load Omni/
  )
  expect(screen.queryByText('925,000')).toBeNull()
  expect(screen.queryByText('****9rQ_')).toBeNull()
  expect(screen.queryByText('private provider error')).toBeNull()
  expect(
    JSON.stringify(client.getQueriesData({ queryKey: ['content-risk'] }))
  ).not.toContain('dcaf23456789abcd')
  fireEvent.click(refresh())
  expect(await screen.findByText('****9rQ_')).toBeVisible()
})

test('site change cancels in-flight reads and revoking access removes all loaded usage', async () => {
  const get = vi
    .spyOn(api, 'get')
    .mockImplementationOnce(() => new Promise(() => {}))
    .mockResolvedValue(response(daily))
  const { client, rerender } = renderWithAdmin(<Overview status={manager} />)
  const signal = get.mock.calls[0][1]?.signal
  rerender(
    <QueryClientProvider client={client}>
      <Overview status={{ ...manager, site_id: 0 }} />
    </QueryClientProvider>
  )
  expect(signal?.aborted).toBe(true)
  expect(await screen.findByText('925,000')).toBeVisible()
  expect(get).toHaveBeenLastCalledWith(
    usagePath,
    expect.objectContaining({ params: { site_id: 0 } })
  )
  rerender(
    <QueryClientProvider client={client}>
      <Overview status={status} />
    </QueryClientProvider>
  )
  expect(screen.queryByText('925,000')).toBeNull()
  expect(screen.queryByRole('heading', { name: 'Daily Omni usage' })).toBeNull()
})

test('unmasked key labels are rejected before rendering or caching any credential', async () => {
  const unsafe = 'sk-should-never-be-visible'
  vi.spyOn(api, 'get').mockResolvedValue(
    response({ ...daily, keys: [{ ...row, key_label: unsafe }] })
  )
  const { client } = renderWithAdmin(<Overview status={manager} />)
  expect(await screen.findByRole('alert')).toHaveTextContent(
    /Unable to load Omni/
  )
  expect(screen.queryByText(unsafe)).toBeNull()
  expect(
    JSON.stringify(client.getQueriesData({ queryKey: ['content-risk'] }))
  ).not.toContain(unsafe)
})

test('a meter write failure flags possible undercounting for authorized operators', async () => {
  vi.spyOn(api, 'get').mockResolvedValue(response(daily))
  renderWithAdmin(
    <Overview status={{ ...manager, metrics: { omni_meter_errors: 3 } }} />
  )
  expect(await screen.findByText('925,000')).toBeVisible()
  expect(screen.getByRole('status')).toHaveTextContent(
    'Local totals may be incomplete'
  )
})

test('a disabled key still shows its local token usage and short ID even after removal from all nodes', async () => {
  const removed = {
    ...row,
    key_label: '****',
    active: false,
    nodes: [],
  }
  vi.spyOn(api, 'get').mockResolvedValue(
    response({ ...daily, keys: [removed] })
  )
  renderWithAdmin(<Overview status={manager} />)
  fireEvent.click(await screen.findByRole('button', { name: /Usage by key/ }))
  const archived = screen.getByRole('row', { name: /Disabled or removed/ })
  expect(archived).toHaveTextContent('dcaf23456789abcd')
  expect(archived).toHaveTextContent('925,000')
})

test('keys with matching suffixes have distinct progress labels and keep the last token visible before reaching the reference TPD', async () => {
  const nearLimit = {
    ...row,
    key_id: '123456abcdef1234',
    nodes: ['Omni #2'],
    tokens: 999999,
    estimated_tokens: 99999,
  }
  vi.spyOn(api, 'get').mockResolvedValue(
    response({
      ...daily,
      keys: [row, nearLimit],
      total: {
        tokens: 1924999,
        reported_tokens: 1800000,
        estimated_tokens: 124999,
        calls: 200,
        reported_calls: 150,
        failed_calls: 16,
        failed_tokens: 3284,
        uncounted_calls: 4,
      },
    })
  )
  renderWithAdmin(<Overview status={manager} />)
  expect(await screen.findByText('1,924,999')).toBeVisible()
  fireEvent.click(details())
  expect(
    screen.getByRole('progressbar', { name: /dcaf23456789abcd/ })
  ).toBeVisible()
  expect(
    screen.getByRole('progressbar', { name: /123456abcdef1234/ })
  ).toBeVisible()
  expect(screen.getByText('99.9999%')).toBeVisible()
})

test('the eleventh key starts a new page and the local reference survives collapsing the table', async () => {
  const keys = Array.from({ length: 11 }, (_, i) => ({
    ...row,
    key_id: i.toString(16).padStart(16, '0'),
    nodes: [`Omni #${i + 1}`],
  }))
  vi.spyOn(api, 'get').mockResolvedValue(response({ ...daily, keys }))
  renderWithAdmin(<Overview status={manager} />)
  fireEvent.click(await screen.findByRole('button', { name: /Usage by key/ }))
  const tpd = () =>
    screen.getByRole('spinbutton', { name: 'Reference TPD per key' })
  fireEvent.change(tpd(), { target: { value: '2500000' } })
  const table = within(screen.getByRole('table'))
  expect(table.getAllByRole('row')).toHaveLength(11)
  expect(table.queryByText('Omni #11')).toBeNull()
  const previous = screen.getByRole('button', { name: 'Previous page' })
  const next = screen.getByRole('button', { name: 'Next page' })
  expect(previous).toBeDisabled()
  fireEvent.click(next)
  expect(table.getByText('Omni #11')).toBeVisible()
  expect(table.queryByText('Omni #1')).toBeNull()
  expect(next).toBeDisabled()
  fireEvent.click(previous)
  expect(table.getByText('Omni #1')).toBeVisible()
  fireEvent.click(details())
  expect(screen.queryByRole('table')).toBeNull()
  fireEvent.click(details())
  expect(tpd()).toHaveValue(2500000)
})

test('only visible tabs showing today refresh automatically every thirty seconds', async () => {
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValueOnce(response(daily))
    .mockResolvedValueOnce(
      response({
        ...daily,
        total: { ...counts, tokens: 925001, estimated_tokens: 25001 },
      })
    )
    .mockResolvedValue(response({ ...daily, date: '2024-01-03' }))
  renderWithAdmin(<Overview status={manager} />)
  await screen.findByText('925,000')
  await act(async () => {
    await vi.advanceTimersByTimeAsync(30000)
  })
  expect(await screen.findByText('925,001')).toBeVisible()
  await act(async () => {
    focusManager.setFocused(false)
    await vi.advanceTimersByTimeAsync(30000)
    focusManager.setFocused(true)
  })
  expect(get).toHaveBeenCalledTimes(2)
  fireEvent.change(screen.getByLabelText('Date (UTC)'), {
    target: { value: '2024-01-03' },
  })
  await screen.findByText('925,000')
  await act(async () => {
    await vi.advanceTimersByTimeAsync(30000)
  })
  expect(get).toHaveBeenCalledTimes(3)
  fireEvent.click(refresh())
  expect(get).toHaveBeenCalledTimes(4)
})
