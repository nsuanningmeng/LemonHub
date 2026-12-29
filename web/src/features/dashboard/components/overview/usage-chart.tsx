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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import { formatNumber, formatQuota } from '@/lib/format'
import { cn } from '@/lib/utils'

import type { hourlyUsage } from '../../lib/hourly-usage'

type Metric = 'quota' | 'requests'

interface UsageChartProps {
  usage: ReturnType<typeof hourlyUsage>
  loading: boolean
  failed: boolean
  onRetry: () => void
}

export function UsageChart(props: UsageChartProps) {
  const { t } = useTranslation()
  const [metric, setMetric] = useState<Metric>('quota')
  const [selected, setSelected] = useState<number | null>(null)
  const { hours } = props.usage
  const format = metric === 'quota' ? formatQuota : formatNumber
  const max = Math.max(...hours.map((hour) => hour[metric]))
  const labels = { quota: t('Usage'), requests: t('Requests') }
  const emptyMetric =
    metric === 'quota'
      ? t('No recent usage')
      : t('No requests in the last 24 hours')
  const cursor = selected ?? hours.length - 1
  const position = (cursor / (hours.length - 1)) * 100
  const reading = `${dayjs.unix(hours[cursor].timestamp).format('HH:mm')} · ${format(hours[cursor][metric])}`

  if (props.loading) return <Skeleton className='min-h-40 flex-1' />
  if (props.failed) {
    return (
      <div className='text-muted-foreground flex min-h-40 flex-1 flex-col items-center justify-center gap-3 text-sm'>
        <span className='text-xl font-semibold'>--</span>
        {t('Failed to load')}
        <Button variant='outline' onClick={props.onRetry}>
          {t('Retry')}
        </Button>
      </div>
    )
  }

  return (
    <figure className='flex min-w-0 flex-1 flex-col gap-4'>
      <figcaption className='flex flex-wrap items-center justify-between gap-2'>
        <div className='flex min-w-0 flex-wrap items-baseline gap-x-3 gap-y-1'>
          <span className='text-muted-foreground text-sm font-medium'>
            {t('24 Hours')}
          </span>
          <span className='carbon-mono overflow-x-auto text-2xl font-semibold tracking-tight whitespace-nowrap tabular-nums'>
            {format(props.usage[metric])}
          </span>
        </div>
        <div
          role='group'
          aria-label={t('Usage at a glance')}
          className='bg-muted flex flex-wrap gap-1 rounded-md p-1'
        >
          {(['quota', 'requests'] as const).map((key) => (
            <button
              key={key}
              type='button'
              aria-pressed={metric === key}
              className='text-muted-foreground hover:text-foreground focus-visible:ring-ring aria-pressed:bg-card aria-pressed:text-foreground min-h-7 rounded-sm px-3 text-xs font-medium outline-none focus-visible:ring-2 aria-pressed:shadow-xs motion-safe:transition-colors'
              onClick={() => setMetric(key)}
            >
              {labels[key]}
            </button>
          ))}
        </div>
      </figcaption>
      {max > 0 ? (
        <div dir='ltr'>
          <div className='focus-within:ring-ring relative flex h-24 rounded-sm focus-within:ring-2 focus-within:ring-offset-2'>
            <input
              type='range'
              className='absolute inset-0 z-10 m-0 h-full w-full cursor-crosshair touch-pan-y opacity-0'
              aria-label={labels[metric]}
              aria-valuetext={reading}
              min={0}
              max={hours.length - 1}
              value={cursor}
              onPointerMove={(event) => {
                if (event.pointerType !== 'mouse' || event.buttons) return
                const fraction =
                  event.nativeEvent.offsetX / event.currentTarget.clientWidth
                setSelected(
                  Math.min(
                    hours.length - 1,
                    Math.max(0, Math.floor(fraction * hours.length))
                  )
                )
              }}
              onPointerLeave={(event) => {
                if (
                  event.pointerType === 'mouse' &&
                  event.currentTarget !== document.activeElement
                ) {
                  setSelected(null)
                }
              }}
              onFocus={() => setSelected(cursor)}
              onBlur={() => setSelected(null)}
              onChange={(event) => setSelected(event.target.valueAsNumber)}
            />
            {hours.map((hour, index) => (
              <div
                key={hour.timestamp}
                aria-hidden='true'
                className='flex-1 px-[1.5px] @min-[32rem]/chart:px-1'
              >
                <div
                  className={cn(
                    'h-full origin-bottom rounded-t-sm motion-safe:transition-[transform,background-color] motion-safe:duration-200 motion-safe:ease-out',
                    selected === index ? 'bg-(--citrus)' : 'bg-primary'
                  )}
                  style={{ transform: `scaleY(${hour[metric] / max})` }}
                />
              </div>
            ))}
            {selected !== null && (
              <div
                aria-hidden='true'
                className='bg-foreground text-background pointer-events-none absolute top-0 w-max max-w-full rounded-md px-2 py-1 text-xs font-medium tabular-nums'
                style={{
                  left: `${position}%`,
                  transform: `translateX(-${position}%)`,
                }}
              >
                {reading}
              </div>
            )}
          </div>
          <div
            aria-hidden
            className='text-muted-foreground mt-2 flex justify-between text-xs tabular-nums'
          >
            {[0, 6, 12, 18, 23].map((index) => (
              <span key={index}>
                {dayjs.unix(hours[index].timestamp).format('HH:mm')}
              </span>
            ))}
          </div>
        </div>
      ) : (
        <div className='text-muted-foreground flex min-h-28 items-center justify-center text-sm'>
          {!props.usage.quota && !props.usage.requests
            ? t('No activity in this period')
            : emptyMetric}
        </div>
      )}
    </figure>
  )
}
