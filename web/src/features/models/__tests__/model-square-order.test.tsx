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
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { ModelSquareOrderDialog } from '../components/dialogs/model-square-order-dialog'

const order = {
  sort_mode: 'mixed',
  sort_metric: 'tokens',
  sort_days: 7,
  sort_models: ['beta'],
}
const response = {
  data: {
    success: true,
    data: {
      order,
      models: [
        { model_name: 'alpha', requests: 20, tokens: 10 },
        { model_name: 'beta', requests: 5, tokens: 1 },
        { model_name: 'gamma', requests: 3, tokens: 60 },
      ],
    },
  },
}
afterEach(() => vi.restoreAllMocks())

function renderDialog() {
  const close = vi.fn()
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <ModelSquareOrderDialog onClose={close} />
    </QueryClientProvider>
  )
  return close
}

test('waits for saved pins before editing and writes the entire new order once', async () => {
  const user = userEvent.setup()
  let resolve!: (value: typeof response) => void
  const pending = new Promise<typeof response>((done) => {
    resolve = done
  })
  vi.spyOn(api, 'get').mockImplementation(async () => pending)
  const save = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const close = renderDialog()
  expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled()
  resolve(response)
  const preview = await screen.findByRole('list', { name: 'Other models' })
  expect(within(preview).getAllByRole('listitem')[0]).toHaveTextContent('gamma')
  await user.click(screen.getByRole('button', { name: 'Requests' }))
  expect(within(preview).getAllByRole('listitem')[0]).toHaveTextContent('alpha')
  await user.click(screen.getByRole('combobox', { name: 'Add pinned model' }))
  await user.click(await screen.findByRole('option', { name: 'gamma' }))
  await user.click(screen.getByRole('button', { name: 'Move gamma up' }))
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(close).toHaveBeenCalledOnce())
  expect(save).toHaveBeenCalledOnce()
  const [url, body] = save.mock.calls[0]
  expect(url).toBe('/api/option/')
  expect(body).toMatchObject({ key: 'ModelSquareOrder' })
  expect(JSON.parse((body as { value: string }).value)).toEqual({
    ...order,
    sort_metric: 'requests',
    sort_models: ['gamma', 'beta'],
  })
})

test('failed loading cannot overwrite the saved order with defaults', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({ data: { success: false } })
  const save = vi.spyOn(api, 'put')
  renderDialog()
  expect(await screen.findByRole('alert')).toBeVisible()
  expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled()
  expect(save).not.toHaveBeenCalled()
})

test('rejected saves leave the unsaved order available for another attempt', async () => {
  const user = userEvent.setup()
  vi.spyOn(api, 'get').mockResolvedValue(response)
  vi.spyOn(api, 'put').mockResolvedValue({
    data: { success: false, message: 'Rejected' },
  })
  const close = renderDialog()
  await user.click(await screen.findByRole('button', { name: 'Remove beta' }))
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Save' })).toBeEnabled()
  )
  expect(close).not.toHaveBeenCalled()
  expect(screen.queryByRole('button', { name: 'Remove beta' })).toBeNull()
})
