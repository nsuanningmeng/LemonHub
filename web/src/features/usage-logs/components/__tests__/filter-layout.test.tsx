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
import { getCoreRowModel, useReactTable } from '@tanstack/react-table'
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'

import { LogsFilterToolbar, LogsFilterInput } from '../logs-filter-toolbar'

function FilterPanel(props: { disabled?: boolean; onSearch: () => void }) {
  const table = useReactTable({
    data: [],
    columns: [],
    getCoreRowModel: getCoreRowModel(),
  })
  const request = (
    <LogsFilterInput placeholder='Request ID' defaultValue='request-01' />
  )
  return (
    <LogsFilterToolbar
      table={table}
      primaryFilters={<LogsFilterInput placeholder='Model Name' />}
      mobilePinnedFilters={<button type='button'>Choose dates</button>}
      mobileFilters={request}
      advancedFilters={request}
      hasActiveFilters
      searchLoading={props.disabled}
      onSearch={props.onSearch}
      onReset={() => {}}
    />
  )
}

afterEach(() => {
  vi.restoreAllMocks()
})

it('expands accessible request filters by keyboard and prevents submitting while loading', async () => {
  const user = userEvent.setup()
  const onSearch = vi.fn()
  render(<FilterPanel disabled onSearch={onSearch} />)
  expect(screen.getByRole('textbox', { name: 'Model Name' })).toBeVisible()
  const toggle = screen.getByRole('button', {
    name: 'Filters',
    expanded: false,
  })
  toggle.focus()
  await user.keyboard(' ')
  expect(toggle).toHaveAttribute('aria-expanded', 'true')
  expect(screen.getByRole('textbox', { name: 'Request ID' })).toHaveValue(
    'request-01'
  )
  const search = screen.getByRole('button', { name: 'Search' })
  expect(search).toBeDisabled()
  await user.click(search)
  expect(onSearch).not.toHaveBeenCalled()
})

it('keeps mobile filter controls available when the date row is collapsed', async () => {
  const user = userEvent.setup()
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
  const originalMatchMedia = window.matchMedia
  vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({
    ...originalMatchMedia(query),
    matches: query === '(max-width: 640px)',
  }))
  const onSearch = vi.fn()
  render(<FilterPanel onSearch={onSearch} />)
  await user.click(screen.getByRole('button', { name: 'Collapse' }))
  expect(
    screen.queryByRole('button', { name: 'Choose dates' })
  ).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Filter' }))
  const drawer = within(await screen.findByRole('dialog'))
  expect(drawer.getByRole('textbox', { name: 'Request ID' })).toBeVisible()
  drawer.getByRole('button', { name: 'Search' }).focus()
  await user.keyboard('{Enter}')
  expect(onSearch).toHaveBeenCalledTimes(1)
})
