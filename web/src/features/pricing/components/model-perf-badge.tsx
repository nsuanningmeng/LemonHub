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
import { memo } from 'react'
import { useTranslation } from 'react-i18next'

import {
  resolveSuccessRate,
  successRateDotClass,
  useSuccessRateConfig,
} from '@/features/performance-metrics/lib/success-rate'
import { cn } from '@/lib/utils'

const STATUS_BAR_KEYS = ['oldest', 'middle', 'newest']

export type ModelPerfBadgeData = {
  avg_latency_ms: number
  success_rate: number
  avg_tps: number
  recent_success_rates?: number[]
}

export interface ModelPerfBadgeProps extends React.HTMLAttributes<HTMLDivElement> {
  perf: ModelPerfBadgeData | undefined
  status?: 'pending' | 'error' | 'success'
}

function formatCompactNumber(value: number): string {
  if (!Number.isFinite(value) || value <= 0) return '—'
  return value > 1 ? String(Math.round(value)) : value.toFixed(1)
}

function formatCompactLatency(ms: number): string {
  if (!Number.isFinite(ms) || ms <= 0) return '—'
  if (ms >= 1_000) return `${formatCompactNumber(ms / 1_000)}s`
  return `${formatCompactNumber(ms)}ms`
}

function formatCompactThroughput(tps: number): string {
  if (!Number.isFinite(tps) || tps <= 0) return '—'
  if (tps >= 1_000) return `${formatCompactNumber(tps / 1_000)}Kt`
  return `${formatCompactNumber(tps)}t`
}

export const ModelPerfBadge = memo(function ModelPerfBadge(
  props: ModelPerfBadgeProps
) {
  const { t } = useTranslation()
  const srConfig = useSuccessRateConfig()

  if (props.status === 'pending' || props.status === 'error') {
    return (
      <div
        role={props.status === 'error' ? 'alert' : 'status'}
        className={cn(
          'text-muted-foreground text-xs wrap-anywhere',
          props.className
        )}
      >
        {props.status === 'error'
          ? t('Failed to load performance data')
          : t('Loading...')}
      </div>
    )
  }

  // When a model has no metrics yet, optionally treat it as 100% healthy
  // (green) instead of hiding the badge entirely.
  if (!props.perf && !srConfig.noDataAsFull) {
    return null
  }

  const avg_latency_ms = props.perf?.avg_latency_ms ?? 0
  const avg_tps = props.perf?.avg_tps ?? 0
  // Resolve a possibly-missing rate so models without metrics can still render
  // as healthy when the admin enables "no data => 100%".
  const success_rate = resolveSuccessRate(
    props.perf ? props.perf.success_rate : Number.NaN,
    srConfig
  )

  const recentRates =
    props.perf?.recent_success_rates?.filter((rate) => Number.isFinite(rate)) ??
    []
  const statusRates =
    recentRates.length > 0 ? recentRates.slice(-3) : [success_rate]
  const statusBars = [
    ...Array(Math.max(0, 3 - statusRates.length)).fill(null),
    ...statusRates,
  ].slice(-3)

  return (
    <div
      className={cn(
        'relative z-10 flex max-w-full flex-wrap gap-x-4 gap-y-1 tabular-nums',
        props.className
      )}
    >
      <div title={t('Average latency')} className='min-w-0'>
        <div className='text-muted-foreground text-xs leading-4'>
          {t('Latency short')}
        </div>
        <div className='text-foreground text-xs leading-5 font-medium wrap-anywhere'>
          {formatCompactLatency(avg_latency_ms)}
        </div>
      </div>
      <div title={t('Throughput')} className='min-w-0'>
        <div className='text-muted-foreground text-xs leading-4'>
          {t('Throughput short')}
        </div>
        <div className='text-foreground text-xs leading-5 font-medium wrap-anywhere'>
          {formatCompactThroughput(avg_tps)}
        </div>
      </div>
      <div
        title={`${t('Success rate')}: ${Number.isFinite(success_rate) ? success_rate.toFixed(1) : '—'}%`}
        className='min-w-0'
      >
        <div className='text-muted-foreground text-xs leading-4'>
          {t('Status short')}
        </div>
        <span className='sr-only'>
          {t('Success rate')}{' '}
          {Number.isFinite(success_rate) ? `${success_rate.toFixed(1)}%` : '—'}
        </span>
        <div className='flex h-5 items-center gap-0.5'>
          {statusBars.map((rate, index) => {
            let toneClass = 'bg-muted-foreground/15'
            if (rate != null) {
              toneClass = successRateDotClass(rate, srConfig)
            } else if (index === 0) {
              toneClass = 'bg-muted-foreground/10'
            }
            return (
              <span
                key={STATUS_BAR_KEYS[index]}
                className={cn(
                  'w-1 rounded-full',
                  index === 0 && 'h-2',
                  index === 1 && 'h-2.5',
                  index === 2 && 'h-3',
                  toneClass
                )}
              />
            )
          })}
        </div>
      </div>
    </div>
  )
})
