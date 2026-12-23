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
import { Activity, ChartNoAxesCombined, Plus, ShieldCheck } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import { formatCompactNumber, formatQuota } from '@/lib/format'
import { cn } from '@/lib/utils'

import type { UserWalletData } from '../types'
import { BalancePanel } from './balance-panel'

interface WalletStatsCardProps {
  error?: boolean
  onRetry?: () => void
  onAddFunds?: () => void
  user: UserWalletData | null
  loading?: boolean
  compactRequests?: boolean
  className?: string
}

export function WalletStatsCard(props: WalletStatsCardProps) {
  const { t } = useTranslation()
  const requestCount = props.user?.request_count ?? 0
  const formattedRequests = props.compactRequests
    ? formatCompactNumber(requestCount)
    : requestCount.toLocaleString()
  const remainQuota = Math.max(0, Number(props.user?.quota ?? 0))
  const usedQuota = Math.max(0, Number(props.user?.used_quota ?? 0))
  const totalObserved = remainQuota + usedQuota
  const remainPercent =
    totalObserved > 0
      ? Math.min(100, Math.max(2, (remainQuota / totalObserved) * 100))
      : 0

  const stats = [
    {
      label: t('Total Usage'),
      value: props.user ? formatQuota(props.user.used_quota) : '—',
      description: t('Total consumed quota'),
      icon: ChartNoAxesCombined,
      tone: 'text-tone-violet-strong',
    },
    {
      label: t('API Requests'),
      value: props.user ? formattedRequests : '—',
      description: t('Total requests made'),
      icon: Activity,
      tone: 'text-tone-teal-strong',
    },
  ]

  return (
    <section
      aria-label={t('Current Balance')}
      aria-busy={Boolean(props.loading)}
      className={cn('@container/wallet-stats min-w-0', props.className)}
    >
      <div className='grid grid-cols-1 gap-4 @min-[44rem]/wallet-stats:grid-cols-[minmax(0,1.85fr)_minmax(0,3.15fr)]'>
        <BalancePanel
          kicker={t('Account Balance')}
          label={t('Current Balance')}
          quota={props.user?.quota}
          loading={props.loading}
          meter={
            !props.loading &&
            props.user &&
            !props.error && (
              <div aria-hidden='true' className='space-y-1.5'>
                <div className='flex h-1.5 w-full overflow-hidden rounded-full bg-white/10'>
                  <div
                    className='h-full rounded-full bg-(--carbon-signal) motion-safe:transition-[width] motion-safe:duration-300'
                    style={{ width: `${remainPercent}%` }}
                  />
                </div>
              </div>
            )
          }
          detail={
            props.error ? (
              <div
                role='alert'
                className='flex flex-wrap items-center gap-2 text-sm'
              >
                <span>{t('Failed to load')}</span>
                {props.onRetry && (
                  <Button
                    size='sm'
                    variant='ghost'
                    onClick={props.onRetry}
                    className='bg-white/10 hover:bg-white/20 hover:text-white'
                  >
                    {t('Retry')}
                  </Button>
                )}
              </div>
            ) : (
              <p className='text-xs text-(--carbon-deck-muted)'>
                {t('Remaining quota')}
              </p>
            )
          }
          action={
            props.onAddFunds && (
              <Button
                variant='ghost'
                className='h-auto min-h-9 w-full justify-center gap-2 rounded-lg bg-(--carbon-signal) px-4 py-2 text-xs font-semibold whitespace-normal text-(--carbon-signal-ink) hover:bg-white hover:text-(--carbon-signal-ink) dark:hover:bg-white'
                onClick={props.onAddFunds}
              >
                <Plus className='size-4' aria-hidden />
                {t('Add Funds')}
              </Button>
            )
          }
        />
        <div className='carbon-plate flex min-w-0 flex-col justify-between overflow-hidden'>
          <dl
            aria-busy={props.loading}
            className='grid min-w-0 flex-1 grid-cols-1 divide-y @min-[20rem]/wallet-stats:grid-cols-2 @min-[20rem]/wallet-stats:divide-x @min-[20rem]/wallet-stats:divide-y-0'
          >
            {stats.map((item) => (
              <div
                key={item.label}
                className='flex min-w-0 flex-col justify-center gap-2 p-4 @min-[44rem]/wallet-stats:p-5'
              >
                <dt className='text-muted-foreground flex items-center gap-2 text-sm font-medium [overflow-wrap:anywhere]'>
                  <item.icon
                    className='text-primary size-4 shrink-0'
                    aria-hidden
                  />
                  {item.label}
                </dt>
                <dd>
                  {props.loading ? (
                    <Skeleton className='h-8 w-24 max-w-full' />
                  ) : (
                    <div
                      className={cn(
                        'carbon-mono overflow-x-auto text-xl font-semibold tracking-tight whitespace-nowrap tabular-nums @min-[60rem]/wallet-stats:text-2xl',
                        props.user && item.tone
                      )}
                      title={item.value}
                    >
                      {item.value}
                    </div>
                  )}
                  <p className='text-muted-foreground mt-1 text-xs'>
                    {item.description}
                  </p>
                </dd>
              </div>
            ))}
          </dl>
          <div className='bg-muted/30 text-muted-foreground flex flex-wrap items-center gap-1.5 border-t px-4 py-2.5 text-xs'>
            <ShieldCheck
              className='text-primary size-3.5 shrink-0'
              aria-hidden='true'
            />
            <span className='font-medium text-(--foreground)'>
              {t('Deduction order')}:
            </span>
            <span>{t('Subscription quota first, then wallet balance')}</span>
          </div>
        </div>
      </div>
    </section>
  )
}
