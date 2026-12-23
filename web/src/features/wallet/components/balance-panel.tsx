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
import { WalletCards } from 'lucide-react'
import type { ReactNode } from 'react'

import { Skeleton } from '@/components/ui/skeleton'
import { formatQuota } from '@/lib/format'

interface BalancePanelProps {
  label: string
  quota: number | undefined
  loading?: boolean
  kicker?: string
  status?: ReactNode
  meter?: ReactNode
  detail?: ReactNode
  action?: ReactNode
}

export function BalancePanel(props: BalancePanelProps) {
  const amount = props.quota == null ? '—' : formatQuota(props.quota)

  return (
    <div className='carbon-deck-surface @container/balance relative isolate flex min-w-0 flex-col justify-between gap-4 overflow-hidden rounded-xl border p-5 sm:p-5'>
      <div
        aria-hidden='true'
        className='pointer-events-none absolute inset-x-0 top-0 h-px bg-gradient-to-r from-transparent via-(--carbon-signal)/60 to-transparent'
      />
      <dl
        aria-busy={Boolean(props.loading)}
        className='flex flex-1 flex-col justify-between gap-4'
      >
        <div className='space-y-1.5'>
          {props.kicker && (
            <div className='font-mono text-[11px] font-semibold tracking-wider text-(--carbon-deck-muted) uppercase'>
              {props.kicker}
            </div>
          )}
          <dt className='flex flex-wrap items-center justify-between gap-2 text-sm font-medium text-(--carbon-deck-foreground)'>
            <span className='flex min-w-0 items-center gap-2'>
              <span className='flex size-6 shrink-0 items-center justify-center rounded-md border border-white/10 bg-white/5 text-(--carbon-signal)'>
                <WalletCards className='size-3.5' aria-hidden />
              </span>
              <span className='wrap-anywhere sm:truncate' title={props.label}>
                {props.label}
              </span>
            </span>
            {props.status}
          </dt>
        </div>
        <dd className='space-y-3'>
          {props.loading ? (
            <Skeleton className='h-10 w-36 max-w-full bg-white/15' />
          ) : (
            <div
              className='carbon-mono overflow-x-auto text-[clamp(1.5rem,8.5cqi,2.5rem)] leading-tight font-semibold tracking-tight whitespace-nowrap text-(--carbon-deck-foreground) tabular-nums'
              title={amount}
            >
              {amount}
            </div>
          )}
          {props.meter}
          {props.detail}
        </dd>
      </dl>
      {props.action && (
        <div className='border-t border-white/10 pt-3.5'>{props.action}</div>
      )}
    </div>
  )
}
