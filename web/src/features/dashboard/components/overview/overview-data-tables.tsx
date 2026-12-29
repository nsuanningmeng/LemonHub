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
import { Link } from '@tanstack/react-router'
import { ArrowRight, Cpu, History } from 'lucide-react'
import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import { getUserQuotaDates } from '@/features/dashboard/api'
import type { UsageLog } from '@/features/usage-logs/data/schema'
import { useIsSidebarModuleVisible } from '@/hooks/use-sidebar-config'
import { api } from '@/lib/api'
import dayjs from '@/lib/dayjs'
import {
  formatLogQuota,
  formatNumber,
  formatQuota,
  formatTimestampToDate,
  formatTokens,
  formatUseTime,
} from '@/lib/format'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import { usageWindow } from '../../lib/hourly-usage'
import type { QuotaDataItem } from '../../types'

interface AggregatedModelRow {
  model: string
  requests: number
  tokens: number
  quota: number
  sharePercent: number
}

function aggregateModels24h(
  items: QuotaDataItem[],
  startTimestamp: number,
  endTimestamp: number,
  fallbackName: string
): {
  rows: AggregatedModelRow[]
  totalRequests: number
  totalTokens: number
  totalQuota: number
} {
  const byModel = new Map<
    string,
    { requests: number; tokens: number; quota: number }
  >()
  let totalRequests = 0
  let totalTokens = 0
  let totalQuota = 0

  for (const item of items) {
    if (
      typeof item.created_at === 'number' &&
      (item.created_at < startTimestamp || item.created_at > endTimestamp)
    ) {
      continue
    }
    const requests = Math.max(0, Number(item.count) || 0)
    const tokens = Math.max(0, Number(item.token_used) || 0)
    const quota = Math.max(0, Number(item.quota) || 0)
    if (requests === 0 && tokens === 0 && quota === 0) {
      continue
    }
    const model = item.model_name?.trim() || fallbackName
    const current = byModel.get(model) ?? { requests: 0, tokens: 0, quota: 0 }
    byModel.set(model, {
      requests: current.requests + requests,
      tokens: current.tokens + tokens,
      quota: current.quota + quota,
    })
    totalRequests += requests
    totalTokens += tokens
    totalQuota += quota
  }

  const sorted = [...byModel.entries()]
    .sort(
      (a, b) =>
        b[1].quota - a[1].quota ||
        b[1].requests - a[1].requests ||
        a[0].localeCompare(b[0])
    )
    .slice(0, 8)
    .map(([model, stats]) => {
      let sharePercent = 0
      if (totalQuota > 0) {
        sharePercent = (stats.quota / totalQuota) * 100
      } else if (totalRequests > 0) {
        sharePercent = (stats.requests / totalRequests) * 100
      }
      return {
        model,
        requests: stats.requests,
        tokens: stats.tokens,
        quota: stats.quota,
        sharePercent,
      }
    })

  return {
    rows: sorted,
    totalRequests,
    totalTokens,
    totalQuota,
  }
}

function formatShortLogTime(timestamp?: number): string {
  if (!timestamp || timestamp <= 0) return '-'
  return dayjs(timestamp * 1000).format('MM-DD HH:mm:ss')
}

