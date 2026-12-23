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
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { cleanup, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { readOnboardingIntent, saveOnboardingIntent } from '@/components/carbon'
import { api } from '@/lib/api'
import * as copyModule from '@/lib/copy-to-clipboard'

import { API_KEY_STATUS } from '../../constants'
import type { ApiKey } from '../../types'
import { ApiKeysProvider } from '../api-keys-provider'
import { ClientIntegrationWorkbench } from '../client-integration-workbench'

const SAMPLE_KEY: ApiKey = {
  id: 42,
  key: 'abc***123',
  status: API_KEY_STATUS.ENABLED,
  name: 'Prod Gateway Key',
  created_time: 1700000000,
  accessed_time: 1700000100,
  expired_time: -1,
  remain_quota: 500000,
  unlimited_quota: true,
  used_quota: 1000,
  model_limits_enabled: false,
  model_limits: '',
  allow_ips: '',
  group: 'vip',
  cross_group_retry: false,
  auto_groups: [],
}

const clients: QueryClient[] = []

afterEach(() => {
  cleanup()
  clients.splice(0).forEach((c) => c.clear())
  vi.restoreAllMocks()
  sessionStorage.clear()
  localStorage.clear()
})

async function renderWorkbench(keys: ApiKey[] = [SAMPLE_KEY]) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)

  const root = createRootRoute()
  const keysRoute = createRoute({
    getParentRoute: () => root,
    path: 'keys',
    component: () => (
      <ApiKeysProvider>
        <ClientIntegrationWorkbench keys={keys} isLoading={false} />
      </ApiKeysProvider>
    ),
  })
  const logsRoute = createRoute({
    getParentRoute: () => root,
    path: 'usage-logs/$section',
    component: () => <div>Logs</div>,
  })

  const router = createRouter({
    routeTree: root.addChildren([keysRoute, logsRoute]),
    history: createMemoryHistory({ initialEntries: ['/keys'] }),
  })
  await router.load()

  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
}

describe('ClientIntegrationWorkbench', () => {
  it('hydrates saved onboarding intent, resolves real key only on copy, and clears intent when dismissed', async () => {
    saveOnboardingIntent({
      client: 'codex',
      model: 'gpt-5.4',
      group: 'vip',
    })

    vi.spyOn(api, 'get').mockResolvedValue({
      data: {
        success: true,
        data: { server_address: window.location.origin },
      },
    })
    const postSpy = vi.spyOn(api, 'post').mockResolvedValue({
      data: {
        success: true,
        data: { key: 'real-secret-token-999' },
      },
    })
    const copySpy = vi
      .spyOn(copyModule, 'copyToClipboard')
      .mockResolvedValue(true)

    await renderWorkbench()

    expect(screen.getByRole('button', { name: 'Codex CLI' })).toHaveAttribute(
      'aria-pressed',
      'true'
    )
    expect(screen.getByLabelText(/Target model/)).toHaveValue('gpt-5.4')
    expect(screen.getByText(/Continuing setup/)).toHaveTextContent('gpt-5.4')

    // Preview must keep the key masked in the rendered DOM
    const previewCode = screen.getByText(/OPENAI_BASE_URL=/).textContent ?? ''
    expect(previewCode).toContain(`${window.location.origin}/v1`)
    expect(previewCode).toContain('sk-abc***123')
    expect(previewCode).not.toContain('real-secret-token-999')

    // Clicking "Click to copy" fetches the unmasked key on demand
    await userEvent.click(screen.getByRole('button', { name: 'Click to copy' }))
    expect(postSpy).toHaveBeenCalledWith('/api/token/42/key')
    expect(copySpy).toHaveBeenCalledTimes(1)
    expect(copySpy.mock.calls[0]?.[0]).toContain('sk-real-secret-token-999')
    expect(copySpy.mock.calls[0]?.[0]).toContain(`${window.location.origin}/v1`)

    // DOM preview still never leaks the real secret
    expect(screen.getByText(/OPENAI_BASE_URL=/).textContent).not.toContain(
      'real-secret-token-999'
    )

    // Dismissing saved setup clears sessionStorage
    await userEvent.click(
      screen.getByRole('button', { name: 'Dismiss saved setup' })
    )
    expect(readOnboardingIntent()).toBeNull()
    expect(screen.queryByText(/Continuing setup/)).not.toBeInTheDocument()
  })
})
