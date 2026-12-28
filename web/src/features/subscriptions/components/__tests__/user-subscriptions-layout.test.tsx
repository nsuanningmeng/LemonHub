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
import { render, screen, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { UserSubscriptionsDialog } from '../dialogs/user-subscriptions-dialog'

afterEach(() => {
  vi.restoreAllMocks()
})

test('long subscription lists keep their full height inside the scrolling drawer', async () => {
  const records = Array.from({ length: 12 }, (_, index) => ({
    subscription: {
      id: index + 1,
      plan_id: 1,
      source: `order-${index + 1}`,
      status: 'active',
    },
  }))
  vi.spyOn(api, 'get').mockImplementation(async (url) => ({
    data: { success: true, data: url.endsWith('/plans') ? [] : records },
  }))
  render(
    <UserSubscriptionsDialog open onOpenChange={vi.fn()} user={{ id: 4 }} />
  )

  const lastRow = await screen.findByRole('row', { name: /order-12/ })
  expect(within(lastRow).getByRole('button', { name: 'Actions' })).toBeEnabled()
  const table = screen.getByRole('table')
  expect(table.closest('.overflow-y-auto')).toHaveClass('flex-col')
  expect(table.closest('.overflow-hidden')).toHaveClass('shrink-0')
})
