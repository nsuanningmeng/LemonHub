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
import { render, screen } from '@testing-library/react'
import { describe, expect, test } from 'vitest'

import { formatLogQuota } from '@/lib/format'

import { usageLogSchema } from '../../../data/schema'
import type { LogOtherData } from '../../../types'
import { DetailsDialog } from '../details-dialog'

function renderBillingDetails(other: LogOtherData): void {
  const log = usageLogSchema.parse({
    id: 1,
    user_id: 1,
    created_at: 1728000000,
    type: 2,
    content: '',
    model_name: 'billing-test',
    quota: 800000,
    other: JSON.stringify(other),
  })
  render(
    <DetailsDialog
      log={log}
      isAdmin={false}
      open
      onOpenChange={() => undefined}
    />
  )
}

describe('subscription billing details', () => {
  test.each([300000, 0, 800000])(
    'keeps total cost and reports actual source amounts when subscription pays %i',
    (subscriptionQuota) => {
      renderBillingDetails({
        billing_source: 'subscription',
        subscription_consumed: subscriptionQuota,
        wallet_quota_deducted: 800000 - subscriptionQuota,
      })

      expect(screen.getByText('Total Cost').parentElement).toHaveTextContent(
        formatLogQuota(800000)
      )
      expect(
        screen.getByText('Deducted by subscription').parentElement
      ).toHaveTextContent(formatLogQuota(subscriptionQuota))
      expect(
        screen.getByText('Deducted from wallet').parentElement
      ).toHaveTextContent(formatLogQuota(800000 - subscriptionQuota))
    }
  )

  test('preserves legacy subscription details when the wallet split is absent', () => {
    renderBillingDetails({
      billing_source: 'subscription',
      subscription_consumed: 800000,
    })

    expect(screen.getByText('Final Consumed').parentElement).toHaveTextContent(
      formatLogQuota(800000)
    )
    expect(screen.queryByText('Deducted from wallet')).not.toBeInTheDocument()
  })
})

test('recorded time tier displays its exact conditions and all configured rates', () => {
  const expression =
    'hour("Asia/Shanghai") >= 9 && hour("Asia/Shanghai") < 18 ? tier("peak", p * 3 + c * 15 + cr * 0.3) : tier("off-peak", p * 1.5 + c * 7.5 + cr * 0.15)'
  renderBillingDetails({
    billing_mode: 'tiered_expr',
    expr_b64: btoa(expression),
    matched_tier: 'off-peak',
    cache_tokens: 100,
  })
  expect(
    screen.getAllByText(/09:00.*18:00.*Asia\/Shanghai/).length
  ).toBeGreaterThan(0)
  expect(screen.getAllByText(/!.*hour.*Asia\/Shanghai/).length).toBeGreaterThan(
    0
  )
  expect(screen.getAllByText('Matched').length).toBeGreaterThan(0)
})

test('shows the 12-hour write price and splits its tokens from the aggregate cache writes', () => {
  renderBillingDetails({
    model_ratio: 5,
    completion_ratio: 4,
    group_ratio: 1,
    cache_creation_tokens: 1500,
    cache_creation_ratio: 1.25,
    cache_creation_tokens_12h: 1000,
    cache_creation_ratio_12h: 2.5,
  })
  expect(screen.getByText('Cache Write (30m)').parentElement).toHaveTextContent(
    '500'
  )
  expect(screen.getByText('Cache Write (12h)').parentElement).toHaveTextContent(
    '1,000'
  )
  expect(
    screen.getByText('Cache Creation (30m)').parentElement
  ).toHaveTextContent('$12.5/M')
  expect(
    screen.getByText('Cache Creation (12h)').parentElement
  ).toHaveTextContent('$25/M')
  expect(screen.queryByText('Cache Write')).not.toBeInTheDocument()
})

test('keeps legacy undivided cache write counts without inventing a TTL split', () => {
  renderBillingDetails({
    cache_creation_tokens: 1500,
    cache_creation_ratio: 1.25,
  })
  expect(screen.getByText('Cache Write').parentElement).toHaveTextContent(
    '1,500'
  )
  expect(screen.queryByText('Cache Write (12h)')).not.toBeInTheDocument()
})

test('shows cache rates for standard OpenAI usage without Claude or a long TTL', () => {
  renderBillingDetails({
    model_ratio: 5,
    completion_ratio: 4,
    group_ratio: 1,
    cache_tokens: 800,
    cache_ratio: 0.1,
    cache_creation_tokens: 100,
    cache_creation_ratio: 1.25,
  })

  expect(screen.getByText('$1/M')).toBeInTheDocument()
  expect(screen.getByText('$12.5/M')).toBeInTheDocument()
})
