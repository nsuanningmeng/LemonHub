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
import { act, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { submitMcpConsent } from '../api'
import { McpConsent } from '../consent'

const request = 'R'.repeat(43)
const preview = {
  client_id: 'grok-ops',
  redirect_uri: 'https://connector.example/return?workspace=alpha',
  resource: 'https://admin.example/mcp',
  scope: 'mcp',
}
const active = {
  id: 3,
  revision: 'a'.repeat(64),
  name: 'Support operations',
  oauth_enabled: true,
  scopes: ['ticket_detail'],
  expires_at: 4102444800,
}

afterEach(() => useAuthStore.getState().auth.reset())

function renderConsent(role: number, handle: string = request) {
  useAuthStore.getState().auth.setUser({ id: 11, username: 'operator', role })
  const client = new QueryClient()
  render(
    <QueryClientProvider client={client}>
      <McpConsent request={handle} />
    </QueryClientProvider>
  )
  return client
}

function consentApis() {
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        credentials: [
          active,
          { ...active, id: 4, name: 'Legacy', oauth_enabled: false },
          { ...active, id: 5, name: 'Expired', expires_at: 1 },
          { ...active, id: 6, name: 'Missing revision', revision: undefined },
          { ...active, id: 7, name: 'Invalid revision', revision: 'invalid' },
        ],
        available_tools: active.scopes,
        oauth_client_id: preview.client_id,
        oauth_resource: preview.resource,
      },
    },
  })
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValueOnce({ data: { success: true, data: preview } })
  return { post, get }
}

test.each([ROLE.GUEST, ROLE.USER, ROLE.SITE_ADMIN])(
  'does not request consent data for role %s',
  (role) => {
    const { get, post } = consentApis()
    renderConsent(role)
    expect(screen.getByRole('alert')).toHaveTextContent('Permission denied')
    expect(post).not.toHaveBeenCalled()
    expect(get).not.toHaveBeenCalled()
  }
)

test('rejects an invalid handoff locally', () => {
  const { post } = consentApis()
  renderConsent(ROLE.ADMIN, 'https://example.test/')
  expect(screen.getByRole('alert')).toHaveTextContent('invalid or has expired')
  expect(post).not.toHaveBeenCalled()
})

test('shows the registered client and grants only the explicitly selected active connection', async () => {
  const { post } = consentApis()
  post.mockResolvedValueOnce({
    data: {
      success: true,
      data: {
        redirect_uri: 'https://unregistered.example/return?code=fixture',
      },
    },
  })
  const user = userEvent.setup()
  renderConsent(ROLE.ADMIN)
  expect(await screen.findByText(preview.client_id)).toBeVisible()
  expect(screen.getByText(preview.redirect_uri)).toBeVisible()
  expect(screen.getByText('Signed in as operator')).toBeVisible()
  expect(screen.getAllByRole('radio')).toHaveLength(1)
  const approve = screen.getByRole('button', { name: 'Authorize' })
  expect(approve).toBeDisabled()
  expect(post).toHaveBeenCalledTimes(1)
  await user.click(screen.getByRole('radio', { name: active.name }))
  expect(screen.getByText('Read ticket messages')).toBeVisible()
  await user.click(approve)
  expect(post).toHaveBeenLastCalledWith(
    '/api/mcp/oauth/consent',
    {
      request,
      approve: true,
      credential_id: active.id,
      credential_revision: active.revision,
    },
    expect.any(Object)
  )
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Authorization could not be completed'
  )
})

test('requires an explicit new selection when the shared management query changes', async () => {
  const { get, post } = consentApis()
  const user = userEvent.setup()
  const client = renderConsent(ROLE.ADMIN)
  const radio = await screen.findByRole('radio', { name: active.name })
  await user.click(radio)
  const approve = screen.getByRole('button', { name: 'Authorize' })
  expect(approve).toBeEnabled()

  const next = { ...active, revision: 'b'.repeat(64), scopes: ['ticket_list'] }
  const queryKey = ['mcp-credentials', 11]
  const records = (item: typeof active) => ({
    credentials: [item],
    available_tools: item.scopes,
    oauth_client_id: preview.client_id,
    oauth_resource: preview.resource,
  })
  get.mockResolvedValue({ data: { success: true, data: records(next) } })
  await user.click(
    screen.getByRole('button', { name: 'Manage MCP connections' })
  )
  await screen.findByRole('dialog')
  await act(() => client.invalidateQueries({ queryKey }))
  await user.keyboard('{Escape}')
  await waitFor(() =>
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  )
  expect(
    await screen.findByText(
      'This connection changed. Select it again to review its current permissions.'
    )
  ).toBeVisible()
  expect(radio).not.toBeChecked()
  expect(approve).toBeDisabled()
  expect(post).toHaveBeenCalledTimes(1)

  // A reappearing old cache entry cannot restore a discarded choice.
  await act(async () => {
    client.setQueryData(queryKey, records(active))
  })
  expect(approve).toBeDisabled()
  await act(async () => {
    client.setQueryData(queryKey, records(next))
  })
  await user.click(radio)
  expect(await screen.findByText('List support tickets')).toBeVisible()
  expect(approve).toBeEnabled()
})

test('allows denial without choosing a connection and handles an expired decision', async () => {
  const { post } = consentApis()
  post.mockRejectedValueOnce(new Error('invalid_request'))
  const user = userEvent.setup()
  renderConsent(ROLE.SUPER_ADMIN)
  await user.click(await screen.findByRole('button', { name: 'Deny access' }))
  expect(post).toHaveBeenLastCalledWith(
    '/api/mcp/oauth/consent',
    { request, approve: false },
    expect.any(Object)
  )
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Reconnect from your agent'
  )
})

test('accepts the registered HTTPS callback with its original query and OAuth response parameters', async () => {
  const next = `${
    preview.redirect_uri
  }&code=fixture&state=client-state&iss=https%3A%2F%2Fadmin.example`
  vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: { redirect_uri: next } },
  })
  expect(
    (
      await submitMcpConsent(
        request,
        {
          approve: true,
          credential_id: active.id,
          credential_revision: active.revision,
        },
        preview.redirect_uri
      )
    ).href
  ).toBe(next)
})

test.each([
  'http://connector.example/return?workspace=alpha',
  'https://connector.example/other?workspace=alpha',
  'https://connector.example/return?workspace=beta',
  'https://user@connector.example/return?workspace=alpha',
  'https://connector.example/return?workspace=alpha#location',
])('rejects changed callback %s', async (next) => {
  vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: { redirect_uri: next } },
  })
  await expect(
    submitMcpConsent(
      request,
      {
        approve: true,
        credential_id: active.id,
        credential_revision: active.revision,
      },
      preview.redirect_uri
    )
  ).rejects.toThrow()
})
