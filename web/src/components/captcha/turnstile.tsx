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
import { useEffect, useRef, useState } from 'react'

import { useTheme } from '@/context/theme-provider'
import { cn } from '@/lib/utils'

import { CaptchaRetry } from './captcha-retry'
import { loadCaptchaScript } from './captcha-script'
import type { CaptchaChannelProps } from './types'

const turnstileScript = {
  id: 'cf-turnstile',
  src: 'https://challenges.cloudflare.com/turnstile/v0/api.js?render=explicit',
  isReady: () => typeof window.turnstile?.render === 'function',
}

declare global {
  interface Window {
    turnstile?: {
      render: (
        element: HTMLElement,
        options: Record<string, unknown>
      ) => string | void
      remove?: (id: string) => void
    }
  }
}

interface TurnstileProps extends CaptchaChannelProps {
  siteKey: string
}

export function Turnstile({
  siteKey,
  onVerify,
  onExpire,
  className,
}: TurnstileProps) {
  const { resolvedTheme } = useTheme()
  const ref = useRef<HTMLDivElement | null>(null)
  const [failed, setFailed] = useState(false)
  const onVerifyRef = useRef(onVerify)
  const onExpireRef = useRef(onExpire)
  onVerifyRef.current = onVerify
  onExpireRef.current = onExpire

  useEffect(() => {
    if (failed) return
    let cancelled = false
    let widgetId: string | void
    const expire = () => {
      if (!cancelled) onExpireRef.current?.()
    }
    const fail = () => setFailed(true)
    const render = () => {
      if (!ref.current || !window.turnstile) return
      try {
        widgetId = window.turnstile.render(ref.current, {
          sitekey: siteKey,
          theme: resolvedTheme,
          size: 'flexible',
          callback: (token: string) => {
            if (!cancelled) onVerifyRef.current(token)
          },
          'error-callback': expire,
          'expired-callback': expire,
        })
      } catch {
        fail()
      }
    }

    const unsubscribe = loadCaptchaScript(turnstileScript, render, fail)
    return () => {
      cancelled = true
      unsubscribe()
      if (widgetId) window.turnstile?.remove?.(widgetId)
    }
  }, [siteKey, resolvedTheme, failed])

  if (failed) return <CaptchaRetry onRetry={() => setFailed(false)} />
  return <div ref={ref} className={cn('w-full min-w-0', className)} />
}
