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
import { Gift, Sparkles } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import { formatQuotaWithCurrency } from '@/lib/currency'

import { useRewardSummary } from '../hooks/use-rewards'

export function RewardSummaryCards() {
  const { t } = useTranslation()
  const summary = useRewardSummary()
  if (summary.isError) {
    return (
      <div
        role='alert'
        className='carbon-plate flex flex-wrap items-center gap-3 p-4'
      >
        <p className='text-sm'>{t('Unable to load rewards')}</p>
        <Button
          type='button'
          variant='outline'
          onClick={() => void summary.refetch()}
        >
          {t('Retry')}
        </Button>
      </div>
    )
  }
  return (
    <div className='grid gap-4 md:grid-cols-2'>
      <section
        aria-labelledby='reward-credit-heading'
        className='carbon-plate flex min-w-0 flex-col justify-between p-4 sm:p-6'
      >
        <div className='flex items-start justify-between gap-4 border-b pb-3'>
          <div className='space-y-1'>
            <div className='carbon-kicker'>{t('Reward Credits')}</div>
            <h2 id='reward-credit-heading' className='text-base font-semibold'>
              {t('Rewards to claim')}
            </h2>
          </div>
          <Gift
            className='text-muted-foreground mt-0.5 size-4 shrink-0'
            aria-hidden='true'
          />
        </div>
        <div className='my-6 flex flex-wrap items-baseline gap-3'>
          {summary.isPending ? (
            <Skeleton className='h-11 w-16' />
          ) : (
            <span className='carbon-mono text-primary text-4xl font-semibold tracking-tight tabular-nums'>
              {summary.data?.fixed_count ?? 0}
            </span>
          )}
          <span className='text-muted-foreground text-sm'>
            {t('ready to claim')}
          </span>
        </div>
        <div className='text-muted-foreground mt-auto border-t pt-3 text-xs'>
          {t('Available reward credit')}:{' '}
          <span className='carbon-mono text-foreground font-semibold tabular-nums'>
            {summary.isPending
              ? '—'
              : formatQuotaWithCurrency(summary.data?.fixed_quota ?? 0)}
          </span>
        </div>
      </section>
      <section
        aria-labelledby='reward-packets-heading'
        className='carbon-deck-surface flex min-w-0 flex-col justify-between rounded-lg border p-4 sm:p-6'
      >
        <div className='flex items-start justify-between gap-4 border-b border-white/10 pb-3'>
          <div className='space-y-1'>
            <div className='font-mono text-[11px] font-medium tracking-wider text-(--carbon-deck-muted) uppercase'>
              {t('Lucky Red Packets')}
            </div>
            <h2
              id='reward-packets-heading'
              className='text-base font-semibold text-(--carbon-deck-foreground)'
            >
              {t('My red packets')}
            </h2>
            <p className='text-xs text-(--carbon-deck-muted)'>
              {t('Open a little surprise, straight to your balance')}
            </p>
          </div>
          <Sparkles
            className='mt-0.5 size-4 shrink-0 text-(--carbon-signal)'
            aria-hidden='true'
          />
        </div>
        <div className='my-6 flex flex-wrap items-baseline gap-3'>
          {summary.isPending ? (
            <Skeleton className='h-11 w-16 bg-white/15' />
          ) : (
            <span className='carbon-mono text-4xl font-semibold tracking-tight text-(--carbon-signal) tabular-nums'>
              {summary.data?.random_count ?? 0}
            </span>
          )}
          <span className='text-sm text-(--carbon-deck-muted)'>
            {t('ready to claim')}
          </span>
        </div>
        <p className='mt-auto border-t border-white/10 pt-3 text-xs text-(--carbon-deck-muted)'>
          {t('Your lucky amount will be revealed when opened')}
        </p>
      </section>
    </div>
  )
}
