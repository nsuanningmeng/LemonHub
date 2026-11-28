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
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { AxiosHeaders, type AxiosResponse } from 'axios'
import { useState } from 'react'
import { expect, test, vi } from 'vitest'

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
  scopes: ['ticket_get'],
  expires_at: 2000000000,
}
function listed(credentials: (typeof credential)[] = []) {
  return response({
    success: true,
    data: {
      credentials,
      available_tools: [
        'ticket_get',
        'survey_reward_grant',
        'dashboard_admin_api',
      ],
    },
  })
}

function ManageCredentials() {
  const [open, setOpen] = useState(true)
  return open ? (
    <McpCredentialsDialog
      ownerId={1}
      canManageSurveys={false}
      onClose={() => setOpen(false)}
    />
  ) : (
    <button type='button' onClick={() => setOpen(true)}>
      Manage
    </button>
  )
}

function renderManager() {
  const client = new QueryClient()
  render(
    <QueryClientProvider client={client}>
      <ManageCredentials />
    </QueryClientProvider>
  )
  return client
}

test('issues only selected tools and clears the one-time token when the dialog is dismissed', async () => {
  vi.spyOn(api, 'get')
    .mockResolvedValueOnce(listed())
    .mockResolvedValue(listed([credential]))
  const issued = 'mcp_fixture_secret'
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue(
      response({ success: true, data: { credential, secret: issued } })
    )
  const user = userEvent.setup()
  const client = renderManager()
  expect(await screen.findByLabelText('MCP server URL')).toHaveValue(
    new URL('/mcp', window.location.origin).href
  )
  await user.type(await screen.findByLabelText('Name'), credential.name)
  const create = screen.getByRole('button', { name: 'Create MCP credential' })
  expect(create).toBeDisabled()
  await user.click(screen.getByRole('checkbox', { name: 'ticket_get' }))
  await user.click(create)
  expect(post).toHaveBeenCalledWith('/api/mcp-credentials/', {
    name: credential.name,
    scopes: credential.scopes,
    expires_at: expect.any(Number),
  })
  expect(await screen.findByLabelText('MCP bearer token')).toHaveValue(issued)
  expect(await screen.findByText(credential.name)).toBeVisible()
  expect(
    JSON.stringify(
      client
        .getQueryCache()
        .getAll()
        .map((item) => item.state.data)
    )
  ).not.toContain(issued)
  await user.keyboard('{Escape}')
  await user.click(await screen.findByRole('button', { name: 'Manage' }))
  expect(await screen.findByRole('button', { name: 'Revoke' })).toBeVisible()
  expect(screen.queryByDisplayValue(issued)).not.toBeInTheDocument()
})

test('reward grants require a valid campaign and dropping the grant removes the binding', async () => {
  vi.spyOn(api, 'get').mockResolvedValue(listed())
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue(response({ success: false }))
  const user = userEvent.setup()
  renderManager()
  await user.type(await screen.findByLabelText('Name'), 'Survey')
  const grant = screen.getByRole('checkbox', { name: 'survey_reward_grant' })
  await user.click(grant)
  const create = screen.getByRole('button', { name: 'Create MCP credential' })
  expect(create).toBeDisabled()
  const campaign = screen.getByLabelText('Survey campaign ID')
  await user.type(campaign, '12')
  await user.click(create)
  expect(post).toHaveBeenCalledWith(
    '/api/mcp-credentials/',
    expect.objectContaining({
      scopes: ['survey_reward_grant'],
      survey_campaign_id: 12,
    })
  )
  await user.click(grant)
  expect(screen.queryByLabelText('Survey campaign ID')).not.toBeInTheDocument()
  await user.click(screen.getByRole('checkbox', { name: 'ticket_get' }))
  await user.click(create)
  expect(post.mock.lastCall?.[1]).not.toHaveProperty('survey_campaign_id')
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
  expect(await screen.findByText('No MCP credentials')).toBeVisible()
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
    name: 'Extended dashboard API access (high privilege)',
  })
  const survey = screen.getByRole('checkbox', { name: 'survey_reward_grant' })
  const ticket = screen.getByRole('checkbox', { name: 'ticket_get' })
  const create = screen.getByRole('button', { name: 'Create MCP credential' })

  expect(extended).not.toBeChecked()
  expect(extended).toHaveAccessibleDescription(/read and change site data/)
  await user.click(ticket)
  await user.click(survey)
  await user.type(screen.getByLabelText('Survey campaign ID'), '7')
  await user.click(extended)
  expect(ticket).not.toBeChecked()
  expect(survey).not.toBeChecked()
  expect(screen.queryByLabelText('Survey campaign ID')).not.toBeInTheDocument()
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
    scopes: ['ticket_get'],
    expires_at: expect.any(Number),
  })
})

test('extended dashboard access is hidden when the server offers only scoped tools', async () => {
  vi.spyOn(api, 'get').mockResolvedValue(
    response({
      success: true,
      data: { credentials: [], available_tools: ['ticket_get'] },
    })
  )
  renderManager()
  expect(
    await screen.findByRole('checkbox', { name: 'ticket_get' })
  ).toBeVisible()
  expect(
    screen.queryByRole('checkbox', {
      name: 'Extended dashboard API access (high privilege)',
    })
  ).not.toBeInTheDocument()
})
