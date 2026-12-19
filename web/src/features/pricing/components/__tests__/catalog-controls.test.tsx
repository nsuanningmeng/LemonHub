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
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import type { PricingModel } from '../../types'
import { CatalogBillingFilter } from '../catalog-billing-filter'
import { EmptyState } from '../empty-state'
import { LoadingSkeleton } from '../loading-skeleton'
import { ModelCard } from '../model-card'
import { PricingSidebar } from '../pricing-sidebar'
import { PricingToolbar, type PricingToolbarProps } from '../pricing-toolbar'
import { SearchBar } from '../search-bar'

const model: PricingModel = {
  id: 1,
  model_name: 'reasoning-model-with-a-deliberately-long-identifier',
  vendor_name: 'Example AI',
  description: 'A model for complex reasoning tasks.',
  quota_type: 0,
  model_ratio: 1,
  completion_ratio: 2,
  enable_groups: ['default'],
}
let client: QueryClient

beforeEach(() => {
  client = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  })
  client.setQueryData(['status'], {})
  vi.spyOn(api, 'get').mockResolvedValue({ data: { success: true, data: {} } })
})

afterEach(() => client.clear())

function SearchFixture() {
  const [search, setSearch] = useState('')
  return (
    <SearchBar
      value={search}
      onChange={setSearch}
      onClear={() => setSearch('')}
    />
  )
}

function FilterFixture() {
  const [vendor, setVendor] = useState('all')
  return (
    <PricingSidebar
      quotaTypeFilter='all'
      endpointTypeFilter='all'
      vendorFilter={vendor}
      groupFilter='all'
      tagFilter='all'
      onQuotaTypeChange={() => undefined}
      onEndpointTypeChange={() => undefined}
      onVendorChange={setVendor}
      onGroupChange={() => undefined}
      onTagChange={() => undefined}
      vendors={[{ id: 1, name: 'Example AI' }]}
      groups={['default']}
      tags={[]}
      models={[model]}
      hasActiveFilters={vendor !== 'all'}
      onClearFilters={() => setVendor('all')}
    />
  )
}

test('catalog search can be focused from the keyboard, cleared and dismissed', async () => {
  const user = userEvent.setup()
  render(<SearchFixture />)
  const input = screen.getByRole('textbox', { name: 'Search models' })
  await user.keyboard('{Control>}k{/Control}')
  expect(input).toHaveFocus()
  await user.type(input, 'reasoning')
  expect(input).toHaveValue('reasoning')
  await user.click(screen.getByRole('button', { name: 'Clear search' }))
  expect(input).toHaveValue('')
  await user.keyboard('{Control>}k{/Control}{Escape}')
  expect(input).not.toHaveFocus()
})

test('selecting and resetting a provider exposes the selected state to assistive technology', async () => {
  const user = userEvent.setup()
  render(<FilterFixture />)
  const provider = screen.getByRole('button', { name: /Example AI/ })
  expect(provider).toHaveAttribute('aria-pressed', 'false')
  expect(screen.getByRole('button', { name: 'Reset' })).toBeDisabled()
  await user.click(provider)
  expect(provider).toHaveAttribute('aria-pressed', 'true')
  await user.click(screen.getByRole('button', { name: 'Reset' }))
  expect(provider).toHaveAttribute('aria-pressed', 'false')
  expect(screen.getByRole('button', { name: 'Reset' })).toBeDisabled()
})

