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
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import {
  client,
  data,
  openPage,
  path,
  renderPage,
  setupToolPage,
} from './management-fixture'

setupToolPage()

test('an empty tool history still shows the paid probe budget and allows editing settings', async () => {
  data.history = []
  const user = await openPage()
  expect(screen.getByText('No recent probes')).toBeVisible()
  expect(screen.getByText(/5,000 \/ 70,000/)).toBeVisible()
  expect(
    screen.getByRole('progressbar', { name: 'Daily token budget' })
  ).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Settings' }))
  const dialog = within(await screen.findByRole('dialog'))
  expect(dialog.getByText(/still learn from live requests/)).toBeVisible()
  expect(
    dialog.getByRole('spinbutton', { name: 'Probe cooldown (hours)' })
  ).toHaveValue(24)
  expect(api.post).not.toHaveBeenCalled()
})

test.each([
  { enabled: false, probes_enabled: true },
  { enabled: true, probes_enabled: false },
])(
  'a disabled legacy switch prevents paid probes until the operator confirms both budgets ($enabled, $probes_enabled)',
  async (flags) => {
    Object.assign(data.settings, flags)
    const user = await openPage()
    expect(screen.getByText('Disabled')).toBeVisible()
    await user.click(screen.getByRole('button', { name: 'Settings' }))
    const dialog = within(await screen.findByRole('dialog'))
    const paid = dialog.getByRole('switch', { name: 'Allow paid probes' })
    expect(paid).not.toBeChecked()
    await user.click(paid)
    await user.click(dialog.getByRole('button', { name: 'Save Settings' }))
    const confirm = within(await screen.findByRole('alertdialog'))
    expect(confirm.getByText('Gemini channels only')).toBeVisible()
    expect(confirm.getByText(/Daily limits/)).toHaveTextContent(
      /70,000.*30,000/
    )
    expect(api.put).not.toHaveBeenCalled()
    await user.click(confirm.getByRole('button', { name: 'Save Settings' }))
    await waitFor(() =>
      expect(api.put).toHaveBeenCalledWith(
        `${path}/settings`,
        {
          expected_settings: data.settings,
          enabled: true,
          probes_enabled: true,
          daily_tokens: 70000,
          channel_daily_tokens: 30000,
          cooldown_hours: 24,
          gemini_only: true,
        },
        expect.anything()
      )
    )
  }
)

test('disabling paid probes preserves a zero budget and the selected channel scope', async () => {
  const user = await openPage()
  await user.click(screen.getByRole('button', { name: 'Settings' }))
  const dialog = within(await screen.findByRole('dialog'))
  await user.click(dialog.getByRole('switch', { name: 'Allow paid probes' }))
  fireEvent.change(
    dialog.getByRole('spinbutton', { name: 'Daily tokens per channel' }),
    { target: { value: '0' } }
  )
  await user.click(dialog.getByRole('button', { name: 'Save Settings' }))
  await waitFor(() =>
    expect(api.put).toHaveBeenCalledWith(
      `${path}/settings`,
      {
        ...data.settings,
        expected_settings: data.settings,
        enabled: false,
        probes_enabled: false,
        channel_daily_tokens: 0,
      },
      expect.anything()
    )
  )
  expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
})

test('invalid cooldown blocks saving and expanding the paid scope requires confirmation', async () => {
  const user = await openPage()
  await user.click(screen.getByRole('button', { name: 'Settings' }))
  const dialog = within(await screen.findByRole('dialog'))
  await user.click(
    dialog.getByRole('switch', { name: 'Limit paid probes to Gemini channels' })
  )
  const cooldown = dialog.getByRole('spinbutton', {
    name: 'Probe cooldown (hours)',
  })
  const save = dialog.getByRole('button', { name: 'Save Settings' })
  fireEvent.change(cooldown, { target: { value: '0' } })
  await user.click(save)
  await dialog.findByText('Enter a whole number in the allowed range.')
  expect(cooldown).toBeInvalid()
  expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  fireEvent.change(cooldown, { target: { value: '12' } })
  await user.click(save)
  const confirm = within(await screen.findByRole('alertdialog'))
  expect(confirm.getByText('All channel types')).toBeVisible()
  expect(confirm.getByText(/other types.*incur probe charges/)).toBeVisible()
  expect(api.put).not.toHaveBeenCalled()
  await user.click(confirm.getByRole('button', { name: 'Save Settings' }))
  await waitFor(() =>
    expect(api.put).toHaveBeenCalledWith(
      `${path}/settings`,
      {
        ...data.settings,
        expected_settings: data.settings,
        gemini_only: false,
        cooldown_hours: 12,
      },
      expect.anything()
    )
  )
})

test('a failed settings fetch keeps edits unavailable until a successful retry', async () => {
  vi.mocked(api.get).mockRejectedValueOnce(new Error('network'))
  renderPage()
  await screen.findByRole('alert')
  expect(screen.getByRole('button', { name: 'Settings' })).toBeDisabled()
  await userEvent.setup().click(screen.getByRole('button', { name: 'Retry' }))
  await screen.findByText('Used or reserved today (UTC)')
  expect(screen.getByRole('button', { name: 'Settings' })).toBeEnabled()
})

test('a refreshed paid probe switch invalidates an open confirmation', async () => {
  const user = await openPage()
  await user.click(screen.getByRole('button', { name: 'Settings' }))
  const dialog = within(await screen.findByRole('dialog'))
  await user.click(dialog.getByRole('button', { name: 'Save Settings' }))
  await screen.findByRole('alertdialog')
  vi.mocked(api.get).mockResolvedValueOnce({
    data: {
      success: true,
      data: { ...data, settings: { ...data.settings, enabled: false } },
    },
  })
  await act(async () => client.invalidateQueries())
  await screen.findByText('Disabled')
  await waitFor(() =>
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  )
  expect(dialog.getByRole('alert')).toHaveTextContent('Configuration changed')
  expect(dialog.getByRole('button', { name: 'Save Settings' })).toBeDisabled()
  expect(api.put).not.toHaveBeenCalled()
})
