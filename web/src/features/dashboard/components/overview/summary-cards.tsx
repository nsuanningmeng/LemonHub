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
import { ArrowRight, ArrowUpRight, Maximize2 } from 'lucide-react'
import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from '@/components/ui/dialog'
import { Skeleton } from '@/components/ui/skeleton'
import { getUserQuotaDates } from '@/features/dashboard/api'
import { useSummaryCardsConfig } from '@/features/dashboard/hooks/use-dashboard-config'
import { BalancePanel } from '@/features/wallet/components/balance-panel'
import { useIsSidebarModuleVisible } from '@/hooks/use-sidebar-config'
import { useStatus } from '@/hooks/use-status'
import { getCurrencyLabel } from '@/lib/currency'
import { formatNumber, formatQuota } from '@/lib/format'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { hourlyUsage, usageWindow } from '../../lib/hourly-usage'
import { UsageChart } from './usage-chart'
import {
  WorkspaceActivityChart,
  type ActivityMetric,
} from './workspace-activity-chart'

function getRunwayDays(
  remainQuota: number,
  recentUsage: number
): number | null {
  if (remainQuota <= 0 || recentUsage <= 0) return null
  const days = remainQuota / recentUsage
  if (!Number.isFinite(days)) return null
  return days
}

type HealthLevel = 'healthy' | 'caution' | 'critical'

function getHealthLevel(remainQuota: number, recentUsage: number): HealthLevel {
  if (remainQuota <= 0) return 'critical'
  const days = getRunwayDays(remainQuota, recentUsage)
  if (days !== null && days < 3) return 'caution'
  return 'healthy'
}

const HEALTH_CONFIG: Record<
  HealthLevel,
  { dotClass: string; labelKey: string }
> = {
  healthy: {
    dotClass: 'bg-success',
    labelKey: 'Healthy',
  },
  caution: {
    dotClass: 'bg-warning',
    labelKey: 'Low balance',
  },
  critical: {
    dotClass: 'bg-destructive',
    labelKey: 'Balance depleted',
  },
}

