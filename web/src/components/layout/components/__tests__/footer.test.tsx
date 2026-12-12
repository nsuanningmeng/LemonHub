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
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { cleanup, render, screen, within } from '@testing-library/react'
import { afterEach, expect, test } from 'vitest'

import { useSystemConfigStore } from '@/stores/system-config-store'

import { Footer } from '../footer'

const originalConfig = useSystemConfigStore.getState()

afterEach(() => {
  cleanup()
  useSystemConfigStore.setState(originalConfig, true)
  localStorage.clear()
})

test('custom footer strips executable HTML while preserving text and safe links', () => {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { enabled: false, retry: false } },
  })
  queryClient.setQueryData(['status'], {})
  useSystemConfigStore.getState().setConfig({
    footerHtml: `
      <p id="contact">Site support <a href="https://example.com/help" target="_blank" rel="opener nofollow">Help</a></p>
      <img alt="Brand" src="https://example.com/logo.png" onerror="alert(document.domain)">
      <svg onload="alert(document.domain)"></svg>
      <a href="javascript:alert(document.domain)">Unsafe link</a>
      <script>alert(document.domain)</script>
      <iframe srcdoc="<script>alert(parent.document.domain)</script>"></iframe>
    `,
  })

  render(
    <QueryClientProvider client={queryClient}>
      <Footer />
    </QueryClientProvider>
  )

  const footer = screen.getByRole('contentinfo')
  expect(
    within(footer).getByRole('link', {
      name: 'Frontend design and development by New API contributors.',
    })
  ).toHaveAttribute('href', 'https://github.com/QuantumNous/new-api')
  expect(document.querySelector('#contact')).toHaveTextContent('Site support')
  const link = within(footer).getByRole('link', { name: 'Help' })
  expect(link).toHaveAttribute('target', '_blank')
  const rel = link.getAttribute('rel')?.split(/\s+/)
  expect(rel).toEqual(
    expect.arrayContaining(['noopener', 'noreferrer', 'nofollow'])
  )
  expect(rel).not.toContain('opener')
  expect(within(footer).getByRole('link', { name: 'Help' })).toHaveAttribute(
    'href',
    'https://example.com/help'
  )
  expect(within(footer).getByAltText('Brand')).not.toHaveAttribute('onerror')
  expect(footer.querySelector('[onload], script, iframe')).toBeNull()
  expect(within(footer).getByText('Unsafe link')).not.toHaveAttribute('href')
  queryClient.clear()
})

test('a long custom brand remains readable and can wrap inside the footer on narrow screens', async () => {
  const name =
    'ResearchWorkspaceWithAnUnbrokenNameThatExceedsASmallMobileViewport'
  useSystemConfigStore
    .getState()
    .setConfig({ systemName: name, footerHtml: '' })
  const client = new QueryClient({
    defaultOptions: { queries: { enabled: false, retry: false } },
  })
  const router = createRouter({
    routeTree: createRootRoute({ component: Footer }),
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  await router.load()
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  const brand = screen.getByText(name)
  expect(brand).toHaveClass('min-w-0', '[overflow-wrap:anywhere]')
  expect(brand.closest('a')).toHaveClass('min-w-0')
  expect(screen.getByRole('img', { name })).toHaveClass('shrink-0')
  client.clear()
})
