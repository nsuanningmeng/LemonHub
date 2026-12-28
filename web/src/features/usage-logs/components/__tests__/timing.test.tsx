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
import {
  flexRender,
  getCoreRowModel,
  useReactTable,
} from '@tanstack/react-table'
import { render, screen } from '@testing-library/react'
import { describe, expect, test } from 'vitest'

import { usageLogSchema, type UsageLog } from '../../data/schema'
import { useCommonLogsColumns } from '../columns/common-logs-columns'
import { DetailsDialog } from '../dialogs/details-dialog'
import { UsageLogsMobileList } from '../usage-logs-mobile-card'

function TimingRow(props: { log: UsageLog; mobile?: boolean }) {
  const columns = useCommonLogsColumns(false).filter(
    (column) =>
      'accessorKey' in column &&
      ['created_at', 'is_stream', 'use_time'].includes(
        String(column.accessorKey)
      )
  )
  const table = useReactTable({
    data: [props.log],
    columns,
    getCoreRowModel: getCoreRowModel(),
  })
  if (props.mobile) {
    return <UsageLogsMobileList table={table} logCategory='common' />
  }
  return table
    .getRowModel()
    .rows[0].getAllCells()
    .map((cell) => (
      <div key={cell.id}>
        {flexRender(cell.column.columnDef.cell, cell.getContext())}
      </div>
    ))
}

const stream = usageLogSchema.parse({
  id: 1,
  user_id: 1,
  created_at: 1728000000,
  type: 2,
  content: '',
  is_stream: true,
  completion_tokens: 120,
  use_time: 12,
  other: JSON.stringify({ duration_ms: 12500, frt: 12100 }),
})

describe.each([false, true])('usage timing (mobile=%s)', (mobile) => {
  test('shows total duration but bases speed and its color on time after the first token', () => {
    render(<TimingRow log={stream} mobile={mobile} />)
    expect(screen.getByText('300 t/s')).toBeVisible()
    expect(screen.getByText('12.1s')).toBeVisible()
    expect(screen.getByText('12.5s')).toHaveClass('text-success')
  })

  test('uses precise duration even for requests that finished within one second', () => {
    const log = {
      ...stream,
      use_time: 0,
      other: JSON.stringify({ duration_ms: 750, frt: 250 }),
    }
    render(<TimingRow log={log} mobile={mobile} />)
    expect(screen.getByText('240 t/s')).toBeVisible()
    expect(screen.getByText('0.8s')).toBeVisible()
  })
})

test('the details dialog uses precise total duration and the same generation speed color', async () => {
  render(
    <DetailsDialog log={stream} isAdmin={false} open onOpenChange={() => {}} />
  )
  expect(await screen.findByText('12.5s')).toHaveClass('text-emerald-600')
})

test('non-streaming logs use full duration even when a first response was recorded', () => {
  render(<TimingRow log={{ ...stream, is_stream: false }} />)
  expect(screen.getByText('10 t/s')).toBeVisible()
  expect(screen.queryByText('12.1s')).not.toBeInTheDocument()
})

test('legacy logs can estimate decoding speed when the first token precedes the end', () => {
  const log = {
    ...stream,
    completion_tokens: 377,
    use_time: 2,
    other: '{"frt":970}',
  }
  render(<TimingRow log={log} />)
  expect(screen.getByText('366 t/s')).toBeVisible()
})

test.each([
  '',
  '{"frt":-5}',
  '{"frt":12000}',
  '{"frt":12200}',
  '{"frt":"5000"}',
])(
  'legacy logs fall back to full duration with missing or unusable timing %s',
  (other) => {
    render(<TimingRow log={{ ...stream, other }} />)
    expect(screen.getByText('10 t/s')).toBeVisible()
  }
)

test.each([{ completion_tokens: 0 }, { use_time: 0, other: '' }])(
  'shows no speed without tokens or usable duration %o',
  (fields) => {
    render(<TimingRow log={{ ...stream, ...fields }} />)
    expect(screen.getByText('—')).toBeVisible()
  }
)
