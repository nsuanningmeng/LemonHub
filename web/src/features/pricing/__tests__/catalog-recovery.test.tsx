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
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { Pricing } from '../index'
import type { PricingData } from '../types'

// Canvas is outside jsdom; this test exercises the real catalog and request state.
vi.mock('@visactor/react-vchart', () => ({ VChart: () => null }))
vi.mock('@visactor/vchart', () => ({
  ThemeManager: { setCurrentTheme: () => undefined },
}))

const payload: PricingData = {
  success: true,
  data: [
    {
      id: 1,
      model_name: 'chat-model',
      vendor_id: 1,
      quota_type: 1,
      billing_mode: 'tiered_expr',
      billing_expr: 'tier("standard", p * 1 + c * 2)',
      model_ratio: 1,
      completion_ratio: 2,
      enable_groups: ['default'],
    },
    {
      id: 2,
      model_name: 'image-model',
      vendor_id: 1,
      quota_type: 0,
      billing_mode: 'tiered_expr',
      billing_expr: 'tier("request", 0.1)',
      model_ratio: 1,
      completion_ratio: 1,
      model_price: 0.1,
      enable_groups: ['default'],
    },
  ],
  vendors: [{ id: 1, name: 'Example' }],
  group_ratio: { default: 1 },
  usable_group: { default: { desc: 'Default', ratio: 1 } },
  supported_endpoint: {},
  auto_groups: [],
}
const clients: QueryClient[] = []
afterEach(() => {
  clients.splice(0).forEach((client) => client.clear())
  localStorage.clear()
})

async function renderCatalog(initialPath = '/pricing/') {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  })
  clients.push(client)
  client.setQueryData(['status'], {})
  client.setQueryData(['notice'], { success: true, data: '' })
  vi.spyOn(window, 'scrollTo').mockImplementation(() => undefined)
  const root = createRootRoute()
  const route = createRoute({
    getParentRoute: () => root,
    path: 'pricing/',
    component: Pricing,
  })
  const router = createRouter({
    routeTree: root.addChildren([route]),
    history: createMemoryHistory({ initialEntries: [initialPath] }),
  })
  await router.load()
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  return userEvent.setup()
}

test.each(['http', 'response'])(
  'a failed %s catalog request shows a retry action instead of claiming that no models match',
  async (failure) => {
    let pricingAttempts = 0
    vi.spyOn(api, 'get').mockImplementation(async (url) => {
      if (url === '/api/pricing') {
        pricingAttempts++
        if (pricingAttempts === 1) {
          if (failure === 'http') throw new Error('Service unavailable')
          return { data: { success: false, message: 'Service unavailable' } }
        }
        return { data: payload }
      }
      return { data: { success: true, data: { models: [] } } }
    })
    const user = await renderCatalog()
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('Unable to load the model catalog.')
    expect(screen.queryByText('No models found')).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Retry' }))
    expect(
      await screen.findByRole('article', { name: 'chat-model' })
    ).toBeVisible()
    expect(api.get).toHaveBeenCalledWith('/api/pricing', {
      params: { available_only: true },
    })
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  }
)

function mockPricing(pricing: PricingData) {
  vi.spyOn(api, 'get').mockImplementation(async (url) => ({
    data:
      url === '/api/pricing'
        ? pricing
        : { success: true, data: { models: [] } },
  }))
}