test('a model entry keeps long names readable, copies without opening details and supports keyboard navigation', async () => {
  const user = userEvent.setup()
  const onDetails = vi.fn()
  const writeText = vi
    .spyOn(navigator.clipboard, 'writeText')
    .mockResolvedValue()
  render(
    <QueryClientProvider client={client}>
      <ModelCard model={model} onClick={onDetails} />
    </QueryClientProvider>
  )
  expect(screen.getByRole('article', { name: model.model_name })).toBeVisible()
  expect(screen.getByRole('heading', { name: model.model_name })).toHaveClass(
    '[overflow-wrap:anywhere]'
  )
  expect(screen.getByText('Example AI')).toBeVisible()
  expect(screen.getByText('A model for complex reasoning tasks.')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Copy model name' }))
  expect(writeText).toHaveBeenCalledWith(model.model_name)
  expect(onDetails).not.toHaveBeenCalled()
  const details = screen.getByRole('button', { name: model.model_name })
  details.focus()
  await user.keyboard('{Enter}')
  expect(onDetails).toHaveBeenCalledOnce()
})

test('model metadata shows two capability tags and only the explicitly selected group', () => {
  const item: PricingModel = {
    ...model,
    tags: 'chat,reasoning,vision,audio',
    enable_groups: ['default', 'premium'],
    supported_endpoint_types: ['openai', 'anthropic'],
  }
  const { rerender } = render(
    <QueryClientProvider client={client}>
      <ModelCard model={item} selectedGroup='all' onClick={() => {}} />
    </QueryClientProvider>
  )
  expect(screen.getByText('Token-based')).toBeVisible()
  expect(screen.getByText('chat')).toBeVisible()
  expect(screen.getByText('reasoning')).toBeVisible()
  expect(screen.getByText('+2')).toBeVisible()
  for (const hidden of [
    'vision',
    'audio',
    'openai',
    'anthropic',
    'default',
    'premium',
  ]) {
    expect(screen.queryByText(hidden)).not.toBeInTheDocument()
  }
  rerender(
    <QueryClientProvider client={client}>
      <ModelCard model={item} selectedGroup='premium' onClick={() => {}} />
    </QueryClientProvider>
  )
  expect(screen.getByText('premium')).toBeVisible()
  expect(screen.getByText('+2')).toBeVisible()
})

function BillingFixture() {
  const [value, setValue] = useState('all')
  return (
    <CatalogBillingFilter
      models={[
        model,
        { ...model, id: 2, model_name: 'image-generation', quota_type: 1 },
      ]}
      value={value}
      onChange={setValue}
    />
  )
}

test('billing categories expose their model counts and preserve a single selected category', async () => {
  const user = userEvent.setup()
  render(<BillingFixture />)
  const all = screen.getByRole('button', { name: /^All Models/ })
  const token = screen.getByRole('button', { name: /^Token-based/ })
  const request = screen.getByRole('button', { name: /^Per Request/ })
  expect(all).toHaveTextContent('2')
  expect(token).toHaveTextContent('1')
  expect(request).toHaveTextContent('1')
  expect(all).toHaveAttribute('aria-pressed', 'true')
  await user.click(request)
  expect(request).toHaveAttribute('aria-pressed', 'true')
  expect(all).toHaveAttribute('aria-pressed', 'false')
  expect(token).toHaveAttribute('aria-pressed', 'false')
  await user.click(all)
  expect(all).toHaveAttribute('aria-pressed', 'true')
  expect(request).toHaveAttribute('aria-pressed', 'false')
})

test('an empty model search retains a clear recovery action within its colored surface', async () => {
  const user = userEvent.setup()
  const onClear = vi.fn()
  render(
    <EmptyState
      searchQuery='unavailable-model'
      hasActiveFilters
      onClearFilters={onClear}
    />
  )
  expect(screen.getByRole('heading', { name: 'No models found' })).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Clear all filters' }))
  expect(onClear).toHaveBeenCalledOnce()
})

test.each(['card', 'table'] as const)(
  'the %s catalog loading view communicates its busy state without presenting placeholder values as models',
  (viewMode) => {
    render(<LoadingSkeleton viewMode={viewMode} />)
    expect(
      screen.getByRole('status', { name: 'Loading models' })
    ).toHaveAttribute('aria-busy', 'true')
    expect(screen.queryByRole('article')).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'Details' })
    ).not.toBeInTheDocument()
  }
)

const props: PricingToolbarProps = {
  filteredCount: 0,
  sortBy: 'name',
  onSortChange: () => undefined,
  tokenUnit: 'M',
  onTokenUnitChange: () => undefined,
  showRechargePrice: false,
  onRechargePriceChange: () => undefined,
  viewMode: 'card',
  onViewModeChange: () => undefined,
  quotaTypeFilter: 'all',
  endpointTypeFilter: 'all',
  vendorFilter: 'all',
  groupFilter: 'all',
  tagFilter: 'all',
  onQuotaTypeChange: () => undefined,
  onEndpointTypeChange: () => undefined,
  onVendorChange: () => undefined,
  onGroupChange: () => undefined,
  onTagChange: () => undefined,
  vendors: [],
  groups: [],
  tags: [],
  models: [],
  hasActiveFilters: false,
  activeFilterCount: 0,
  onClearFilters: () => undefined,
}

