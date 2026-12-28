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
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import * as authSession from '@/lib/auth-session'
import { useAuthStore } from '@/stores/auth-store'

import { sendChatCompletion } from '../api'

const originalAdapter = api.defaults.adapter

afterEach(() => {
  api.defaults.adapter = originalAdapter
  useAuthStore.getState().auth.reset('idle')
  vi.restoreAllMocks()
})

test('a non-streaming upstream 401 is returned to the playground without refreshing the user session', async () => {
  useAuthStore.getState().auth.setBundle({
    access_token: 'current-token',
    token_type: 'Bearer',
    access_expires_at: Math.floor(Date.now() / 1000) + 600,
    user: { id: 1, username: 'tester', role: 1 },
    session: {
      sid: 'session-1',
      current: true,
      login_method: 'password',
      ip: '127.0.0.1',
      user_agent: 'test',
      created_at: 100,
      last_active_at: 100,
      expires_at: 1000,
    },
  })
  const refresh = vi
    .spyOn(authSession, 'refreshAuthentication')
    .mockResolvedValue({
      kind: 'transient_error',
      error: new Error('Unexpected refresh'),
    })
  const response = {
    status: 401,
    data: { error: { message: 'Invalid channel key' } },
  }
  api.defaults.adapter = async (config) => {
    expect(config.headers.Authorization).toBe('Bearer current-token')
    throw Object.assign(new Error('Unauthorized'), { config, response })
  }

  await expect(
    sendChatCompletion({ model: 'test', stream: false, messages: [] })
  ).rejects.toMatchObject({ response })
  expect(refresh).not.toHaveBeenCalled()
  expect(useAuthStore.getState().auth.accessToken).toBe('current-token')
})
