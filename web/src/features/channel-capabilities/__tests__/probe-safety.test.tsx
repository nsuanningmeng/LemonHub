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
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { data, openPage, path, setupCapabilityPage } from './management-fixture'

setupCapabilityPage()

test('two consecutive confirmations cannot enqueue a second paid probe', async () => {
  const user = await openPage()
  await user.click(screen.getByRole('button', { name: 'Run probe' }))
  const confirm = within(await screen.findByRole('alertdialog'))
  const button = confirm.getByRole('button', { name: 'Run probe' })
  fireEvent.click(button)
  fireEvent.click(button)
  await waitFor(() =>
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  )
  expect(api.post).toHaveBeenCalledWith(
    `${path}/4/probe`,
    { config_version: 3 },
    expect.anything()
  )
  expect(api.post).toHaveBeenCalledTimes(1)
})

test('a changed probe target requires fresh consent for the new version', async () => {
  const user = await openPage()
  await user.click(screen.getByRole('button', { name: 'Run probe' }))
  const dialog = within(await screen.findByRole('alertdialog'))
  const confirm = dialog.getByRole('button', { name: 'Run probe' })
  vi.mocked(api.post).mockResolvedValueOnce({ data: { success: false } })
  vi.mocked(api.get).mockResolvedValueOnce({
    data: {
      success: true,
      data: {
        ...data,
        profiles: [
          { ...data.profiles[0], config_version: 4, probe_target: 16384 },
        ],
      },
    },
  })
  await user.click(confirm)
  await dialog.findByText((16384).toLocaleString())
  expect(dialog.getByRole('alert')).toHaveTextContent(/reopen/i)
  expect(confirm).toBeDisabled()
  await user.click(dialog.getByRole('button', { name: 'Cancel' }))
  await user.click(screen.getByRole('button', { name: 'Run probe' }))
  const reviewed = within(await screen.findByRole('alertdialog'))
  expect(reviewed.getByText((16384).toLocaleString())).toBeVisible()
  expect(api.post).toHaveBeenCalledTimes(1)
  await user.click(reviewed.getByRole('button', { name: 'Run probe' }))
  await waitFor(() =>
    expect(api.post).toHaveBeenLastCalledWith(
      `${path}/4/probe`,
      { config_version: 4 },
      expect.anything()
    )
  )
})

test('a failed probe can be retried after review without an automatic retry', async () => {
  const user = await openPage()
  await user.click(screen.getByRole('button', { name: 'Run probe' }))
  const confirm = within(await screen.findByRole('alertdialog'))
  vi.mocked(api.post).mockResolvedValueOnce({ data: { success: false } })
  const button = confirm.getByRole('button', { name: 'Run probe' })
  await user.click(button)
  await waitFor(() => expect(api.get).toHaveBeenCalledTimes(2))
  await waitFor(() => expect(button).toBeEnabled())
  expect(api.post).toHaveBeenCalledTimes(1)
  await user.click(button)
  await waitFor(() =>
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  )
  expect(api.post).toHaveBeenCalledTimes(2)
})

test('a rejected refresh hides cached profiles and disables actions until access is restored', async () => {
  const user = await openPage()
  expect(screen.getByText(data.profiles[0].model)).toBeVisible()
  vi.mocked(api.get).mockResolvedValueOnce({
    data: { success: false, message: 'Permission denied' },
  })
  await user.click(screen.getByRole('button', { name: 'Refresh' }))
  await screen.findByRole('alert')
  expect(screen.queryByText(data.profiles[0].model)).not.toBeInTheDocument()
  expect(
    screen.queryByRole('button', { name: 'Run probe' })
  ).not.toBeInTheDocument()
  expect(screen.getByRole('button', { name: 'Settings' })).toBeDisabled()
  await user.click(screen.getByRole('button', { name: 'Retry' }))
  expect(await screen.findByRole('button', { name: 'Run probe' })).toBeEnabled()
  expect(api.post).not.toHaveBeenCalled()
})
