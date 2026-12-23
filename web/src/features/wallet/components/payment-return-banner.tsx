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
  CheckCircle2,
  Clock,
  Receipt,
  RefreshCw,
  X,
  XCircle,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { cn } from '@/lib/utils'

type NormalizedPayReturnStatus = 'success' | 'pending' | 'failed'

function parsePayReturnStatus(
  raw?: string | null
): NormalizedPayReturnStatus | null {
  if (!raw) return null
  const normalized = raw.trim().toLowerCase()
  if (
    normalized === 'success' ||
    normalized === 'ok' ||
    normalized === 'paid'
  ) {
    return 'success'
  }
  if (normalized === 'pending' || normalized === 'processing') {
    return 'pending'
  }
  if (
    normalized === 'fail' ||
    normalized === 'failed' ||
    normalized === 'cancel' ||
    normalized === 'cancelled' ||
    normalized === 'canceled'
  ) {
    return 'failed'
  }
  return null
}

export interface PaymentReturnBannerProps {
  rawStatus?: string | null
  onRefreshBalance: () => void
  onOpenHistory: () => void
  onDismiss: () => void
}

export function PaymentReturnBanner(props: PaymentReturnBannerProps) {
  const { t } = useTranslation()
  const status = parsePayReturnStatus(props.rawStatus)
  if (!status) return null

  let toneClass =
    'border-emerald-500/35 bg-emerald-500/[0.08] text-emerald-950 dark:text-emerald-100'
  let Icon = CheckCircle2
  let title = t('Returned from payment checkout')
  let detail = t(
    'If the payment callback has settled, your balance is already updated. Check Order History if settlement takes a few seconds.'
  )

  if (status === 'pending') {
    toneClass =
      'border-amber-500/35 bg-amber-500/[0.08] text-amber-950 dark:text-amber-100'
    Icon = Clock
    title = t('Payment confirmation pending')
    detail = t(
      'Waiting for payment gateway callback. Refresh balance or check Order History before submitting another payment to avoid duplicate charges.'
    )
  } else if (status === 'failed') {
    toneClass =
      'border-rose-500/35 bg-rose-500/[0.08] text-rose-950 dark:text-rose-100'
    Icon = XCircle
    title = t('Payment was not completed')
    detail = t(
      'No credits were added for the cancelled or failed checkout. Verify Order History before retrying.'
    )
  }

  return (
    <div
      role='status'
      className={cn(
        'flex min-w-0 flex-wrap items-start justify-between gap-3 rounded-xl border px-4 py-3 text-sm',
        toneClass
      )}
    >
      <div className='flex min-w-0 flex-1 items-start gap-2.5'>
        <Icon className='mt-0.5 size-4 shrink-0' aria-hidden='true' />
        <div className='min-w-0 space-y-0.5'>
          <div className='font-semibold wrap-anywhere'>{title}</div>
          <p className='text-xs leading-relaxed wrap-anywhere opacity-85'>
            {detail}
          </p>
        </div>
      </div>

      <div className='flex shrink-0 flex-wrap items-center gap-1.5'>
        <Button
          type='button'
          size='sm'
          variant='outline'
          className='bg-background/80 h-7 gap-1 px-2.5 text-xs'
          onClick={props.onRefreshBalance}
        >
          <RefreshCw className='size-3' aria-hidden='true' />
          {t('Refresh balance')}
        </Button>
        <Button
          type='button'
          size='sm'
          variant='outline'
          className='bg-background/80 h-7 gap-1 px-2.5 text-xs'
          onClick={props.onOpenHistory}
        >
          <Receipt className='size-3' aria-hidden='true' />
          {t('Order History')}
        </Button>
        <button
          type='button'
          onClick={props.onDismiss}
          aria-label={t('Dismiss payment notice')}
          className='hover:bg-foreground/10 inline-flex size-7 items-center justify-center rounded-md'
        >
          <X className='size-3.5' aria-hidden='true' />
        </button>
      </div>
    </div>
  )
}
