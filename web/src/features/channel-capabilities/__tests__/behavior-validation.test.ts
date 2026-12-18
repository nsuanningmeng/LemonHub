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

import { newProfile, profileSchema } from '../types'

const custom = {
  ...newProfile,
  model: 'unit-chat',
  channel_id: 5,
  behavior_mode: 'custom',
}

test('custom markers and tools keep complete Unicode characters up to their trimmed limits', () => {
  const valid = {
    ...custom,
    require_json: true,
    required_text: '🟢'.repeat(128),
    forbidden_text: '🔴'.repeat(128),
    required_tool: '🔍'.repeat(64),
    reply_language: 'zh',
  }
  expect(
    profileSchema.parse({
      ...valid,
      required_tool: ` ${valid.required_tool} `,
      behavior: { state: 'degraded' },
    })
  ).toEqual(valid)
})

test.each([
  { required_text: '🟢'.repeat(129) },
  { forbidden_text: '🔴'.repeat(129) },
  { required_tool: '🔍'.repeat(65) },
  { required_text: 'ok\0' },
  { reply_language: 'fr' },
  { required_tool: '   ' },
])('invalid custom rule %o cannot be saved', (rule) => {
  expect(profileSchema.safeParse({ ...custom, ...rule }).success).toBe(false)
})

test('automatic detection discards custom markers and stale validation while retaining its own retest choice', () => {
  expect(
    profileSchema.parse({
      ...custom,
      behavior_mode: 'auto',
      required_text: 'a'.repeat(129),
      required_tool: 'search',
      reply_language: 'en',
      behavior_retest: true,
    })
  ).toMatchObject({
    required_text: '',
    required_tool: '',
    reply_language: '',
    behavior_retest: true,
    auto_probe: false,
  })
})
