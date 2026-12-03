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
import { VStack } from '@astryxdesign/core/VStack'
import type { TFunction } from 'i18next'
import { useTranslation } from 'react-i18next'

const toolLabels = new Map<string, (t: TFunction) => string>([
  ['channel_list', (t) => t('View channel status')],
  ['channel_priority_read', (t) => t('View channel priorities')],
  ['channel_priority_reorder', (t) => t('Change channel priorities')],
  ['channel_set_status', (t) => t('Enable or disable channels')],
  ['channel_routing_read', (t) => t('View channel routing')],
  ['channel_update', (t) => t('Edit channel settings')],
  ['api_key_list', (t) => t('List API keys for your account')],
  ['api_key_create', (t) => t('Create API keys for your account')],
  ['api_key_update', (t) => t('Edit API keys for your account')],
  ['redemption_read', (t) => t('View main-site redemption code details')],
  ['redemption_create', (t) => t('Create main-site redemption codes')],
  ['redemption_update', (t) => t('Edit main-site redemption codes')],
  ['user_list', (t) => t('List user accounts')],
  ['user_lookup', (t) => t('Look up user accounts')],
  ['user_admin_read', (t) => t('View user account details')],
  ['user_update', (t) => t('Edit user display names and notes')],
  ['user_set_group', (t) => t('Change user group assignments')],
  ['user_set_status', (t) => t('Enable or disable user accounts')],
  ['usage_logs', (t) => t('View usage and error logs')],
  ['usage_error_detail', (t) => t('View error log details')],
  ['usage_summary', (t) => t('View usage totals')],
  ['usage_top_users', (t) => t('Rank users by quota used')],
  ['site_setting_read', (t) => t('View public site content')],
  ['site_setting_update', (t) => t('Publish public site content')],
  ['ticket_list', (t) => t('List support tickets')],
  ['ticket_detail', (t) => t('Read ticket messages')],
  ['ticket_attachment_read', (t) => t('View ticket image attachments')],
  ['ticket_reply', (t) => t('Reply to support tickets')],
  ['ticket_close', (t) => t('Close support tickets')],
  ['survey_reward_grant', (t) => t('Grant verified survey rewards')],
  [
    'dashboard_admin_api',
    (t) => t('Extended dashboard API access (high privilege)'),
  ],
])

export function McpToolLabel(props: { tool: string }) {
  const { t } = useTranslation()
  const label = toolLabels.get(props.tool)
  return (
    <VStack as='span' gap={0} className='min-w-0 wrap-anywhere'>
      {label?.(t)}
      <code
        translate='no'
        className='text-muted-foreground text-xs font-normal'
      >
        {props.tool}
      </code>
    </VStack>
  )
}
