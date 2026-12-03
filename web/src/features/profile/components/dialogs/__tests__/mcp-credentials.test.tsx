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
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { AxiosHeaders, type AxiosResponse } from 'axios'
import { createInstance } from 'i18next'
import { useState } from 'react'
import { I18nextProvider } from 'react-i18next'
import { toast } from 'sonner'
import { expect, test, vi } from 'vitest'

import type { McpConnection } from '@/features/profile/hooks/use-mcp-connections'
import en from '@/i18n/locales/en.json'
import zh from '@/i18n/locales/zh.json'
import { api } from '@/lib/api'
import dayjs from '@/lib/dayjs'

import { McpCredentialsDialog } from '../mcp-credentials-dialog'

function response<T>(data: T): AxiosResponse<T> {
  return {
    data,
    status: 200,
    statusText: 'OK',
    headers: {},
    config: { headers: new AxiosHeaders() },
  }
}

const credential = {
  id: 32,
  name: 'Support',
  scopes: ['ticket_detail'],
  oauth_enabled: true,
  expires_at: 2000000000,
}
function listed(
  credentials: McpConnection[] = [],
  tools = ['ticket_detail', 'dashboard_admin_api']
) {
  return response({
    success: true,
    data: {
      credentials,
      available_tools: tools,
      oauth_resource: 'https://main.example/mcp',
      oauth_client_id: 'grok-ops',
    },
  })
}

function ManageCredentials(props: { canManageSurveys: boolean }) {
  const [open, setOpen] = useState(true)
  return open ? (
    <McpCredentialsDialog
      ownerId={1}
      canManageSurveys={props.canManageSurveys}
      onClose={() => setOpen(false)}
    />
  ) : (
    <button type='button' onClick={() => setOpen(true)}>
      Manage
    </button>
  )
}

function renderManager(canManageSurveys = false) {
  const client = new QueryClient()
  render(
    <QueryClientProvider client={client}>
      <ManageCredentials canManageSurveys={canManageSurveys} />
    </QueryClientProvider>
  )
  return client
}

test('creates a named connection with only the selected tools and shows the configured OAuth resource and client ID', async () => {
  vi.spyOn(api, 'get')
    .mockResolvedValueOnce(listed())
    .mockResolvedValue(listed([credential]))
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue(response({ success: true, data: { credential } }))
  const user = userEvent.setup()
  renderManager()
  expect(await screen.findByLabelText('MCP server URL')).toHaveValue(
    'https://main.example/mcp'
  )
  expect(screen.getByLabelText('OAuth Client ID')).toHaveValue('grok-ops')
  await user.type(await screen.findByLabelText('Name'), credential.name)
  const create = screen.getByRole('button', { name: 'Create MCP connection' })
  expect(create).toBeDisabled()
  await user.click(screen.getByRole('checkbox', { name: /ticket_detail/ }))
  await user.click(create)
  expect(post).toHaveBeenCalledWith('/api/mcp-credentials/', {
    name: credential.name,
    scopes: credential.scopes,
    expires_at: expect.any(Number),
  })
  expect(await screen.findByText(credential.name)).toBeVisible()
  await waitFor(() => expect(screen.getByLabelText('Name')).toHaveValue(''))
  expect(screen.queryByLabelText('MCP bearer token')).not.toBeInTheDocument()
})

