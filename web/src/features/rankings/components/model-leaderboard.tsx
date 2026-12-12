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

import { getLobeIcon } from '@/lib/lobe-icon'

import { formatTokens } from '../lib/format'
import type { ModelRanking } from '../types'
import { ModelLink, VendorLink } from './entity-links'
import { GrowthText } from './growth-text'

type ModelLeaderboardProps = {
  rows: ModelRanking[]
  /** Density variant. `compact` is used inside per-category sections; the
   * default fits the larger overall "Top Models" section. */
  variant?: 'default' | 'compact'
  /** Optional cap (rows beyond this are dropped). */
  limit?: number
}

/**
 * Both the model name and vendor name are clickable: model jumps to
 * `/pricing/{modelName}` and vendor jumps to `/pricing?vendor={vendor}`.
 */
export function ModelLeaderboard(props: ModelLeaderboardProps) {
  const { t } = useTranslation()
  const compact = props.variant === 'compact'
  const limited = props.limit ? props.rows.slice(0, props.limit) : props.rows
  if (!limited.length) return null

  return (
    <ul className='divide-border/70 divide-y'>
      {limited.map((row) => (
        <li
          key={row.model_name}
          className={
            compact
              ? 'flex items-center gap-3 py-2'
              : 'flex items-center gap-3 py-2.5'
          }
        >
          <span className='text-muted-foreground w-5 shrink-0 text-xs tabular-nums'>
            {row.rank}.
          </span>
          <span className='shrink-0'>
            {getLobeIcon(row.vendor_icon, compact ? 20 : 22)}
          </span>
          <div className='min-w-0 flex-1'>
            <ModelLink
              modelName={row.model_name}
              className={
                compact
                  ? 'text-foreground block text-xs font-medium wrap-anywhere'
                  : 'text-foreground block text-sm font-medium wrap-anywhere'
              }
            >
              {row.model_name}
            </ModelLink>
            <p className='text-muted-foreground text-xs wrap-anywhere'>
              <VendorLink vendor={row.vendor}>{row.vendor}</VendorLink>
            </p>
          </div>
          <div className='max-w-[40%] shrink-0 text-right wrap-anywhere'>
            <div
              className={
                compact
                  ? 'text-foreground text-xs font-semibold tabular-nums'
                  : 'text-foreground text-sm font-semibold tabular-nums'
              }
            >
              {formatTokens(row.total_tokens)}
              {!compact && (
                <>
                  {' '}
                  <span className='text-muted-foreground font-normal'>
                    {t('tokens')}
                  </span>
                </>
              )}
            </div>
            <GrowthText value={row.growth_pct} className='text-xs' />
          </div>
        </li>
      ))}
    </ul>
  )
}
