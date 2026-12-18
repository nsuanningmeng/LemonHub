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
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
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

import { PolicyPanel } from '..'
import { renderWithAdmin, response, status } from '../../__tests__/fixtures'
import { emptyTemplate, validatePolicy } from '../lib/validation'
import type { Config } from '../types'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  useAuthStore.getState().auth.reset()
})

const config: Config = {
  version: 2,
  enabled: true,
  mode: 'block',
  wait_ms: 3000,
  background_ms: 10000,
  high_at: 3,
  disable_at: 5,
  auto_disable: false,
  notify_user: true,
  admin_email: '',
  appeal_url: '',
  low_water: 75,
  high_water: 90,
  window_hours: 24,
  watch_minutes: 30,
  high_minutes: 1440,
  retention_days: 7,
  max_storage_bytes: 1024,
  min_free_bytes: 1,
  cleanup_minutes: 10,
  workers: 16,
  queue: 12,
  queue_bytes: 8192,
  max_bytes: 4096,
  failures: 3,
  min_samples: 3,
  cooldown_sec: 15,
  probe_concurrency: 1,
  recovery: 2,
  users: {},
  groups: {},
  limits: { mode: 'disabled', business: 32, review: 8, rate: 10, burst: 8 },
  default_policy: 'main',
  error: {
    status: 403,
    code: 'content_blocked',
    type: 'policy_error',
    message: 'Rejected {request_id}',
  },
  channel_errors: {},
  policies: [
    {
      id: 'main',
      name: 'Main',
      mode: 'split',
      nodes: ['primary'],
      error: emptyTemplate(),
      directions: [
        {
          id: 'security',
          name: 'Security',
          enabled: true,
          provider: 'jev',
          instructions: 'Classify',
          categories: [],
          proxy: false,
          positive: '',
          negative: '',
          omni: { review: 0.6, block: 0.9, penalty: 0.98 },
          jev: { review: 0.7, block: 0.95, penalty: 0.99 },
          action: 'review',
          auto_penalty: false,
          count: true,
          disable_at: 0,
          error: emptyTemplate(),
        },
      ],
    },
  ],
  nodes: [
    {
      id: 'primary',
      name: 'Test node',
      enabled: true,
      provider: 'jev',
      base_url: 'https://test.invalid',
      model: 'jev-1.16.0',
      keys: ['****1234'],
      group: 'test',
      concurrency: 3,
      timeout_ms: 2000,
      weight: 1,
      context: 32000,
      rpm: 0,
      tpm: 0,
      extensions: [],
    },
  ],
}
const view = {
  site_id: 3,
  config,
  legacy_channels: 2,
  channels: 7,
  users: 19,
  versions: [],
}

async function openPanel(serverConfig: unknown = config, draft?: Config) {
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url.endsWith('/status')) {
      return response({ ...status, permissions: ['list', 'policy'] })
    }
    if (url.endsWith('/config')) {
      return response({ ...view, config: serverConfig, draft })
    }
    throw new Error('Unexpected request')
  })
  const router = createRouter({
    routeTree: createRootRoute({ component: PolicyPanel }),
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  await router.load()
  renderWithAdmin(<RouterProvider router={router} />)
  await screen.findByText('Preview and publish', {}, { timeout: 10000 })
}

test('switching to observation requires a scope preview and explicit publication', async () => {
  await openPanel()
  const post = vi.spyOn(api, 'post').mockResolvedValue(response(view))
  fireEvent.change(screen.getByRole('combobox', { name: 'Review mode' }), {
    target: { value: 'observe' },
  })
  expect(screen.getByText(/Observation cannot block/)).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: 'Preview and publish' }))
  const confirm = within(
    await screen.findByRole('alertdialog', {}, { timeout: 10000 })
  )
  expect(post).toHaveBeenCalledTimes(1)
  expect(post).toHaveBeenCalledWith(
    '/api/content-risk/config',
    { action: 'preview', config: { ...config, mode: 'observe' } },
    { params: { site_id: 3 } }
  )
  expect(confirm.getByText(/7 Channels · 19 Users/)).toBeVisible()
  fireEvent.click(confirm.getByRole('button', { name: 'Confirm' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/content-risk/config',
      { action: 'publish', config: { ...config, mode: 'observe' } },
      { params: { site_id: 3 } }
    )
  )
})

test('an invalid deadline cannot be published and a draft can still be saved', async () => {
  await openPanel()
  const post = vi.spyOn(api, 'post').mockResolvedValue(response(view))
  fireEvent.change(screen.getByLabelText('Review deadline (ms)'), {
    target: { value: '0' },
  })
  fireEvent.click(screen.getByRole('button', { name: 'Preview and publish' }))
  expect(screen.getByRole('alert')).toHaveTextContent('Check timeouts')
  expect(post).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button', { name: 'Save draft' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/content-risk/config',
      { action: 'draft', config: { ...config, wait_ms: 0 } },
      { params: { site_id: 3 } }
    )
  )
})

