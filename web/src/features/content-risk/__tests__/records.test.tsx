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
import {
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { Records } from '../components/records'
import { event, details, renderWithAdmin, response } from './fixtures'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  useAuthStore.getState().auth.reset()
})

test('filters use the selected site and send pagination to the server, resetting starts over', async () => {
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValue(response({ items: [event], total: 18 }))
  renderWithAdmin(<Records permissions={['list']} />)
  await screen.findByText('Page 1 of 2')
  const advanced = screen.getByRole('button', { name: 'More filters' })
  expect(advanced).toHaveAttribute('aria-expanded', 'false')
  fireEvent.click(advanced)
  expect(advanced).toHaveAttribute('aria-expanded', 'true')
  const user = userEvent.setup()
  await user.type(screen.getByLabelText('Site ID'), '3')
  await user.type(
    screen.getByLabelText('Search user, request or model'),
    '  example  '
  )
  await user.selectOptions(screen.getByLabelText('Result'), 'block')
  await user.click(screen.getByRole('button', { name: 'Search' }))
  await waitFor(
    () =>
      expect(get).toHaveBeenLastCalledWith(
        '/api/content-risk/events',
        expect.objectContaining({
          params: {
            search: 'example',
            site_id: '3',
            result: 'block',
            p: 1,
            page_size: 15,
          },
        })
      ),
    { timeout: 10_000 }
  )
  fireEvent.click(await screen.findByRole('button', { name: 'Next page' }))
  await screen.findByText('Page 2 of 2')
  expect(get.mock.calls.at(-1)?.[1]?.params).toEqual({
    search: 'example',
    site_id: '3',
    result: 'block',
    p: 2,
    page_size: 15,
  })
  fireEvent.click(screen.getByRole('button', { name: 'Reset' }))
  await screen.findByText('Page 1 of 2')
  expect(get.mock.calls.at(-1)?.[1]?.params).toEqual({ p: 1, page_size: 15 })
})

test('upstream tab requests only verified signal source and displays a real empty state', async () => {
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValue(response({ items: null, total: 0 }))
  renderWithAdmin(<Records permissions={['list']} upstream />, 5)
  expect(await screen.findByText('No upstream safety signals')).toBeVisible()
  expect(get.mock.calls[0]?.[1]?.params).toEqual({
    p: 1,
    page_size: 15,
    result: 'upstream',
  })
  fireEvent.click(screen.getByRole('button', { name: 'More filters' }))
  expect(screen.queryByLabelText('Site ID')).not.toBeInTheDocument()
})

test('list-only operator sees the decision without any evidence request or action controls and returns to the row by keyboard', async () => {
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValueOnce(response({ items: [event], total: 1 }))
    .mockResolvedValue(response(details))
  const user = userEvent.setup()
  renderWithAdmin(<Records permissions={['list']} />)
  const button = await screen.findByRole('button', { name: 'Details' })
  button.focus()
  await user.keyboard('{Enter}')
  const dialog = within(await screen.findByRole('dialog'))
  expect(
    await dialog.findByText('You do not have permission to view evidence.')
  ).toBeVisible()
  expect(dialog.getByText('Not sent')).toBeVisible()
  expect(dialog.queryByText(/Omni skipped/)).toBeNull()
  expect(dialog.queryByRole('button', { name: 'Confirm violation' })).toBeNull()
  expect(get.mock.calls.some(([path]) => path.includes('/evidence'))).toBe(
    false
  )
  expect(get.mock.calls.at(-1)?.[1]?.params).toEqual({ site_id: 3 })
  await user.keyboard('{Escape}')
  await waitFor(() => expect(button).toHaveFocus())
})

test('a clipped pass without stored scores identifies the omitted middle in the reason', async () => {
  const passed = {
    ...event,
    result: 'pass',
    reason: 'omni_clipped',
    details: { ...event.details, result: 'pass', scores: [] },
  }
  vi.spyOn(api, 'get')
    .mockResolvedValueOnce(response({ items: [passed], total: 1 }))
    .mockResolvedValue(response({ ...details, event: passed }))
  renderWithAdmin(<Records permissions={['list']} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Details' }))
  const dialog = within(await screen.findByRole('dialog'))
  expect(await dialog.findByText(/Omni passed the clipped input/)).toBeVisible()
  expect(dialog.queryByText('omni_clipped')).toBeNull()
})

test('a clipped record shows omitted bytes once and explains offsets for all retained chunks', async () => {
  const score = {
    ...event.details.scores[0],
    omni_current_turn: true,
    omni_omitted_bytes: 72,
  }
  const compact = {
    ...event,
    details: {
      ...event.details,
      scores: [score, { ...score, start: 261816, end: 262216 }],
    },
  }
  vi.spyOn(api, 'get')
    .mockResolvedValueOnce(response({ items: [compact], total: 1 }))
    .mockResolvedValue(response({ ...details, event: compact }))
  renderWithAdmin(<Records permissions={['list']} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Details' }))
  expect(await screen.findByText(/Omni skipped 72 bytes/)).toBeVisible()
  fireEvent.click(await screen.findByText('Category scores and metadata'))
  expect(await screen.findByText(/input before clipping/)).toHaveTextContent(
    'extracted turn'
  )
})

test('network errors expose retry without showing stale records', async () => {
  vi.spyOn(api, 'get')
    .mockRejectedValueOnce(new Error('offline'))
    .mockResolvedValue(response({ items: [event], total: 1 }))
  renderWithAdmin(<Records permissions={['list']} />)
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Unable to load review records'
  )
  fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
  const row = await screen.findByRole('row', { name: /example-model/ })
  expect(within(row).getByText('Blocked by moderation')).toBeVisible()
  expect(within(row).getByText('0.999')).toBeVisible()
})

test('upstream signal rows show the original request ID used by the gateway logs', async () => {
  const signal = {
    ...event,
    request_id: 'gateway-123:upstream',
    result: 'upstream',
  }
  vi.spyOn(api, 'get').mockResolvedValue(
    response({ items: [signal], total: 1 })
  )
  renderWithAdmin(<Records permissions={['list']} upstream />)
  expect(await screen.findByText('gateway-123')).toBeVisible()
  expect(screen.queryByText('gateway-123:upstream')).toBeNull()
})

test('a detail with an unexpected site cannot trigger a separate evidence read', async () => {
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValueOnce(response({ items: [event], total: 1 }))
    .mockResolvedValue(
      response({ ...details, event: { ...event, site_id: 5 } })
    )
  renderWithAdmin(<Records permissions={['list', 'evidence']} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Details' }))
  expect(await screen.findByText('Unable to load record details')).toBeVisible()
  expect(get.mock.calls.some(([path]) => path.endsWith('/evidence'))).toBe(
    false
  )
})
