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
import { Activity, ChartNoAxesCombined, Plus } from 'lucide-react'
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
  const stats = [
    {
      label: t('Total Usage'),
      value: props.user ? formatQuota(props.user.used_quota) : '—',
      description: t('Total consumed quota'),
      icon: ChartNoAxesCombined,
    },
    {
      label: t('API Requests'),
      value: props.user ? formattedRequests : '—',
      description: t('Total requests made'),
      icon: Activity,
    },
  ]

  return (
    <section
      aria-label={t('Current Balance')}
      aria-busy={Boolean(props.loading)}
      className={cn('@container/wallet-stats min-w-0', props.className)}
    >
      <div className='grid grid-cols-1 gap-4 @min-[44rem]/wallet-stats:grid-cols-[minmax(0,2fr)_minmax(0,3fr)]'>
        <BalancePanel
          label={t('Current Balance')}
          quota={props.user?.quota}
          loading={props.loading}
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
              <p className='text-sm text-white/80'>{t('Remaining quota')}</p>
            )
          }
          action={
            props.onAddFunds && (
              <Button
                variant='ghost'
                className='h-auto min-h-10 w-fit max-w-full gap-2 bg-(--citrus) px-4 whitespace-normal text-(--citrus-ink) hover:bg-white hover:text-(--citrus-ink) dark:hover:bg-white'
                onClick={props.onAddFunds}
              >
                <Plus aria-hidden />
                {t('Add Funds')}
              </Button>
            )
          }
        />
        <dl
          aria-busy={props.loading}
          className='bg-card grid min-w-0 grid-cols-1 divide-y rounded-xl border @min-[20rem]/wallet-stats:grid-cols-2 @min-[20rem]/wallet-stats:divide-x @min-[20rem]/wallet-stats:divide-y-0'
        >
          {stats.map((item) => (
            <div
              key={item.label}
              className='flex min-w-0 flex-col justify-center gap-2 p-4 @min-[44rem]/wallet-stats:gap-4 @min-[44rem]/wallet-stats:p-6'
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
                    className='overflow-x-auto text-xl font-semibold tracking-tight whitespace-nowrap tabular-nums @min-[60rem]/wallet-stats:text-2xl'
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
      </div>
    </section>
  )
}
