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
import { useTranslation } from 'react-i18next'

import { Progress } from '@/components/ui/progress'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { formatQuota } from '@/lib/format'

import type { ApiKey } from '../types'
import { UnlimitedQuotaBadge } from './api-keys-cells'

function getQuotaProgressColor(percentage: number): string {
  if (percentage <= 10) return '[&_[data-slot=progress-indicator]]:bg-rose-500'
  if (percentage <= 30) {
    return '[&_[data-slot=progress-indicator]]:bg-amber-500'
  }
  return '[&_[data-slot=progress-indicator]]:bg-primary'
}

export function ApiKeyQuota(props: {
  apiKey: ApiKey
  layout: 'table' | 'card'
}) {
  const { t } = useTranslation()
  const key = props.apiKey
  const total = key.used_quota + key.remain_quota
  const remaining = formatQuota(key.remain_quota)
  const percentage = total > 0 ? (key.remain_quota / total) * 100 : 0
  const meter = (
    <Progress
      aria-label={t('Remaining quota')}
      value={Math.max(0, Math.min(100, percentage))}
      className={getQuotaProgressColor(percentage)}
    />
  )

  if (props.layout === 'card') {
    return (
      <div className='grid grid-rows-[auto_0.25rem] gap-2 text-sm tabular-nums'>
        <dl className='grid grid-cols-2 gap-x-2 wrap-anywhere'>
          <div>
            <dt className='text-muted-foreground text-xs'>{t('Used')}</dt>
            <dd className='mt-1 font-semibold'>
              {formatQuota(key.used_quota)}
            </dd>
          </div>
          <div className='text-end'>
            <dt className='text-muted-foreground text-xs'>
              {t('Remaining quota')}
            </dt>
            <dd className='mt-1 font-semibold'>
              {key.unlimited_quota ? t('Unlimited') : remaining}
            </dd>
          </div>
        </dl>
        {!key.unlimited_quota && meter}
      </div>
    )
  }

  if (key.unlimited_quota) return <UnlimitedQuotaBadge used={key.used_quota} />
  return (
    <Tooltip>
      <TooltipTrigger
        render={<div tabIndex={0} className='min-w-36 space-y-1' />}
      >
        <div className='flex justify-between gap-2 text-xs tabular-nums'>
          <span className='font-medium'>{remaining}</span>
          <span className='text-muted-foreground'>{formatQuota(total)}</span>
        </div>
        {meter}
      </TooltipTrigger>
      <TooltipContent>
        <div className='space-y-1 text-xs'>
          <div>
            {t('Used:')} {formatQuota(key.used_quota)}
          </div>
          <div>
            {t('Remaining:')} {remaining} ({percentage.toFixed(1)}%)
          </div>
          <div>
            {t('Total:')} {formatQuota(total)}
          </div>
        </div>
      </TooltipContent>
    </Tooltip>
  )
}
