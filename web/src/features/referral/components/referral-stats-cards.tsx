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
import {
  Banknote,
  CheckCircle2,
  Clock,
  Coins,
  Percent,
  TrendingUp,
  Users,
  Wallet,
  type LucideIcon,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { CopyFeedbackButton } from '@/components/carbon'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Skeleton } from '@/components/ui/skeleton'
import { formatQuota } from '@/lib/format'

import type { AffStats } from '../types'

interface ReferralStatsCardsProps {
  stats?: AffStats
  loading: boolean
  affiliateLink: string
  onTransfer: () => void
}

interface StatTile {
  label: string
  value: string
  icon: LucideIcon
}

export function ReferralStatsCards(props: ReferralStatsCardsProps) {
  const { t } = useTranslation()

  if (props.loading) {
    return (
      <div className='carbon-plate overflow-hidden'>
        <div className='grid grid-cols-2 gap-4 p-4 sm:grid-cols-3 sm:p-6 lg:grid-cols-6 lg:gap-0 lg:divide-x'>
          {['balance', 'paid', 'month', 'activated', 'invited', 'rate'].map(
            (metric) => (
              <div
                key={metric}
                className='min-w-0 space-y-2 lg:px-4 lg:first:ps-0 lg:last:pe-0'
              >
                <Skeleton className='h-3.5 w-20 max-w-full' />
                <Skeleton className='h-6 w-24 max-w-full' />
              </div>
            )
          )}
        </div>
        <div className='bg-muted/25 border-t px-4 py-4 sm:px-6'>
          <Skeleton className='h-3.5 w-28' />
          <Skeleton className='mt-2 h-9 w-full rounded-md' />
        </div>
      </div>
    )
  }

  const stats = props.stats
  const hasPending = (stats?.pending_quota ?? 0) > 0
  const isCashSettled = stats?.is_cash_settled ?? false

  const rateTile: StatTile = {
    label: t('Commission Rate'),
    value: `${Number.parseFloat((stats?.commission_percent ?? 0).toFixed(2))}%`,
    icon: Percent,
  }

  const tiles: StatTile[] = isCashSettled
    ? [
        {
          label: t('Cash Owed'),
          value: formatQuota(stats?.cash_commission_owed ?? 0),
          icon: Coins,
        },
        {
          label: t('Cash Paid'),
          value: formatQuota(stats?.cash_commission_paid ?? 0),
          icon: Banknote,
        },
        {
          label: t("This Month's Commission"),
          value: formatQuota(stats?.month_commission_quota ?? 0),
          icon: TrendingUp,
        },
        {
          label: t('Activated'),
          value: (stats?.activated_count ?? 0).toLocaleString(),
          icon: CheckCircle2,
        },
        {
          label: t('Total Invited'),
          value: (stats?.total_invited ?? 0).toLocaleString(),
          icon: Users,
        },
        rateTile,
      ]
    : [
        {
          label: t('Pending'),
          value: formatQuota(stats?.pending_quota ?? 0),
          icon: Clock,
        },
        {
          label: t('Total Earned'),
          value: formatQuota(stats?.total_earned_quota ?? 0),
          icon: Wallet,
        },
        {
          label: t("This Month's Commission"),
          value: formatQuota(stats?.month_commission_quota ?? 0),
          icon: TrendingUp,
        },
        {
          label: t('Activated'),
          value: (stats?.activated_count ?? 0).toLocaleString(),
          icon: CheckCircle2,
        },
        {
          label: t('Total Invited'),
          value: (stats?.total_invited ?? 0).toLocaleString(),
          icon: Users,
        },
        rateTile,
      ]

  return (
    <div className='carbon-plate overflow-hidden'>
      <div className='bg-muted/30 flex flex-wrap items-center justify-between gap-2 border-b px-4 py-3 sm:px-6'>
        <span className='carbon-kicker'>{t('Referral Dashboard')}</span>
        {isCashSettled && (
          <div className='flex flex-wrap items-center gap-x-2 gap-y-1'>
            <Badge variant='warning'>{t('Cash settled')}</Badge>
            <span className='text-muted-foreground text-xs'>
              {t(
                'Commission is settled off-platform in cash and is not credited to your balance.'
              )}
            </span>
          </div>
        )}
      </div>

      <dl className='grid grid-cols-2 gap-4 p-4 sm:grid-cols-3 sm:p-6 lg:grid-cols-6 lg:gap-0 lg:divide-x'>
        {tiles.map((tile, index) => (
          <div
            key={tile.label}
            className='min-w-0 lg:px-4 lg:first:ps-0 lg:last:pe-0'
          >
            <dt className='text-muted-foreground flex items-center gap-1.5 text-xs font-medium'>
              <tile.icon className='size-3.5 shrink-0' aria-hidden='true' />
              <span className='min-w-0 wrap-anywhere'>{tile.label}</span>
            </dt>
            <dd
              title={tile.value}
              className={
                index === 0
                  ? 'carbon-mono text-primary mt-2 text-xl leading-none font-semibold wrap-anywhere tabular-nums sm:text-2xl'
                  : 'carbon-mono text-foreground mt-2 text-lg leading-none font-semibold wrap-anywhere tabular-nums'
              }
            >
              {tile.value}
            </dd>
          </div>
        ))}
      </dl>

      <div className='bg-muted/25 border-t px-4 py-4 sm:px-6'>
        <Label
          htmlFor='referral-link'
          className='text-muted-foreground text-xs font-medium'
        >
          {t('Your Referral Link')}
        </Label>
        <div className='mt-2 flex flex-wrap items-center gap-2'>
          <Input
            id='referral-link'
            value={props.affiliateLink}
            readOnly
            className='bg-card h-9 min-w-0 flex-1 font-mono text-xs'
          />
          <CopyFeedbackButton
            value={props.affiliateLink}
            label={t('Click to copy')}
            copiedLabel={t('Copied')}
            ariaLabel={t('Copy referral link')}
            variant='default'
            size='sm'
            className='h-9 px-3'
          />
          {hasPending && (
            <Button
              onClick={props.onTransfer}
              className='h-9 shrink-0 px-4'
              size='sm'
            >
              {t('Transfer to Balance')}
            </Button>
          )}
        </div>
      </div>
    </div>
  )
}
