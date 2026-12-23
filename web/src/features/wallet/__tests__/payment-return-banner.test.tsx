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
import { cleanup, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { PaymentReturnBanner } from '../components/payment-return-banner'

afterEach(() => {
  cleanup()
})

describe('PaymentReturnBanner', () => {
  it('renders nothing for empty or unknown payment status values', () => {
    const { container } = render(
      <PaymentReturnBanner
        rawStatus='unknown'
        onRefreshBalance={vi.fn()}
        onOpenHistory={vi.fn()}
        onDismiss={vi.fn()}
      />
    )
    expect(container).toBeEmptyDOMElement()
  })

  it.each([
    {
      rawStatus: 'pending',
      expectedTitle: 'Payment confirmation pending',
      expectedSnippet: 'avoid duplicate charges',
    },
    {
      rawStatus: 'success',
      expectedTitle: 'Returned from payment checkout',
      expectedSnippet: 'Check Order History',
    },
    {
      rawStatus: 'fail',
      expectedTitle: 'Payment was not completed',
      expectedSnippet: 'No credits were added',
    },
  ])(
    'renders status-specific guidance for ?pay=$rawStatus and wires reconciliation actions',
    async ({ rawStatus, expectedTitle, expectedSnippet }) => {
      const onRefreshBalance = vi.fn()
      const onOpenHistory = vi.fn()
      const onDismiss = vi.fn()

      render(
        <PaymentReturnBanner
          rawStatus={rawStatus}
          onRefreshBalance={onRefreshBalance}
          onOpenHistory={onOpenHistory}
          onDismiss={onDismiss}
        />
      )

      const banner = screen.getByRole('status')
      expect(banner).toHaveTextContent(expectedTitle)
      expect(banner).toHaveTextContent(expectedSnippet)

      await userEvent.click(
        screen.getByRole('button', { name: 'Refresh balance' })
      )
      expect(onRefreshBalance).toHaveBeenCalledTimes(1)

      await userEvent.click(
        screen.getByRole('button', { name: 'Order History' })
      )
      expect(onOpenHistory).toHaveBeenCalledTimes(1)

      await userEvent.click(
        screen.getByRole('button', { name: 'Dismiss payment notice' })
      )
      expect(onDismiss).toHaveBeenCalledTimes(1)
    }
  )
})
