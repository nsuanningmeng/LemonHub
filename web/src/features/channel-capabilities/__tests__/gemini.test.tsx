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
import { beforeEach, expect, test } from 'vitest'

import { api } from '@/lib/api'

import {
  data,
  openPage,
  path,
  profile,
  setupCapabilityPage,
} from './management-fixture'

setupCapabilityPage()

beforeEach(() => {
  data.settings = {
    ...data.settings,
    gemini_only: true,
    gemini_defaults: true,
    daily_tokens: 65536,
    channel_daily_tokens: 16384,
  }
  data.profiles[0] = {
    ...profile,
    gemini_channel: true,
    gemini_default: true,
    probe_output_limit: 256,
    auto_probe: true,
    initial_probe_mode: 'health_check',
    protocol: 'gemini',
  }
})

test('before discovery the page and settings explain paid defaults for unsaved upgrades', async () => {
  data.profiles = []
  data.settings.probes_enabled = false
  data.settings.daily_tokens = 0
  data.settings.channel_daily_tokens = 0
  const user = await openPage()
  const notice = screen.getByText(/capability settings have never been saved/)
  expect(notice).toHaveTextContent(
    /first automatically created Gemini profile enables paid probes for Gemini channels only/
  )
  expect(notice).toHaveTextContent(/after an upgrade/)
  expect(notice).toHaveTextContent(
    /per UTC day are 65,536 tokens site-wide and 16,384 per channel/
  )
  await user.click(screen.getByRole('button', { name: 'Settings' }))
  const dialog = within(await screen.findByRole('dialog'))
  expect(
    dialog.getByText(/capability settings have never been saved/)
  ).toHaveTextContent(/Saved switches and zero budgets take precedence/)
  expect(api.put).not.toHaveBeenCalled()
  expect(api.post).not.toHaveBeenCalled()
})

test('turning off automatic registration hides the paid defaults on the empty page', async () => {
  data.profiles = []
  data.settings.gemini_defaults = false
  await openPage()
  expect(screen.getByText('No capability profiles yet')).toBeVisible()
  expect(
    screen.queryByText(/capability settings have never been saved/)
  ).not.toBeInTheDocument()
})

test('Gemini-only mode uses the channel type and blocks a Gemini model alias on another channel, including missing type information', async () => {
  data.profiles[0].protocol = 'chat'
  data.profiles.push(
    {
      ...profile,
      id: 6,
      model: 'gemini-foo',
      protocol: 'gemini',
      gemini_channel: false,
    },
    { ...profile, id: 8 }
  )
  const user = await openPage()
  expect(screen.getByText(/Active probes · Gemini channels only/)).toBeVisible()
  expect(screen.getByText('Automatic Gemini profile')).toBeVisible()
  const [eligible, alias, unknown] = screen.getAllByRole('button', {
    name: 'Run probe',
  })
  expect(eligible).toBeEnabled()
  expect(alias).toBeDisabled()
  expect(unknown).toBeDisabled()
  await user.click(alias)
  expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  expect(api.post).not.toHaveBeenCalled()
})

test('a thinking model reserves both 256-token responses before a manual probe can be confirmed', async () => {
  data.settings.channel_daily_tokens = 12891
  const user = await openPage()
  await user.click(screen.getByRole('button', { name: 'Run probe' }))
  const confirm = within(await screen.findByRole('alertdialog'))
  expect(confirm.getByText(/including thinking tokens/)).toBeVisible()
  expect(confirm.getByText(`≥ ${(11392).toLocaleString()}`)).toBeVisible()
  expect(confirm.getByRole('button', { name: 'Run probe' })).toBeDisabled()
  expect(confirm.getByRole('alert')).toHaveTextContent(/Insufficient budget/)
  expect(api.post).not.toHaveBeenCalled()
})

test('an explicit zero budget survives disabling Gemini auto-creation and leaves existing profiles registered', async () => {
  const user = await openPage()
  await user.click(screen.getByRole('button', { name: 'Settings' }))
  const dialog = within(await screen.findByRole('dialog'))
  const create = dialog.getByRole('switch', {
    name: 'Automatically create Gemini profiles',
  })
  expect(create).toBeChecked()
  expect(dialog.getByText(/11,264 tokens/)).toHaveTextContent(
    /stops new profiles only/
  )
  await user.click(create)
  fireEvent.change(
    dialog.getByRole('spinbutton', { name: 'Daily token budget' }),
    { target: { value: '0' } }
  )
  await user.click(dialog.getByRole('button', { name: 'Save Settings' }))
  await waitFor(() =>
    expect(api.put).toHaveBeenCalledWith(
      `${path}/settings`,
      { ...data.settings, gemini_defaults: false, daily_tokens: 0 },
      expect.anything()
    )
  )
  expect(api.delete).not.toHaveBeenCalled()
  expect(api.post).not.toHaveBeenCalled()
})

test('expanding the paid scope warns about existing automated profiles before unlocking other channel types', async () => {
  const user = await openPage()
  await user.click(screen.getByRole('button', { name: 'Settings' }))
  const dialog = within(await screen.findByRole('dialog'))
  const scope = dialog.getByRole('switch', {
    name: 'Limit paid probes to Gemini channels',
  })
  expect(scope).toBeChecked()
  await user.click(scope)
  await user.click(dialog.getByRole('button', { name: 'Save Settings' }))
  const confirm = within(await screen.findByRole('alertdialog'))
  expect(confirm.getByText('All channel types')).toBeVisible()
  expect(confirm.getByText(/other channel types.*incur charges/)).toBeVisible()
  expect(api.put).not.toHaveBeenCalled()
  await user.click(confirm.getByRole('button', { name: 'Save Settings' }))
  await waitFor(() =>
    expect(api.put).toHaveBeenCalledWith(
      `${path}/settings`,
      { ...data.settings, gemini_only: false },
      expect.anything()
    )
  )
})

test('saving an automatically created passive profile needs consent before becoming manually managed', async () => {
  data.profiles[0].auto_probe = false
  const user = await openPage()
  await user.click(screen.getByRole('button', { name: 'Edit' }))
  const dialog = within(await screen.findByRole('dialog'))
  await user.click(dialog.getByRole('button', { name: 'Save' }))
  const confirm = within(await screen.findByRole('alertdialog'))
  expect(confirm.getByText(/manual management/)).toBeVisible()
  expect(api.put).not.toHaveBeenCalled()
})

test('deleting a default profile explains that it will stay deleted', async () => {
  const user = await openPage()
  await user.click(screen.getByRole('button', { name: 'Delete' }))
  const confirm = within(await screen.findByRole('alertdialog'))
  expect(confirm.getByText(/not be recreated automatically/)).toBeVisible()
  expect(api.delete).not.toHaveBeenCalled()
})
