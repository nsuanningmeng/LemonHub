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
import { Cpu, Layers } from 'lucide-react'
import { motion, useReducedMotion } from 'motion/react'
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { formatLogQuota } from '@/lib/format'
import { cn } from '@/lib/utils'

export interface AttributionRowLike {
  model_name?: unknown
  group?: unknown
  quota?: unknown
  type?: unknown
}

export interface LogsAttributionRibbonProps {
  rows: AttributionRowLike[]
  activeModel?: string
  activeGroup?: string
  sensitiveVisible: boolean
  onSelectModel: (model: string) => void
  onSelectGroup: (group: string) => void
}

export function LogsAttributionRibbon(props: LogsAttributionRibbonProps) {
  const { t } = useTranslation()
  const shouldReduce = useReducedMotion()

  const summary = useMemo(() => {
    const modelMap = new Map<string, { quota: number; count: number }>()
    const groupMap = new Map<string, { quota: number; count: number }>()
    let sliceTotalQuota = 0

    for (const row of props.rows) {
      const quota =
        typeof row.quota === 'number' && row.quota > 0 ? row.quota : 0
      sliceTotalQuota += quota

      const model =
        typeof row.model_name === 'string' ? row.model_name.trim() : ''
      if (model) {
        const prev = modelMap.get(model) ?? { quota: 0, count: 0 }
        modelMap.set(model, {
          quota: prev.quota + quota,
          count: prev.count + 1,
        })
      }

      const group = typeof row.group === 'string' ? row.group.trim() : ''
      if (group) {
        const prev = groupMap.get(group) ?? { quota: 0, count: 0 }
        groupMap.set(group, {
          quota: prev.quota + quota,
          count: prev.count + 1,
        })
      }
    }

    const models = [...modelMap.entries()]
      .sort((a, b) => b[1].quota - a[1].quota || b[1].count - a[1].count)
      .slice(0, 4)
      .map(([name, data]) => ({
        name,
        quota: data.quota,
        count: data.count,
        share:
          sliceTotalQuota > 0
            ? Math.round((data.quota / sliceTotalQuota) * 100)
            : Math.round((data.count / Math.max(1, props.rows.length)) * 100),
      }))

    const groups = [...groupMap.entries()]
      .sort((a, b) => b[1].count - a[1].count)
      .slice(0, 3)
      .map(([name, data]) => ({
        name,
        count: data.count,
      }))

    return { models, groups }
  }, [props.rows])

  if (summary.models.length === 0 && summary.groups.length === 0) {
    return null
  }

  return (
    <div
      role='region'
      aria-label={t('Quick filter')}
      className='carbon-inset flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1.5 px-3 py-2 text-xs'
    >
      <span className='carbon-kicker shrink-0'>{t('Quick filter')}</span>

      {summary.models.length > 0 && (
        <div className='flex min-w-0 flex-wrap items-center gap-1.5'>
          {summary.models.map((item) => {
            const isActive = props.activeModel === item.name
            let badgeText = '••••'
            if (props.sensitiveVisible) {
              badgeText =
                item.quota > 0 ? formatLogQuota(item.quota) : `${item.count}×`
            }
            return (
              <button
                key={item.name}
                type='button'
                onClick={() => props.onSelectModel(isActive ? '' : item.name)}
                aria-pressed={isActive}
                title={`${item.name} (${item.count})`}
                className={cn(
                  'focus-visible:ring-ring relative inline-flex max-w-52 min-w-0 items-center gap-1.5 rounded-md border px-2 py-0.5 text-[11px] transition-[color,border-color,background-color,scale] duration-180 ease-[cubic-bezier(0.22,1,0.36,1)] outline-none focus-visible:ring-2 motion-safe:active:scale-[0.96] motion-reduce:transition-none',
                  isActive
                    ? 'text-primary-foreground border-primary font-semibold'
                    : 'bg-card hover:border-primary/35 hover:bg-accent/60'
                )}
              >
                {isActive &&
                  (shouldReduce ? (
                    <span
                      aria-hidden='true'
                      className='bg-primary pointer-events-none absolute inset-0 rounded-[calc(var(--radius-md)-1px)]'
                    />
                  ) : (
                    <motion.span
                      aria-hidden='true'
                      layoutId='logs-ribbon-model-pill'
                      transition={{
                        type: 'spring',
                        stiffness: 460,
                        damping: 33,
                      }}
                      className='bg-primary pointer-events-none absolute inset-0 rounded-[calc(var(--radius-md)-1px)] shadow-2xs'
                    />
                  ))}
                <Cpu
                  className='relative z-10 size-3 shrink-0 opacity-75'
                  aria-hidden='true'
                />
                <span className='carbon-mono relative z-10 truncate'>
                  {item.name}
                </span>
                <span
                  className={cn(
                    'carbon-mono relative z-10 shrink-0 text-[10px]',
                    isActive
                      ? 'text-primary-foreground/85'
                      : 'text-muted-foreground'
                  )}
                >
                  {badgeText}
                </span>
              </button>
            )
          })}
        </div>
      )}

      {summary.groups.length > 0 && props.sensitiveVisible && (
        <div className='ms-auto flex min-w-0 flex-wrap items-center gap-1.5'>
          {summary.groups.map((item) => {
            const isActive = props.activeGroup === item.name
            return (
              <button
                key={item.name}
                type='button'
                onClick={() => props.onSelectGroup(isActive ? '' : item.name)}
                aria-pressed={isActive}
                className={cn(
                  'focus-visible:ring-ring relative inline-flex max-w-40 min-w-0 items-center gap-1 rounded-md border px-2 py-0.5 text-[11px] transition-[color,border-color,background-color,scale] duration-180 ease-[cubic-bezier(0.22,1,0.36,1)] outline-none focus-visible:ring-2 motion-safe:active:scale-[0.96] motion-reduce:transition-none',
                  isActive
                    ? 'text-primary-foreground border-primary font-semibold'
                    : 'bg-card text-muted-foreground hover:text-foreground hover:border-primary/35'
                )}
              >
                {isActive &&
                  (shouldReduce ? (
                    <span
                      aria-hidden='true'
                      className='bg-primary pointer-events-none absolute inset-0 rounded-[calc(var(--radius-md)-1px)]'
                    />
                  ) : (
                    <motion.span
                      aria-hidden='true'
                      layoutId='logs-ribbon-group-pill'
                      transition={{
                        type: 'spring',
                        stiffness: 460,
                        damping: 33,
                      }}
                      className='bg-primary pointer-events-none absolute inset-0 rounded-[calc(var(--radius-md)-1px)] shadow-2xs'
                    />
                  ))}
                <Layers
                  className='relative z-10 size-3 shrink-0'
                  aria-hidden='true'
                />
                <span className='carbon-mono relative z-10 truncate'>
                  {item.name}
                </span>
                <span className='carbon-mono relative z-10 text-[10px] opacity-75'>
                  ({item.count})
                </span>
              </button>
            )
          })}
        </div>
      )}
    </div>
  )
}
