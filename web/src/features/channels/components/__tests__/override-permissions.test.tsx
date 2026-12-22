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
  flexRender,
  getCoreRowModel,
  useReactTable,
} from '@tanstack/react-table'
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { CanceledError } from 'axios'
import { useState } from 'react'
import { toast } from 'sonner'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { CHANNEL_TYPE_ADVANCED_CUSTOM } from '../../lib/advanced-custom'
import { channelsQueryKeys } from '../../lib/channel-actions'
import { channelSchema, type Channel } from '../../types'
import { useChannelsColumns } from '../channels-columns'
import { ChannelsProvider } from '../channels-provider'
import { ChannelMutateDrawer } from '../drawers/channel-mutate-drawer'

const animationsDescriptor = Object.getOwnPropertyDescriptor(
  HTMLElement.prototype,
  'getAnimations'
)
const originalAuth = useAuthStore.getState().auth
let client: QueryClient
let channel: Channel & {
  param_override_configured: boolean
  header_override_configured: boolean
}

function EditingHarness() {
  const [open, setOpen] = useState(true)
  return (
    <QueryClientProvider client={client}>
      <ChannelsProvider>
        <button type='button' onClick={() => setOpen(true)}>
          Reopen editor
        </button>
        <ChannelMutateDrawer
          open={open}
          onOpenChange={setOpen}
          currentRow={open ? channel : null}
        />
      </ChannelsProvider>
    </QueryClientProvider>
  )
}

beforeEach(() => {
  Object.defineProperty(HTMLElement.prototype, 'getAnimations', {
    configurable: true,
    value: () => [],
  })
  localStorage.clear()
  channel = {
    ...channelSchema.parse({
      id: 42,
      name: 'Existing channel',
      type: 1,
      key: '',
      status: 1,
      created_time: 1,
      test_time: 0,
      response_time: 0,
      balance_updated_time: 0,
      models: 'custom-model',
      group: 'default',
      base_url: 'https://saved.example',
      param_override: null,
      header_override: null,
    }),
    param_override_configured: true,
    header_override_configured: true,
  }
  client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  useAuthStore.setState({
    auth: {
      ...originalAuth,
      user: {
        id: 2,
        username: 'writer',
        role: ROLE.ADMIN,
        permissions: {
          admin_permissions: {
            channel: {
              read: true,
              write: true,
              sensitive_write: true,
              secret_view: false,
            },
          },
        },
      },
    },
  })
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === `/api/channel/${channel.id}`) {
      return { data: { success: true, data: channel } }
    }
    if (url === '/api/channel/models') {
      return { data: { success: true, data: [{ id: 'custom-model' }] } }
    }
    if (url === '/api/group/') {
      return { data: { success: true, data: ['default'] } }
    }
    if (url === '/api/prefill_group') {
      return { data: { success: true, data: [] } }
    }
    if (url === '/api/user/2fa/status' || url === '/api/user/passkey') {
      return { data: { success: true, data: { enabled: false } } }
    }
    throw new Error(`Unexpected GET ${url}`)
  })
})

afterEach(() => {
  cleanup()
  if (animationsDescriptor) {
    Object.defineProperty(
      HTMLElement.prototype,
      'getAnimations',
      animationsDescriptor
    )
  } else {
    Reflect.deleteProperty(HTMLElement.prototype, 'getAnimations')
  }
  client.clear()
  localStorage.clear()
  useAuthStore.setState({ auth: originalAuth })
  vi.restoreAllMocks()
})

async function openOverrides() {
  await screen.findByDisplayValue('Existing channel')
  const input = screen.queryByRole('textbox', {
    name: 'Request Header Override',
  })
  if (!input) {
    await userEvent.click(
      screen.getByRole('button', {
        name: /^Advanced Settings Request overrides/,
      })
    )
  }
  return screen.findByRole('textbox', { name: 'Request Header Override' })
}

