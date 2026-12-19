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
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { ContentRisk } from '..'
import { Overview } from '../components/overview'
import { renderWithAdmin, response, status } from './fixtures'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  useAuthStore.getState().auth.reset()
})

test('an open circuit reports forwarding separately from account rejection and queue pressure', () => {
  render(
    <Overview
      status={{
        ...status,
        legacy: true,
        engine: {
          ...status.engine,
          nodes: [
            {
              id: 'offline',
              group: 'a',
              model: 'test',
              open: true,
              opened_at: 1740000000,
              last_probe: 1740000001,
              recovered_at: 0,
              active: 0,
              calls: 22,
              errors: 8,
              probes: 3,
              rps: 0,
              tps: 0,
              reason: 'invalid_response',
            },
          ],
        },
      }}
    />
  )
  expect(screen.getByRole('alert')).toHaveTextContent(
    'Moderation unavailable. Eligible requests continue to be forwarded.'
  )
  expect(screen.getByRole('alert')).toHaveTextContent('offline')
  expect(
    screen.getByText('Legacy keyword rules may still block requests.')
  ).toBeVisible()
  expect(screen.getByText('1.0 KiB / 2.0 KiB')).toBeVisible()
  expect(screen.getByText('(7.0%)')).toBeVisible()
  expect(screen.getByText('Workers').closest('div.grid')).toHaveClass(
    'grid-cols-2',
    'lg:grid-cols-4'
  )
})

test('Omni input totals show clipped reviews and selection sizes separately from daily provider usage', () => {
  const { rerender } = render(<Overview status={status} />)
  expect(screen.queryByText(/Before and after selection/)).toBeNull()
  rerender(
    <Overview
      status={{
        ...status,
        metrics: {
          omni_current_turn: 8,
          omni_full_fallback: 2,
          omni_clipped: 1,
          omni_source_bytes: 2097152,
          omni_selected_bytes: 524288,
        },
      }}
    />
  )
  expect(
    screen.getByText(/Current turn 8 · Structured input fallback 2/)
  ).toHaveTextContent(
    'Clipped 1 · Before and after selection 2.0 MiB → 512.0 KiB'
  )
  expect(screen.getByText(/do not measure daily token usage/)).toBeVisible()
})

test('Omni fallback counts display without any current-turn extractions or clipping', () => {
  render(
    <Overview
      status={{
        ...status,
        metrics: {
          omni_full_fallback: 1,
          omni_source_bytes: 512,
          omni_selected_bytes: 512,
        },
      }}
    />
  )
  expect(
    screen.getByText(/Current turn 0 · Structured input fallback 1/)
  ).toHaveTextContent('Clipped 0 · Before and after selection 512 B → 512 B')
})

test('observation warns it cannot block requests and does not display an active blocking badge', () => {
  render(<Overview status={{ ...status, mode: 'observe' }} />)
  expect(screen.getByText('Observation only')).toBeVisible()
  expect(screen.getByText(/It cannot block/)).toBeVisible()
})

test('list-only operators can see runtime but cannot edit policies, purge caches or clean evidence', async () => {
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValueOnce(response(status))
    .mockResolvedValue(response({ items: [], total: 0 }))
  renderWithAdmin(<ContentRisk />)
  expect(
    await screen.findByRole('tab', { name: 'Review records' })
  ).toHaveAttribute('aria-selected', 'true')
  expect(screen.queryByRole('tab', { name: 'Policy settings' })).toBeNull()
  fireEvent.click(screen.getByRole('tab', { name: 'Runtime and hashes' }))
  expect(await screen.findByText('No node activity yet')).toBeVisible()
  expect(screen.queryByRole('button', { name: 'Clean up evidence' })).toBeNull()
  expect(
    screen.queryByRole('button', { name: 'Invalidate cached decisions' })
  ).toBeNull()
  expect(get.mock.calls.some(([path]) => path.includes('evidence'))).toBe(false)
})

test('without list access no records are fetched', async () => {
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValue(response({ ...status, permissions: [] }))
  renderWithAdmin(<ContentRisk />)
  expect(await screen.findByRole('alert')).toHaveTextContent('Access denied')
  expect(get.mock.calls.map(([path]) => path)).toEqual([
    '/api/content-risk/status',
  ])
})

test('invalidating a policy cache requires explicit site and policy confirmation', async () => {
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url.endsWith('/status')) {
      return response({ ...status, permissions: ['list', 'policy'] })
    }
    return response({ items: [], total: 0 })
  })
  const post = vi.spyOn(api, 'post').mockResolvedValue(response({ count: 3 }))
  renderWithAdmin(<ContentRisk />)
  fireEvent.click(
    await screen.findByRole('tab', { name: 'Runtime and hashes' })
  )
  fireEvent.change(screen.getByRole('spinbutton', { name: 'Site ID' }), {
    target: { value: '2' },
  })
  fireEvent.change(screen.getByLabelText('Policy ID'), {
    target: { value: 'policy-b' },
  })
  fireEvent.click(
    screen.getByRole('button', { name: 'Invalidate cached decisions' })
  )
  const dialog = await screen.findByRole('alertdialog')
  expect(dialog).toHaveTextContent('policy-b')
  expect(post).not.toHaveBeenCalled()
  fireEvent.click(within(dialog).getByRole('button', { name: 'Continue' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/content-risk/cache',
      { policy: 'policy-b' },
      { params: { site_id: 2 } }
    )
  )
})

test('missing evidence keys and records awaiting review expose storage warnings', () => {
  render(
    <Overview
      status={{
        ...status,
        storage: {
          used_bytes: 0,
          free_bytes: 999,
          last_cleanup: 0,
          last_deleted: 0,
          missing_count: 2,
          pending_expiry: 3,
          evidence_key_ready: false,
        },
      }}
    />
  )
  expect(screen.getByRole('alert')).toHaveTextContent(/encryption key/)
  expect(screen.getByRole('status')).toHaveTextContent('3 pending records')
})

test('revoking list from a signed-in operator drops records and the cached permission set immediately', async () => {
  const get = vi
    .spyOn(api, 'get')
    .mockImplementation(async (url) =>
      response(url.endsWith('/status') ? status : { items: [], total: 0 })
    )
  renderWithAdmin(<ContentRisk />, 10)
  await screen.findByText('No review records found')
  act(() => {
    useAuthStore.getState().auth.setUser({
      id: 12,
      username: 'staff',
      role: 10,
      permissions: { admin_permissions: { content_risk: { list: false } } },
    })
  })
  expect(screen.getByRole('alert')).toHaveTextContent('Access denied')
  expect(screen.queryByText('No review records found')).toBeNull()
  expect(get).toHaveBeenCalledTimes(2)
})
