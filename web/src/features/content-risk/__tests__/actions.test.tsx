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
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { Details } from '../components/details'
import type { EventDetails } from '../types'
import { details, event, response, renderWithAdmin } from './fixtures'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  useAuthStore.getState().auth.reset()
})

async function openDetails(record: EventDetails) {
  const get = vi.spyOn(api, 'get').mockResolvedValue(response(record))
  renderWithAdmin(
    <Details
      event={record.event}
      permissions={['list', 'action']}
      returnFocus={document.body}
      onClose={() => {}}
    />
  )
  await screen.findByText('Review history')
  return get
}

test.each([
  { mode: 'observe', evidence_status: 'saved' },
  { mode: 'block', evidence_status: 'missing' },
  { mode: 'block', evidence_status: 'expired' },
])(
  'when mode is $mode and evidence is $evidence_status the event cannot be used to count or disable',
  async ({ mode, evidence_status }) => {
    await openDetails({
      ...details,
      event: { ...event, mode, evidence_status },
    })
    expect(
      screen.queryByRole('button', { name: 'Confirm violation' })
    ).toBeNull()
    expect(screen.queryByRole('button', { name: 'Disable account' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Add note' })).toBeVisible()
  }
)

test('confirming a pending case requires a second action then updates the visible disposition', async () => {
  const get = await openDetails(details)
  const post = vi.spyOn(api, 'post').mockResolvedValue(response({}))
  fireEvent.click(screen.getByRole('button', { name: 'Confirm violation' }))
  const dialog = within(await screen.findByRole('alertdialog'))
  expect(post).not.toHaveBeenCalled()
  fireEvent.change(dialog.getByLabelText('Review note'), {
    target: { value: '  verified  ' },
  })
  get.mockResolvedValue(
    response({ ...details, event: { ...event, status: 'confirmed', count: 1 } })
  )
  fireEvent.click(dialog.getByRole('button', { name: 'Confirm' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/content-risk/events/231',
      { action: 'confirm', note: 'verified' },
      { params: { site_id: 3 } }
    )
  )
  expect(await screen.findByText('Confirmed violation')).toBeVisible()
  expect(screen.getByRole('button', { name: 'Revoke violation' })).toBeVisible()
  expect(
    screen.queryByRole('button', { name: 'Lift risk suspension' })
  ).toBeNull()
})

test('a rejected note remains editable without presenting a success state', async () => {
  await openDetails(details)
  vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: false, message: 'Conflict' },
  })
  fireEvent.click(screen.getByRole('button', { name: 'Add note' }))
  const dialog = within(await screen.findByRole('alertdialog'))
  expect(dialog.getByRole('button', { name: 'Confirm' })).toBeDisabled()
  fireEvent.change(dialog.getByLabelText('Review note'), {
    target: { value: 'needs further review' },
  })
  fireEvent.click(dialog.getByRole('button', { name: 'Confirm' }))
  expect(await dialog.findByRole('alert')).toHaveTextContent(/Could not update/)
  expect(dialog.getByLabelText('Review note')).toHaveValue(
    'needs further review'
  )
})

test('record-specific access takes precedence over a global action grant', async () => {
  await openDetails({ ...details, can_act: false })
  expect(screen.queryByRole('button', { name: 'Add note' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Confirm violation' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Disable account' })).toBeNull()
})

test('a policy snapshot without countable hits cannot offer manual confirmation', async () => {
  await openDetails({
    ...details,
    event: {
      ...event,
      rules: {
        id: 'p',
        name: 'Test',
        mode: 'block',
        nodes: [],
        directions: [],
        error: {
          status: 400,
          code: 'rejected',
          type: 'blocked',
          message: 'blocked',
        },
      },
    },
  })
  expect(screen.queryByRole('button', { name: 'Confirm violation' })).toBeNull()
  expect(
    screen.getByRole('button', { name: 'Mark false positive' })
  ).toBeVisible()
})

test('an account limit without a moderation mode does not imply that a review was performed', async () => {
  await openDetails({
    ...details,
    event: {
      ...event,
      mode: '',
      result: 'account_limit',
      status: 'recorded',
      policy: '',
    },
  })
  expect(screen.queryByText('Synchronous review')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Confirm violation' })).toBeNull()
})
