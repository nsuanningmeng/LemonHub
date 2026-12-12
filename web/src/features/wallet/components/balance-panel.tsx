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
  status?: ReactNode
  detail?: ReactNode
  action?: ReactNode
}

export function BalancePanel(props: BalancePanelProps) {
  const amount = props.quota == null ? '—' : formatQuota(props.quota)

  return (
    <div className='@container/balance relative isolate flex min-w-0 flex-col justify-between gap-5 overflow-hidden rounded-xl bg-(--citrus-ink) p-5 text-white sm:p-6'>
      <svg
        aria-hidden='true'
        className='pointer-events-none absolute top-0 right-0 -z-10 h-auto w-48 max-w-[52%] text-(--citrus) opacity-[0.13]'
        fill='none'
        stroke='currentColor'
        viewBox='-96 -36 144 132'
      >
        <circle r='94' strokeWidth='2' />
        <circle r='88' />
        {Array.from({ length: 10 }, (_, i) => (
          <g key={i} transform={`rotate(${36 * i + 12})`}>
            <path d='M-3 -13 -21 -74 Q-22 -79 -17 -80 Q0 -84 17 -80 Q22 -79 21 -74 L3 -13 Q0 -7 -3 -13Z' />
            <path d='M-3 -34 -11 -73 M2 -27 5 -57' />
          </g>
        ))}
      </svg>
      <dl
        aria-busy={Boolean(props.loading)}
        className='flex flex-1 flex-col justify-between gap-5'
      >
        <dt className='flex flex-wrap items-center justify-between gap-2 text-sm font-medium'>
          <span className='flex min-w-0 items-center gap-2'>
            <WalletCards
              className='size-4 shrink-0 text-(--citrus)'
              aria-hidden
            />
            <span className='wrap-anywhere sm:truncate' title={props.label}>
              {props.label}
            </span>
          </span>
          {props.status}
        </dt>
        <dd className='space-y-2'>
          {props.loading ? (
            <Skeleton className='h-10 w-36 max-w-full bg-white/15' />
          ) : (
            <div
              className='overflow-x-auto text-[clamp(1.5rem,9cqi,2.625rem)] leading-tight font-semibold tracking-tight whitespace-nowrap tabular-nums'
              title={amount}
            >
              {amount}
            </div>
          )}
          {props.detail}
        </dd>
      </dl>
      {props.action}
    </div>
  )
}
