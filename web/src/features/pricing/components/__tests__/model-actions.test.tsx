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
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, test, vi } from 'vitest'

import * as currency from '@/lib/currency'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { ModelCard } from '../model-card'
import { PricingTable } from '../pricing-table'

const model = {
  id: 1,
  model_name: 'model-identifier-'.repeat(6),
  quota_type: 0,
  model_ratio: 1,
  completion_ratio: 3,
  enable_groups: ['default'],
}
const client = new QueryClient({
  defaultOptions: { queries: { enabled: false } },
})
afterEach(() => client.clear())

test('the complete model name wraps in a narrow card and copying it leaves details closed', async () => {
  const user = userEvent.setup()
  const onDetails = vi.fn()
  render(
    <QueryClientProvider client={client}>
      <ModelCard model={model} onClick={onDetails} />
    </QueryClientProvider>
  )
  expect(screen.getByRole('heading', { name: model.model_name })).toHaveClass(
    '[overflow-wrap:anywhere]'
  )
  await user.click(screen.getByRole('button', { name: 'Copy model name' }))
  expect(await navigator.clipboard.readText()).toBe(model.model_name)
  expect(onDetails).not.toHaveBeenCalled()
  const details = screen.getByRole('button', { name: 'Details' })
  expect(details).toHaveAccessibleDescription(model.model_name)
  details.focus()
  await user.keyboard('{Enter}')
  expect(onDetails).toHaveBeenCalledOnce()
})

test('the table opens a model from the keyboard and displays the chosen unit after a change', async () => {
  const user = userEvent.setup()
  const onModelClick = vi.fn()
  const models = [model]
  const table = (unit: 'M' | 'K') => (
    <QueryClientProvider client={client}>
      <PricingTable
        models={models}
        tokenUnit={unit}
        onModelClick={onModelClick}
      />
    </QueryClientProvider>
  )
  const view = render(table('M'))
  expect(screen.getByText('/ 1M tokens')).toBeInTheDocument()
  view.rerender(table('K'))
  expect(screen.getByText('/ 1K tokens')).toBeInTheDocument()
  const button = screen.getByRole('button', { name: model.model_name })
  button.focus()
  await user.keyboard('{Enter}')
  expect(onModelClick).toHaveBeenCalledExactlyOnceWith(model.model_name)
})

test('unfiltered prices use the best rate and only explicitly selected groups are identified', () => {
  const groups = {
    ...model,
    enable_groups: ['default', 'pro'],
    group_ratio: { default: 1, pro: 0.9 },
  }
  const card = (group?: string) => (
    <QueryClientProvider client={client}>
      <ModelCard
        model={groups}
        onClick={() => undefined}
        selectedGroup={group}
      />
    </QueryClientProvider>
  )
  const view = render(card())
  expect(screen.getByText('$1.8')).toBeVisible()
  expect(screen.queryByText('pro')).not.toBeInTheDocument()
  view.rerender(card('default'))
  expect(screen.getByText('default')).toBeVisible()
  expect(screen.getByText('$2')).toBeVisible()
})

test.each([
  ['fr-FR', 'credits 0,125'],
  ['en-US', 'credits 0.125'],
  ['zh-CN', 'credits 0.125'],
])(
  'card and table preserve localized fractional prices for %s',
  (locale, expected) => {
    const { config, setConfig } = useSystemConfigStore.getState()
    const { formatCurrencyFromUSD, formatBillingCurrencyFromUSD } = currency
    vi.spyOn(currency, 'formatCurrencyFromUSD').mockImplementation(
      (amount, options) => formatCurrencyFromUSD(amount, { ...options, locale })
    )
    vi.spyOn(currency, 'formatBillingCurrencyFromUSD').mockImplementation(
      (amount, options) =>
        formatBillingCurrencyFromUSD(amount, { ...options, locale })
    )
    setConfig({
      currency: {
        ...config.currency,
        quotaDisplayType: 'CUSTOM',
        customCurrencySymbol: 'credits',
        customCurrencyExchangeRate: 1,
      },
    })
    try {
      const models = [
        {
          ...model,
          id: 1,
          model_name: 'token',
          model_ratio: 0.0625,
          cache_ratio: 1,
        },
        {
          ...model,
          id: 2,
          model_name: 'request',
          quota_type: 1,
          model_price: 0.125,
        },
        {
          ...model,
          id: 3,
          model_name: 'dynamic',
          billing_mode: 'tiered_expr',
          billing_expr: 'tier("base", p * 0.125 + c * 2 + cr * 0.125)',
        },
      ]
      render(
        <QueryClientProvider client={client}>
          {models.map((item) => (
            <ModelCard key={item.id} model={item} onClick={() => undefined} />
          ))}
          <PricingTable models={models} />
        </QueryClientProvider>
      )
      const prices = [
        ...screen.getAllByRole('article'),
        ...screen.getAllByRole('row').slice(1),
      ]
      expect(prices).toHaveLength(6)
      for (const item of prices) expect(item).toHaveTextContent(expected)
    } finally {
      setConfig(config)
    }
  }
)
