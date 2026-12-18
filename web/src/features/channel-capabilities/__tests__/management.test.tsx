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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { ChannelCapabilities } from '../index'
import type { Capabilities, Profile } from '../types'

const path = '/api/channel/capabilities'
const passiveDefaults = {
  behavior_mode: 'auto',
  require_json: false,
  required_text: '',
  forbidden_text: '',
  reply_language: '',
  required_tool: '',
  behavior_retest: false,
} as const
const profile: Profile = {
  ...passiveDefaults,
  id: 4,
  channel_id: 5,
  channel_name: 'Artemis',
  model: 'unit-chat',
  upstream_model: 'unit-chat-v1',
  protocol: 'chat',
  strategy: 'monitor',
  key_fingerprint: '',
  config_version: 3,
  context_limit: 0,
  reserve_tokens: 0,
  reinforce_at: 0,
  reminder: '',
  probe_target: 8192,
  auto_probe: false,
  initial_probe_mode: 'on_demand',
  locked: false,
  state: 'unknown',
  verified_tokens: 0,
  failed_tokens: 0,
  instruction_tokens: 0,
  observed_tokens: 0,
  samples: 0,
  anomalies: 0,
  unknown_samples: 0,
  consecutive: 0,
  last_observed_at: 0,
  last_probe_at: 0,
  running_until: 0,
  probe_count: 0,
  probe_tokens: 0,
  last_result: '',
}
let data: Capabilities
let client: QueryClient

beforeEach(() => {
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  data = {
    profiles: [{ ...profile }],
    history: [],
    used_today: 5000,
    channel_usage: { 5: 1500 },
    settings: {
      enabled: true,
      probes_enabled: true,
      daily_tokens: 70000,
      channel_daily_tokens: 30000,
      cooldown_hours: 24,
      anomaly_threshold: 3,
    },
  }
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === path) return { data: { success: true, data } }
    if (url === '/api/channel') {
      return {
        data: {
          success: true,
          data: {
            items: [
              {
                id: 5,
                name: 'Artemis',
                models: 'unit-chat,unit-chat-v2',
                channel_info: {
                  is_multi_key: true,
                  multi_key_size: 102,
                  multi_key_status_list: { 100: 2 },
                },
              },
            ],
          },
        },
      }
    }
    throw new Error('Unexpected request')
  })
  vi.spyOn(api, 'post').mockImplementation(async () => ({
    data: { success: true },
  }))
  vi.spyOn(api, 'put').mockImplementation(async () => ({
    data: { success: true },
  }))
  vi.spyOn(api, 'delete').mockImplementation(async () => ({
    data: { success: true },
  }))
})
afterEach(() => client.clear())

