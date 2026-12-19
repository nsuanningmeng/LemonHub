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

import { channelSchema } from '../../types'
import {
  CHANNEL_FORM_DEFAULT_VALUES,
  transformChannelToFormDefaults,
  transformFormDataToCreatePayload,
  transformFormDataToUpdatePayload,
} from '../channel-form'

test.each([
  [24, true],
  [41, false],
  [1, false],
] as const)(
  'new channel type %i defaults adaptive tool calling to %s',
  (type, expected) => {
    const { channel } = transformFormDataToCreatePayload({
      ...CHANNEL_FORM_DEFAULT_VALUES,
      type,
    })
    expect(JSON.parse(channel.setting ?? '{}')).toHaveProperty(
      'tool_call_compatibility_enabled',
      expected
    )
  }
)

test('an explicit opt-out survives batch creation of Gemini channels', () => {
  const { channel } = transformFormDataToCreatePayload({
    ...CHANNEL_FORM_DEFAULT_VALUES,
    type: 24,
    multi_key_mode: 'batch',
    tool_call_compatibility_enabled: false,
  })
  expect(JSON.parse(channel.setting ?? '{}')).toHaveProperty(
    'tool_call_compatibility_enabled',
    false
  )
})

test.each([
  [24, null, true],
  [24, '{}', true],
  [24, '{"tool_call_compatibility_enabled":false}', false],
  [1, '{"tool_call_compatibility_enabled":true}', true],
] as const)(
  'editing channel type %i with setting %s shows and saves adaptive tool calling as %s',
  (type, setting, expected) => {
    const channel = channelSchema.parse({
      id: 1,
      type,
      setting,
      key: '',
      name: 'Channel',
      status: 1,
      created_time: 1,
      test_time: 0,
      response_time: 0,
      balance_updated_time: 0,
    })
    const form = transformChannelToFormDefaults(channel)
    expect(form.tool_call_compatibility_enabled).toBe(expected)
    const payload = transformFormDataToUpdatePayload(form, channel.id)
    expect(JSON.parse(payload.setting ?? '{}')).toHaveProperty(
      'tool_call_compatibility_enabled',
      expected
    )
  }
)
