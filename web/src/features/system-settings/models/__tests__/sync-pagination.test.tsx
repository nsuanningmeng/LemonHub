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
import userEvent from '@testing-library/user-event'
import { expect, test, vi } from 'vitest'

import { UpstreamRatioSyncTable } from '../upstream-ratio-sync-table'

function table(rows: number) {
  const differences = Object.fromEntries(
    Array.from({ length: rows }, (_, i) => [
      `model-${i + 1}`,
      {
        model_ratio: {
          current: 1,
          upstreams: { example: 2 },
          confidence: { example: true },
        },
      },
    ])
  )
  return (
    <UpstreamRatioSyncTable
      differences={differences}
      resolutions={{}}
      isDisabled={false}
      isSyncing={false}
      onSelectValue={vi.fn()}
      onSelectValues={vi.fn()}
      onUnselectValue={vi.fn()}
      onUnselectValues={vi.fn()}
    />
  )
}

test('upstream price changes preserve the current page and clamp a removed page to the new last page', async () => {
  const user = userEvent.setup()
  const view = render(table(23))
  await user.click(screen.getByRole('button', { name: 'Go to next page' }))
  await user.click(screen.getByRole('button', { name: 'Go to next page' }))
  expect(screen.getByText('model-23')).toBeVisible()
  view.rerender(table(22))
  expect(await screen.findByText('model-22')).toBeVisible()
  expect(screen.queryByText('model-23')).not.toBeInTheDocument()
  view.rerender(table(18))
  expect(await screen.findByText('model-18')).toBeVisible()
  expect(screen.queryByText('model-1')).not.toBeInTheDocument()
  view.rerender(table(0))
  expect(screen.getByText('No upstream price differences found')).toBeVisible()
  view.rerender(table(21))
  expect(await screen.findByText('model-1')).toBeVisible()
})
