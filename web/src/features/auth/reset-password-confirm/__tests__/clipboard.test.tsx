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
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { Toaster } from 'sonner'
import { expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import * as clipboard from '@/lib/copy-to-clipboard'

import { ResetPasswordConfirm } from '..'

test('if automatic copy fails, the password stays selectable and retry reports success without repeating the password in notifications', async () => {
  const generated = 'Sample-Password'
  vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: generated },
  })
  vi.spyOn(clipboard, 'copyToClipboard')
    .mockResolvedValueOnce(false)
    .mockResolvedValueOnce(true)
  const router = createRouter({
    routeTree: createRootRoute({
      component: () => (
        <>
          <ResetPasswordConfirm
            email='member@example.org'
            token='reset-token'
          />
          <Toaster />
        </>
      ),
    }),
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  const user = userEvent.setup()
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  })
  queryClient.setQueryData(['status'], {})
  render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  await user.click(
    await screen.findByRole('button', {
      name: 'auth.resetPasswordConfirm.confirm',
    })
  )

  const password = await screen.findByLabelText('New password')
  expect(password).toHaveValue(generated)
  expect(password).toBeEnabled()
  expect(password).toHaveAttribute('readonly')
  expect(await screen.findByRole('status')).toHaveTextContent('Copy failed')
  expect(
    screen.queryByText(generated, { exact: false })
  ).not.toBeInTheDocument()

  await user.click(screen.getByRole('button', { name: 'Copy password' }))
  expect(await screen.findByRole('button', { name: 'Copied' })).toBeEnabled()
  expect(screen.getByRole('status')).toHaveTextContent(
    'Password has been copied to clipboard'
  )
  expect(
    screen.queryByText(generated, { exact: false })
  ).not.toBeInTheDocument()
})
