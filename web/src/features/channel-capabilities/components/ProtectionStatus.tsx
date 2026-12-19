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
import { Fragment, useId, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Button } from '@/components/ui/button'
import { formatTimestampToDate } from '@/lib/format'

import { resetProfile, useCapabilityAction } from '../api'
import { strategyLabels } from '../labels'
import { activeRecallGuard } from '../policy'
import type { Profile } from '../types'

export function ProtectionStatus(props: {
  profile: Profile
  enabled: boolean
  close: () => void
}) {
  const { t } = useTranslation()
  const p = props.profile
  const guard = props.enabled && activeRecallGuard(p)
  const heading = useId()
  const [reviewedVersion, setReviewedVersion] = useState<number>()
  const reset = useCapabilityAction(
    resetProfile,
    t('Reset completed'),
    props.close
  )
  const blocked =
    p.locked || p.running_until > Date.now() / 1000 || p.state === 'stale'
  const actions: Record<string, string> = {
    reroute: t('Rerouted'),
    trim: t('Older messages trimmed'),
    reject: t('Rejected'),
    reinforce: t('Instructions reinforced'),
    monitor: t('Monitor only'),
  }
  const reasons: Record<string, string> = {
    confirmed_loss: t('Confirmed context loss'),
    prefix_loss: t('Missing system and opening markers'),
    instruction_decline: t('Lower compliance'),
    usage_anomaly: t('Token usage anomaly'),
    manual: t('Manual'),
    unconfirmed: t('Insufficient data'),
    disabled: t('Disabled'),
    route_changed: t('Configuration changed'),
    within_window: t('Within the safe window'),
    unknown_window: t('Unknown context window'),
    unsupported: t('Unsupported'),
    unverified_key: t('Unverified channel key'),
    monitor: t('Monitor only'),
  }
  const quality = p.quality
  const metrics = [
    [t('Empty replies'), quality?.empty],
    [t('Reasoning only'), quality?.reasoning_only],
    [t('Abnormal endings'), quality?.interrupted],
    [t('Stream errors'), quality?.stream_error],
    [t('Invalid tool calls'), quality?.invalid_tool],
    [t('Reported output exceeds the limit'), quality?.output_overrun],
  ] as const
  return (
    <>
      <section className='mb-4 space-y-1 border-b pb-4 text-sm'>
        <header className='flex flex-wrap items-center justify-between gap-2'>
          <h3 className='font-medium'>
            {t('Request protection')} ·{' '}
            {props.enabled ? strategyLabels(t)[p.strategy] : t('Paused')}
          </h3>
          <Button
            type='button'
            size='sm'
            variant='outline'
            disabled={blocked}
            onClick={() => setReviewedVersion(p.config_version)}
          >
            {t('Reset learning')}
          </Button>
        </header>
        {guard && (
          <>
            <p className='font-medium'>{t('Temporary protection by user')}</p>
            <p className='text-xs tabular-nums'>
              {t('Lowest threshold · {{tokens}} input tokens', {
                tokens: guard.tokens.toLocaleString(),
              })}
              {' / '}
              {t('Next expiry · {{time}}', {
                time: formatTimestampToDate(guard.until),
              })}
            </p>
            <p className='text-muted-foreground text-xs'>
              {t(
                'Protection applies only to the same user, API, channel key and streaming mode. The verified window stays unchanged.'
              )}
            </p>
          </>
        )}
        {p.protection_action && (
          <p>
            {t('Last decision')} ·{' '}
            {actions[p.protection_action] ?? t('Unknown')}
            {!!p.protection_at && (
              <> · {formatTimestampToDate(p.protection_at)}</>
            )}
          </p>
        )}
        {p.protection_reason && (
          <p className='text-muted-foreground text-xs'>
            {t('Reason')} · {reasons[p.protection_reason] ?? t('Unknown')}
          </p>
        )}
        {blocked && (
          <p className='text-muted-foreground text-xs'>
            {p.locked
              ? t('Locked')
              : p.state === 'stale' && t('Configuration changed')}
            {p.running_until > Date.now() / 1000 &&
              t('A probe is already running.')}
          </p>
        )}
      </section>
      {quality && (
        <section aria-labelledby={heading} className='mb-4'>
          <h3 id={heading} className='mb-2 font-medium'>
            {t('Response quality')}
          </h3>
          <dl className='grid grid-cols-2 gap-x-3 gap-y-1.5 text-xs sm:grid-cols-4'>
            {metrics.map(([label, count]) => (
              <Fragment key={label}>
                <dt className='text-muted-foreground'>{label}</dt>
                <dd className='text-end font-medium tabular-nums'>
                  {(count ?? 0).toLocaleString()}
                </dd>
              </Fragment>
            ))}
          </dl>
        </section>
      )}
      {reviewedVersion !== undefined && (
        <ConfirmDialog
          open
          title={t('Reset learning')}
          desc={t(
            'Clear learned limits and measurements for this profile? Settings, probe history, spending, cooldown and tool strategies are kept.'
          )}
          confirmText={t('Reset learning')}
          destructive
          isLoading={reset.isPending}
          disabled={blocked || p.config_version !== reviewedVersion}
          onOpenChange={(open) => {
            if (!open && !reset.isPending) setReviewedVersion(undefined)
          }}
          handleConfirm={() =>
            reset.mutate({ id: p.id, config_version: reviewedVersion })
          }
        >
          {p.config_version !== reviewedVersion && (
            <p role='alert'>{t('Configuration changed')}</p>
          )}
        </ConfirmDialog>
      )}
    </>
  )
}
