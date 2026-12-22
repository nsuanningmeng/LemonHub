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
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, onTestFinished, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { SettingsPageProvider } from '../../components/settings-page-context'
import { RateLimitDialog } from '../rate-limit-dialog'
import { RateLimitSection } from '../rate-limit-section'

test('group request limits preserve zero for unlimited and the full success count', async () => {
  const onSave = vi.fn()
  const user = userEvent.setup()
  render(
    <RateLimitDialog
      open
      onOpenChange={vi.fn()}
      onSave={onSave}
      editData={{ groupName: 'vip', maxRequests: 10, maxSuccess: 5 }}
    />
  )
  const requests = screen.getByRole('spinbutton', {
    name: 'Max Requests (including failures)',
  })
  const successes = screen.getByRole('spinbutton', {
    name: 'Max Successful Requests',
  })
  fireEvent.change(requests, { target: { value: '0' } })
  fireEvent.change(successes, { target: { value: '1e2' } })
  await user.click(screen.getByRole('button', { name: 'Update' }))
  expect(onSave).toHaveBeenCalledExactlyOnceWith({
    groupName: 'vip',
    maxRequests: 0,
    maxSuccess: 100,
  })
})

function renderLimits() {
  const client = new QueryClient()
  const actions = document.createElement('div')
  document.body.append(actions)
  const user = userEvent.setup()
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  onTestFinished(() => {
    actions.remove()
    client.clear()
  })
  render(
    <QueryClientProvider client={client}>
      <SettingsPageProvider actionsContainer={actions}>
        <RateLimitSection
          defaultValues={{
            ModelRequestRateLimitEnabled: true,
            ModelRequestRateLimitDurationMinutes: 1,
            ModelRequestRateLimitCount: 10,
            ModelRequestRateLimitSuccessCount: 5,
            ModelRequestRateLimitGroup: '{"vip":[10,5]}',
          }}
        />
      </SettingsPageProvider>
    </QueryClientProvider>
  )
  const save = screen.getByRole('button', { name: 'Save rate limits' })
  return { put, user, save }
}

test('a fractional request cap cannot silently disable the global limit on save', async () => {
  const { put, user, save } = renderLimits()
  const requests = screen.getByRole('spinbutton', {
    name: 'Max requests per period',
  })
  fireEvent.change(requests, { target: { value: '0.5' } })
  await user.click(save)
  expect(requests).toBeInvalid()
  expect(put).not.toHaveBeenCalled()

  fireEvent.change(requests, { target: { value: '1e2' } })
  await user.click(save)
  await waitFor(() =>
    expect(put).toHaveBeenCalledExactlyOnceWith(
      '/api/option/',
      { key: 'ModelRequestRateLimitCount', value: 100 },
      expect.anything()
    )
  )
})

test.each([
  ['{"vip":[1e2,2.0]}', '{"vip":[100,2]}'],
  ['', '{}'],
])(
  'saves group JSON %j as integer limits accepted by the API',
  async (input, expected) => {
    const { put, user, save } = renderLimits()
    await user.click(screen.getByRole('button', { name: 'JSON Mode' }))
    const editor = screen.getByRole('textbox', {
      name: 'Group-based rate limits',
    })
    fireEvent.input(editor, { target: { value: input } })
    await user.click(save)
    await waitFor(() =>
      expect(put).toHaveBeenCalledExactlyOnceWith(
        '/api/option/',
        { key: 'ModelRequestRateLimitGroup', value: expected },
        expect.anything()
      )
    )
  }
)
