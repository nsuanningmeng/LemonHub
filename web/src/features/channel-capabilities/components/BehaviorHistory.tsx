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

import { StatusBadge } from '@/components/status-badge'
import { Progress } from '@/components/ui/progress'
import { formatTimestampToDate } from '@/lib/format'

import { behaviorStatus } from '../labels'
import type { BehaviorSummary, Profile } from '../types'

const lowerBounds = [0, 8192, 16384, 32768, 65536, 131072]
const percent = new Intl.NumberFormat(undefined, {
  style: 'percent',
  maximumFractionDigits: 1,
})

function ComplianceTable(props: { bands: BehaviorSummary['bands'] }) {
  const { t } = useTranslation()
  return (
    <div className='overflow-x-auto rounded-lg border px-3'>
      <table className='w-full text-end text-xs tabular-nums'>
        <caption className='py-2 text-start font-medium'>
          {t('Compliance by input length')}
        </caption>
        <thead className='text-muted-foreground'>
          <tr>
            <th scope='col' className='pb-2 text-start'>
              {t('Input tokens')}
            </th>
            <th scope='col' className='px-2 pb-2'>
              {t('Passed / total')}
            </th>
            <th scope='col' className='pb-2'>
              {t('Compliance')}
            </th>
          </tr>
        </thead>
        <tbody className='divide-y'>
          {lowerBounds.map((min, i) => {
            const band = props.bands.find((b) => b.min_tokens === min)
            const samples = band?.samples ?? 0
            const passed = samples - (band?.failures ?? 0)
            const max = lowerBounds[i + 1]
            return (
              <tr key={min}>
                <th
                  scope='row'
                  className='py-2 text-start font-normal whitespace-nowrap'
                >
                  {min.toLocaleString()}
                  {max ? `–${(max - 1).toLocaleString()}` : '+'}
                </th>
                <td className='px-2 whitespace-nowrap'>
                  {passed.toLocaleString()} / {samples.toLocaleString()}
                </td>
                <td>
                  {samples ? (
                    <div className='flex items-center justify-end gap-2'>
                      <Progress
                        aria-hidden='true'
                        className='hidden max-w-28 sm:flex'
                        value={(passed / samples) * 100}
                      />
                      <span className='min-w-12'>
                        {percent.format(passed / samples)}
                      </span>
                    </div>
                  ) : (
                    <span className='text-muted-foreground'>
                      {t('Unknown')}
                    </span>
                  )}
                </td>
              </tr>
            )
          })}
        </tbody>
      </table>
    </div>
  )
}

export function BehaviorHistory(props: {
  profile: Profile
  threshold: number
}) {
  const { t } = useTranslation()
  const [state, variant] = behaviorStatus(t, props.profile)
  const summary = props.profile.behavior
  const header = (
    <div className='flex flex-wrap items-center gap-2'>
      <h3 className='font-medium'>{t('Instruction following')}</h3>
      <StatusBadge label={state} variant={variant} copyable={false} />
      {props.profile.behavior_mode !== 'off' && (
        <span className='text-muted-foreground text-xs'>
          {t('Last 7 days (UTC)')}
        </span>
      )}
    </div>
  )
  if (!summary || props.profile.behavior_mode === 'off') {
    return <section className='mt-6'>{header}</section>
  }
  const failed = [
    ['json', t('Invalid JSON')],
    ['required', t('Required text missing')],
    ['forbidden', t('Forbidden text present')],
    ['language', t('Wrong language')],
    ['tool', t('Required tool missing')],
    ['prefix_loss', t('Missing system and opening markers')],
  ].filter(([key]) => summary.reasons[key] > 0)
  const counts = [
    [t('Scored replies'), summary.samples],
    [t('Failed replies'), summary.failures],
    [t('Skipped'), summary.skipped],
    [t('Duplicates'), summary.duplicates],
  ] as const
  const comparison = [
    [t('Short inputs'), summary.baseline_rate, summary.baseline_samples],
    [t('Long inputs'), summary.long_rate, summary.long_samples],
  ] as const
  return (
    <section className='mt-6 space-y-3'>
      {header}
      {(summary.state === 'degraded' || summary.state === 'suspect') && (
        <div
          role='status'
          className='bg-muted space-y-1 rounded-lg p-3 text-xs'
        >
          {summary.suspect_tokens > 0 && (
            <p className='font-medium'>
              {t('Affected range starts at {{tokens}} tokens', {
                tokens: summary.suspect_tokens.toLocaleString(),
              })}
            </p>
          )}
          <p>
            {props.profile.strategy === 'auto'
              ? t(
                  'After a confirmed decline, automatic protection can reinforce explicit constraints.'
                )
              : t(
                  'Lower compliance on long inputs can have other causes. This signal alone never changes limits or requests.'
                )}
          </p>
        </div>
      )}
      <dl
        aria-label={t('Matched comparison')}
        className='grid grid-cols-2 gap-3 rounded-lg border p-3'
      >
        {comparison.map(([label, rate, count]) => (
          <div key={label}>
            <dt className='text-muted-foreground text-xs'>{label}</dt>
            <dd className='flex flex-wrap items-baseline gap-x-2 tabular-nums'>
              <strong className='text-base'>
                {count ? percent.format(rate / 100) : t('Unknown')}
              </strong>
              <span className='text-muted-foreground text-xs'>
                {t('{{samples}} samples', { samples: count.toLocaleString() })}
              </span>
            </dd>
          </div>
        ))}
      </dl>
      <div className='text-muted-foreground space-y-1 text-xs'>
        <p>
          {t(
            'Only matching instructions and channel keys are compared. The strongest signal is shown. Totals across all inputs are descriptive only.'
          )}
        </p>
        <details>
          <summary className='text-foreground cursor-pointer'>
            {t('How comparisons work')}
          </summary>
          <p className='mt-1'>
            {t(
              'The baseline needs 10 or more samples with at least 90% compliance. A decline needs at least 8 longer inputs in one range and {{failures}} failures from at least two sources.',
              {
                failures: Math.max(3, props.threshold),
              }
            )}{' '}
            {t(
              'Compliance must drop by at least 25 percentage points and 30% relative to the baseline.'
            )}
          </p>
        </details>
      </div>
      <ComplianceTable bands={summary.bands} />
      <dl className='grid grid-cols-2 gap-2 sm:grid-cols-4'>
        {counts.map(([label, value]) => (
          <div key={label}>
            <dt className='text-muted-foreground text-xs'>{label}</dt>
            <dd className='font-medium tabular-nums'>
              {value.toLocaleString()}
            </dd>
          </div>
        ))}
      </dl>
      {failed.length > 0 && (
        <dl
          aria-label={t('Failed checks')}
          className='flex flex-wrap gap-x-4 gap-y-1 text-xs'
        >
          {failed.map(([key, label]) => (
            <div key={key} className='flex gap-1.5'>
              <dt className='text-muted-foreground'>{label}</dt>
              <dd>{summary.reasons[key].toLocaleString()}</dd>
            </div>
          ))}
        </dl>
      )}
      <p className='text-muted-foreground text-xs'>
        {t('Last observation')} ·{' '}
        {formatTimestampToDate(summary.last_observed_at)}
      </p>
    </section>
  )
}
