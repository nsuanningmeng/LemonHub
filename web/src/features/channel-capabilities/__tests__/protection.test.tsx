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
import { screen, waitFor, within } from '@testing-library/react'
import { expect, test } from 'vitest'

import { api } from '@/lib/api'
import { formatTimestampToDate } from '@/lib/format'

import {
  data,
  profile,
  openPage,
  path,
  setupCapabilityPage,
} from './management-fixture'

setupCapabilityPage()

test('temporary protection identifies affected users separately from the verified window and expires', async () => {
  const until = 4000000000
  Object.assign(data.profiles[0], {
    strategy: 'auto',
    effective_tokens: 0,
    recall_guard_tokens: 8192,
    recall_guard_until: until,
    protection_action: 'reject',
    protection_reason: 'prefix_loss',
    behavior: {
      state: 'insufficient',
      samples: 3,
      failures: 2,
      skipped: 0,
      duplicates: 0,
      last_observed_at: 1770000000,
      baseline_samples: 0,
      long_samples: 0,
      reasons: { prefix_loss: 2 },
      bands: [{ min_tokens: 8192, samples: 3, failures: 2 }],
    },
  })
  data.profiles.push(
    { ...data.profiles[0], id: 5, model: 'expired', recall_guard_until: 1 },
    { ...profile, id: 6, model: 'legacy' }
  )
  const user = await openPage()
  await user.selectOptions(
    screen.getByRole('combobox', { name: 'Status' }),
    screen.getByRole('option', { name: 'Temporary protection by user' })
  )
  expect(screen.queryByText('expired')).not.toBeInTheDocument()
  expect(screen.queryByText('legacy')).not.toBeInTheDocument()
  expect(screen.getByText(profile.model)).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Details' }))
  const dialog = within(await screen.findByRole('dialog'))
  expect(dialog.getByText(/Lowest threshold/)).toHaveTextContent('8,192')
  expect(dialog.getByText(/Next expiry/)).toHaveTextContent(
    formatTimestampToDate(until)
  )
  expect(dialog.getByText(/same user/)).toHaveTextContent(/streaming mode/)
  expect(
    dialog.getByText(/Reason · Missing system and opening markers/)
  ).toBeVisible()
  expect(dialog.getByLabelText('Failed checks')).toHaveTextContent(
    /Missing system and opening markers\s*2/
  )
})

test('the active window and head loss remain visible when usage looks normal', async () => {
  Object.assign(data.profiles[0], {
    strategy: 'auto',
    verified_tokens: 11007,
    reliable_tokens: 4096,
    effective_tokens: 4096,
    protection_action: 'reroute',
    protection_reason: 'confirmed_loss',
    protection_at: 1770000000,
    quality: {
      empty: 3,
      reasoning_only: 7,
      interrupted: 1,
      invalid_tool: 5,
      stream_error: 2,
      output_overrun: 4,
    },
  })
  data.history = [
    {
      id: 1,
      channel_id: 5,
      profile_id: 4,
      result: 'head_loss',
      reason: 'health_check',
      target: 11007,
      reserved_tokens: 16000,
      tokens: 11500,
      started_at: 1780000000,
      finished_at: 1780000136,
      timeout_seconds: 210,
      instruction: false,
      head: false,
      middle: true,
      tail: true,
    },
  ]
  const user = await openPage()
  expect(screen.getByText(/Automatic protection/)).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Details' }))
  const dialog = within(await screen.findByRole('dialog'))
  expect(dialog.getByText('Reliable input')).toBeVisible()
  expect(dialog.getByText(/Confirmed context loss/)).toBeVisible()
  expect(dialog.getByText(/Rerouted/)).toBeVisible()
  expect(dialog.getByText(/Start of input lost/)).toBeVisible()
  expect(dialog.getByText('Start · Failed')).toBeVisible()
  expect(dialog.getByText(/210 s/)).toBeVisible()
  expect(dialog.getByText(/136 s/)).toBeVisible()
  const quality = within(
    dialog.getByRole('region', { name: 'Response quality' })
  )
  expect(quality.getByText('Reasoning only')).toBeVisible()
  expect(quality.getByText('7')).toBeVisible()
  expect(quality.getByText('Invalid tool calls')).toBeVisible()
  expect(quality.getByText('5')).toBeVisible()
})

test('reset needs confirmation and sends the reviewed version without deleting the profile', async () => {
  const user = await openPage()
  await user.click(screen.getByRole('button', { name: 'Details' }))
  const dialog = within(await screen.findByRole('dialog'))
  await user.click(dialog.getByRole('button', { name: 'Reset learning' }))
  expect(api.post).not.toHaveBeenCalled()
  const confirm = within(await screen.findByRole('alertdialog'))
  expect(confirm.getByText(/cooldown/)).toBeVisible()
  await user.click(confirm.getByRole('button', { name: 'Reset learning' }))
  await waitFor(() =>
    expect(api.post).toHaveBeenCalledWith(
      `${path}/4/reset`,
      { config_version: 3 },
      expect.anything()
    )
  )
  expect(api.delete).not.toHaveBeenCalled()
})

test('a locked profile keeps its inspection tools but cannot reset learning', async () => {
  data.profiles[0].locked = true
  const user = await openPage()
  await user.click(screen.getByRole('button', { name: 'Details' }))
  const dialog = within(await screen.findByRole('dialog'))
  expect(dialog.getByRole('button', { name: 'Reset learning' })).toBeDisabled()
})

test('automatic protection requires explicit review and only submits editable policy fields', async () => {
  Object.assign(data.profiles[0], {
    effective_tokens: 9072,
    reliable_tokens: 9072,
  })
  const user = await openPage()
  await user.click(screen.getByRole('button', { name: 'Edit' }))
  const dialog = within(await screen.findByRole('dialog'))
  await user.selectOptions(
    dialog.getByRole('combobox', {
      name: 'When the context limit is exceeded',
    }),
    'auto'
  )
  expect(dialog.getByText(/same group.*trim/i)).toBeVisible()
  expect(dialog.getByText(/distinct markers/)).toHaveTextContent(/24 hours/)
  await user.click(dialog.getByRole('button', { name: 'Save' }))
  const confirm = within(await screen.findByRole('alertdialog'))
  expect(api.put).not.toHaveBeenCalled()
  await user.click(confirm.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(api.put).toHaveBeenCalledWith(
      `${path}/4`,
      expect.objectContaining({ config_version: 3, strategy: 'auto' }),
      expect.anything()
    )
  )
  expect(api.put).not.toHaveBeenCalledWith(
    `${path}/4`,
    expect.objectContaining({ effective_tokens: 9072 }),
    expect.anything()
  )
})

test('filtering by reasoning-only failures excludes empty replies and legacy profiles without quality data', async () => {
  data.profiles.push(
    {
      ...profile,
      id: 5,
      model: 'reasoning-channel',
      quality: { reasoning_only: 3 },
    },
    { ...profile, id: 6, model: 'empty-channel', quality: { empty: 2 } }
  )
  const user = await openPage()
  await user.selectOptions(
    screen.getByRole('combobox', { name: 'Status' }),
    screen.getByRole('option', { name: 'Reasoning only' })
  )
  expect(screen.getByText('reasoning-channel')).toBeVisible()
  expect(screen.queryByText('empty-channel')).not.toBeInTheDocument()
  expect(screen.queryByText(profile.model)).not.toBeInTheDocument()
})