test('changing language updates available and issued tool names while preserving their protocol IDs', async () => {
  const issued = { ...credential, scopes: ['ticket_detail', 'retired_tool'] }
  vi.spyOn(api, 'get').mockResolvedValue(listed([issued]))
  const i18n = createInstance()
  await i18n.init({ lng: 'en', fallbackLng: 'en', resources: { en, zh } })
  const nameKey = 'Read ticket messages'
  render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={new QueryClient()}>
        <ManageCredentials canManageSurveys={false} />
      </QueryClientProvider>
    </I18nextProvider>
  )
  const ticket = await screen.findByRole('checkbox', { name: /ticket_detail/ })
  expect(ticket).toHaveAccessibleName(/Read ticket messages/)
  expect(screen.getAllByText(nameKey)).toHaveLength(2)
  await act(async () => {
    await i18n.changeLanguage('zh')
  })
  const translated = i18n.t(nameKey)
  expect(translated).not.toBe(nameKey)
  expect(ticket).toHaveAccessibleName(new RegExp(translated))
  expect(ticket).toHaveAccessibleName(/ticket_detail/)
  expect(screen.getAllByText(translated)).toHaveLength(2)
  expect(screen.getAllByText('ticket_detail')).toHaveLength(2)
  expect(screen.getByText('retired_tool')).toBeVisible()
})

test.each([false, true])(
  'the default credential screen omits survey controls (root = %s)',
  async (isRoot) => {
    vi.spyOn(api, 'get').mockResolvedValue(
      listed([], ['ticket_detail', 'survey_reward_grant'])
    )
    renderManager(isRoot)
    expect(
      await screen.findByRole('checkbox', { name: /ticket_detail/ })
    ).toBeVisible()
    expect(screen.queryByText(/survey/i)).not.toBeInTheDocument()
    expect(
      screen.queryByLabelText('Survey campaign ID')
    ).not.toBeInTheDocument()
    const activities = screen.queryByRole('button', {
      name: 'Temporary activities',
    })
    if (isRoot) expect(activities).toBeVisible()
    else expect(activities).not.toBeInTheDocument()
  }
)

test('a root can explicitly issue a campaign credential and then return to ordinary issuance', async () => {
  vi.spyOn(api, 'get').mockResolvedValue(listed())
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue(response({ success: false }))
  const user = userEvent.setup()
  renderManager(true)
  await user.click(
    await screen.findByRole('button', { name: 'Temporary activities' })
  )
  const campaign = screen.getByLabelText('Survey campaign ID')
  await user.type(campaign, '0')
  expect(screen.getByRole('button', { name: 'Use campaign' })).toBeDisabled()
  await user.clear(campaign)
  await user.type(campaign, '12')
  await user.click(screen.getByRole('button', { name: 'Use campaign' }))
  const grant = screen.getByRole('checkbox', { name: /survey_reward_grant/ })
  expect(grant).toBeChecked()
  expect(grant).toHaveAttribute('aria-disabled', 'true')
  expect(
    screen.queryByRole('checkbox', {
      name: /Extended dashboard API access/,
    })
  ).not.toBeInTheDocument()
  await user.type(await screen.findByLabelText('Name'), 'Seasonal support')
  await user.click(screen.getByRole('checkbox', { name: /ticket_detail/ }))
  await user.click(
    screen.getByRole('button', { name: 'Create MCP connection' })
  )
  expect(post).toHaveBeenCalledWith('/api/mcp-credentials/', {
    name: 'Seasonal support',
    scopes: ['survey_reward_grant', 'ticket_detail'],
    survey_campaign_id: 12,
    expires_at: expect.any(Number),
  })
  await user.click(screen.getByRole('button', { name: 'Back' }))
  expect(screen.queryByLabelText('Survey campaign ID')).not.toBeInTheDocument()
  expect(screen.getByLabelText('Name')).toHaveValue('')
  await user.type(screen.getByLabelText('Name'), 'Ops')
  await user.click(screen.getByRole('checkbox', { name: /ticket_detail/ }))
  await user.click(
    screen.getByRole('button', { name: 'Create MCP connection' })
  )
  expect(post.mock.lastCall).toEqual([
    '/api/mcp-credentials/',
    {
      name: 'Ops',
      scopes: ['ticket_detail'],
      expires_at: expect.any(Number),
    },
  ])
})

