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
import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { AxiosHeaders, type AxiosResponse } from 'axios'
import { createInstance } from 'i18next'
import { useState } from 'react'
import { I18nextProvider } from 'react-i18next'
import { expect, test, vi } from 'vitest'

import en from '@/i18n/locales/en.json'
import zh from '@/i18n/locales/zh.json'
import { api } from '@/lib/api'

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
  credentials: (typeof credential)[] = [],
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