export function OverviewDataTables() {
  const { t } = useTranslation()
  const user = useAuthStore((state) => state.auth.user)
  const showAnalytics = useIsSidebarModuleVisible('/dashboard/models')
  const showUsageLogs = useIsSidebarModuleVisible('/usage-logs')

  const [summaryTimeRange, setSummaryTimeRange] = useState(() =>
    usageWindow(Date.now() / 1000)
  )
  useEffect(() => {
    const nextHour = (summaryTimeRange.end_timestamp + 1) * 1000
    const timer = window.setTimeout(
      () => {
        setSummaryTimeRange(usageWindow(Date.now() / 1000))
      },
      Math.max(1, nextHour - Date.now())
    )
    return () => window.clearTimeout(timer)
  }, [summaryTimeRange])

  // Shares the exact queryKey and queryFn contract with SummaryCards so only 1 /api/data/self request fires.
  const usageTrendQuery = useQuery({
    queryKey: [
      'dashboard',
      'overview',
      'summary-sparklines',
      user?.id,
      summaryTimeRange.start_timestamp,
      summaryTimeRange.end_timestamp,
    ],
    enabled: Boolean(user),
    queryFn: async () =>
      getUserQuotaDates(
        {
          start_timestamp: summaryTimeRange.start_timestamp,
          end_timestamp: summaryTimeRange.end_timestamp,
          default_time: 'hour',
        },
        false,
        { skipBusinessError: true, skipErrorHandler: true }
      ).catch((cause: unknown) => {
        throw new Error('Failed to fetch usage', { cause })
      }),
    staleTime: 60 * 1000,
    retry: false,
  })

  const recentLogsQuery = useQuery({
    queryKey: ['dashboard', 'overview', 'recent-logs', user?.id],
    enabled: Boolean(user && showUsageLogs),
    queryFn: async (): Promise<UsageLog[]> => {
      try {
        const response = await api.get<{
          success?: boolean
          data?: { items?: UsageLog[] } | UsageLog[]
        }>('/api/log/self', {
          params: { p: 1, page_size: 6, type: 2 },
          skipBusinessError: true,
          skipErrorHandler: true,
        })
        if (!response.data?.success) {
          return []
        }
        const raw = response.data.data
        if (Array.isArray(raw)) {
          return raw
        }
        if (raw && Array.isArray(raw.items)) {
          return raw.items
        }
        return []
      } catch {
        return []
      }
    },
    staleTime: 30 * 1000,
    retry: false,
  })

  const modelBreakdown = useMemo(
    () =>
      aggregateModels24h(
        usageTrendQuery.data?.data ?? [],
        summaryTimeRange.start_timestamp,
        summaryTimeRange.end_timestamp,
        t('Unknown')
      ),
    [
      summaryTimeRange.end_timestamp,
      summaryTimeRange.start_timestamp,
      t,
      usageTrendQuery.data?.data,
    ]
  )

  const trendFailed =
    usageTrendQuery.isError || usageTrendQuery.data?.success === false
  const recentLogs = recentLogsQuery.data ?? []

  return (
    <div
      className={cn(
        'grid min-w-0 grid-cols-1 gap-4',
        showUsageLogs &&
          '@min-[68rem]/overview:grid-cols-[minmax(0,0.94fr)_minmax(0,1.06fr)]'
      )}
    >
      {/* Table 1: 24h Model Usage Breakdown */}
      <section
        aria-label={t('24h Model Usage')}
        aria-busy={usageTrendQuery.isPending}
        className='carbon-plate flex min-w-0 flex-col overflow-hidden'
      >
        <div className='bg-muted/30 flex flex-wrap items-center justify-between gap-2 border-b px-4 py-3 sm:px-6'>
          <div className='flex min-w-0 items-center gap-2'>
            <Cpu
              className='text-muted-foreground size-4 shrink-0'
              aria-hidden='true'
            />
            <h3 className='text-sm font-semibold tracking-tight sm:text-base'>
              {t('24h Model Usage')}
            </h3>
          </div>
          {showAnalytics && (
            <Button
              variant='ghost'
              size='xs'
              className='text-muted-foreground hover:text-foreground gap-1 text-xs'
              render={
                <Link to='/dashboard/$section' params={{ section: 'models' }} />
              }
            >
              {t('View details')}
              <ArrowRight className='size-3.5' aria-hidden='true' />
            </Button>
          )}
        </div>

        <div className='min-w-0 flex-1 overflow-x-auto'>
          <table className='w-full min-w-[26rem] border-collapse text-left text-xs'>
            <thead>
              <tr className='bg-muted/20 text-muted-foreground border-b'>
                <th scope='col' className='px-4 py-2.5 font-medium sm:px-6'>
                  {t('Model')}
                </th>
                <th
                  scope='col'
                  className='px-3 py-2.5 text-right font-medium whitespace-nowrap'
                >
                  {t('Requests')}
                </th>
                <th
                  scope='col'
                  className='px-3 py-2.5 text-right font-medium whitespace-nowrap'
                >
                  {t('Tokens')}
                </th>
                <th
                  scope='col'
                  className='px-3 py-2.5 text-right font-medium whitespace-nowrap'
                >
                  {t('Cost')}
                </th>
                <th
                  scope='col'
                  className='px-4 py-2.5 text-right font-medium whitespace-nowrap sm:px-6'
                >
                  {t('Share')}
                </th>
              </tr>
            </thead>
            <tbody className='divide-y'>
              {usageTrendQuery.isPending &&
                ['m-1', 'm-2', 'm-3'].map((key) => (
                  <tr key={key}>
                    <td className='px-4 py-2.5 sm:px-6'>
                      <Skeleton className='h-4 w-32' />
                    </td>
                    <td className='px-3 py-2.5 text-right'>
                      <Skeleton className='ms-auto h-4 w-10' />
                    </td>
                    <td className='px-3 py-2.5 text-right'>
                      <Skeleton className='ms-auto h-4 w-12' />
                    </td>
                    <td className='px-3 py-2.5 text-right'>
                      <Skeleton className='ms-auto h-4 w-14' />
                    </td>
                    <td className='px-4 py-2.5 text-right sm:px-6'>
                      <Skeleton className='ms-auto h-4 w-16' />
                    </td>
                  </tr>
                ))}

              {!usageTrendQuery.isPending && trendFailed && (
                <tr>
                  <td
                    colSpan={5}
                    className='text-muted-foreground px-4 py-8 text-center text-xs sm:px-6'
                  >
                    {t('Usage data unavailable')}
                  </td>
                </tr>
              )}

              {!usageTrendQuery.isPending &&
                !trendFailed &&
                modelBreakdown.rows.length === 0 && (
                  <tr>
                    <td
                      colSpan={5}
                      className='text-muted-foreground px-4 py-8 text-center text-xs sm:px-6'
                    >
                      {t('No model calls in the last 24 hours')}
                    </td>
                  </tr>
                )}

              {!usageTrendQuery.isPending &&
                !trendFailed &&
                modelBreakdown.rows.map((row) => (
                  <tr
                    key={row.model}
                    className='hover:bg-muted/35 transition-colors'
                  >
                    <td className='max-w-48 truncate px-4 py-2.5 font-mono font-medium sm:px-6'>
                      <span title={row.model}>{row.model}</span>
                    </td>
                    <td className='carbon-mono px-3 py-2.5 text-right whitespace-nowrap tabular-nums'>
                      {formatNumber(row.requests)}
                    </td>
                    <td className='carbon-mono text-muted-foreground px-3 py-2.5 text-right whitespace-nowrap tabular-nums'>
                      {formatTokens(row.tokens)}
                    </td>
                    <td className='carbon-mono px-3 py-2.5 text-right font-medium whitespace-nowrap tabular-nums'>
                      {formatQuota(row.quota)}
                    </td>
                    <td className='px-4 py-2.5 text-right whitespace-nowrap sm:px-6'>
                      <div className='inline-flex items-center justify-end gap-2'>
                        <span
                          aria-hidden='true'
                          className='bg-muted hidden h-1.5 w-12 overflow-hidden rounded-full sm:inline-block'
                        >
                          <span
                            className='bg-primary block h-full rounded-full'
                            style={{
                              width: `${Math.min(100, Math.max(4, row.sharePercent))}%`,
                            }}
                          />
                        </span>
                        <span className='carbon-mono text-muted-foreground w-10 text-right tabular-nums'>
                          {row.sharePercent.toFixed(0)}%
                        </span>
                      </div>
                    </td>
                  </tr>
                ))}
            </tbody>
            {!usageTrendQuery.isPending &&
              !trendFailed &&
              modelBreakdown.rows.length > 1 && (
                <tfoot>
                  <tr className='bg-muted/25 border-t font-semibold'>
                    <td className='px-4 py-2 sm:px-6'>{t('Total')}</td>
                    <td className='carbon-mono px-3 py-2 text-right tabular-nums'>
                      {formatNumber(modelBreakdown.totalRequests)}
                    </td>
                    <td className='carbon-mono px-3 py-2 text-right tabular-nums'>
                      {formatTokens(modelBreakdown.totalTokens)}
                    </td>
                    <td className='carbon-mono px-3 py-2 text-right tabular-nums'>
                      {formatQuota(modelBreakdown.totalQuota)}
                    </td>
                    <td className='carbon-mono text-muted-foreground px-4 py-2 text-right tabular-nums sm:px-6'>
                      100%
                    </td>
                  </tr>
                </tfoot>
              )}
          </table>
        </div>
      </section>

      {/* Table 2: Recent API Requests */}
      {showUsageLogs && (
        <section
          aria-label={t('Recent Requests')}
          aria-busy={recentLogsQuery.isPending}
          className='carbon-plate flex min-w-0 flex-col overflow-hidden'
        >
          <div className='bg-muted/30 flex flex-wrap items-center justify-between gap-2 border-b px-4 py-3 sm:px-6'>
            <div className='flex min-w-0 items-center gap-2'>
              <History
                className='text-muted-foreground size-4 shrink-0'
                aria-hidden='true'
              />
              <h3 className='text-sm font-semibold tracking-tight sm:text-base'>
                {t('Recent Requests')}
              </h3>
            </div>
            <Button
              variant='ghost'
              size='xs'
              className='text-muted-foreground hover:text-foreground gap-1 text-xs'
              render={
                <Link
                  to='/usage-logs/$section'
                  params={{ section: 'common' }}
                />
              }
            >
              {t('View all logs')}
              <ArrowRight className='size-3.5' aria-hidden='true' />
            </Button>
          </div>

          <div className='min-w-0 flex-1 overflow-x-auto'>
            <table className='w-full min-w-[32rem] border-collapse text-left text-xs'>
              <thead>
                <tr className='bg-muted/20 text-muted-foreground border-b'>
                  <th
                    scope='col'
                    className='px-4 py-2.5 font-medium whitespace-nowrap sm:px-6'
                  >
                    {t('Time')}
                  </th>
                  <th scope='col' className='px-3 py-2.5 font-medium'>
                    {t('Model')}
                  </th>
                  <th scope='col' className='px-3 py-2.5 font-medium'>
                    {t('Key')}
                  </th>
                  <th
                    scope='col'
                    className='px-3 py-2.5 text-right font-medium whitespace-nowrap'
                  >
                    {t('In / Out')}
                  </th>
                  <th
                    scope='col'
                    className='px-3 py-2.5 text-right font-medium whitespace-nowrap'
                  >
                    {t('Latency')}
                  </th>
                  <th
                    scope='col'
                    className='px-4 py-2.5 text-right font-medium whitespace-nowrap sm:px-6'
                  >
                    {t('Cost')}
                  </th>
                </tr>
              </thead>
              <tbody className='divide-y'>
                {recentLogsQuery.isPending &&
                  ['r-1', 'r-2', 'r-3'].map((key) => (
                    <tr key={key}>
                      <td className='px-4 py-2.5 sm:px-6'>
                        <Skeleton className='h-4 w-24' />
                      </td>
                      <td className='px-3 py-2.5'>
                        <Skeleton className='h-4 w-28' />
                      </td>
                      <td className='px-3 py-2.5'>
                        <Skeleton className='h-4 w-16' />
                      </td>
                      <td className='px-3 py-2.5 text-right'>
                        <Skeleton className='ms-auto h-4 w-16' />
                      </td>
                      <td className='px-3 py-2.5 text-right'>
                        <Skeleton className='ms-auto h-4 w-10' />
                      </td>
                      <td className='px-4 py-2.5 text-right sm:px-6'>
                        <Skeleton className='ms-auto h-4 w-14' />
                      </td>
                    </tr>
                  ))}

                {!recentLogsQuery.isPending && recentLogs.length === 0 && (
                  <tr>
                    <td
                      colSpan={6}
                      className='text-muted-foreground px-4 py-8 text-center text-xs sm:px-6'
                    >
                      {t('No API requests recorded yet')}
                    </td>
                  </tr>
                )}

                {!recentLogsQuery.isPending &&
                  recentLogs.map((item, index) => (
                    <tr
                      key={item.id ?? `${item.created_at}-${index}`}
                      className='hover:bg-muted/35 transition-colors'
                    >
                      <td
                        className='carbon-mono text-muted-foreground px-4 py-2.5 whitespace-nowrap tabular-nums sm:px-6'
                        title={formatTimestampToDate(item.created_at)}
                      >
                        {formatShortLogTime(item.created_at)}
                      </td>
                      <td className='max-w-44 truncate px-3 py-2.5 font-mono font-medium'>
                        <span title={item.model_name || '-'}>
                          {item.model_name || '-'}
                        </span>
                      </td>
                      <td className='text-muted-foreground max-w-28 truncate px-3 py-2.5'>
                        <span title={item.token_name || '-'}>
                          {item.token_name || '-'}
                        </span>
                      </td>
                      <td className='carbon-mono text-muted-foreground px-3 py-2.5 text-right whitespace-nowrap tabular-nums'>
                        {formatTokens(item.prompt_tokens || 0)} /{' '}
                        {formatTokens(item.completion_tokens || 0)}
                      </td>
                      <td className='carbon-mono text-muted-foreground px-3 py-2.5 text-right whitespace-nowrap tabular-nums'>
                        {item.use_time > 0 ? formatUseTime(item.use_time) : '-'}
                      </td>
                      <td className='carbon-mono px-4 py-2.5 text-right font-medium whitespace-nowrap tabular-nums sm:px-6'>
                        {formatLogQuota(item.quota || 0)}
                      </td>
                    </tr>
                  ))}
              </tbody>
            </table>
          </div>
        </section>
      )}
    </div>
  )
}
