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
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { RedemptionGenerateDrawer } from '../redemption-generate-drawer'

async function openDrawer() {
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: ['fixture'] },
  })
  const user = userEvent.setup()
  render(
    <RedemptionGenerateDrawer
      open
      onOpenChange={vi.fn()}
      onGenerated={vi.fn()}
    />
  )
  await user.type(screen.getByRole('textbox', { name: 'Name' }), 'Gift')
  const quantity = screen.getByRole('spinbutton', { name: 'Quantity' })
  const generate = screen.getByRole('button', { name: 'Generate' })
  return { user, post, quantity, generate }
}

it('blocks empty, fractional and out-of-range quantities before a purchase', async () => {
  const { user, post, quantity, generate } = await openDrawer()
  for (const value of ['', '0', '1.9', '101']) {
    fireEvent.change(quantity, { target: { value } })
    expect(quantity).toBeInvalid()
    await user.click(generate)
    expect(post).not.toHaveBeenCalled()
  }
})

it.each([
  { value: '0', message: 'Quota must be a positive number' },
  { value: '0.01', message: 'Quota must be a positive number' },
  { value: '1000000000000000', message: 'Please enter a valid number' },
])(
  'blocks a purchase when $value converts to an invalid quota',
  async ({ value, message }) => {
    const { config, setConfig } = useSystemConfigStore.getState()
    setConfig({
      currency: {
        ...config.currency,
        quotaDisplayType: 'USD',
        quotaPerUnit: 10,
      },
    })
    try {
      const { user, post, generate } = await openDrawer()
      const input = screen.getByRole('spinbutton', { name: 'Quota (USD)' })
      fireEvent.change(input, { target: { value } })
      await user.click(generate)
      expect(await screen.findByText(message)).toBeVisible()
      expect(input).toHaveAttribute('aria-invalid', 'true')
      expect(post).not.toHaveBeenCalled()
    } finally {
      setConfig(config)
      localStorage.removeItem('system-config-storage')
    }
  }
)

it.each([
  { value: 'default', count: 1 },
  { value: '1e2', count: 100 },
])('purchases $count codes with quantity $value', async ({ value, count }) => {
  const { user, post, quantity, generate } = await openDrawer()
  if (value !== 'default') fireEvent.change(quantity, { target: { value } })
  await user.click(generate)
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/site-admin/redemption/',
      expect.objectContaining({ name: 'Gift', count })
    )
  )
  expect(post).toHaveBeenCalledTimes(1)
})
