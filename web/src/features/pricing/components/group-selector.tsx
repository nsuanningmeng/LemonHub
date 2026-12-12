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
import { ChevronDown } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { cn } from '@/lib/utils'

import { FILTER_ALL } from '../constants'
import { filterByGroup } from '../lib/filters'
import { getGroupDescription } from '../lib/model-helpers'
import type { PricingGroups, PricingModel } from '../types'

interface GroupSelectorProps {
  groups: string[]
  models: PricingModel[]
  groupRatios?: Record<string, number>
  usableGroup?: PricingGroups
  value: string
  onChange: (value: string) => void
  compact?: boolean
}

const GROUP_PREVIEW_LIMIT = 3

export function GroupSelector(props: GroupSelectorProps) {
  const { t } = useTranslation()
  const [expanded, setExpanded] = useState(false)
  if (!props.groups.length) return null

  function describeGroup(name: string) {
    if (name === FILTER_ALL) return t('View all currently available models')
    const description = getGroupDescription(props.usableGroup ?? {}, name)
    if (description && description.toLowerCase() !== name.toLowerCase()) {
      return description
    }
    const count = filterByGroup(props.models, name).length
    return `${count.toLocaleString()} ${count === 1 ? t('model') : t('models')}`
  }

  const canCollapse =
    !props.compact && props.groups.length > GROUP_PREVIEW_LIMIT
  const visibleGroups =
    canCollapse && !expanded
      ? props.groups.slice(0, GROUP_PREVIEW_LIMIT)
      : props.groups
  if (
    canCollapse &&
    !expanded &&
    props.groups.includes(props.value) &&
    !visibleGroups.includes(props.value)
  ) {
    visibleGroups[GROUP_PREVIEW_LIMIT - 1] = props.value
  }

  return (
    <div role='group' aria-label={t('Filter by group')} className='min-w-0'>
      <div
        className={cn(
          'bg-border flex flex-wrap gap-px overflow-hidden rounded-xl border',
          props.compact && 'flex-col'
        )}
      >
        {[FILTER_ALL, ...visibleGroups].map((name) => {
          const all = name === FILTER_ALL
          const label = all ? t('All Groups') : name
          const description = describeGroup(name)
          const ratio = all ? undefined : props.groupRatios?.[name]
          return (
            <button
              key={name}
              type='button'
              aria-pressed={props.value === name}
              aria-label={label}
              aria-description={[
                description,
                ratio != null && `${t('Group Ratio')} ${ratio}`,
              ]
                .filter(Boolean)
                .join(', ')}
              onClick={() => props.onChange(name)}
              className={cn(
                'group bg-card hover:bg-muted aria-pressed:bg-accent flex min-h-11 min-w-0 flex-col justify-start gap-1 px-4 py-3 text-start wrap-anywhere transition-colors focus-visible:-outline-offset-2 motion-reduce:transition-none',
                !props.compact && 'flex-[1_1_13rem]'
              )}
            >
              <span className='flex w-full items-center gap-2 text-sm font-semibold'>
                <span
                  aria-hidden
                  className='border-input group-aria-pressed:border-primary group-aria-pressed:bg-card size-3.5 shrink-0 rounded-full border group-aria-pressed:border-4'
                />
                {label}
                {ratio != null && (
                  <span className='text-muted-foreground ml-auto text-xs font-medium tabular-nums'>
                    {ratio}×
                  </span>
                )}
              </span>
              {description && (
                <span
                  className={cn(
                    'text-muted-foreground pl-5.5 text-xs leading-relaxed whitespace-pre-line',
                    all && 'hidden sm:block'
                  )}
                >
                  {description}
                </span>
              )}
            </button>
          )
        })}
      </div>
      {canCollapse && (
        <button
          type='button'
          aria-expanded={expanded}
          onClick={() => setExpanded(!expanded)}
          className='text-primary ml-auto flex min-h-10 items-center gap-2 text-sm font-medium'
        >
          {expanded ? t('Collapse') : t('Expand')}
          <ChevronDown
            className={cn(
              'size-4 motion-safe:transition-transform',
              expanded && 'rotate-180'
            )}
          />
        </button>
      )}
    </div>
  )
}
