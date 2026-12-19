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
import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { formatTimestampToDate } from '@/lib/format'

import { protocolNames, type ToolOverview } from '../types'
import { ToolRecords } from './ToolStrategies'

export function ToolProbeHistory(props: { data: ToolOverview }) {
  const { t } = useTranslation()
  const heading = useId()
  const [channelId, setChannelId] = useState<number>()
  const results: Record<string, string> = {
    running: t('Running'),
    output_overrun: t('Reported output exceeds the limit'),
    native: t('Native calls'),
    repair: t('Text repair'),
    prompt: t('Prompt simulation'),
    timeout: t('Probe timed out'),
    expired: t('Expired'),
  }
  return (
    <section aria-labelledby={heading} className='text-sm'>
      <h2 id={heading} className='mb-2 font-medium'>
        {t('Recent tool probes')}
      </h2>
      {!props.data.history.length && (
        <p className='text-muted-foreground py-4'>{t('No recent probes')}</p>
      )}
      <ul className='divide-y'>
        {props.data.history.map((probe) => (
          <li
            key={probe.id}
            className='flex flex-wrap items-center justify-between gap-2 py-3 tabular-nums'
          >
            <section className='min-w-0 space-y-1'>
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
            </section>
            <Button
              type='button'
              size='sm'
              variant='outline'
              aria-label={`${t('Channel tool strategies')} · #${probe.channel_id}`}
              onClick={() => setChannelId(probe.channel_id)}
            >
              {t('Channel tool strategies')}
            </Button>
          </li>
        ))}
      </ul>
      {channelId !== undefined && (
        <Dialog
          open
          onOpenChange={(open) => {
            if (!open) setChannelId(undefined)
          }}
          title={`${t('Channel tool strategies')} · #${channelId}`}
          description={
            <>
              {t('Used or reserved today (UTC)')} ·{' '}
              {(props.data.channel_usage[channelId] ?? 0).toLocaleString()} /{' '}
              {props.data.settings.channel_daily_tokens.toLocaleString()}{' '}
              {t('tokens')}
            </>
          }
        >
          <ToolRecords channelId={channelId} />
        </Dialog>
      )}
    </section>
  )
}
