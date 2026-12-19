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
import { expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { formatTimestampToDate } from '@/lib/format'

import { data, openPage, path, setupToolPage } from './management-fixture'

setupToolPage()

const tool = {
  cache_key: 'a'.repeat(64),
  channel_id: 5,
  upstream_model: 'unit-chat-v1',
  upstream_protocol: 'gemini',
  context_floor: 8192,
  stream: true,
  strategy: 'repair',
  failures: 2,
  last_failure: 'missing_required',
  observed_at: 1730000000,
  expires_at: 4000000000,
  locked: false,
}

test('paid tool probes show usage and upstream output overruns', async () => {
  data.history[0].result = 'output_overrun'
  data.history[0].tokens = 1090
  await openPage()
  const row = within(
    screen.getByRole('region', { name: 'Recent tool probes' })
  ).getByRole('listitem')
  expect(row).toHaveTextContent('#5')
  expect(row).toHaveTextContent('Gemini')
  expect(row).toHaveTextContent('Reported output exceeds the limit')
  expect(row).toHaveTextContent('Reserved 1,024 · Used 1,090 tokens')
  expect(row).toHaveTextContent('Timeout · 12 s')
})

test('only active trials for required calls explain temporary compatibility without changing the saved strategy', async () => {
  const trial = {
    ...tool,
    strategy: 'unknown',
    failures: 1,
    forced_trial_strategy: 'prompt',
    forced_trial_until: 3000000000,
  }
  const user = await openPage()
  vi.mocked(api.get).mockResolvedValueOnce({
    data: {
      success: true,
      data: {
        enabled: true,
        passthrough: false,
        strategies: [
          trial,
          { ...trial, cache_key: 'b'.repeat(64), forced_trial_until: 1 },
          {
            ...trial,
            cache_key: 'c'.repeat(64),
            strategy: 'native',
            locked: true,
          },
        ],
      },
    },
  })
  await user.click(
    screen.getByRole('button', { name: /Channel tool strategies/ })
  )
  const dialog = within(await screen.findByRole('dialog'))
  const notice = await dialog.findByText(/Required calls without strict mode/)
  expect(notice).toHaveTextContent('Prompt simulation')
  expect(notice).toHaveTextContent(
    formatTimestampToDate(trial.forced_trial_until)
  )
  expect(dialog.getByText(/Unknown · Auto · Eligible/)).toBeVisible()
  expect(dialog.getByText(/Unknown · Auto · Inactive/)).toBeVisible()
  expect(api.post).not.toHaveBeenCalled()
})

test('only the selected tool target is locked after explicit confirmation', async () => {
  const user = await openPage()
  const button = screen.getByRole('button', { name: /Channel tool strategies/ })
  expect(api.get).not.toHaveBeenCalledWith(
    `${path}/strategies/5`,
    expect.anything()
  )
  vi.mocked(api.get).mockResolvedValueOnce({
    data: {
      success: true,
      data: {
        enabled: true,
        passthrough: false,
        strategies: [
          {
            ...tool,
            cache_key: 'c'.repeat(64),
            context_floor: 32768,
            strategy: '',
          },
          {
            ...tool,
            cache_key: 'b'.repeat(64),
            stream: false,
            context_floor: 0,
            strategy: 'native',
          },
          tool,
        ],
      },
    },
  })
  button.focus()
  await user.keyboard(' ')
  const dialog = within(await screen.findByRole('dialog'))
  expect(dialog.getByText(/Used or reserved today/)).toHaveTextContent(
    '1,500 / 30,000'
  )
  await dialog.findByText(/Text repair/)
  expect(dialog.getByText(/8,192–32,767/)).toHaveTextContent(/Streaming/)
  expect(dialog.getByText(/Unknown · Auto · Inactive/)).toBeVisible()
  expect(dialog.queryByText(tool.cache_key)).not.toBeInTheDocument()
  await user.click(
    dialog.getByRole('button', { name: /Manage strategy.*aaaa/ })
  )
  const confirm = within(await screen.findByRole('alertdialog'))
  expect(confirm.getByText(/30 seconds/)).toHaveTextContent(
    /keeps probe history/
  )
  await user.selectOptions(
    confirm.getByRole('combobox', { name: 'Tool strategy' }),
    'prompt'
  )
  expect(api.post).not.toHaveBeenCalled()
  await user.click(confirm.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(api.post).toHaveBeenCalledWith(
      `${path}/strategies/5`,
      {
        cache_key: tool.cache_key,
        strategy: 'prompt',
        expected_locked: false,
        expected_strategy: 'repair',
      },
      expect.anything()
    )
  )
  expect(api.post).toHaveBeenCalledTimes(1)
})

test('a concurrent lock refreshes the strategy and blocks the stale reset', async () => {
  const user = await openPage()
  const response = (locked: boolean) => ({
    data: {
      success: true,
      data: {
        enabled: true,
        passthrough: false,
        strategies: [{ ...tool, locked }],
      },
    },
  })
  vi.mocked(api.get)
    .mockResolvedValueOnce(response(false))
    .mockResolvedValueOnce(response(true))
  vi.mocked(api.post).mockResolvedValueOnce({
    data: { success: false, message: 'Configuration changed' },
  })
  await user.click(
    screen.getByRole('button', { name: /Channel tool strategies/ })
  )
  const dialog = within(await screen.findByRole('dialog'))
  await user.click(
    await dialog.findByRole('button', { name: /Manage strategy/ })
  )
  const confirm = within(await screen.findByRole('alertdialog'))
  await user.selectOptions(
    confirm.getByRole('combobox', { name: 'Tool strategy' }),
    'reset'
  )
  await user.click(confirm.getByRole('button', { name: 'Save' }))
  expect(await confirm.findByRole('alert')).toHaveTextContent(
    'Configuration changed'
  )
  expect(confirm.getByRole('button', { name: 'Save' })).toBeDisabled()
  expect(api.post).toHaveBeenCalledTimes(1)
})

test('a failed strategy fetch offers a retry and passthrough explains why saved strategies are inactive', async () => {
  const user = await openPage()
  vi.mocked(api.get)
    .mockResolvedValueOnce({ data: { success: false, message: 'private' } })
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: { enabled: true, passthrough: true, strategies: null },
      },
    })
  await user.click(
    screen.getByRole('button', { name: /Channel tool strategies/ })
  )
  const dialog = within(await screen.findByRole('dialog'))
  await dialog.findByRole('alert')
  expect(dialog.queryByText('private')).not.toBeInTheDocument()
  await user.click(dialog.getByRole('button', { name: 'Retry' }))
  await dialog.findByText(/Body passthrough/i)
  expect(dialog.getByText('No tool strategies recorded')).toBeVisible()
  expect(api.post).not.toHaveBeenCalled()
})
