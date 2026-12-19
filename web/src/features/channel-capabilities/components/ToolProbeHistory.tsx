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
import { useTranslation } from 'react-i18next'

import { formatTimestampToDate } from '@/lib/format'

import { resultLabels } from '../labels'
import { protocolNames, type Probe } from '../types'

// A tool probe spends the shared budget even when the channel has no context profile.
export function ToolProbeHistory(props: { history: Probe[] }) {
  const { t } = useTranslation()
  const probes = props.history.filter((probe) => probe.reason === 'tool')
  if (!probes.length) return null
  const results = resultLabels(t)
  return (
    <details className='text-sm'>
      <summary className='cursor-pointer font-medium'>
        {t('Recent tool probes')}
      </summary>
      <ul className='max-h-72 divide-y overflow-y-auto overscroll-contain'>
        {probes.map((probe) => (
          <li key={probe.id} className='space-y-1 py-2 tabular-nums'>
            <p>
              #{probe.channel_id} ·{' '}
              {(probe.upstream_protocol &&
                protocolNames[probe.upstream_protocol]) ||
                t('Unknown')}{' '}
              · {results[probe.result] ?? t('Unknown')}
            </p>
            <p className='text-muted-foreground text-xs'>
              {formatTimestampToDate(probe.started_at)} ·{' '}
              {t('Reserved {{reserved}} · Used {{used}} tokens', {
                reserved: probe.reserved_tokens.toLocaleString(),
                used: probe.tokens ? probe.tokens.toLocaleString() : '—',
              })}
              {!!probe.timeout_seconds && (
                <>
                  {' / '}
                  {t('Timeout · {{seconds}} s', {
                    seconds: probe.timeout_seconds,
                  })}
                </>
              )}
            </p>
          </li>
        ))}
      </ul>
    </details>
  )
}