test('revoking requires confirmation and removes the credential after success', async () => {
  vi.spyOn(api, 'get')
    .mockResolvedValueOnce(listed([credential]))
    .mockResolvedValue(listed())
  const del = vi
    .spyOn(api, 'delete')
    .mockResolvedValue(response({ success: true }))
  const user = userEvent.setup()
  renderManager()
  await user.click(await screen.findByRole('button', { name: 'Revoke' }))
  expect(del).not.toHaveBeenCalled()
  await user.click(
    within(screen.getByRole('alertdialog')).getByRole('button', {
      name: 'Cancel',
    })
  )
  expect(del).not.toHaveBeenCalled()
  await user.click(screen.getByRole('button', { name: 'Revoke' }))
  await user.click(
    within(screen.getByRole('alertdialog')).getByRole('button', {
      name: 'Revoke',
    })
  )
  expect(del).toHaveBeenCalledWith('/api/mcp-credentials/32')
  await waitFor(() =>
    expect(screen.queryByText(credential.name)).not.toBeInTheDocument()
  )
  expect(await screen.findByText('No MCP connections')).toBeVisible()
})

test('extended dashboard access and individual tools replace one another when selected', async () => {
  vi.spyOn(api, 'get').mockResolvedValue(listed())
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue(response({ success: false }))
  const user = userEvent.setup()
  renderManager()
  await user.type(await screen.findByLabelText('Name'), 'Dashboard')
  const extended = screen.getByRole('checkbox', {
    name: /Extended dashboard API access/,
  })
  const ticket = screen.getByRole('checkbox', { name: /ticket_detail/ })
  const create = screen.getByRole('button', { name: 'Create MCP connection' })

  expect(extended).not.toBeChecked()
  expect(extended).toHaveAccessibleDescription(/read and change site data/)
  await user.click(ticket)
  await user.click(extended)
  expect(ticket).not.toBeChecked()
  await user.click(create)
  expect(post.mock.lastCall?.[1]).toEqual({
    name: 'Dashboard',
    scopes: ['dashboard_admin_api'],
    expires_at: expect.any(Number),
  })

  await user.click(ticket)
  expect(extended).not.toBeChecked()
  await user.click(create)
  expect(post.mock.lastCall?.[1]).toEqual({
    name: 'Dashboard',
    scopes: ['ticket_detail'],
    expires_at: expect.any(Number),
  })
})

test('extended dashboard access is hidden when the server offers only scoped tools', async () => {
  vi.spyOn(api, 'get').mockResolvedValue(listed([], ['ticket_detail']))
  renderManager()
  expect(
    await screen.findByRole('checkbox', { name: /ticket_detail/ })
  ).toBeVisible()
  expect(
    screen.queryByRole('checkbox', {
      name: /Extended dashboard API access/,
    })
  ).not.toBeInTheDocument()
})

test('legacy tokens can still be revoked when OAuth has not been configured', async () => {
  vi.spyOn(api, 'get').mockResolvedValue(
    response({
      success: true,
      data: {
        credentials: [{ ...credential, oauth_enabled: false }],
        available_tools: [],
      },
    })
  )
  renderManager()
  expect(await screen.findByText('Legacy token disabled')).toBeVisible()
  expect(
    screen.getByText('OAuth client registration is not configured.')
  ).toBeVisible()
  expect(
    screen.queryByRole('button', { name: 'Create MCP connection' })
  ).not.toBeInTheDocument()
  expect(screen.getByRole('button', { name: 'Revoke' })).toBeEnabled()
})

