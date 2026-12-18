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
import { afterEach, describe, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { SettingsPageProvider } from '../../components/settings-page-context'
import { SensitiveWordsSection } from '../sensitive-words-section'

describe('Sensitive word matching policy', () => {
  const clients: QueryClient[] = []
  const actionContainers: HTMLDivElement[] = []

  afterEach(() => {
    for (const client of clients.splice(0)) client.clear()
    for (const actions of actionContainers.splice(0)) actions.remove()
  })

  test.each([
    {
      key: 'SensitiveWordsWholeWordEnabled',
      label: 'Match English keywords as whole words',
      enabled: false,
    },
    {
      key: 'SensitiveWordsWholeWordEnabled',
      label: 'Match English keywords as whole words',
      enabled: true,
    },
    {
      key: 'SensitiveWordsWarnOnlyEnabled',
      label: 'Warn only on keyword matches',
      enabled: false,
    },
    {
      key: 'SensitiveWordsWarnOnlyEnabled',
      label: 'Warn only on keyword matches',
      enabled: true,
    },
  ])(
    'toggles $key from $enabled by keyboard without replacing the dictionary',
    async ({ key, label, enabled }) => {
      const user = userEvent.setup()
      const client = new QueryClient({
        defaultOptions: { mutations: { retry: false } },
      })
      clients.push(client)
      const actions = document.createElement('div')
      document.body.append(actions)
      actionContainers.push(actions)
      const put = vi.spyOn(api, 'put').mockResolvedValue({
        data: { success: true },
      })
      render(
        <QueryClientProvider client={client}>
          <SettingsPageProvider actionsContainer={actions}>
            <SensitiveWordsSection
              defaultValues={{
                CheckSensitiveEnabled: true,
                CheckSensitiveOnPromptEnabled: true,
                SensitiveWordsWarnOnlyEnabled:
                  key === 'SensitiveWordsWarnOnlyEnabled' && enabled,
                SensitiveWordsWholeWordEnabled:
                  key === 'SensitiveWordsWholeWordEnabled' && enabled,
                SensitiveWords: 'cch',
              }}
            />
          </SettingsPageProvider>
        </QueryClientProvider>
      )

      const toggle = screen.getByRole('switch', {
        name: label,
      })
      expect(toggle).toHaveAttribute('aria-checked', String(enabled))
      toggle.focus()
      await user.keyboard(' ')
      expect(toggle).toHaveAttribute('aria-checked', String(!enabled))
      expect(
        screen.getByRole('textbox', { name: 'Blocked keywords' })
      ).toHaveValue('cch')
      if (key === 'SensitiveWordsWarnOnlyEnabled') {
        expect(screen.getByRole('status')).toHaveTextContent(
          enabled ? 'blocked before AI review' : 'generate a server warning'
        )
      }
      await user.click(
        screen.getByRole('button', { name: 'Save sensitive words' })
      )

      await waitFor(() =>
        expect(put).toHaveBeenCalledExactlyOnceWith(
          '/api/option/',
          {
            key,
            value: !enabled,
          },
          expect.objectContaining({
            skipBusinessError: true,
            skipErrorHandler: true,
          })
        )
      )
    }
  )
})

test('enabling prompt warnings installs warn-only mode before either switch can enforce the dictionary', async () => {
  const client = new QueryClient()
  const status = ['content-risk', 'status', 23, 100]
  client.setQueryData(status, { legacy_mode: 'off' })
  const actions = document.createElement('div')
  document.body.append(actions)
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  render(
    <QueryClientProvider client={client}>
      <SettingsPageProvider actionsContainer={actions}>
        <SensitiveWordsSection
          defaultValues={{
            CheckSensitiveEnabled: false,
            CheckSensitiveOnPromptEnabled: true,
            SensitiveWordsWarnOnlyEnabled: false,
            SensitiveWordsWholeWordEnabled: false,
            SensitiveWords: 'old',
          }}
        />
      </SettingsPageProvider>
    </QueryClientProvider>
  )
  const user = userEvent.setup()
  await user.click(screen.getByRole('switch', { name: 'Enable filtering' }))
  await user.click(
    screen.getByRole('switch', { name: 'Warn only on keyword matches' })
  )
  await user.click(screen.getByRole('button', { name: 'Save sensitive words' }))
  await waitFor(() => expect(put).toHaveBeenCalledTimes(2))
  expect(put.mock.calls.map(([, data]) => data)).toEqual([
    { key: 'SensitiveWordsWarnOnlyEnabled', value: true },
    { key: 'CheckSensitiveEnabled', value: true },
  ])
  await waitFor(() =>
    expect(client.getQueryState(status)?.isInvalidated).toBe(true)
  )
  client.clear()
  actions.remove()
})