describe('restricted channel override editing', { timeout: 20000 }, () => {
  test('enabling adaptive tool calling preserves hidden overrides and the hidden proxy', async () => {
    channel = Object.assign(channel, { proxy_configured: true, setting: '{}' })
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    const user = userEvent.setup()
    render(<EditingHarness />)
    await openOverrides()
    const toggle = screen.getByRole('switch', { name: 'Adaptive tool calling' })
    expect(toggle).not.toBeChecked()
    expect(toggle).toHaveAccessibleDescription(
      /at most one eligible test per channel per hour/i
    )
    expect(toggle).toHaveAccessibleDescription(/500 ms.*initial validation/i)
    expect(toggle).toHaveAccessibleDescription(
      /checks may incur upstream charges/i
    )
    toggle.focus()
    await user.keyboard(' ')
    expect(toggle).toBeChecked()
    await user.click(screen.getByRole('button', { name: 'Update Channel' }))
    await waitFor(() => expect(put).toHaveBeenCalledOnce())
    const payload = put.mock.calls[0]?.[1] as Channel
    const settings = JSON.parse(payload.setting ?? '{}')
    expect(settings).toHaveProperty('tool_call_compatibility_enabled', true)
    expect(settings).not.toHaveProperty('proxy')
    expect(payload).not.toHaveProperty('param_override')
    expect(payload).not.toHaveProperty('header_override')
  })

  test('saved tool strategies load on demand without submitting channel edits', async () => {
    const put = vi.spyOn(api, 'put')
    const user = userEvent.setup()
    render(<EditingHarness />)
    await openOverrides()
    const button = screen.getByRole('button', {
      name: 'Channel tool strategies',
    })
    expect(button).toHaveAttribute('aria-expanded', 'false')
    vi.mocked(api.get).mockResolvedValueOnce({
      data: {
        success: true,
        data: { enabled: false, passthrough: false, strategies: [] },
      },
    })
    await user.click(button)
    expect(api.get).toHaveBeenCalledWith(
      '/api/channel/tool-compatibility/strategies/42',
      expect.anything()
    )
    await screen.findByText('No tool strategies recorded')
    expect(put).not.toHaveBeenCalled()
  })

  test('body passthrough locks the saved tool setting until passthrough is disabled', async () => {
    channel.setting = JSON.stringify({
      pass_through_body_enabled: true,
      tool_call_compatibility_enabled: true,
    })
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    const user = userEvent.setup()
    render(<EditingHarness />)
    await openOverrides()
    const toggle = screen.getByRole('switch', { name: 'Adaptive tool calling' })
    expect(toggle).toBeChecked()
    expect(toggle).toHaveAttribute('aria-disabled', 'true')
    await user.click(screen.getByRole('switch', { name: 'Pass Through Body' }))
    expect(toggle).not.toHaveAttribute('aria-disabled', 'true')
    await user.click(toggle)
    await user.click(screen.getByRole('button', { name: 'Update Channel' }))
    await waitFor(() => expect(put).toHaveBeenCalledOnce())
    const payload = put.mock.calls[0]?.[1] as Channel
    expect(JSON.parse(payload.setting ?? '{}')).toMatchObject({
      pass_through_body_enabled: false,
      tool_call_compatibility_enabled: false,
    })
  })

  test('a routing edit preserves hidden proxy, custom routes and credential-bearing base URL', async () => {
    channel = Object.assign(channel, {
      type: CHANNEL_TYPE_ADVANCED_CUSTOM,
      base_url: null,
      base_url_redacted: true,
      proxy_configured: true,
      advanced_custom_configured: true,
      setting: '{"http_protocol":"auto"}',
      settings: '{"upstream_model_update_check_enabled":true}',
    })
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    render(<EditingHarness />)
    await screen.findByDisplayValue('Existing channel')
    expect(screen.getByRole('button', { name: 'Clear Base URL' })).toBeEnabled()
    expect(
      screen.getByRole('button', { name: 'Clear Proxy Address' })
    ).toBeEnabled()
    fireEvent.change(screen.getByRole('textbox', { name: /^Name/ }), {
      target: { value: 'Renamed hidden channel' },
    })
    await userEvent.click(
      screen.getByRole('button', { name: 'Update Channel' })
    )
    await waitFor(() => expect(put).toHaveBeenCalled())
    const payload = put.mock.calls[0]?.[1] as Record<string, string>
    expect(payload).toMatchObject({ name: 'Renamed hidden channel' })
    expect(payload).not.toHaveProperty('base_url')
    expect(JSON.parse(payload.setting)).not.toHaveProperty('proxy')
    expect(JSON.parse(payload.settings)).not.toHaveProperty('advanced_custom')
  })

  test('explicit replacement and subsequent clearing of a hidden proxy is submitted', async () => {
    channel = Object.assign(channel, { proxy_configured: true, setting: '{}' })
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    render(<EditingHarness />)
    await openOverrides()
    const input = screen.getByRole('textbox', { name: 'Proxy Address' })
    fireEvent.change(input, { target: { value: 'http://replacement:3128' } })
    fireEvent.change(input, { target: { value: '' } })
    await userEvent.click(
      screen.getByRole('button', { name: 'Update Channel' })
    )
    await waitFor(() => expect(put).toHaveBeenCalled())
    const payload = put.mock.calls[0]?.[1] as Record<string, string>
    expect(JSON.parse(payload.setting)).toHaveProperty('proxy', '')
  })

  test('a hidden base URL is preserved for a channel type that requires an endpoint', async () => {
    channel = Object.assign(channel, {
      type: 8,
      base_url: null,
      base_url_redacted: true,
    })
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    render(<EditingHarness />)
    await screen.findByDisplayValue('Existing channel')
    await userEvent.click(
      screen.getByRole('button', { name: 'Update Channel' })
    )
    await waitFor(() => expect(put).toHaveBeenCalled())
    expect(put.mock.calls[0]?.[1]).not.toHaveProperty('base_url')
  })

  test('an explicit hidden base URL replacement is submitted while the proxy remains untouched', async () => {
    channel = Object.assign(channel, {
      base_url: null,
      base_url_redacted: true,
      proxy_configured: true,
      setting: '{}',
    })
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    render(<EditingHarness />)
    await screen.findByDisplayValue('Existing channel')
    fireEvent.change(screen.getByRole('textbox', { name: 'Base URL' }), {
      target: { value: 'https://replacement.example' },
    })
    await userEvent.click(
      screen.getByRole('button', { name: 'Update Channel' })
    )
    await waitFor(() => expect(put).toHaveBeenCalled())
    const payload = put.mock.calls[0]?.[1] as Record<string, string>
    expect(payload).toHaveProperty('base_url', 'https://replacement.example')
    expect(JSON.parse(payload.setting)).not.toHaveProperty('proxy')
  })

  test('model preview for hidden custom routes omits untouched sensitive configuration', async () => {
    channel = Object.assign(channel, {
      type: CHANNEL_TYPE_ADVANCED_CUSTOM,
      base_url: null,
      base_url_redacted: true,
      proxy_configured: true,
      advanced_custom_configured: true,
      setting: '{}',
      settings: '{}',
    })
    const post = vi
      .spyOn(api, 'post')
      .mockResolvedValue({ data: { success: true, data: ['custom-model'] } })
    render(<EditingHarness />)
    await screen.findByDisplayValue('Existing channel')
    await userEvent.click(
      screen.getByRole('button', { name: 'Fetch from Upstream' })
    )
    await waitFor(() => expect(post).toHaveBeenCalled())
    const payload = post.mock.calls[0]?.[1] as Record<string, unknown>
    expect(payload).toMatchObject({
      channel_id: 42,
      type: CHANNEL_TYPE_ADVANCED_CUSTOM,
    })
    for (const field of [
      'base_url',
      'proxy',
      'advanced_custom',
      'header_override',
    ]) {
      expect(payload[field]).toBeUndefined()
    }
  })

  test('routing-only save by a sensitive writer preserves both hidden overrides', async () => {
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    render(<EditingHarness />)
    await screen.findByDisplayValue('Existing channel')
    fireEvent.change(screen.getByRole('textbox', { name: /^Name/ }), {
      target: { value: 'Renamed channel' },
    })
    await userEvent.click(
      screen.getByRole('button', { name: 'Update Channel' })
    )
    await waitFor(() => expect(put).toHaveBeenCalled())
    expect(put.mock.calls[0]?.[1]).toMatchObject({ name: 'Renamed channel' })
    expect(put.mock.calls[0]?.[1]).not.toHaveProperty('param_override')
    expect(put.mock.calls[0]?.[1]).not.toHaveProperty('header_override')
  })

  test('a pending mapping confirmation closes when sensitive write permission is revoked', async () => {
    channel.model_mapping = '{"custom-model":"mapped"}'
    const put = vi.spyOn(api, 'put')
    render(<EditingHarness />)
    await screen.findByDisplayValue('Existing channel')
    fireEvent.change(await screen.findByPlaceholderText('gpt-3.5-turbo'), {
      target: { value: 'missing-model' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Update Channel' }))
    const confirm = await screen.findByText('Add and submit')
    const { auth } = useAuthStore.getState()
    await act(async () => {
      useAuthStore.setState({
        auth: {
          ...auth,
          user: {
            id: 2,
            username: 'writer',
            role: ROLE.ADMIN,
            permissions: {
              admin_permissions: {
                channel: { read: true, write: true, sensitive_write: false },
              },
            },
          },
        },
      })
    })
    await waitFor(() => expect(confirm).not.toBeInTheDocument())
    expect(put).not.toHaveBeenCalled()
  })

  test('canceling an update keeps the draft and retries without replacing hidden overrides', async () => {
    let cancel!: (error: Error) => void
    const pending = new Promise<never>((_, reject) => {
      cancel = reject
    })
    const put = vi
      .spyOn(api, 'put')
      .mockReturnValueOnce(pending)
      .mockResolvedValueOnce({
        data: { success: false, message: 'Update denied' },
      })
      .mockResolvedValue({ data: { success: true } })
    const showError = vi.spyOn(toast, 'error')
    render(<EditingHarness />)
    const name = await screen.findByDisplayValue('Existing channel')
    fireEvent.change(name, { target: { value: 'Draft name' } })
    const submit = screen.getByRole('button', { name: 'Update Channel' })
    fireEvent.click(submit)
    await waitFor(() => expect(submit).toBeDisabled())
    await act(async () => cancel(new CanceledError('Update canceled')))
    await waitFor(() => expect(submit).toBeEnabled())
    expect(showError).not.toHaveBeenCalled()
    expect(put).toHaveBeenCalledOnce()

    fireEvent.click(submit)
    await waitFor(() => expect(showError).toHaveBeenCalledWith('Update denied'))
    await waitFor(() => expect(submit).toBeEnabled())
    expect(name).toHaveValue('Draft name')
    fireEvent.click(submit)
    await waitFor(() => expect(put).toHaveBeenCalledTimes(3))
    const retry = put.mock.calls[2]?.[1]
    expect(retry).toMatchObject({ name: 'Draft name' })
    expect(retry).not.toHaveProperty('param_override')
    expect(retry).not.toHaveProperty('header_override')
    await waitFor(() => expect(name).not.toBeInTheDocument())
  })

  test('explicit Clear on a hidden empty field submits only that override', async () => {
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    render(<EditingHarness />)
    const input = await openOverrides()
    expect(input).toHaveValue('')
    const clearButtons = screen.getAllByRole('button', { name: 'Clear' })
    const clear = clearButtons.at(-1)
    expect(clear).toBeDefined()
    if (!clear) {
      throw new Error('Missing header clear action')
    }
    await userEvent.click(clear)
    await userEvent.click(
      screen.getByRole('button', { name: 'Update Channel' })
    )
    await waitFor(() => expect(put).toHaveBeenCalled())
    expect(put.mock.calls[0]?.[1]).toMatchObject({ header_override: '' })
    expect(put.mock.calls[0]?.[1]).not.toHaveProperty('param_override')
  })

  test('header template replaces one hidden configuration and preserves the other', async () => {
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    render(<EditingHarness />)
    await openOverrides()
    await userEvent.click(
      screen.getByRole('button', { name: 'Passthrough Template' })
    )
    await userEvent.click(
      screen.getByRole('button', { name: 'Update Channel' })
    )
    await waitFor(() => expect(put).toHaveBeenCalled())
    expect(put.mock.calls[0]?.[1]).toMatchObject({
      header_override: JSON.stringify({ '*': true }, null, 2),
    })
    expect(put.mock.calls[0]?.[1]).not.toHaveProperty('param_override')
  })
})

test('typing JSON into a hidden parameter override replaces only that field', async () => {
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  render(<EditingHarness />)
  await openOverrides()
  const input = screen.getByRole('textbox', { name: 'Parameter Override' })
  fireEvent.input(input, { target: { value: '{"temperature":0}' } })
  await userEvent.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  expect(put.mock.calls[0]?.[1]).toMatchObject({
    param_override: '{"temperature":0}',
  })
  expect(put.mock.calls[0]?.[1]).not.toHaveProperty('header_override')
}, 20000)

test('saving the visual editor marks a hidden parameter override as explicitly edited', async () => {
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  render(<EditingHarness />)
  await openOverrides()
  await userEvent.click(screen.getByRole('button', { name: 'Visual edit' }))
  await userEvent.click(await screen.findByRole('button', { name: 'Save' }))
  await userEvent.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  expect(put.mock.calls[0]?.[1]).toHaveProperty('param_override')
  expect(put.mock.calls[0]?.[1]).not.toHaveProperty('header_override')
}, 20000)

test('closing and reopening discards explicit edit intent and preserves hidden values', async () => {
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  render(<EditingHarness />)
  await openOverrides()
  await userEvent.click(
    screen.getByRole('button', { name: 'Passthrough Template' })
  )
  await userEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  await userEvent.click(
    await screen.findByRole('button', { name: 'Reopen editor' })
  )
  const input = await screen.findByRole('textbox', {
    name: 'Request Header Override',
  })
  expect(input).toHaveValue('')
  await userEvent.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  expect(put.mock.calls[0]?.[1]).not.toHaveProperty('param_override')
  expect(put.mock.calls[0]?.[1]).not.toHaveProperty('header_override')
}, 20000)

test.each([42, 43])(
  'a late update to channel 42 leaves the reopened draft for channel %i intact',
  async (nextId) => {
    let finish!: () => void
    const pending = new Promise<{ data: { success: boolean } }>((resolve) => {
      finish = () => resolve({ data: { success: true } })
    })
    const put = vi.spyOn(api, 'put').mockReturnValueOnce(pending)
    const list = channelsQueryKeys.list({})
    client.setQueryData(list, [channel])
    render(<EditingHarness />)
    const first = await screen.findByDisplayValue('Existing channel')
    fireEvent.change(first, { target: { value: 'First update' } })
    fireEvent.click(screen.getByRole('button', { name: 'Update Channel' }))
    await waitFor(() => expect(put).toHaveBeenCalledOnce())
    expect(put.mock.calls[0]?.[1]).toMatchObject({
      id: 42,
      name: 'First update',
    })

    fireEvent.click(screen.getByRole('button', { name: 'Close' }))
    await waitFor(() => expect(first).not.toBeInTheDocument())
    if (nextId !== channel.id) {
      channel = { ...channel, id: nextId, name: 'Reopened channel' }
    }
    fireEvent.click(screen.getByRole('button', { name: 'Reopen editor' }))
    const next = await screen.findByDisplayValue(channel.name)
    fireEvent.change(next, { target: { value: 'New draft' } })
    const submit = screen.getByRole('button', { name: 'Update Channel' })
    if (nextId !== 42) expect(submit).toBeEnabled()
    // An immediate detail refetch on the same channel would reset this draft.
    if (nextId === 42) channel = { ...channel, name: 'First update' }
    await act(async () => finish())
    await waitFor(() =>
      expect(client.getQueryState(list)?.isInvalidated).toBe(true)
    )
    expect(screen.getByDisplayValue('New draft')).toBeVisible()
    const originalDetail = client
      .getQueryCache()
      .find({ queryKey: channelsQueryKeys.detail(42), exact: false })
    expect(originalDetail?.state.isInvalidated).toBe(true)
    await waitFor(() => expect(submit).toBeEnabled())
    expect(put).toHaveBeenCalledOnce()
  },
  30000
)

test.each([true, false])(
  'secret-view permission %s controls read access without granting sensitive writes',
  async (secretView) => {
    channel.param_override = '{"private":"PARAM_SENTINEL"}'
    channel.header_override = '{"X-Private":"HEADER_SENTINEL"}'
    useAuthStore.setState({
      auth: {
        ...originalAuth,
        user: {
          id: 2,
          username: 'reader',
          role: ROLE.ADMIN,
          permissions: {
            admin_permissions: {
              channel: {
                read: true,
                write: true,
                sensitive_write: false,
                secret_view: secretView,
              },
            },
          },
        },
      },
    })
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    render(<EditingHarness />)
    const input = await openOverrides()
    expect(input).toBeDisabled()
    expect(
      screen.getByRole('switch', { name: 'Adaptive tool calling' })
    ).toHaveAttribute('aria-disabled', 'true')
    expect(
      screen.queryByRole('button', { name: 'Channel tool strategies' })
    ).not.toBeInTheDocument()
    expect(input).toHaveValue(secretView ? channel.header_override : '')
    expect(
      screen.getByRole('textbox', { name: 'Parameter Override' })
    ).toHaveValue(secretView ? channel.param_override : '')
    if (!secretView) {
      expect(
        screen.getAllByText(
          'Existing configuration is hidden because you do not have permission to view channel secrets.'
        )
      ).toHaveLength(2)
    }
    await userEvent.click(
      screen.getByRole('button', { name: 'Update Channel' })
    )
    await waitFor(() => expect(put).toHaveBeenCalled())
    expect(put.mock.calls[0]?.[1]).not.toHaveProperty('param_override')
    expect(put.mock.calls[0]?.[1]).not.toHaveProperty('header_override')
  },
  20000
)

function NameCell() {
  const table = useReactTable({
    data: [channel],
    columns: useChannelsColumns({ enableSelection: false }),
    getCoreRowModel: getCoreRowModel(),
  })
  const cell = table
    .getRowModel()
    .rows[0]?.getAllCells()
    .find((item) => item.column.id === 'name')
  return cell ? flexRender(cell.column.columnDef.cell, cell.getContext()) : null
}

test('a configured but hidden parameter override keeps the list indicator', async () => {
  render(
    <QueryClientProvider client={client}>
      <ChannelsProvider>
        <NameCell />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  expect(
    screen.getByRole('img', { name: 'Override request parameters' })
  ).toBeInTheDocument()
})

test.each([false, true])(
  'changing authorization scope (secret view %s) removes prior values when the new detail request fails',
  async (secretView) => {
    channel.param_override = '{"private":"PARAM_SENTINEL"}'
    channel.header_override = '{"X-Private":"HEADER_SENTINEL"}'
    useAuthStore.setState({
      auth: {
        ...originalAuth,
        user: { id: 1, username: 'root', role: ROLE.SUPER_ADMIN },
      },
    })
    render(<EditingHarness />)
    const input = await openOverrides()
    expect(input).toHaveValue(channel.header_override)
    vi.mocked(api.get).mockRejectedValueOnce(new Error('Access denied'))
    await act(async () => {
      useAuthStore.setState({
        auth: {
          ...originalAuth,
          user: {
            id: secretView ? 2 : 1,
            username: 'operator',
            role: ROLE.ADMIN,
            permissions: {
              admin_permissions: {
                channel: {
                  read: true,
                  write: true,
                  sensitive_write: true,
                  secret_view: secretView,
                },
              },
            },
          },
        },
      })
    })
    await waitFor(() => {
      expect(
        screen.getByRole('textbox', { name: 'Request Header Override' })
      ).toHaveValue('')
    })
    expect(
      screen.queryByDisplayValue(channel.param_override)
    ).not.toBeInTheDocument()
    expect(
      screen.queryByDisplayValue(channel.header_override)
    ).not.toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'Update Channel' })
    ).toBeDisabled()
  },
  20000
)

test('revealed keys are cleared when the signed-in root identity changes', async () => {
  useAuthStore.setState({
    auth: {
      ...originalAuth,
      user: { id: 1, username: 'first-root', role: ROLE.SUPER_ADMIN },
    },
  })
  vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: { key: 'FIRST_ROOT_KEY_SENTINEL' } },
  })
  render(<EditingHarness />)
  await screen.findByDisplayValue('Existing channel')
  await userEvent.click(screen.getByRole('button', { name: 'Reveal key' }))
  await screen.findByDisplayValue('FIRST_ROOT_KEY_SENTINEL')
  await act(async () => {
    useAuthStore.setState({
      auth: {
        ...originalAuth,
        user: { id: 7, username: 'second-root', role: ROLE.SUPER_ADMIN },
      },
    })
  })
  await waitFor(() =>
    expect(
      screen.getByPlaceholderText('Hidden — verify to reveal')
    ).toHaveValue('')
  )
}, 20000)

