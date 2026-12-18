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

import { renderWithAdmin, response, status } from '../../__tests__/fixtures'
import { WhitelistButton } from '../Whitelist'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  useAuthStore.getState().auth.reset()
})

const grant = {
  site_id: 3,
  user_id: 4,
  username: 'sam',
  version: 7,
  reason: 'approved team',
  status: 'active',
  expires_at: 0,
  actor_id: 8,
}

async function openEditor(edit: boolean, existing = true) {
  const permissions = ['list', 'whitelist']
  if (edit) permissions.push('edit_whitelist')
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url.endsWith('/status')) return response({ ...status, permissions })
    if (url.endsWith('/whitelist')) {
      return response({
        site_id: 3,
        total: existing ? 1 : 0,
        items: existing ? [grant] : null,
      })
    }
    if (url.endsWith('/audit')) return response([])
    throw new Error('Unexpected request')
  })
  renderWithAdmin(<WhitelistButton username='sam' userId={4} siteId={3} />)
  fireEvent.click(
    await screen.findByText('User whitelist', {}, { timeout: 10000 })
  )
  await screen.findByText('Change history', {}, { timeout: 10000 })
}

test('when viewing without edit permission, current exemption and history remain read-only', async () => {
  await openEditor(false)
  expect(screen.getByText('Active · Permanent')).toBeVisible()
  expect(screen.queryByLabelText('Reason')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Renew exemption' })).toBeNull()
})

test('adding an exemption requires a reason and explicitly selecting an expiry or permanent grant', async () => {
  await openEditor(true, false)
  const post = vi.spyOn(api, 'post').mockResolvedValue(response(null))
  const add = screen.getByRole('button', { name: 'Add exemption' })
  fireEvent.click(add)
  expect(
    await screen.findByText('Choose a future date', {}, { timeout: 10000 })
  ).toBeVisible()
  expect(screen.getByText('A reason is required')).toBeVisible()
  fireEvent.change(screen.getByRole('combobox'), {
    target: { value: 'permanent' },
  })
  fireEvent.change(screen.getByRole('textbox'), {
    target: { value: '  service account  ' },
  })
  fireEvent.click(add)
  const confirmation = within(
    await screen.findByRole('alertdialog', {}, { timeout: 10000 })
  )
  expect(confirmation.getByText('Site 3 · UID 4 · sam')).toBeVisible()
  expect(
    confirmation.getByText(/all current and future API keys/)
  ).toBeVisible()
  expect(post).not.toHaveBeenCalled()
  fireEvent.click(confirmation.getByRole('button', { name: 'Confirm' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/content-risk/whitelist',
      {
        user_id: 4,
        version: 0,
        reason: 'service account',
        permanent: true,
        revoke: false,
        expires_at: 0,
      },
      { params: { site_id: 3 } }
    )
  )
})

test('revoking uses the current version and retains the form on a conflict', async () => {
  await openEditor(true)
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: false, message: 'Changed elsewhere' },
  })
  fireEvent.change(screen.getByRole('combobox'), {
    target: { value: 'revoke' },
  })
  fireEvent.change(screen.getByLabelText('Reason'), {
    target: { value: 'contract ended' },
  })
  fireEvent.click(screen.getByRole('button', { name: 'Revoke exemption' }))
  const confirmation = within(
    await screen.findByRole('alertdialog', {}, { timeout: 10000 })
  )
  fireEvent.click(confirmation.getByRole('button', { name: 'Confirm' }))
  expect(
    await screen.findByText('Changed elsewhere', {}, { timeout: 10000 })
  ).toBeVisible()
  expect(post).toHaveBeenCalledWith(
    '/api/content-risk/whitelist',
    {
      user_id: 4,
      version: 7,
      reason: 'contract ended',
      permanent: false,
      revoke: true,
      expires_at: 0,
    },
    { params: { site_id: 3 } }
  )
  expect(screen.getByLabelText('Reason')).toHaveValue('contract ended')
})

test('a malformed status response cannot grant access or break a user row', async () => {
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValue(response({ items: [], total: 0 }))
  const { client } = renderWithAdmin(
    <WhitelistButton username='sam' userId={4} siteId={0} startOpen />
  )
  await waitFor(() =>
    expect(client.getQueryCache().getAll()[0]?.state.status).toBe('error')
  )
  expect(get).toHaveBeenCalledTimes(1)
  expect(screen.queryByRole('dialog')).toBeNull()
})

test('ordinary users cannot view or query whitelist details', () => {
  const get = vi.spyOn(api, 'get')
  renderWithAdmin(<WhitelistButton username='sam' userId={4} siteId={3} />, 1)
  expect(screen.queryByRole('button', { name: 'User whitelist' })).toBeNull()
  expect(get).not.toHaveBeenCalled()
})

test('admins with edit grants can read but cannot change exemptions for peers', async () => {
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url.endsWith('/status')) {
      return response({
        ...status,
        permissions: ['list', 'whitelist', 'edit_whitelist'],
      })
    }
    if (url.endsWith('/whitelist')) {
      return response({ site_id: 3, total: 1, items: [grant] })
    }
    return response([])
  })
  renderWithAdmin(
    <WhitelistButton
      username='sam'
      userId={4}
      targetRole={10}
      siteId={3}
      startOpen
    />,
    10
  )
  await screen.findByText('Change history', {}, { timeout: 10000 })
  expect(screen.getByText('Active · Permanent')).toBeVisible()
  expect(screen.queryByLabelText('Reason')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Renew exemption' })).toBeNull()
})