test('renaming keeps the exact expiry and unavailable tools without interrupting the agent', async () => {
  const expiry = dayjs().add(3, 'day').second(37).unix()
  const issued = {
    ...credential,
    revision: '1'.repeat(64),
    expires_at: expiry,
    scopes: ['ticket_detail', 'retired_tool'],
  }
  vi.spyOn(api, 'get').mockResolvedValue(listed([issued]))
  const patch = vi
    .spyOn(api, 'patch')
    .mockResolvedValue(
      response({ success: true, data: { reauthorization_required: false } })
    )
  const notify = vi.spyOn(toast, 'success')
  const user = userEvent.setup()
  renderManager()
  await user.click(await screen.findByRole('button', { name: 'Edit Support' }))
  const expires = screen.getByLabelText<HTMLInputElement>('Expires at')
  expect(new Date(expires.value).getTime() / 1000).toBe(expiry)
  expect(screen.getByRole('checkbox', { name: /retired_tool/ })).toBeChecked()
  expect(screen.getByRole('button', { name: 'Save changes' })).toBeDisabled()
  await user.clear(screen.getByLabelText('Name'))
  await user.type(screen.getByLabelText('Name'), 'Triage')
  await user.click(screen.getByRole('button', { name: 'Save changes' }))
  expect(patch).toHaveBeenCalledWith('/api/mcp-credentials/32', {
    name: 'Triage',
    base_revision: issued.revision,
  })
  expect(notify).toHaveBeenCalledWith('Connection updated.')
})

test('switching the dashboard delegation or changing its deadline prompts reauthorization', async () => {
  const issued = {
    ...credential,
    revision: '2'.repeat(64),
    name: '🚀'.repeat(80),
    scopes: ['dashboard_admin_api'],
  }
  vi.spyOn(api, 'get').mockResolvedValue(listed([issued]))
  const patch = vi
    .spyOn(api, 'patch')
    .mockResolvedValue(
      response({ success: true, data: { reauthorization_required: true } })
    )
  const notify = vi.spyOn(toast, 'success')
  const user = userEvent.setup()
  renderManager()
  await user.click(
    await screen.findByRole('button', { name: `Edit ${issued.name}` })
  )
  const dashboard = screen.getByRole('checkbox', {
    name: /dashboard_admin_api/,
  })
  expect(dashboard).toBeChecked()
  await user.click(screen.getByRole('checkbox', { name: /ticket_detail/ }))
  expect(dashboard).not.toBeChecked()
  expect(
    screen.getByText(/Changing the allowed tools or expiration/)
  ).toBeVisible()
  const name = screen.getByLabelText('Name')
  fireEvent.change(name, { target: { value: 'a'.repeat(81) } })
  expect(
    await screen.findByText(
      'Use 1 to 80 printable characters for the credential name.'
    )
  ).toBeVisible()
  expect(screen.getByRole('button', { name: 'Save changes' })).toBeDisabled()
  fireEvent.change(name, { target: { value: issued.name } })
  const deadline = dayjs().add(4, 'day').second(31)
  fireEvent.change(screen.getByLabelText('Expires at'), {
    target: { value: deadline.format('YYYY-MM-DDTHH:mm:ss') },
  })
  await user.click(screen.getByRole('button', { name: 'Save changes' }))
  expect(patch).toHaveBeenCalledWith('/api/mcp-credentials/32', {
    base_revision: issued.revision,
    scopes: ['ticket_detail'],
    expires_at: deadline.unix(),
  })
  expect(notify).toHaveBeenCalledWith(
    'Connection updated. Reconnect your agent to authorize it again.'
  )
})

test('editing a survey connection preserves its campaign and reward grant in ordinary mode', async () => {
  const issued = {
    ...credential,
    revision: '3'.repeat(64),
    scopes: ['survey_reward_grant', 'ticket_detail'],
    survey_campaign_id: 13,
  }
  vi.spyOn(api, 'get').mockResolvedValue(
    listed([issued], ['ticket_detail', 'dashboard_admin_api', 'ticket_close'])
  )
  const patch = vi
    .spyOn(api, 'patch')
    .mockResolvedValue(
      response({ success: true, data: { reauthorization_required: true } })
    )
  const user = userEvent.setup()
  renderManager(true)
  await user.click(await screen.findByRole('button', { name: 'Edit Support' }))
  expect(screen.getByText('Survey campaign ID · 13')).toBeVisible()
  const grant = screen.getByRole('checkbox', { name: /survey_reward_grant/ })
  expect(grant).toBeChecked()
  expect(grant).toHaveAttribute('aria-disabled', 'true')
  expect(
    screen.queryByRole('checkbox', { name: /dashboard_admin_api/ })
  ).not.toBeInTheDocument()
  await user.click(screen.getByRole('checkbox', { name: /ticket_close/ }))
  await user.click(screen.getByRole('button', { name: 'Save changes' }))
  expect(patch).toHaveBeenCalledWith('/api/mcp-credentials/32', {
    base_revision: issued.revision,
    scopes: ['survey_reward_grant', 'ticket_detail', 'ticket_close'],
  })
})

