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
import { Activity, ChevronDown, RefreshCw } from 'lucide-react'
import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { toIntlLocale } from '@/i18n/languages'

import { useOmniUsage, type OmniDay } from '../hooks/use-omni-usage'
import { OmniKeyUsage } from './OmniKeyUsage'

export function OmniUsage(props: { siteId: number; meterErrors: number }) {
  const { t } = useTranslation()
  const [selectedDate, setSelectedDate] = useState<string>()
  const { query, today, earliestDate, validDate } = useOmniUsage(
    props.siteId,
    selectedDate
  )
  const data = validDate && query.isSuccess ? query.data : undefined
  const [expanded, setExpanded] = useState(false)
  const [reference, setReference] = useState('1000000')
  const keys = data?.keys ?? []
  const details = useId()
  const title = useId()

  return (
    <section
      aria-labelledby={title}
      className='min-w-0 space-y-3 border-t pt-4'
    >
      <header className='flex flex-wrap items-center justify-between gap-2'>
        <h3 id={title} className='flex items-center gap-2 font-semibold'>
          <Activity aria-hidden className='text-success size-4' />
          {t('Daily Omni usage')}
        </h3>
        <fieldset className='flex min-w-0 flex-wrap items-center gap-2'>
          <label className='text-muted-foreground flex items-center gap-2 text-xs'>
            {t('Date (UTC)')}
            <Input
              type='date'
              className='h-8 w-auto text-sm tabular-nums'
              min={earliestDate}
              max={today}
              value={selectedDate ?? data?.date ?? today}
              aria-invalid={!validDate}
              onChange={(event) =>
                setSelectedDate(
                  event.target.value === today ? undefined : event.target.value
                )
              }
            />
          </label>
          <Button
            size='sm'
            variant='ghost'
            disabled={selectedDate === undefined}
            onClick={() => setSelectedDate(undefined)}
          >
            {t('Today')}
          </Button>
          <Button
            size='icon-sm'
            variant='outline'
            aria-label={t('Refresh Omni usage')}
            title={t('Refresh Omni usage')}
            disabled={!validDate || query.isFetching}
            onClick={() => void query.refetch()}
          >
            <RefreshCw
              aria-hidden
              className={query.isFetching ? 'motion-safe:animate-spin' : ''}
            />
          </Button>
        </fieldset>
      </header>
      {props.meterErrors > 0 && (
        <p role='status' className='text-xs text-amber-800 dark:text-amber-300'>
          {t(
            'Some Omni usage records failed to save since this process started. Local totals may be incomplete.'
          )}
        </p>
      )}
      {!validDate && (
        <p role='alert' className='text-destructive'>
          {t('Choose a UTC date up to today')}
        </p>
      )}
      {validDate && query.isPending && <p role='status'>{t('Loading...')}</p>}
      {validDate && (query.isError || data === null) && (
        <p role='alert' className='text-destructive'>
          {t('Unable to load Omni usage. Check your access and try again.')}
        </p>
      )}
      {data && !keys.length && (
        <p role='status' className='text-muted-foreground'>
          {t('No Omni keys or usage for this date')}
        </p>
      )}
      {data && keys.length > 0 && (
        <>
          <PoolUsage day={data} />
          <Button
            size='sm'
            variant='outline'
            aria-expanded={expanded}
            aria-controls={details}
            onClick={() => setExpanded(!expanded)}
          >
            <ChevronDown aria-hidden className={expanded ? 'rotate-180' : ''} />
            {t('Usage by key')} ({keys.length})
          </Button>
          <section id={details} hidden={!expanded}>
            {expanded && (
              <OmniKeyUsage
                rows={keys}
                unmetered={data.total.uncounted_calls > 0}
                reference={reference}
                setReference={setReference}
              />
            )}
          </section>
        </>
      )}
    </section>
  )
}

function PoolUsage(props: { day: OmniDay }) {
  const { t, i18n } = useTranslation()
  const total = props.day.total
  const { format } = new Intl.NumberFormat(toIntlLocale(i18n.language))
  const metrics = [
    [t('Pool tokens (local)'), format(total.tokens)],
    [
      t('Reported / estimated'),
      `${format(total.reported_tokens)} / ${format(total.estimated_tokens)}`,
    ],
    [
      t('Calls / failed'),
      `${format(total.calls)} / ${format(total.failed_calls)}`,
    ],
    [t('Failed tokens (est.)'), format(total.failed_tokens)],
    ...(total.uncounted_calls
      ? [[t('Unmetered successes'), format(total.uncounted_calls)] as const]
      : []),
  ] as const
  return (
    <>
      <section className='grid grid-cols-2 items-baseline gap-x-4 gap-y-2 sm:grid-cols-3 xl:flex xl:flex-wrap xl:gap-x-10'>
        {metrics.map(([label, value], index) => (
          <dl key={label} className='min-w-0 space-y-1 wrap-anywhere'>
            <dt className='text-muted-foreground text-xs'>{label}</dt>
            <dd
              className={
                index === 0
                  ? 'text-xl font-semibold tracking-tight tabular-nums'
                  : 'text-base font-medium tabular-nums'
              }
            >
              {value}
            </dd>
          </dl>
        ))}
      </section>
      <p className='text-muted-foreground text-xs leading-relaxed'>
        {t(
          'For successful requests, local totals use token counts returned by the provider or cl100k_base estimates of the exact text sent. Failed requests are shown separately.'
        )}
      </p>
    </>
  )
}
