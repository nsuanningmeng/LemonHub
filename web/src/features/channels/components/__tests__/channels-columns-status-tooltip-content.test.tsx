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
  flexRender,
  getCoreRowModel,
  useReactTable,
} from '@tanstack/react-table'
import { cleanup, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18next from 'i18next'
import { afterEach, beforeEach, expect, test } from 'vitest'

import { channelSchema, type Channel } from '../../types'
import { useChannelsColumns } from '../channels-columns'
import { ChannelsProvider } from '../channels-provider'

let queryClient: QueryClient

beforeEach(() => {
  localStorage.clear()
  queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
})

afterEach(() => {
  cleanup()
  queryClient.clear()
  localStorage.clear()
})

function ExampleAutoDisabledStatusCell(props: {
  channel: Channel
  column?: string
}) {
  const table = useReactTable({
    data: [props.channel],
    columns: useChannelsColumns({ enableSelection: false }),
    getCoreRowModel: getCoreRowModel(),
  })
  const cell = table
    .getRowModel()
    .rows[0]?.getAllCells()
    .find((item) => item.column.id === (props.column ?? 'status'))

  return cell ? flexRender(cell.column.columnDef.cell, cell.getContext()) : null
}

test('hovering an auto-disabled channel displays its unbroken failure reason with wrapping', async () => {
  const reason = 'upstream_connection_failed_'.repeat(12)
  const channelItem = channelSchema.parse({
    id: 1,
    type: 1,
    key: 'test-key',
    name: 'Test-Channel-Item',
    status: 3,
    created_time: 1,
    test_time: 0,
    response_time: 0,
    balance_updated_time: 0,
    other_info: JSON.stringify({ status_reason: reason }),
  })
  const user = userEvent.setup()

  render(
    <QueryClientProvider client={queryClient}>
      <ChannelsProvider>
        <ExampleAutoDisabledStatusCell channel={channelItem} />
      </ChannelsProvider>
    </QueryClientProvider>
  )

  await user.hover(screen.getByText(i18next.t('Auto Disabled')))

  expect(await screen.findByText(reason, { exact: false })).toHaveClass(
    'wrap-anywhere'
  )
})

test('passthrough tooltip describes the explicit parameter override exception', async () => {
  const channel = channelSchema.parse({
    id: 2,
    type: 1,
    key: 'local',
    name: 'Passthrough channel',
    status: 1,
    created_time: 1,
    test_time: 0,
    response_time: 0,
    balance_updated_time: 0,
    setting: JSON.stringify({ pass_through_body_enabled: true }),
  })
  const { container } = render(
    <QueryClientProvider client={queryClient}>
      <ChannelsProvider>
        <ExampleAutoDisabledStatusCell channel={channel} column='name' />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  const trigger = container.querySelector('svg.text-amber-500')
  expect(trigger).not.toBeNull()
  if (!trigger) throw new Error('Missing passthrough tooltip trigger')
  await userEvent.hover(trigger)
  expect(
    await screen.findByText(
      'Forward request bodies unchanged; explicit parameter override rules apply to JSON requests.'
    )
  ).toBeInTheDocument()
})

test('the name cell warns about overrides even when their values are hidden', () => {
  const channel = channelSchema.parse({
    id: 2,
    type: 1,
    key: '',
    name: 'Restricted',
    status: 1,
    created_time: 1,
    test_time: 0,
    response_time: 0,
    balance_updated_time: 0,
    setting: 'null',
    param_override: null,
    param_override_configured: true,
  })
  render(
    <QueryClientProvider client={queryClient}>
      <ChannelsProvider>
        <ExampleAutoDisabledStatusCell channel={channel} column='name' />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  expect(
    screen.getByLabelText('Override request parameters')
  ).toBeInTheDocument()
})