test.each(['reopen', 'channel'] as const)(
  'a late key response cannot populate the editor after %s',
  async (transition) => {
    useAuthStore.setState({
      auth: {
        ...originalAuth,
        user: { id: 1, username: 'root', role: ROLE.SUPER_ADMIN },
      },
    })
    let resolveKey!: (value: {
      data: { success: boolean; data: { key: string } }
    }) => void
    const keyRequest = new Promise<{
      data: { success: boolean; data: { key: string } }
    }>((resolve) => {
      resolveKey = resolve
    })
    const post = vi.spyOn(api, 'post').mockReturnValue(keyRequest)
    const view = render(<EditingHarness />)
    await screen.findByDisplayValue('Existing channel')
    await userEvent.click(screen.getByRole('button', { name: 'Reveal key' }))
    expect(post).toHaveBeenCalledWith(
      '/api/channel/42/key',
      undefined,
      expect.anything()
    )
    if (transition === 'reopen') {
      await userEvent.click(screen.getByRole('button', { name: 'Cancel' }))
      await userEvent.click(
        screen.getByRole('button', { name: 'Reopen editor' })
      )
      await screen.findByDisplayValue('Existing channel')
    } else {
      channel = { ...channel, id: 43, name: 'Next channel' }
      const get = vi.mocked(api.get).getMockImplementation()
      vi.mocked(api.get).mockImplementation(async (url, ...args) => {
        if (url === '/api/channel/43') {
          return { data: { success: true, data: channel } }
        }
        if (!get) throw new Error('Missing original GET fixture')
        return get(url, ...args)
      })
      view.rerender(<EditingHarness />)
      await screen.findByDisplayValue('Next channel')
    }
    await act(async () => {
      resolveKey({
        data: { success: true, data: { key: 'LATE_KEY_SENTINEL' } },
      })
    })
    expect(
      screen.getByPlaceholderText('Hidden — verify to reveal')
    ).toHaveValue('')
    expect(
      screen.queryByDisplayValue('LATE_KEY_SENTINEL')
    ).not.toBeInTheDocument()
  },
  20000
)
