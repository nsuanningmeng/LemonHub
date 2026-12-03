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
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, test, vi } from 'vitest'

import { TooltipProvider } from '@/components/ui/tooltip'
import { api } from '@/lib/api'

import { RedemptionTab } from '../redemption-tab'

test('only unrefunded paused purchases can be voided and a concurrent refund removes the action', async () => {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const user = userEvent.setup()
  const code = {
    id: 12,
    site_id: 9,
    user_id: 14,
    key: 'fixture-code',
    name: 'Paused purchase',
    status: 2,
    quota: 2000,
    cost_amount: 20,
    created_time: 1,
    expired_time: 0,
    redeemed_time: 0,
    used_user_id: 0,
  }
  let pending = true
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
    expect(url).toBe('/api/site-admin/redemption/?p=1&page_size=10')
    const items = [
      { ...code, can_void: pending },
      { ...code, id: 13, name: 'Refunded purchase', can_void: false },
      {
        ...code,
        id: 14,
        name: 'Redeemed purchase',
        status: 3,
        redeemed_time: 20,
        used_user_id: 7,
        can_void: false,
      },
      {
        ...code,
        id: 15,
        name: 'Reactivated refund',
        status: 1,
        can_void: false,
      },
      { ...code, id: 16, name: 'Older unused code', status: 1 },
    ]
    return { data: { success: true, data: { items, total: items.length } } }
  })
  const post = vi.spyOn(api, 'post').mockImplementation(async () => {
    pending = false
    return { data: { success: false, code: 'redemption.already_refunded' } }
  })
  try {
    render(
      <QueryClientProvider client={client}>
        <TooltipProvider>
          <RedemptionTab />
        </TooltipProvider>
      </QueryClientProvider>
    )
    const paused = within(
      await screen.findByRole('row', { name: /Paused purchase/ })
    )
    const refunded = within(
      screen.getByRole('row', { name: /Refunded purchase/ })
    )
    const used = within(screen.getByRole('row', { name: /Redeemed purchase/ }))
    expect(paused.getByText('Disabled')).toBeVisible()
    expect(refunded.getByText('Disabled')).toBeVisible()
    expect(used.getByText('Used')).toBeVisible()
    expect(refunded.queryByRole('button', { name: 'Open menu' })).toBeNull()
    expect(used.queryByRole('button', { name: 'Open menu' })).toBeNull()
    const reactivated = within(
      screen.getByRole('row', { name: /Reactivated refund/ })
    )
    expect(reactivated.queryByRole('button', { name: 'Open menu' })).toBeNull()
    const active = within(
      screen.getByRole('row', { name: /Older unused code/ })
    )
    expect(active.getByRole('button', { name: 'Open menu' })).toBeVisible()

    await user.click(paused.getByRole('button', { name: 'Open menu' }))
    await user.click(await screen.findByRole('menuitem', { name: 'Void' }))
    const dialog = await screen.findByRole('alertdialog', {
      name: 'Void Redemption Code',
    })
    await user.click(within(dialog).getByRole('button', { name: 'Void' }))
    expect(post).toHaveBeenCalledWith('/api/site-admin/redemption/12/void')
    await waitFor(() => {
      expect(screen.queryByRole('alertdialog')).toBeNull()
      expect(
        within(
          screen.getByRole('row', { name: /Paused purchase/ })
        ).queryByRole('button', { name: 'Open menu' })
      ).toBeNull()
    })
  } finally {
    cleanup()
    client.clear()
    get.mockRestore()
    post.mockRestore()
  }
})