test('vendor shortcuts keep every provider with models in order even when a later one is selected', async () => {
  const user = userEvent.setup()
  const onVendorChange = vi.fn()
  const names = [
    'DeepSeek',
    'Anthropic',
    'MiniMax',
    'Openai',
    'OpenAI',
    'Google',
  ]
  const vendors = names.map((name, index) => ({ id: index + 1, name }))
  render(
    <PricingToolbar
      {...props}
      vendorFilter='Google'
      onVendorChange={onVendorChange}
      vendors={[...vendors, { id: 7, name: 'No models' }]}
      models={vendors.map(({ id, name }) => ({
        ...model,
        id,
        model_name: `model-${id}`,
        vendor_name: name,
      }))}
    />
  )
  const shortcuts = within(screen.getByRole('group', { name: 'Vendor' }))
  const buttons = shortcuts.getAllByRole('button')
  expect(buttons).toHaveLength(names.length + 1)
  names.forEach((name, index) => {
    expect(buttons[index + 1]).toHaveAccessibleName(name)
  })
  expect(shortcuts.getByRole('button', { name: 'Google' })).toHaveAttribute(
    'aria-pressed',
    'true'
  )
  await user.click(shortcuts.getByRole('button', { name: 'OpenAI' }))
  expect(onVendorChange).toHaveBeenLastCalledWith('OpenAI')
  await user.click(shortcuts.getByRole('button', { name: 'All Vendors' }))
  expect(onVendorChange).toHaveBeenLastCalledWith('all')
})

test('the layout switch is named and toggles independently of token pricing', async () => {
  const user = userEvent.setup()
  const onViewModeChange = vi.fn()
  const onTokenUnitChange = vi.fn()
  render(
    <PricingToolbar
      {...props}
      onViewModeChange={onViewModeChange}
      onTokenUnitChange={onTokenUnitChange}
    />
  )
  expect(screen.getByRole('button', { name: 'Card view' })).toHaveAttribute(
    'aria-pressed',
    'true'
  )
  await user.click(screen.getByRole('button', { name: 'Table view' }))
  expect(onViewModeChange).toHaveBeenCalledWith('table')
  await user.click(screen.getByRole('button', { name: '/1K' }))
  expect(onTokenUnitChange).toHaveBeenCalledWith('K')
})

test('a filter drawer exposes selected tags and returns focus to the filter button on completion', async () => {
  const user = userEvent.setup()
  const onTagChange = vi.fn()
  render(
    <PricingToolbar
      {...props}
      tags={['image', 'chat']}
      tagFilter='image'
      onTagChange={onTagChange}
    />
  )
  const button = screen.getByRole('button', { name: 'Filter' })
  await user.click(button)
  expect(await screen.findByRole('button', { name: /^image/ })).toHaveAttribute(
    'aria-pressed',
    'true'
  )
  await user.click(screen.getByRole('button', { name: /^chat/ }))
  expect(onTagChange).toHaveBeenCalledWith('chat')
  await user.click(screen.getByRole('button', { name: 'Done' }))
  expect(button).toHaveFocus()
})

test('group options expose descriptions from pricing and from legacy group records', async () => {
  const user = userEvent.setup()
  const onGroupChange = vi.fn()
  render(
    <PricingToolbar
      {...props}
      groups={['default', 'team']}
      groupRatios={{ default: 1, team: 0 }}
      usableGroup={{
        default: 'Shared capacity',
        team: { desc: 'Project members', ratio: 0 },
      }}
      onGroupChange={onGroupChange}
    />
  )
  expect(screen.getByText('Shared capacity')).toBeVisible()
  const team = screen.getByRole('button', { name: 'team' })
  expect(team).toHaveAccessibleDescription(/Project members/)
  expect(team).toHaveTextContent('0×')
  await user.click(team)
  expect(onGroupChange).toHaveBeenCalledWith('team')
  await user.click(screen.getByRole('button', { name: 'Filter' }))
  const drawer = await screen.findByRole('dialog')
  expect(drawer).toHaveTextContent('Shared capacity')
  expect(drawer).toHaveTextContent('Project members')
})

test('groups with blank or repeated descriptions show their available model count', () => {
  const model = {
    quota_type: 0,
    model_ratio: 1,
    completion_ratio: 1,
  }
  render(
    <PricingToolbar
      {...props}
      groups={['team', 'basic', 'retired']}
      usableGroup={{ team: '  ', basic: 'basic', retired: '' }}
      models={[
        {
          ...model,
          id: 1,
          model_name: 'one',
          enable_groups: ['team', 'basic'],
        },
        { ...model, id: 2, model_name: 'two', enable_groups: ['basic'] },
      ]}
    />
  )
  expect(screen.getByRole('button', { name: 'team' })).toHaveTextContent(
    '1 model'
  )
  expect(screen.getByRole('button', { name: 'basic' })).toHaveTextContent(
    '2 models'
  )
  expect(screen.getByRole('button', { name: 'retired' })).toHaveTextContent(
    '0 models'
  )
})
