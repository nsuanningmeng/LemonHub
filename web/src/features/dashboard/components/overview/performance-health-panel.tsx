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
import { useQuery } from '@tanstack/react-query'
import { Gauge, HeartPulse, Timer } from 'lucide-react'
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { Skeleton } from '@/components/ui/skeleton'
import { getDashboardPerfMetricsSummary } from '@/features/performance-metrics/api'
import {
  formatLatency,
  formatThroughput,
} from '@/features/performance-metrics/lib/format'
import {
  formatSuccessRate,
  successRateDotClass,
  successRateTextClass,
  useSuccessRateConfig,
} from '@/features/performance-metrics/lib/success-rate'
import type { PerfModelSummary } from '@/features/performance-metrics/types'
import { cn } from '@/lib/utils'

const PERFORMANCE_WINDOW_HOURS = 24
const TOP_MODEL_LIMIT = 6

type WeightedMetric = 'avg_latency_ms' | 'avg_tps' | 'success_rate'

function simpleAverage(
  rows: PerfModelSummary[],
  metric: WeightedMetric,
  isValid: (value: number) => boolean
): number {
  let total = 0
  let count = 0
  for (const row of rows) {
    const value = Number(row[metric])
    if (!isValid(value)) continue
    total += value
    count++
  }
  return count > 0 ? total / count : Number.NaN
}

export function PerformanceHealthPanel() {
  const { t } = useTranslation()
  const srConfig = useSuccessRateConfig()
  const metricsQuery = useQuery({
    queryKey: ['dashboard-perf-metrics-summary', PERFORMANCE_WINDOW_HOURS],
    queryFn: () => getDashboardPerfMetricsSummary(PERFORMANCE_WINDOW_HOURS),
    staleTime: 60 * 1000,
    retry: false,
  })

  const models = useMemo(
    () => metricsQuery.data?.data.models ?? [],
    [metricsQuery.data]
  )

  const summary = useMemo(() => {
    return {
      avgLatencyMs: Math.round(
        simpleAverage(
          models,
          'avg_latency_ms',
          (v) => Number.isFinite(v) && v > 0
        )
      ),
      avgTps: simpleAverage(
        models,
        'avg_tps',
        (v) => Number.isFinite(v) && v > 0
      ),
      successRate: simpleAverage(models, 'success_rate', Number.isFinite),
    }
  }, [models])

  const topModels = useMemo(() => models.slice(0, TOP_MODEL_LIMIT), [models])
  const loading = metricsQuery.isLoading
  const hasData = models.length > 0

  return (
    <section className='carbon-plate @container/performance h-full min-w-0 overflow-hidden'>
      <div className='bg-muted/30 flex flex-wrap items-center gap-x-2 gap-y-1 border-b px-4 py-3 @min-[26rem]/performance:px-6'>
        <HeartPulse
          className='text-muted-foreground size-4 shrink-0'
          aria-hidden
        />
        <h3 className='text-base font-semibold tracking-tight'>
          {t('Performance health')}
        </h3>
        <span className='text-muted-foreground text-xs @min-[26rem]/performance:ml-auto'>
          {t('Performance metrics for the last 24 hours')}
        </span>
      </div>

      <div className='space-y-4 p-4 @min-[26rem]/performance:p-6'>
        <div className='grid grid-cols-1 divide-y @min-[26rem]/performance:grid-cols-3 @min-[26rem]/performance:divide-x @min-[26rem]/performance:divide-y-0'>
          <MetricCell
            icon={HeartPulse}
            label={t('Success rate')}
            value={formatSuccessRate(summary.successRate, srConfig)}
            loading={loading}
            valueClassName={successRateTextClass(summary.successRate, srConfig)}
          />
          <MetricCell
            icon={Timer}
            label={t('Average latency')}
            value={formatLatency(summary.avgLatencyMs)}
            loading={loading}
          />
          <MetricCell
            icon={Gauge}
            label={t('Throughput')}
            value={formatThroughput(summary.avgTps)}
            loading={loading}
          />
        </div>

        {loading ? (
          <div className='space-y-2'>
            {['success', 'latency', 'throughput'].map((key) => (
              <Skeleton key={key} className='h-5 w-full rounded-sm' />
            ))}
          </div>
        ) : (
          hasData && (
            <div className='border-t pt-3'>
              <span className='text-muted-foreground mb-2 block text-xs font-medium'>
                {t('Top models by traffic')}
              </span>
              <div className='grid grid-cols-1 gap-x-4 gap-y-1 @min-[34rem]/performance:grid-cols-2'>
                {topModels.map((model) => (
                  <div
                    key={model.model_name}
                    className='flex items-center justify-between gap-2 rounded-sm px-2 py-1'
                  >
                    <span
                      title={model.model_name}
                      className='min-w-0 flex-1 truncate font-mono text-xs'
                    >
                      {model.model_name}
                    </span>
                    <span className='inline-flex shrink-0 items-center gap-1.5'>
                      <span
                        className={cn(
                          'size-1.5 rounded-full',
                          successRateDotClass(model.success_rate, srConfig)
                        )}
                        aria-hidden='true'
                      />
                      <span
                        className={cn(
                          'font-mono text-xs font-semibold tabular-nums',
                          successRateTextClass(model.success_rate, srConfig)
                        )}
                      >
                        {formatSuccessRate(model.success_rate, srConfig)}
                      </span>
                    </span>
                  </div>
                ))}
              </div>
            </div>
          )
        )}
      </div>
    </section>
  )
}

function MetricCell(props: {
  icon: React.ComponentType<{ className?: string }>
  label: string
  value: string
  loading: boolean
  valueClassName?: string
}) {
  const Icon = props.icon
  return (
    <div className='flex min-w-0 flex-wrap items-center justify-between gap-x-2 py-3 first:pt-0 last:pb-0 @min-[26rem]/performance:block @min-[26rem]/performance:px-4 @min-[26rem]/performance:py-0 @min-[26rem]/performance:first:pl-0 @min-[26rem]/performance:last:pr-0'>
      <div className='text-muted-foreground flex items-center gap-2 text-xs font-medium'>
        <Icon className='size-3.5 shrink-0' />
        <span className='wrap-anywhere'>{props.label}</span>
      </div>
      {props.loading ? (
        <Skeleton className='mt-2 h-6 w-16' />
      ) : (
        <div
          className={cn(
            'carbon-mono overflow-x-auto text-xl font-semibold tracking-tight whitespace-nowrap tabular-nums @min-[26rem]/performance:mt-2 @min-[26rem]/performance:text-2xl',
            props.valueClassName
          )}
        >
          {props.value}
        </div>
      )}
    </div>
  )
}