test('active billing expressions keep catalog categories and sidebar selection synchronized when either control changes or resets the filter', async () => {
  mockPricing(payload)
  const user = await renderCatalog()
  await screen.findByRole('article', { name: 'chat-model' })
  const categories = within(
    screen.getByRole('region', { name: 'Browse models' })
  )
  await user.click(categories.getByRole('button', { name: /^Per Request/ }))
  expect(
    screen.queryByRole('article', { name: 'chat-model' })
  ).not.toBeInTheDocument()
  expect(screen.getByRole('article', { name: 'image-model' })).toBeVisible()
  const filter = screen.getByRole('button', { name: 'Filter' })
  await user.click(filter)
  const sidebar = within(
    await screen.findByRole('complementary', { name: 'Catalog filters' })
  )
  const billingDisclosure = sidebar.getByRole('button', {
    name: 'Pricing Type',
  })
  expect(billingDisclosure).toHaveTextContent('Per Request')
  await user.click(billingDisclosure)
  expect(sidebar.getByRole('button', { name: /^Per Request/ })).toHaveAttribute(
    'aria-pressed',
    'true'
  )
  await user.click(sidebar.getByRole('button', { name: /^Token-based/ }))
  await user.click(screen.getByRole('button', { name: 'Done' }))
  expect(
    await screen.findByRole('article', { name: 'chat-model' })
  ).toBeVisible()
  expect(
    categories.getByRole('button', { name: /^Token-based/ })
  ).toHaveAttribute('aria-pressed', 'true')
  expect(
    screen.queryByRole('article', { name: 'image-model' })
  ).not.toBeInTheDocument()
  await user.click(filter)
  await user.click(await screen.findByRole('button', { name: 'Reset' }))
  await user.click(screen.getByRole('button', { name: 'Done' }))
  await screen.findByRole('article', { name: 'image-model' })
  expect(
    categories.getByRole('button', { name: /^All Models/ })
  ).toHaveAttribute('aria-pressed', 'true')
  expect(screen.getAllByRole('article')).toHaveLength(2)
})

test('endpoint filters list only advertised types and selecting a custom endpoint finds its models', async () => {
  mockPricing({
    ...payload,
    data: [
      {
        ...payload.data[0],
        supported_endpoint_types: [
          'deepseek-tools-search',
          ' local-chat ',
          'local-chat ',
          'openai',
          '',
          ' ',
          'all',
        ],
      },
      {
        ...payload.data[1],
        supported_endpoint_types: ['image-generation', 'openai'],
      },
    ],
    supported_endpoint: { hidden: '/private' },
  })
  const user = await renderCatalog()
  await user.click(await screen.findByRole('button', { name: 'Filter' }))
  const drawer = within(await screen.findByRole('dialog'))
  await user.click(drawer.getByRole('button', { name: 'Endpoint Type' }))
  const options = within(
    await drawer.findByRole('group', { name: 'Endpoint Type' })
  )
  const buttons = options.getAllByRole('button')
  expect(buttons).toHaveLength(5)
  expect(buttons[0]).toHaveAccessibleName(/^All Types\s*2$/)
  expect(buttons[1]).toHaveAccessibleName(/^Chat\s*2$/)
  expect(buttons[2]).toHaveAccessibleName(/^Image\s*1$/)
  expect(
    options.getByRole('button', { name: /^deepseek-tools-search\s*1$/ })
  ).toBeVisible()
  await user.click(options.getByRole('button', { name: /^local-chat\s*1$/ }))
  await user.click(drawer.getByRole('button', { name: 'Done' }))
  expect(
    await screen.findByRole('article', { name: 'chat-model' })
  ).toBeVisible()
  expect(
    screen.queryByRole('article', { name: 'image-model' })
  ).not.toBeInTheDocument()
})

test('All Types clears an outdated endpoint bookmark when no current models advertise endpoints', async () => {
  mockPricing(payload)
  const user = await renderCatalog('/pricing/?endpointType=retired')
  await screen.findByText('No models found')
  await user.click(screen.getByRole('button', { name: 'Filter' }))
  const drawer = within(await screen.findByRole('dialog'))
  await user.click(drawer.getByRole('button', { name: 'Endpoint Type' }))
  const options = within(
    await drawer.findByRole('group', { name: 'Endpoint Type' })
  )
  expect(options.getAllByRole('button')).toHaveLength(1)
  await user.click(options.getByRole('button', { name: /^All Types\s*2$/ }))
  await user.click(drawer.getByRole('button', { name: 'Done' }))
  expect(await screen.findAllByRole('article')).toHaveLength(2)
})