function renderPage() {
  const router = createRouter({
    routeTree: createRootRoute({ component: ChannelCapabilities }),
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
}

async function openPage() {
  renderPage()
  await screen.findByText('Used or reserved today (UTC)')
  return userEvent.setup()
}

test(
  'an empty list can register the first key without activating probes or rewriting requests',
  { timeout: 15000 },
  async () => {
    data.profiles = []
    const user = await openPage()
    expect(screen.getByText('No capability profiles yet')).toBeVisible()
    await user.click(
      screen.getByRole('button', { name: 'Add capability profile' })
    )
    const dialog = within(await screen.findByRole('dialog'))
    const channel = dialog.getByRole('combobox', { name: 'Channel' })
    expect(dialog.getByRole('combobox', { name: 'Model' })).toBeDisabled()
    expect(api.get).not.toHaveBeenCalledWith('/api/channel', expect.anything())
    expect(
      dialog.queryByRole('combobox', { name: 'First probe trigger' })
    ).not.toBeInTheDocument()
    await user.click(channel)
    await user.click(await screen.findByRole('option', { name: /Artemis/ }))
    await user.click(dialog.getByRole('combobox', { name: 'Model' }))
    await user.click(await screen.findByRole('option', { name: 'unit-chat' }))
    const keys = dialog.getByRole('combobox', { name: 'Channel key' })
    expect(
      within(keys).queryByRole('option', { name: '#101' })
    ).not.toBeInTheDocument()
    await user.selectOptions(keys, '0')
    await user.click(dialog.getByRole('button', { name: 'Next' }))
    expect(keys).toHaveValue('0')
    expect(within(keys).getByRole('option', { name: '#101' })).toBeDisabled()
    expect(within(keys).getByRole('option', { name: '#102' })).toBeEnabled()
    await user.click(dialog.getByRole('button', { name: 'Previous' }))
    expect(keys).toHaveValue('0')
    const auto = dialog.getByRole('switch', { name: 'Automatic probes' })
    expect(auto).not.toBeChecked()
    await user.click(auto)
    expect(
      dialog.getByRole('combobox', { name: 'First probe trigger' })
    ).toHaveValue('health_check')
    await user.click(auto)
    await user.click(dialog.getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(api.post).toHaveBeenCalledWith(
        path,
        {
          channel_id: 5,
          model: 'unit-chat',
          protocol: 'chat',
          key_index: 0,
          strategy: 'monitor',
          context_limit: 0,
          reserve_tokens: 0,
          reinforce_at: 0,
          reminder: '',
          probe_target: 8192,
          auto_probe: false,
          initial_probe_mode: 'health_check',
          ...passiveDefaults,
          locked: false,
        },
        expect.anything()
      )
    )
    expect(api.post).toHaveBeenCalledTimes(1)
  }
)

test('a paid probe requires explicit confirmation after showing the smaller remaining budget', async () => {
  const user = await openPage()
  await user.click(screen.getByRole('button', { name: 'Run probe' }))
  const confirm = within(await screen.findByRole('alertdialog'))
  expect(confirm.getByText((28500).toLocaleString())).toBeVisible()
  expect(api.post).not.toHaveBeenCalled()
  await user.click(confirm.getByRole('button', { name: 'Run probe' }))
  await waitFor(() =>
    expect(api.post).toHaveBeenCalledWith(
      `${path}/4/probe`,
      {},
      expect.anything()
    )
  )
  expect(api.post).toHaveBeenCalledTimes(1)
})

test.each([
  ['disabled probes', { settings: { probes_enabled: false } }],
  [
    'insufficient channel budget',
    { settings: { channel_daily_tokens: 11000 } },
  ],
  ['insufficient global budget', { settings: { daily_tokens: 12500 } }],
  ['locked measurements', { profile: { locked: true } }],
  ['stale configuration', { profile: { state: 'stale' } }],
  ['cooldown', { profile: { last_probe_at: Math.floor(Date.now() / 1000) } }],
] as const)('%s prevent probe confirmation', async (_case, change) => {
  if ('settings' in change) Object.assign(data.settings, change.settings)
  if ('profile' in change) Object.assign(data.profiles[0], change.profile)
  const user = await openPage()
  await user.click(screen.getByRole('button', { name: 'Run probe' }))
  const confirm = within(await screen.findByRole('alertdialog'))
  expect(confirm.getByRole('button', { name: 'Run probe' })).toBeDisabled()
  expect(confirm.getByRole('alert')).toBeVisible()
  expect(api.post).not.toHaveBeenCalled()
})

test(
  'a changed policy requires confirmation and submits only the original version and editable fields',
  { timeout: 15000 },
  async () => {
    const user = await openPage()
    await user.click(screen.getByRole('button', { name: 'Edit' }))
    const dialog = within(await screen.findByRole('dialog'))
    await user.selectOptions(
      dialog.getByRole('combobox', {
        name: 'When the context limit is exceeded',
      }),
      'reject'
    )
    const context = dialog.getByRole('spinbutton', {
      name: 'Context limit (tokens)',
    })
    const reserve = dialog.getByRole('spinbutton', {
      name: 'Output reserve (tokens)',
    })
    fireEvent.change(context, { target: { value: '4096' } })
    fireEvent.change(reserve, { target: { value: '4096' } })
    await user.click(dialog.getByRole('button', { name: 'Save' }))
    await dialog.findByText('Reserve fewer tokens than the context limit.')
    expect(reserve).toBeInvalid()
    fireEvent.change(reserve, { target: { value: '256' } })
    await user.click(dialog.getByRole('button', { name: 'Save' }))
    const confirm = within(await screen.findByRole('alertdialog'))
    expect(api.put).not.toHaveBeenCalled()
    await user.click(confirm.getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(api.put).toHaveBeenCalledWith(
        `${path}/4`,
        {
          config_version: 3,
          strategy: 'reject',
          context_limit: 4096,
          reserve_tokens: 256,
          reinforce_at: 0,
          reminder: '',
          probe_target: 8192,
          auto_probe: false,
          initial_probe_mode: 'on_demand',
          ...passiveDefaults,
          locked: false,
        },
        expect.anything()
      )
    )
  }
)

test('enabling paid probes confirms both daily limits before saving', async () => {
  data.settings.probes_enabled = false
  const user = await openPage()
  await user.click(screen.getByRole('button', { name: 'Settings' }))
  const dialog = within(await screen.findByRole('dialog'))
  await user.click(dialog.getByRole('switch', { name: 'Allow paid probes' }))
  await user.click(dialog.getByRole('button', { name: 'Save Settings' }))
  const confirm = within(await screen.findByRole('alertdialog'))
  expect(confirm.getByText(/Daily limits/)).toHaveTextContent(
    (70000).toLocaleString()
  )
  expect(api.put).not.toHaveBeenCalled()
  await user.click(confirm.getByRole('button', { name: 'Save Settings' }))
  await waitFor(() =>
    expect(api.put).toHaveBeenCalledWith(
      `${path}/settings`,
      { ...data.settings, probes_enabled: true },
      expect.anything()
    )
  )
})

test('a running probe disables duplicate and destructive actions while measurements stay accessible', async () => {
  data.profiles[0].running_until = Math.floor(Date.now() / 1000) + 300
  const user = await openPage()
  for (const name of ['Running', 'Delete', 'Edit']) {
    expect(screen.getByRole('button', { name })).toBeDisabled()
  }
  await user.click(screen.getByRole('button', { name: 'Details' }))
  const dialog = within(await screen.findByRole('dialog'))
  expect(dialog.getByText('No recent probes')).toBeVisible()
  expect(api.post).not.toHaveBeenCalled()
})

test('an error fetching profiles offers a retry and keeps actions unavailable until data is loaded', async () => {
  vi.mocked(api.get).mockRejectedValueOnce(new Error('network'))
  renderPage()
  await screen.findByRole('alert')
  expect(
    screen.getByRole('button', { name: 'Add capability profile' })
  ).toBeDisabled()
  await userEvent.setup().click(screen.getByRole('button', { name: 'Retry' }))
  await screen.findByText('Used or reserved today (UTC)')
  expect(
    screen.getByRole('button', { name: 'Add capability profile' })
  ).toBeEnabled()
})

test('search matches an upstream alias and shows history only for its profile', async () => {
  data.profiles.push({
    ...profile,
    id: 9,
    model: 'another-model',
    upstream_model: 'upstream-b',
    state: 'degraded',
  })
  const record = {
    id: 1,
    profile_id: 4,
    channel_id: 5,
    reason: 'manual',
    result: 'ok',
    target: 6000,
    reserved_tokens: 9000,
    tokens: 6450,
    started_at: 1740000000,
    finished_at: 1740000040,
    instruction: true,
    head: true,
    middle: true,
    tail: true,
  }
  data.history = [
    record,
    {
      ...record,
      id: 2,
      profile_id: 9,
      reason: 'behavior',
      result: 'instruction',
      instruction: false,
    },
  ]
  const user = await openPage()
  const filter = screen.getByRole('searchbox', {
    name: 'Search channel or model',
  })
  fireEvent.change(filter, { target: { value: 'UPSTREAM-B' } })
  expect(screen.queryByText('unit-chat')).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Details' }))
  const dialog = within(await screen.findByRole('dialog'))
  expect(
    dialog.getByText(/Instruction missed · Instruction retest/)
  ).toBeVisible()
  expect(dialog.getByText(/Instruction · Failed/)).toBeVisible()
  expect(dialog.queryByText(/Passed · Manual/)).not.toBeInTheDocument()
})

test('deleting a profile keeps the usage reminder visible and requires confirmation', async () => {
  const user = await openPage()
  await user.click(screen.getByRole('button', { name: 'Delete' }))
  const confirm = within(await screen.findByRole('alertdialog'))
  expect(confirm.getByText(/probe usage is retained/)).toBeVisible()
  expect(api.delete).not.toHaveBeenCalled()
  await user.click(confirm.getByRole('button', { name: 'Delete' }))
  await waitFor(() =>
    expect(api.delete).toHaveBeenCalledWith(`${path}/4`, expect.anything())
  )
})

test('reroute warns about rejection and an output reserve consuming the probe window', async () => {
  const user = await openPage()
  await user.click(screen.getByRole('button', { name: 'Edit' }))
  const dialog = within(await screen.findByRole('dialog'))
  const strategy = dialog.getByRole('combobox', {
    name: 'When the context limit is exceeded',
  })
  fireEvent.change(strategy, { target: { value: 'reroute' } })
  expect(dialog.getByText(/no eligible channel/)).toBeVisible()
  const reserve = dialog.getByRole('spinbutton', {
    name: 'Output reserve (tokens)',
  })
  fireEvent.change(reserve, { target: { value: '8192' } })
  expect(dialog.getByRole('alert')).toHaveTextContent(/no room for input/)
  fireEvent.change(reserve, { target: { value: '300' } })
  expect(dialog.queryByRole('alert')).not.toBeInTheDocument()
  expect(api.put).not.toHaveBeenCalled()
})

test(
  'legacy profiles keep local checks by default and a paid instruction retest requires separate consent',
  { timeout: 15000 },
  async () => {
    Object.assign(data.profiles[0], { behavior_mode: '' })
    const user = await openPage()
    await user.click(screen.getByRole('button', { name: 'Edit' }))
    const dialog = within(await screen.findByRole('dialog'))
    expect(
      dialog.getByRole('combobox', { name: 'Passive checks' })
    ).toHaveValue('auto')
    const paid = dialog.getByRole('switch', {
      name: 'Retest instruction declines',
    })
    expect(paid).not.toBeChecked()
    const lock = dialog.getByRole('switch', { name: 'Lock measurements' })
    await user.click(lock)
    expect(paid).toHaveAttribute('aria-disabled', 'true')
    await user.click(lock)
    await user.click(paid)
    expect(
      dialog.getByRole('switch', { name: 'Automatic probes' })
    ).not.toBeChecked()
    await user.click(dialog.getByRole('button', { name: 'Save' }))
    const confirm = within(await screen.findByRole('alertdialog'))
    expect(
      confirm.getByText(/incur charges even with automatic probes off/)
    ).toBeVisible()
    expect(confirm.getByText(/full target length/)).toHaveTextContent(
      (11136).toLocaleString()
    )
    expect(api.put).not.toHaveBeenCalled()
    await user.click(confirm.getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(api.put).toHaveBeenCalledWith(
        `${path}/4`,
        expect.objectContaining({
          behavior_mode: 'auto',
          behavior_retest: true,
          auto_probe: false,
          strategy: 'monitor',
        }),
        expect.anything()
      )
    )
    expect(api.post).not.toHaveBeenCalled()
  }
)

test(
  'custom checks need a consistent rule, and disabling them warns about losing history and clears all paid and custom fields',
  { timeout: 15000 },
  async () => {
    const user = await openPage()
    await user.click(screen.getByRole('button', { name: 'Edit' }))
    const dialog = within(await screen.findByRole('dialog'))
    const mode = dialog.getByRole('combobox', { name: 'Passive checks' })
    const save = dialog.getByRole('button', { name: 'Save' })
    await user.selectOptions(mode, 'custom')
    await user.click(save)
    expect(await dialog.findByText(/at least one custom check/)).toBeVisible()
    expect(mode).toBeInvalid()
    fireEvent.change(dialog.getByRole('textbox', { name: 'Required text' }), {
      target: { value: 'ref: ok' },
    })
    fireEvent.change(dialog.getByRole('textbox', { name: 'Forbidden text' }), {
      target: { value: 'ok' },
    })
    await user.click(save)
    expect(
      await dialog.findByText(/cannot contain forbidden text/)
    ).toBeVisible()
    await user.click(
      dialog.getByRole('switch', { name: 'Retest instruction declines' })
    )
    await user.selectOptions(mode, 'off')
    expect(
      dialog.queryByRole('textbox', { name: 'Required text' })
    ).not.toBeInTheDocument()
    expect(
      dialog.queryByRole('switch', { name: 'Retest instruction declines' })
    ).not.toBeInTheDocument()
    await user.click(save)
    const confirm = within(await screen.findByRole('alertdialog'))
    expect(confirm.getByText(/clears the instruction history/)).toBeVisible()
    expect(confirm.queryByText(/incur charges/)).not.toBeInTheDocument()
    expect(api.put).not.toHaveBeenCalled()
    await user.click(confirm.getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(api.put).toHaveBeenCalledWith(
        `${path}/4`,
        expect.objectContaining({ ...passiveDefaults, behavior_mode: 'off' }),
        expect.anything()
      )
    )
    expect(api.post).not.toHaveBeenCalled()
  }
)

test('the details separate a matched drop from aggregate bands and exclude raw markers and unknown failure codes', async () => {
  Object.assign(data.profiles[0], {
    behavior_mode: 'custom',
    required_text: 'private-marker',
    behavior: {
      state: 'degraded',
      samples: 36,
      failures: 12,
      skipped: 9,
      duplicates: 2,
      last_observed_at: 1740000040,
      suspect_tokens: 8192,
      baseline_samples: 10,
      baseline_rate: 90,
      long_samples: 8,
      long_rate: 0,
      reasons: { json: 3, required: 9, 'private-unknown-code': 7 },
      bands: [
        { min_tokens: 0, samples: 20, failures: 4 },
        { min_tokens: 8192, samples: 16, failures: 8 },
      ],
    },
  })
  data.profiles.push({
    ...profile,
    id: 7,
    model: 'capacity-only',
    state: 'degraded',
  })
  const user = await openPage()
  await user.selectOptions(
    screen.getByRole('combobox', { name: 'Status' }),
    screen.getByRole('option', { name: 'Lower compliance' })
  )
  expect(screen.queryByText('capacity-only')).not.toBeInTheDocument()
  expect(
    screen.getByText(/Instruction following · Lower compliance/)
  ).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Details' }))
  const dialog = within(await screen.findByRole('dialog'))
  expect(dialog.getByRole('status')).toHaveTextContent(
    /never changes limits or requests/
  )
  const matched = dialog.getByLabelText('Matched comparison')
  expect(matched).toHaveTextContent(/90%.*10 samples/)
  expect(matched).toHaveTextContent(/Long inputs0%.*8 samples/)
  const bands = within(
    dialog.getByRole('table', { name: 'Compliance by input length' })
  )
  expect(bands.getAllByRole('rowheader')).toHaveLength(6)
  expect(bands.getByRole('row', { name: /8 \/ 16/ })).toHaveTextContent('50%')
  expect(bands.getAllByText('Unknown')).toHaveLength(4)
  expect(dialog.getByLabelText('Failed checks')).toHaveTextContent(
    'Required text missing'
  )
  expect(dialog.queryByText(/private-/)).not.toBeInTheDocument()
  await user.click(dialog.getByText('How comparisons work'))
  expect(dialog.getByText(/at least 25 percentage points/)).toBeVisible()
  expect(api.post).not.toHaveBeenCalled()
})

test('unmatched samples have unknown compliance instead of indicating failure', async () => {
  data.profiles[0].behavior = {
    state: 'insufficient',
    samples: 1,
    failures: 0,
    skipped: 5,
    duplicates: 0,
    last_observed_at: 1740000040,
    suspect_tokens: 0,
    baseline_samples: 0,
    baseline_rate: 0,
    long_samples: 0,
    long_rate: 0,
    reasons: {},
    bands: [{ min_tokens: 0, samples: 1, failures: 0 }],
  }
  const user = await openPage()
  await user.click(screen.getByRole('button', { name: 'Details' }))
  const dialog = within(await screen.findByRole('dialog'))
  const matched = within(dialog.getByLabelText('Matched comparison'))
  expect(matched.getAllByText('Unknown')).toHaveLength(2)
  expect(matched.queryByText('0%')).not.toBeInTheDocument()
  expect(dialog.queryByRole('status')).not.toBeInTheDocument()
  expect(dialog.getByText('100%')).toBeVisible()
})

test(
  'a legacy profile stays on demand until an admin confirms the independent first probe after a permitted check',
  { timeout: 15000 },
  async () => {
    Object.assign(data.profiles[0], {
      auto_probe: true,
      initial_probe_mode: '',
    })
    const user = await openPage()
    await user.click(screen.getByRole('button', { name: 'Edit' }))
    const dialog = within(await screen.findByRole('dialog'))
    const trigger = dialog.getByRole('combobox', {
      name: 'First probe trigger',
    })
    expect(trigger).toHaveValue('on_demand')
    expect(dialog.getByText(/first regular request/)).toBeVisible()
    await user.selectOptions(trigger, 'health_check')
    expect(dialog.getByText(/channel\.sensitive_write/)).toHaveTextContent(
      /User traffic never triggers/
    )
    const lock = dialog.getByRole('switch', { name: 'Lock measurements' })
    await user.click(lock)
    expect(trigger).toBeDisabled()
    await user.click(lock)
    await user.click(dialog.getByRole('button', { name: 'Save' }))
    const confirm = within(await screen.findByRole('alertdialog'))
    expect(confirm.getByText(/After a successful channel check/)).toBeVisible()
    expect(confirm.getByText(/incur upstream charges/)).toBeVisible()
    expect(api.put).not.toHaveBeenCalled()
    await user.click(confirm.getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(api.put).toHaveBeenCalledWith(
        `${path}/4`,
        expect.objectContaining({
          auto_probe: true,
          initial_probe_mode: 'health_check',
          behavior_retest: false,
        }),
        expect.anything()
      )
    )
    expect(api.post).not.toHaveBeenCalled()
  }
)

test('health checks appear as a distinct reason in the probe history', async () => {
  data.history = [
    {
      id: 51,
      profile_id: 4,
      channel_id: 5,
      reason: 'health_check',
      result: 'ok',
      target: 8192,
      reserved_tokens: 12000,
      tokens: 8761,
      started_at: 1740000000,
      finished_at: 1740000040,
      instruction: true,
      head: true,
      middle: true,
      tail: true,
    },
  ]
  const user = await openPage()
  await user.click(screen.getByRole('button', { name: 'Details' }))
  const dialog = within(await screen.findByRole('dialog'))
  expect(dialog.getByText(/Passed · Channel health check/)).toBeVisible()
  expect(api.post).not.toHaveBeenCalled()
})
