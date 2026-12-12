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
import { cleanup, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { SetupWizard } from '../setup-wizard'

const originalConfig = useSystemConfigStore.getState()
let client: QueryClient

beforeEach(() => {
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  useSystemConfigStore.getState().setLoading(false)
})

afterEach(() => {
  cleanup()
  client.clear()
  useSystemConfigStore.setState(originalConfig, true)
  localStorage.clear()
})

function renderSetup() {
  const router = createRouter({
    routeTree: createRootRoute({ component: SetupWizard }),
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })

  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )

  return userEvent.setup()
}

const status = { status: false, root_init: true, database_type: 'mysql' }

test('failed status checks block progression and retry restores the database step', async () => {
  vi.spyOn(api, 'get')
    .mockResolvedValueOnce({ data: { success: false } })
    .mockResolvedValueOnce({ data: { success: true, data: status } })
  const user = renderSetup()
  const retry = await screen.findByRole('button', { name: 'Retry' })
  expect(screen.queryByRole('button', { name: 'Next' })).not.toBeInTheDocument()
  await user.click(retry)

  expect(await screen.findByRole('button', { name: 'Next' })).toBeEnabled()
  expect(screen.getByText('MySQL detected')).toBeInTheDocument()
})

test('advancing via keyboard highlights the active setup step and focuses its title', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { ...status, root_init: false } },
  })
  const user = renderSetup()
  const next = await screen.findByRole('button', { name: 'Next' })
  next.focus()
  await user.keyboard('{Enter}')

  const current = screen.getByRole('listitem', { current: 'step' })
  expect(current).toHaveTextContent('Administrator account')
  expect(
    screen.getByRole('heading', { name: 'Administrator account' })
  ).toHaveFocus()
  await user.tab()
  expect(screen.getByLabelText('Administrator username')).toHaveFocus()
  await user.click(next)
  expect(screen.getByLabelText('Administrator username')).toHaveAttribute(
    'aria-invalid',
    'true'
  )
  expect(current).toHaveAttribute('aria-current', 'step')
})

test('review preserves the chosen mode across back navigation and avoids prompting an initialized administrator for credentials', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: status },
  })
  const user = renderSetup()
  await user.click(await screen.findByRole('button', { name: 'Next' }))

  expect(
    screen.queryByLabelText('Administrator username')
  ).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Next' }))
  await user.click(screen.getByText('Personal use'))
  await user.click(screen.getByRole('button', { name: 'Next' }))

  expect(screen.getByText('Personal use mode')).toBeInTheDocument()
  expect(
    screen.getByText('Existing account will be reused')
  ).toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Back' }))
  expect(screen.getByRole('radio', { name: /Personal use/ })).toBeChecked()
})
