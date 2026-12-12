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

import {
  CHANNEL_FORM_DEFAULT_VALUES,
  channelFormSchema,
  transformFormDataToCreatePayload,
} from '../channel-form'

test.each([true, false])(
  'VolcEngine preserves upstream discovery settings and only enables auto-sync when discovery is %s',
  (enabled) => {
    const form = channelFormSchema.parse({
      ...CHANNEL_FORM_DEFAULT_VALUES,
      name: 'VolcEngine',
      type: 45,
      base_url: 'https://ark.cn-beijing.volces.com',
      key: 'test-key',
      models: 'doubao',
      upstream_model_update_check_enabled: enabled,
      upstream_model_update_auto_sync_enabled: true,
      upstream_model_update_ignored_models:
        'doubao-image, doubao-image, doubao-video',
    })
    const payload = transformFormDataToCreatePayload(form)
    expect(JSON.parse(payload.channel.settings ?? '{}')).toMatchObject({
      upstream_model_update_check_enabled: enabled,
      upstream_model_update_auto_sync_enabled: enabled,
      upstream_model_update_ignored_models: ['doubao-image', 'doubao-video'],
    })
  }
)