export function SummaryCards() {
  const { t } = useTranslation()
  const [chartMetric, setChartMetric] = useState<ActivityMetric>('usage')
  const user = useAuthStore((state) => state.auth.user)
  const { loading } = useStatus()
  const currency = useSystemConfigStore((state) => state.config.currency)
  const showWallet = useIsSidebarModuleVisible('/wallet')
  const showAnalytics = useIsSidebarModuleVisible('/dashboard/models')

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
  const remainQuota = Number(user?.quota ?? 0)
  const usedQuota = Number(user?.used_quota ?? 0)
  const requestCount = Number(user?.request_count ?? 0)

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
        // Retain known account totals and let the usage card offer local recovery.
        throw new Error('Failed to fetch usage', { cause })
      }),
    staleTime: 60 * 1000,
    retry: false,
  })

  const summaryValues = {
    usedDisplay: formatQuota(usedQuota),
    requestCountDisplay: formatNumber(requestCount),
  }
  const currencyEnabled = currency.quotaDisplayType !== 'TOKENS'
  const currencyLabel = currencyEnabled ? getCurrencyLabel() : 'Tokens'

  const usage = useMemo(
    () =>
      hourlyUsage(
        usageTrendQuery.data?.data ?? [],
        summaryTimeRange.start_timestamp
      ),
    [summaryTimeRange.start_timestamp, usageTrendQuery.data?.data]
  )
  const recentUsage = usage.quota
  const trendFailed =
    usageTrendQuery.isError || usageTrendQuery.data?.success === false
  const trendReady = !usageTrendQuery.isPending && !trendFailed
  const healthLevel = getHealthLevel(remainQuota, recentUsage)
  const healthCfg = HEALTH_CONFIG[healthLevel]
  const runwayDays = getRunwayDays(remainQuota, recentUsage)

  let runwayDisplay: string
  if (trendFailed) {
    runwayDisplay = t('Failed to fetch usage')
  } else if (!trendReady) {
    runwayDisplay = t('Loading')
  } else if (runwayDays !== null) {
    if (runwayDays < 1) {
      runwayDisplay = t('Less than 1 day left')
    } else if (runwayDays > 999) {
      runwayDisplay = `999+ ${t('days')}`
    } else {
      runwayDisplay = `~${formatNumber(Math.floor(runwayDays))} ${t('days')}`
    }
  } else if (remainQuota <= 0) {
    runwayDisplay = t('Balance depleted')
  } else {
    runwayDisplay = t('No recent usage')
  }

  const items = useSummaryCardsConfig({
    ...summaryValues,
    currencyEnabled,
    currencyLabel,
  })

  return (
    <Dialog>
      <div className='@container/summary'>
        <div className='grid min-w-0 grid-cols-1 gap-4 @min-[46rem]/summary:grid-cols-[minmax(0,2fr)_minmax(0,3.4fr)]'>
          <BalancePanel
            label={t('Credit remaining')}
            loading={loading || !user}
            quota={remainQuota}
            status={
              (trendReady || remainQuota <= 0) && (
                <div className='flex items-center gap-1.5 text-xs'>
                  <span
                    className={cn('size-2 rounded-full', healthCfg.dotClass)}
                    aria-hidden
                  />
                  {t(healthCfg.labelKey)}
                </div>
              )
            }
            detail={
              <p className='flex flex-wrap gap-x-2 text-sm text-white/80'>
                <span>{t('Runway')}</span>
                <span className='font-medium text-white tabular-nums'>
                  {runwayDisplay}
                </span>
              </p>
            }
            action={
              showWallet && (
                <Button
                  variant='ghost'
                  className='group h-auto min-h-10 w-fit max-w-full gap-3 bg-(--citrus) px-4 whitespace-normal text-(--citrus-ink) hover:bg-white hover:text-(--citrus-ink) dark:hover:bg-white'
                  render={<Link to='/wallet' />}
                >
                  {t('Wallet')}
                  <ArrowUpRight
                    aria-hidden
                    className='motion-safe:transition-transform motion-safe:group-hover:translate-x-0.5 motion-safe:group-hover:-translate-y-0.5'
                  />
                </Button>
              )
            }
          />
          <section
            aria-label={t('Usage at a glance')}
            className='bg-card @container/chart flex min-w-0 flex-col gap-4 rounded-xl border p-4 sm:p-5'
          >
            <div className='flex flex-wrap items-center justify-between gap-1'>
              <h3 className='text-base font-semibold tracking-tight'>
                {t('Usage at a glance')}
              </h3>
              {showAnalytics && (
                <Button
                  variant='ghost'
                  size='sm'
                  className='text-muted-foreground h-auto min-h-8 max-w-full whitespace-normal'
                  render={
                    <Link
                      to='/dashboard/$section'
                      params={{ section: 'models' }}
                    />
                  }
                >
                  {t('Model Call Analytics')}{' '}
                  <ArrowRight data-icon='inline-end' />
                </Button>
              )}
            </div>
            <UsageChart
              usage={usage}
              loading={loading || usageTrendQuery.isPending}
              failed={trendFailed}
              onRetry={() => void usageTrendQuery.refetch()}
            />
            <div className='grid grid-cols-1 gap-x-4 gap-y-2 border-t pt-3 @min-[22rem]/chart:grid-cols-2'>
              {items.map((item) => {
                const metric = item.key === 'requests' ? 'requests' : 'usage'
                const trendLabel =
                  metric === 'requests'
                    ? t('Requests by time of day')
                    : t('Usage by time of day')
                return (
                  <article
                    key={item.key}
                    aria-label={item.title}
                    aria-busy={loading}
                    className='flex min-w-0 items-center gap-1'
                  >
                    <div className='flex min-w-0 flex-1 flex-wrap items-center gap-x-3 gap-y-1'>
                      <h4
                        className='text-muted-foreground flex items-center gap-1.5 text-xs font-medium wrap-anywhere'
                        title={item.description}
                      >
                        <item.icon className='size-3.5 shrink-0' aria-hidden />
                        {item.title}
                      </h4>
                      {loading ? (
                        <Skeleton className='h-5 w-16 max-w-full' />
                      ) : (
                        <span
                          className='overflow-x-auto font-semibold whitespace-nowrap tabular-nums'
                          title={item.value}
                        >
                          {item.value}
                        </span>
                      )}
                    </div>
                    <DialogTrigger
                      type='button'
                      aria-label={`${trendLabel} (${t('Last 24 hours')})`}
                      title={`${trendLabel} (${t('Last 24 hours')})`}
                      onClick={() => setChartMetric(metric)}
                      className='text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:ring-ring inline-flex size-9 shrink-0 items-center justify-center rounded-md outline-none focus-visible:ring-2 motion-safe:transition-colors'
                    >
                      <Maximize2 className='size-3.5' aria-hidden />
                    </DialogTrigger>
                  </article>
                )
              })}
            </div>
          </section>
        </div>
      </div>
      <DialogContent className='sm:max-w-2xl'>
        <DialogHeader>
          <DialogTitle>{t('Workspace activity')}</DialogTitle>
          <DialogDescription>{t('Last 24 hours')}</DialogDescription>
        </DialogHeader>
        <WorkspaceActivityChart
          selected={chartMetric}
          onSelect={setChartMetric}
          series={{
            usage: usage.hours.map((hour) => hour.quota),
            requests: usage.hours.map((hour) => hour.requests),
          }}
          start={summaryTimeRange.start_timestamp}
          end={summaryTimeRange.end_timestamp + 1}
          loading={usageTrendQuery.isPending}
          failed={trendFailed}
          retry={() => void usageTrendQuery.refetch()}
        />
      </DialogContent>
    </Dialog>
  )
}
