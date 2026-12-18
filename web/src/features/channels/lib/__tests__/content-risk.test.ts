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
import { canEditChannelReview } from '../content-risk'

test('new channels default to review enabled and preserve explicit disabling on all creation paths', () => {
  expect(
    transformFormDataToCreatePayload(CHANNEL_FORM_DEFAULT_VALUES).channel
      .content_risk_enabled
  ).toBe(true)
  for (const mode of ['single', 'batch', 'multi_to_single'] as const) {
    const payload = transformFormDataToCreatePayload({
      ...CHANNEL_FORM_DEFAULT_VALUES,
      multi_key_mode: mode,
      content_risk_enabled: false,
      content_risk_policy: 'coding',
    })
    expect(payload.channel).toMatchObject({
      content_risk_enabled: false,
      content_risk_policy: 'coding',
    })
  }
})

test('a legacy channel leaves omitted review settings untouched while explicit edits can switch back to site defaults', () => {
  const channel = channelSchema.parse({
    id: 42,
    name: 'Legacy',
    key: '',
    type: 1,
    status: 1,
    created_time: 1,
    test_time: 0,
    response_time: 0,
    balance_updated_time: 0,
    models: 'gpt-4o',
    group: 'default',
    content_risk_enabled: null,
    content_risk_policy: null,
  })
  const fields = transformChannelToFormDefaults(channel)
  const update = transformFormDataToUpdatePayload(fields, 42)
  expect(update).not.toHaveProperty('content_risk_enabled')
  expect(update).not.toHaveProperty('content_risk_policy')
  const explicit = transformFormDataToUpdatePayload(
    { ...fields, content_risk_enabled: false, content_risk_policy: '' },
    42
  )
  expect(explicit).toMatchObject({
    content_risk_enabled: false,
    content_risk_policy: '',
  })
})

test.each([
  { write: false, sensitive_write: true, allowed: false },
  { write: true, sensitive_write: false, allowed: false },
  { write: true, sensitive_write: true, allowed: true },
])(
  'channel review changes require write=$write and sensitive_write=$sensitive_write',
  ({ write, sensitive_write, allowed }) => {
    const user = {
      id: 14,
      username: 'staff',
      role: 10,
      permissions: {
        admin_permissions: { channel: { write, sensitive_write } },
      },
    }
    expect(canEditChannelReview(user)).toBe(allowed)
    expect(canEditChannelReview({ ...user, role: 100 })).toBe(true)
  }
)
