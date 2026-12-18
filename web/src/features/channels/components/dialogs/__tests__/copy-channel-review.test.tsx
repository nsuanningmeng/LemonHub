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
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { channelSchema } from '../../../types'
import { ChannelsProvider, useChannels } from '../../channels-provider'
import { CopyChannelDialog } from '../copy-channel-dialog'

function CopyFixture() {
  const channels = useChannels()
  return (
    <>
      <button
        type='button'
        onClick={() => {
          channels.setCurrentRow(
            channelSchema.parse({
              id: 3,
              type: 1,
              status: 1,
              name: 'Legacy',
              key: '',
              created_time: 1,
              test_time: 0,
              response_time: 0,
              balance_updated_time: 0,
              content_risk_enabled: false,
              content_risk_policy: 'stored',
            })
          )
          channels.setOpen('copy-channel')
        }}
      >
        Copy legacy channel
      </button>
      <CopyChannelDialog
        open={channels.open === 'copy-channel'}
        onOpenChange={(open) => channels.setOpen(open ? 'copy-channel' : null)}
      />
    </>
  )
}

afterEach(() => {
  vi.restoreAllMocks()
  localStorage.clear()
})

test('cancelling a copy with review disabled does not disable review on the next copy', async () => {
  const client = new QueryClient()
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true } })
  render(
    <QueryClientProvider client={client}>
      <ChannelsProvider>
        <CopyFixture />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  const open = screen.getByText('Copy legacy channel')
  fireEvent.click(open)
  fireEvent.change(await screen.findByLabelText('Content review'), {
    target: { value: 'disabled' },
  })
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  await waitFor(() =>
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  )
  fireEvent.click(open)
  expect(await screen.findByLabelText('Content review')).toHaveValue('enabled')
  fireEvent.click(screen.getByRole('button', { name: 'Copy Channel' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel/copy/3',
      null,
      expect.objectContaining({
        params: expect.objectContaining({ content_risk_enabled: true }),
      })
    )
  )
  client.clear()
})
