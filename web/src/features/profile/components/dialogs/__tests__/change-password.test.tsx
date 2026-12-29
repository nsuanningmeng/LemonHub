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
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { ChangePasswordDialog } from '../change-password-dialog'

test('password changes preserve the exact old and new values and block mismatches and overlong replacements', async () => {
  const user = userEvent.setup()
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const close = vi.fn()
  render(<ChangePasswordDialog open username='member' onOpenChange={close} />)
  const change = (label: string, value: string) =>
    fireEvent.change(screen.getByLabelText(label), { target: { value } })
  change('Current Password', ' current ')
  const save = screen.getByRole('button', { name: 'Change Password' })
  const tooLong = 'a'.repeat(21)
  change('New Password', tooLong)
  change('Confirm New Password', tooLong)
  await user.click(save)
  expect(put).not.toHaveBeenCalled()
  change('New Password', ' secure ')
  change('Confirm New Password', 'secure')
  expect(
    screen.getByLabelText('Confirm New Password')
  ).toHaveAccessibleDescription('Passwords do not match')
  await user.click(save)
  expect(put).not.toHaveBeenCalled()
  change('Confirm New Password', ' secure ')
  await user.click(save)
  await waitFor(() => expect(close).toHaveBeenCalledWith(false))
  expect(put).toHaveBeenCalledWith(
    '/api/user/self',
    { original_password: ' current ', password: ' secure ' },
    { acceptAuthRotation: true }
  )
})

test('first password submission leaves the current password empty and respects the server decision', async () => {
  const user = userEvent.setup()
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValueOnce({
      data: { success: false, message: 'Incorrect password' },
    })
    .mockResolvedValueOnce({ data: { success: true } })
  const close = vi.fn()
  render(<ChangePasswordDialog open username='member' onOpenChange={close} />)
  expect(screen.getByLabelText('Current Password')).toHaveAccessibleDescription(
    'Leave this field blank only if you have never set a password.'
  )
  const value = ' first secret '
  for (const label of ['New Password', 'Confirm New Password']) {
    fireEvent.change(screen.getByLabelText(label), { target: { value } })
  }
  const save = screen.getByRole('button', { name: 'Change Password' })
  await user.click(save)
  expect(put).toHaveBeenCalledWith(
    '/api/user/self',
    { original_password: '', password: value },
    { acceptAuthRotation: true }
  )
  expect(close).not.toHaveBeenCalled()
  await user.click(save)
  await waitFor(() => expect(close).toHaveBeenCalledWith(false))
})
