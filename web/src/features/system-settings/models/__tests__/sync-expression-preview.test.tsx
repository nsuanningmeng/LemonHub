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
import userEvent from '@testing-library/user-event'
import { expect, test, vi } from 'vitest'

import { UpstreamRatioSyncTable } from '../upstream-ratio-sync-table'

function renderSource(expression: string) {
  render(
    <UpstreamRatioSyncTable
      differences={{
        'claude-test': {
          billing_expr: {
            current: 'tier("local", p * 2)',
            upstreams: { example: expression },
            confidence: { example: true },
          },
        },
      }}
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

test('opening an upstream expression shows only the prices configured for each tier and preserves the full formula', async () => {
  const user = userEvent.setup()
  const expression =
    'len <= 128 ? tier("short", p * 2 + cc * 0) : tier("long", c * 0.00001)'
  renderSource(expression)
  const trigger = screen.getByRole('button', { name: expression })
  await user.click(trigger)
  const preview = await screen.findByRole('dialog')
  const short = within(preview).getByRole('region', { name: 'short' })
  const long = within(preview).getByRole('region', { name: 'long' })
  expect(short).toHaveTextContent('128')
  expect(short).toHaveTextContent('Cache Write (5m)')
  expect(short).toHaveTextContent('$0')
  expect(short).toHaveTextContent('$2')
  expect(short).not.toHaveTextContent('Output')
  expect(long).toHaveTextContent('Output')
  expect(long).toHaveTextContent('$0.00001')
  expect(long).not.toHaveTextContent('Cache Write')
  expect(preview).toHaveTextContent(expression)
  expect(trigger).toHaveAttribute('aria-expanded', 'true')
  await user.keyboard('{Escape}')
  expect(trigger).toHaveAttribute('aria-expanded', 'false')
})

test.each([
  'tier("bad", p * 1e400)',
  'tier("per-call", 5000)',
  'tier("bad", p * -1)',
])('keeps %s as raw text without misleading prices', async (expression) => {
  renderSource(expression)
  await userEvent
    .setup()
    .click(screen.getByRole('button', { name: expression }))
  const preview = await screen.findByRole('dialog')
  expect(preview.textContent).toBe(expression)
})
