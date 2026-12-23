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
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { cleanup, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it } from 'vitest'

import { SystemSettings } from '../index'

afterEach(() => {
  cleanup()
})

async function renderSystemSettings(
  initialPath = '/system-settings/site/general'
) {
  const root = createRootRoute()
  const settingsParent = createRoute({
    getParentRoute: () => root,
    path: 'system-settings',
    component: SystemSettings,
  })
  const childSection = createRoute({
    getParentRoute: () => settingsParent,
    path: '$group/$section',
    component: () => <div data-testid='active-settings-pane'>Pane</div>,
  })

  const router = createRouter({
    routeTree: root.addChildren([settingsParent.addChildren([childSection])]),
    history: createMemoryHistory({ initialEntries: [initialPath] }),
  })
  await router.load()
  render(<RouterProvider router={router} />)
}

describe('SystemSettings Engine Matrix', () => {
  it('indexes all system settings sections and filters or clears in real time', async () => {
    await renderSystemSettings()

    const nav = screen.getByRole('navigation', {
      name: 'Settings categories',
    })
    const allInitialLinks = within(nav).getAllByRole('link')
    expect(allInitialLinks.length).toBeGreaterThanOrEqual(40)

    const filterInput = screen.getByLabelText('Filter settings')
    await userEvent.type(filterInput, 'Passkey')

    const passkeyLinks = within(nav).getAllByRole('link')
    expect(passkeyLinks.length).toBe(1)
    expect(passkeyLinks[0]).toHaveAttribute(
      'href',
      '/system-settings/auth/passkey'
    )

    await userEvent.clear(filterInput)
    await userEvent.type(filterInput, 'nonexistent-setting-xyz')
    expect(
      within(nav).getByText('No matching settings sections')
    ).toBeInTheDocument()

    await userEvent.click(screen.getByRole('button', { name: 'Clear search' }))
    expect(within(nav).getAllByRole('link').length).toBe(allInitialLinks.length)
  })
})