test('null node arrays and directions without Omni mappings display coverage gaps instead of crashing', async () => {
  await openPanel({
    ...config,
    nodes: [{ ...config.nodes[0], keys: null, extensions: null }],
    policies: [
      {
        ...config.policies[0],
        directions: [{ ...config.policies[0].directions[0], categories: null }],
      },
    ],
  })
  fireEvent.click(screen.getByRole('button', { name: 'Review nodes' }))
  expect(screen.getByText(/0 Keys/)).toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', { name: 'Review policies' }))
  expect(
    screen.getByText('Jev needs an active node and a question.')
  ).toBeVisible()
  fireEvent.change(screen.getByLabelText('Model assignment'), {
    target: { value: 'omni' },
  })
  expect(
    screen.getByText('Select an active Omni node and supported categories.')
  ).toBeVisible()
})

test('a backwards score threshold is rejected for its own direction', async () => {
  await openPanel()
  fireEvent.click(screen.getByRole('button', { name: 'Review policies' }))
  fireEvent.click(screen.getByText(/Security ·/))
  fireEvent.change(screen.getByRole('spinbutton', { name: 'Manual review' }), {
    target: { value: '0.98' },
  })
  fireEvent.click(screen.getByRole('button', { name: 'Preview and publish' }))
  expect(screen.getByRole('alert')).toHaveTextContent('Security')
})

test('stored credentials cannot be redirected and changing provider retains node limits and state', async () => {
  await openPanel()
  fireEvent.click(screen.getByRole('button', { name: 'Review nodes' }))
  fireEvent.click(screen.getByText(/Test node ·/))
  const provider = screen.getByLabelText('Provider')
  expect(provider).toBeDisabled()
  expect(screen.getByLabelText('Base URL')).toBeDisabled()
  expect(screen.getByText('****1234')).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: 'Remove' }))
  expect(provider).toBeEnabled()
  fireEvent.change(provider, { target: { value: 'omni' } })
  expect(screen.getByRole('switch', { name: 'Enabled' })).toBeChecked()
  expect(screen.getByLabelText('Name')).toHaveValue('Test node')
  expect(screen.getByLabelText('Quota group')).toHaveValue('test')
  expect(screen.getByLabelText('Concurrency')).toHaveValue(3)
  expect(screen.getByLabelText('Base URL')).toHaveValue(
    'https://api.openai.com'
  )
  fireEvent.click(screen.getByRole('button', { name: 'Add key' }))
  const input = screen.getByLabelText('New key')
  fireEvent.change(input, { target: { value: '****reserved-secret' } })
  expect(screen.queryByText('****reserved-secret')).not.toBeInTheDocument()
  expect(input).toHaveValue('')
  expect(screen.getByRole('button', { name: 'Save draft' })).toBeDisabled()
  fireEvent.change(input, { target: { value: 'replacement-secret' } })
  expect(screen.getByRole('button', { name: 'Save draft' })).toBeEnabled()
  expect(input).toHaveAttribute('type', 'password')
  expect(input).toHaveValue('replacement-secret')
  expect(provider).toBeDisabled()
  expect(screen.getByLabelText('Base URL')).toBeDisabled()
})

test('opening a policy never lets an untouched published version overwrite the saved draft', async () => {
  await openPanel(config, { ...config, enabled: false })
  expect(screen.getByRole('button', { name: 'Save draft' })).toBeDisabled()
  fireEvent.click(screen.getByRole('button', { name: 'Load draft' }))
  expect(
    screen.getByRole('switch', { name: 'Enable content review for this site' })
  ).not.toBeChecked()
  fireEvent.change(screen.getByLabelText('Review deadline (ms)'), {
    target: { value: '1234' },
  })
  fireEvent.click(screen.getByRole('button', { name: 'Load draft' }))
  fireEvent.click(
    within(await screen.findByRole('alertdialog')).getByRole('button', {
      name: 'Cancel',
    })
  )
  expect(screen.getByLabelText('Review deadline (ms)')).toHaveValue(1234)
})

test('retired directions can keep historical thresholds without blocking a valid live policy', () => {
  const active = config.policies[0].directions[0]
  const retired = {
    ...active,
    id: 'retired',
    enabled: false,
    jev: { review: 0.96, block: 0.7, penalty: 0.98 },
  }
  expect(
    validatePolicy({
      ...config,
      policies: [{ ...config.policies[0], directions: [active, retired] }],
    })
  ).toBeUndefined()
})
