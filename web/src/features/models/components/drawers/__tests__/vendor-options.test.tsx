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
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, onTestFinished, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { ModelMutateDrawer } from '../model-mutate-drawer'

test.each(['rejected', 'repeated'])(
  'a %s vendor page prompts retry instead of offering a partial list when adding a model',
  async (failure) => {
    const user = userEvent.setup()
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    onTestFinished(() => client.clear())
    let recovered = false
    vi.spyOn(api, 'get').mockImplementation(async (url, config) => {
      if (url === '/api/option/') return { data: { success: true, data: [] } }
      if (url !== '/api/vendors/search') {
        throw new Error(`Unexpected GET ${url}`)
      }
      const params = config?.params as { p?: number } | undefined
      const page = params?.p ?? 1
      if (page === 2 && !recovered && failure === 'rejected') {
        return { data: { success: false, message: 'Page unavailable' } }
      }
      return {
        data: {
          success: true,
          data: {
            page,
            total: 2,
            page_size: 1,
            items:
              page === 2 && recovered
                ? [{ id: 1, name: 'Earlier vendor' }]
                : [{ id: 2, name: 'Latest vendor' }],
          },
        },
      }
    })
    render(
      <QueryClientProvider client={client}>
        <ModelMutateDrawer open onOpenChange={() => undefined} />
      </QueryClientProvider>
    )

    expect(
      await screen.findByRole('alert', {}, { timeout: 5000 })
    ).toHaveTextContent('Unable to load vendors')
    const select = screen.getByRole('combobox', { name: 'Vendor' })
    expect(select).toBeDisabled()
    recovered = true
    await user.click(screen.getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(select).toBeEnabled())
    await user.click(select)
    expect(
      await screen.findByRole('option', { name: 'Latest vendor' })
    ).toBeVisible()
    await user.click(screen.getByRole('option', { name: 'Earlier vendor' }))
    expect(select).toHaveTextContent('Earlier vendor')
  }
)
