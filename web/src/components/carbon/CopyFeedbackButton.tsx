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
import { AlertCircle, Check, Copy, Loader2 } from 'lucide-react'
import { motion, useReducedMotion } from 'motion/react'
import { useCallback, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { copyToClipboard } from '@/lib/copy-to-clipboard'
import { cn } from '@/lib/utils'

export type CopyFeedbackState = 'idle' | 'loading' | 'copied' | 'error'

export interface CopyFeedbackButtonProps {
  value?: string
  resolveValue?: () => Promise<string | null>
  label?: string
  copiedLabel?: string
  ariaLabel?: string
  variant?: 'default' | 'deck' | 'ghost' | 'signal'
  size?: 'xs' | 'sm' | 'md'
  className?: string
  onCopied?: (copiedText: string) => void
}

export function CopyFeedbackButton(props: CopyFeedbackButtonProps) {
  const { t } = useTranslation()
  const shouldReduce = useReducedMotion()
  const [state, setState] = useState<CopyFeedbackState>('idle')
  const timerRef = useRef<number | null>(null)

  useEffect(() => {
    return () => {
      if (timerRef.current !== null) {
        window.clearTimeout(timerRef.current)
      }
    }
  }, [])

  const scheduleReset = useCallback(() => {
    if (timerRef.current !== null) {
      window.clearTimeout(timerRef.current)
    }
    timerRef.current = window.setTimeout(() => {
      setState('idle')
      timerRef.current = null
    }, 1800)
  }, [])

  const handleClick = useCallback(async () => {
    if (state === 'loading') return
    try {
      let textToCopy = props.value ?? ''
      if (props.resolveValue) {
        setState('loading')
        const resolved = await props.resolveValue()
        if (!resolved) {
          setState('error')
          scheduleReset()
          return
        }
        textToCopy = resolved
      }
      if (!textToCopy) {
        setState('error')
        scheduleReset()
        return
      }
      const ok = await copyToClipboard(textToCopy)
      if (!ok) {
        setState('error')
        scheduleReset()
        return
      }
      setState('copied')
      props.onCopied?.(textToCopy)
      scheduleReset()
    } catch {
      setState('error')
      scheduleReset()
    }
  }, [props, scheduleReset, state])

  const variant = props.variant ?? 'default'
  const size = props.size ?? 'sm'
  const idleLabel = props.label ?? t('Click to copy')
  const doneLabel = props.copiedLabel ?? t('Copied')

  let visibleText = idleLabel
  if (state === 'copied') {
    visibleText = doneLabel
  } else if (state === 'error') {
    visibleText = t('Copy failed')
  }

  let variantClass =
    'border-border bg-card text-foreground hover:border-primary/35 hover:bg-muted/80'
  if (state === 'copied') {
    variantClass =
      'border-transparent bg-[var(--carbon-signal)] text-[var(--carbon-signal-ink)] font-semibold shadow-2xs'
  } else if (state === 'error') {
    variantClass =
      'border-destructive/40 bg-destructive/10 text-destructive font-medium'
  } else if (variant === 'deck') {
    variantClass =
      'border-[var(--carbon-deck-border)] bg-[var(--carbon-deck-elevated)] text-[var(--carbon-deck-foreground)] hover:border-white/30 hover:bg-white/12'
  } else if (variant === 'signal') {
    variantClass =
      'border-primary bg-primary text-primary-foreground hover:bg-primary/88'
  } else if (variant === 'ghost') {
    variantClass =
      'border-transparent bg-transparent text-muted-foreground hover:bg-muted hover:text-foreground'
  }

  let sizeClass = 'min-h-8 px-2.5 py-1 text-xs gap-1.5 rounded-md'
  if (size === 'xs') {
    sizeClass = 'min-h-7 px-2 py-0.5 text-[11px] gap-1 rounded'
  } else if (size === 'md') {
    sizeClass = 'min-h-9 px-3.5 py-1.5 text-sm gap-1.5 rounded-md'
  }

  return (
    <button
      type='button'
      onClick={() => void handleClick()}
      disabled={state === 'loading'}
      aria-label={
        state === 'idle' ? (props.ariaLabel ?? visibleText) : visibleText
      }
      className={cn(
        'focus-visible:ring-ring inline-flex shrink-0 items-center justify-center border font-medium whitespace-nowrap transition-[background-color,color,border-color,box-shadow,scale] duration-180 ease-[cubic-bezier(0.22,1,0.36,1)] outline-none focus-visible:ring-2 motion-safe:active:scale-[0.95] motion-reduce:transition-none',
        sizeClass,
        variantClass,
        props.className
      )}
    >
      <motion.span
        key={state}
        initial={shouldReduce ? false : { opacity: 0.25, scale: 0.85, y: 1.5 }}
        animate={{ opacity: 1, scale: 1, y: 0 }}
        transition={{ type: 'spring', stiffness: 520, damping: 30 }}
        className='inline-flex items-center gap-1.5'
      >
        {state === 'loading' && (
          <Loader2 aria-hidden='true' className='size-3.5 animate-spin' />
        )}
        {state === 'copied' && (
          <Check aria-hidden='true' className='size-3.5 shrink-0' />
        )}
        {state === 'error' && (
          <AlertCircle aria-hidden='true' className='size-3.5 shrink-0' />
        )}
        {state === 'idle' && (
          <Copy aria-hidden='true' className='size-3.5 shrink-0' />
        )}
        <span>{visibleText}</span>
      </motion.span>
      <span role='status' aria-live='polite' className='sr-only'>
        {state === 'copied' ? doneLabel : ''}
      </span>
    </button>
  )
}
