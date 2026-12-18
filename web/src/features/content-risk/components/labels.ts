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
import dayjs from 'dayjs'
import { useTranslation } from 'react-i18next'

import type { RiskEvent } from '../types'

// The gateway adds a suffix to store the upstream signal separately from
// its local decision. Operators need the original request ID for log lookup.
export function sourceRequestId(event: RiskEvent): string {
  return event.result === 'upstream'
    ? event.request_id.replace(/:upstream$/, '')
    : event.request_id
}

export function eventTime(value: number): string {
  if (!value) return '—'
  return dayjs(value).format('YYYY-MM-DD HH:mm:ss.SSS')
}

export function storageSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KiB`
  return `${(bytes / (1024 * 1024)).toFixed(1)} MiB`
}

export function useRiskLabels() {
  const { t } = useTranslation()
  const result: Record<string, string> = {
    block: t('Blocked by moderation'),
    timeout: t('Allowed after timeout'),
    fault: t('Allowed during outage'),
    late_hit: t('Flagged after forwarding'),
    observe_hit: t('Flagged in observation'),
    review: t('Awaiting review'),
    account_limit: t('Account limit reached'),
    pass: t('Moderation passed'),
    cancelled: t('Cancelled'),
    upstream: t('Upstream safety signal'),
  }
  const status: Record<string, string> = {
    pending: t('Pending'),
    confirmed: t('Confirmed violation'),
    false_positive: t('False positive'),
    revoked: t('Revoked'),
    recorded: t('Recorded'),
  }
  const level: Record<string, string> = {
    normal: t('Normal'),
    watch: t('Watch'),
    high: t('High risk'),
  }
  const mail: Record<string, string> = {
    none: t('None'),
    queued: t('Queued'),
    sent: t('Sent'),
    sending: t('Sending'),
    unknown: t('Unknown'),
    failed: t('Failed'),
    retry: t('Retrying'),
    not_configured: t('Not configured'),
    no_email: t('No email address'),
  }
  const action: Record<string, string> = {
    confirm: t('Confirm violation'),
    false_positive: t('Mark false positive'),
    revoke: t('Revoke violation'),
    note: t('Add note'),
    disable: t('Disable account'),
    unban: t('Lift risk suspension'),
  }
  return { result, status, level, mail, action }
}
