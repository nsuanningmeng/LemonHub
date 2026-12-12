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
import { Link } from '@tanstack/react-router'
import { Share2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent } from '@/components/ui/card'
import { IconBadge } from '@/components/ui/icon-badge'
import { Input } from '@/components/ui/input'
import { Skeleton } from '@/components/ui/skeleton'
import { formatQuota } from '@/lib/format'

import type { UserWalletData } from '../types'

interface AffiliateRewardsCardProps {
  user: UserWalletData | null
  affiliateLink: string
  onTransfer: () => void
  complianceConfirmed?: boolean
  loading?: boolean
}

export function AffiliateRewardsCard({
  user,
  affiliateLink,
  onTransfer,
  complianceConfirmed = true,
  loading,
}: AffiliateRewardsCardProps) {
  const { t } = useTranslation()
  if (loading) {
    return (
      <Card
        role='region'
        aria-label={t('Referral Program')}
        data-card-hover='false'
        className='bg-card @container/affiliate min-w-0 py-0'
      >
        <CardContent className='grid gap-4 p-3 sm:p-4 @min-[52rem]/affiliate:grid-cols-[minmax(220px,1fr)_minmax(220px,0.72fr)_minmax(320px,1.15fr)] @min-[52rem]/affiliate:items-center'>
          <div>
            <Skeleton className='h-5 w-32' />
            <Skeleton className='mt-2 h-4 w-48' />
          </div>
          <Skeleton className='h-14 rounded-lg' />
          <Skeleton className='h-10 rounded-lg' />
        </CardContent>
      </Card>
    )
  }

  const hasRewards = (user?.aff_quota ?? 0) > 0
  const isCashSettled = user?.aff_cash_settled ?? false

  return (
    <Card
      role='region'
      aria-label={t('Referral Program')}
      data-card-hover='false'
      className='bg-card @container/affiliate min-w-0 py-0'
    >
      <CardContent className='grid gap-3 p-3 sm:gap-4 sm:p-4 @min-[52rem]/affiliate:grid-cols-[minmax(200px,1fr)_minmax(180px,0.65fr)_minmax(280px,1fr)] @min-[52rem]/affiliate:items-center'>
        <div className='flex min-w-0 items-center gap-2.5'>
          <IconBadge tone='chart-3'>
            <Share2 />
          </IconBadge>
          <div className='min-w-0'>
            <div className='flex flex-wrap items-center gap-2'>
              <h3 className='text-sm font-semibold wrap-anywhere'>
                {t('Referral Program')}
              </h3>
              {isCashSettled && (
                <Badge
                  variant='secondary'
                  className='shrink-0 bg-amber-500/15 text-amber-700 dark:text-amber-400'
                >
                  {t('Cash settled')}
                </Badge>
              )}
              <Button
                variant='link'
                size='sm'
                className='h-auto shrink-0 p-0 text-xs'
                render={<Link to='/referral' />}
              >
                {t('View Details')}
              </Button>
            </div>
            <p className='text-muted-foreground mt-1 text-xs leading-relaxed wrap-anywhere'>
              {isCashSettled
                ? t(
                    'Commission is settled off-platform in cash and is not credited to your balance.'
                  )
                : t(
                    'Earn rewards when your referrals add funds. Transfer accumulated rewards to your balance anytime.'
                  )}
            </p>
          </div>
        </div>

        <div
          className={`grid gap-1.5 text-center ${isCashSettled ? 'grid-cols-1' : 'grid-cols-3'}`}
        >
          {(isCashSettled
            ? // Cash-settled: the owed/paid breakdown lives on /referral (loaded on demand) to keep
              // money figures out of the long-lived /self → localStorage payload; show only invites here.
              [[t('Invites'), String(user?.aff_count ?? 0)]]
            : [
                [t('Pending'), formatQuota(user?.aff_quota ?? 0)],
                [t('Total Earned'), formatQuota(user?.aff_history_quota ?? 0)],
                [t('Invites'), String(user?.aff_count ?? 0)],
              ]
          ).map(([label, value]) => (
            <div key={label} className='min-w-0'>
              <div className='text-muted-foreground text-[10px] font-medium tracking-wider wrap-anywhere uppercase'>
                {label}
              </div>
              <div
                title={value}
                className='mt-0.5 text-sm font-semibold wrap-anywhere tabular-nums'
              >
                {value}
              </div>
            </div>
          ))}
        </div>

        <div className='flex flex-wrap items-center gap-2'>
          <Input
            value={affiliateLink}
            aria-label={t('Referral link')}
            readOnly
            className='bg-muted/50 h-9 min-w-0 flex-[1_1_10rem] font-mono text-xs'
          />
          <CopyButton
            value={affiliateLink}
            variant='outline'
            className='bg-background size-9 shrink-0'
            iconClassName='size-4'
            tooltip={t('Copy referral link')}
            aria-label={t('Copy referral link')}
          />
          {hasRewards && (
            <Button
              onClick={onTransfer}
              disabled={!complianceConfirmed}
              className='h-auto min-h-9 max-w-full px-3 whitespace-normal'
              size='sm'
            >
              {t('Transfer to Balance')}
            </Button>
          )}
        </div>
        {!complianceConfirmed ? (
          <p className='text-muted-foreground text-xs @min-[52rem]/affiliate:col-span-3'>
            {t(
              'Referral reward transfer is disabled until the administrator confirms compliance terms.'
            )}
          </p>
        ) : null}
      </CardContent>
    </Card>
  )
}