test('a conflicting edit keeps the draft and requires reviewing the latest version', async () => {
  const initial = { ...credential, revision: '4'.repeat(64) }
  const latest = {
    ...initial,
    name: 'Other administrator edit',
    revision: '5'.repeat(64),
    scopes: ['dashboard_admin_api'],
  }
  vi.spyOn(api, 'get')
    .mockResolvedValueOnce(listed([initial]))
    .mockResolvedValue(listed([latest]))
  const patch = vi
    .spyOn(api, 'patch')
    .mockRejectedValueOnce({ isAxiosError: true, response: { status: 409 } })
    .mockResolvedValue(
      response({ success: true, data: { reauthorization_required: false } })
    )
  const user = userEvent.setup()
  renderManager()
  await user.click(await screen.findByRole('button', { name: 'Edit Support' }))
  await user.type(screen.getByLabelText('Name'), ' draft')
  await user.click(screen.getByRole('button', { name: 'Save changes' }))
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'This connection changed.'
  )
  expect(screen.getByLabelText('Name')).toHaveValue('Support draft')
  expect(screen.getByRole('button', { name: 'Save changes' })).toBeDisabled()
  expect(patch).toHaveBeenCalledTimes(1)
  await user.click(screen.getByRole('button', { name: 'Reload settings' }))
  await waitFor(() =>
    expect(screen.getByLabelText('Name')).toHaveValue(latest.name)
  )
  expect(
    screen.getByRole('checkbox', { name: /dashboard_admin_api/ })
  ).toBeChecked()
  await user.type(screen.getByLabelText('Name'), ' reviewed')
  await user.click(screen.getByRole('button', { name: 'Save changes' }))
  expect(patch.mock.lastCall).toEqual([
    '/api/mcp-credentials/32',
    { base_revision: latest.revision, name: `${latest.name} reviewed` },
  ])
})

test('ineligible connections retain their revoke action and a canceled activity edit returns to the same mode', async () => {
  const active = { ...credential, revision: '6'.repeat(64) }
  const oldOwner = { ...credential, id: 33, name: 'Old authorization' }
  const expired = { ...active, id: 34, name: 'Expired', expires_at: 1 }
  const legacy = { ...active, id: 35, name: 'Static', oauth_enabled: false }
  vi.spyOn(api, 'get').mockResolvedValue(
    listed([active, oldOwner, expired, legacy])
  )
  const patch = vi.spyOn(api, 'patch')
  const user = userEvent.setup()
  renderManager(true)
  await user.click(
    await screen.findByRole('button', { name: 'Temporary activities' })
  )
  await user.type(screen.getByLabelText('Survey campaign ID'), '19')
  await user.click(screen.getByRole('button', { name: 'Use campaign' }))
  expect(screen.getByText('Survey campaign ID · 19')).toBeVisible()
  expect(screen.getAllByRole('button', { name: 'Revoke' })).toHaveLength(4)
  expect(screen.getAllByRole('button', { name: /^Edit / })).toHaveLength(1)
  await user.click(screen.getByRole('button', { name: 'Edit Support' }))
  await user.type(screen.getByRole('textbox', { name: 'Name' }), ' canceled')
  await user.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(screen.getByText('Survey campaign ID · 19')).toBeVisible()
  expect(patch).not.toHaveBeenCalled()
})
