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
import { webcrypto } from 'node:crypto'

import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import {
  isMcpConsentReturn,
  rememberMcpConsentReturn,
  takeMcpConsentReturn,
} from '../mcp-consent-return'

const path = `/mcp-consent?request=${'Z'.repeat(43)}`
beforeEach(() => vi.stubGlobal('crypto', webcrypto))
afterEach(() => {
  vi.unstubAllGlobals()
  sessionStorage.clear()
})

test('returns the local consent destination once and only for the corresponding site login', async () => {
  await rememberMcpConsentReturn(path, 'initial-login')
  expect(await takeMcpConsentReturn('other-login')).toBeUndefined()
  await rememberMcpConsentReturn(path, 'current-login')
  expect(await takeMcpConsentReturn('current-login')).toBe(path)
  expect(await takeMcpConsentReturn('current-login')).toBeUndefined()
})

test.each([
  `https://lemon.example${path}`,
  `//external.example${path}`,
  `${path}&redirect=https://other.example/`,
  `${path}#extra`,
  '/mcp-consent?request=short',
])(
  'only carries the canonical scoped consent URL through login',
  async (target) => {
    expect(isMcpConsentReturn(target)).toBe(false)
    await rememberMcpConsentReturn(target, 'login')
    expect(await takeMcpConsentReturn('login')).toBeUndefined()
  }
)
