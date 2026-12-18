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
import { expect, test } from 'vitest'

import { limitsSchema, templateSchema } from '../lib/validation'

test('disabled admission accepts zero limits, while active admission requires positive quotas', () => {
  const empty = { business: 0, review: 0, rate: 0, burst: 0 }
  expect(limitsSchema.safeParse({ mode: 'disabled', ...empty }).success).toBe(
    true
  )
  for (const mode of ['single', 'redis']) {
    expect(limitsSchema.safeParse({ mode, ...empty }).success).toBe(false)
    expect(
      limitsSchema.safeParse({
        mode,
        business: 32,
        review: 8,
        rate: 10,
        burst: 8,
      }).success
    ).toBe(true)
  }
})

test('response templates use the 2048 byte UTF-8 limit including trailing spaces', () => {
  const template = { status: 403, type: 'policy_error', code: 'blocked' }
  const exact = `${'中'.repeat(682)}ab`
  expect(
    templateSchema.safeParse({ ...template, message: exact }).success
  ).toBe(true)
  expect(
    templateSchema.safeParse({ ...template, message: '中'.repeat(683) }).success
  ).toBe(false)
  expect(
    templateSchema.safeParse({ ...template, message: `${exact} ` }).success
  ).toBe(false)
})
