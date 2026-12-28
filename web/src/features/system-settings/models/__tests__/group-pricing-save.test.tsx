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
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { SettingsPageProvider } from '../../components/settings-page-context'
import { RatioSettingsCard } from '../ratio-settings-card'

const client = new QueryClient()
const actions = document.createElement('div')

afterEach(() => {
  actions.remove()
  client.clear()
  vi.restoreAllMocks()
})

function renderGroupSettings(autoGroups: string) {
  document.body.appendChild(actions)
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  render(
    <QueryClientProvider client={client}>
      <SettingsPageProvider actionsContainer={actions}>
        <RatioSettingsCard
          modelDefaults={{
            ModelPrice: '{}',
            ModelRatio: '{}',
            CompletionRatio: '{}',
            CacheRatio: '{}',
            CreateCacheRatio: '{}',
            ImageRatio: '{}',
            AudioRatio: '{}',
            AudioCompletionRatio: '{}',
            BillingMode: '{}',
            BillingExpr: '{}',
            ExposeRatioEnabled: false,
          }}
          groupDefaults={{
            GroupRatio: '{"default":1}',
            TopupGroupRatio: '{}',
            UserUsableGroups: '{}',
            GroupGroupRatio: '{}',
            AutoGroups: autoGroups,
            MaxTokenAutoGroups: 5,
            DefaultUseAutoGroup: false,
            GroupSpecialUsableGroup: '{}',
          }}
          toolPricesDefault='{}'
          visibleTabs={['groups']}
        />
      </SettingsPageProvider>
    </QueryClientProvider>
  )
  return put
}

test.each(['<nil>', 'null'])(
  'a legacy %s Auto order can be saved with a new group',
  async (value) => {
    const user = userEvent.setup()
    const put = renderGroupSettings(value)
    await user.click(screen.getByRole('button', { name: 'Add group' }))
    await user.click(screen.getByRole('button', { name: 'Save group ratios' }))
    const options = { skipErrorHandler: true, skipBusinessError: true }
    await waitFor(() => {
      expect(put).toHaveBeenCalledWith(
        '/api/option/',
        { key: 'GroupRatio', value: '{"group_1":1,"default":1}' },
        options
      )
      expect(put).toHaveBeenCalledWith(
        '/api/option/',
        { key: 'AutoGroups', value: '[]' },
        options
      )
    })
  }
)

test('a malformed Auto order opens the invalid JSON field without overwriting it', async () => {
  const user = userEvent.setup()
  const put = renderGroupSettings('["default",')
  await user.click(screen.getByRole('button', { name: 'Save group ratios' }))
  expect(await screen.findByText('Auto assignment order')).toBeVisible()
  expect(screen.getByText(/JSON is invalid/)).toBeVisible()
  expect(put).not.toHaveBeenCalled()
})
