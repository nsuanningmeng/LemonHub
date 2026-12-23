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
import { Filter, X } from 'lucide-react'
import { motion, useReducedMotion } from 'motion/react'
import { useTranslation } from 'react-i18next'

import { cn } from '@/lib/utils'

export interface ActiveFilterToken {
  id: string
  category: string
  value: string
  onRemove: () => void
}

export interface FilterTokenBarProps {
  tokens: ActiveFilterToken[]
  onClearAll?: () => void
  clearAllLabel?: string
  ariaLabel?: string
  summary?: string
  className?: string
}

export function FilterTokenBar(props: FilterTokenBarProps) {
  const { t } = useTranslation()
  const shouldReduce = useReducedMotion()

  if (props.tokens.length === 0 && !props.summary) {
    return null
  }

  return (
    <div
      role='region'
      aria-label={props.ariaLabel ?? t('Active filters')}
      className={cn(
        'carbon-inset flex min-w-0 flex-wrap items-center gap-1.5 px-2.5 py-1.5',
        props.className
      )}
    >
      <span className='text-muted-foreground inline-flex items-center gap-1 pe-1 text-xs font-medium'>
        <Filter aria-hidden='true' className='size-3.5 shrink-0' />
        <span>{t('Active filters')}</span>
      </span>

      {props.tokens.map((token) => (
        <motion.span
          key={token.id}
          layout={!shouldReduce}
          initial={shouldReduce ? false : { opacity: 0, scale: 0.88, y: -2 }}
          animate={{ opacity: 1, scale: 1, y: 0 }}
          transition={{ type: 'spring', stiffness: 460, damping: 30 }}
          className='carbon-chip max-w-full min-w-0'
        >
          <span className='text-muted-foreground shrink-0 font-medium'>
            {token.category}:
          </span>
          <span className='carbon-mono max-w-48 truncate font-semibold'>
            {token.value}
          </span>
          <button
            type='button'
            onClick={token.onRemove}
            aria-label={`${t('Remove')} ${token.category}: ${token.value}`}
            className='text-muted-foreground hover:bg-foreground/12 hover:text-foreground focus-visible:ring-ring inline-flex size-5 shrink-0 items-center justify-center rounded-full transition-[background-color,color,scale] duration-150 outline-none focus-visible:ring-2 motion-safe:active:scale-90'
          >
            <X aria-hidden='true' className='size-3' />
          </button>
        </motion.span>
      ))}

      {props.summary && (
        <span className='text-muted-foreground carbon-mono text-xs'>
          {props.summary}
        </span>
      )}

      {props.tokens.length > 1 && props.onClearAll && (
        <button
          type='button'
          onClick={props.onClearAll}
          className='text-muted-foreground hover:text-foreground focus-visible:ring-ring ms-auto rounded px-2 py-0.5 text-xs font-medium underline-offset-4 transition-[color,scale] duration-150 hover:underline focus-visible:ring-2 focus-visible:outline-none motion-safe:active:scale-95'
        >
          {props.clearAllLabel ?? t('Reset')}
        </button>
      )}
    </div>
  )
}
