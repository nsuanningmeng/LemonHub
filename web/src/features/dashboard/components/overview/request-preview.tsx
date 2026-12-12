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
import { Link } from '@tanstack/react-router'
import { Copy, TerminalSquare, type LucideIcon } from 'lucide-react'
import { useLayoutEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Button } from '@/components/ui/button'
import { fetchTokenKey } from '@/features/keys/api'
import { copyToClipboard } from '@/lib/copy-to-clipboard'

export interface RequestExample {
  endpoint: string
  model: string
  keyName: string
  keyId?: number
  displayKey: string
  ready: boolean
}

export interface HeroSignal {
  label: string
  value: string
  icon: LucideIcon
}

function quoteShellArgument(value: string): string {
  return `'${value.replaceAll("'", "'\\''")}'`
}

function buildCurlCommand(args: {
  endpoint: string
  apiKey: string
  model: string
}): string {
  const payload = JSON.stringify({
    model: args.model,
    messages: [{ role: 'user', content: 'Say hello in one sentence.' }],
  })
  const authorization = `Authorization: Bearer ${args.apiKey}`
  return [
    `curl --globoff --url ${quoteShellArgument(args.endpoint)} \\`,
    '  -H "Content-Type: application/json" \\',
    `  -H ${quoteShellArgument(authorization)} \\`,
    `  -d ${quoteShellArgument(payload)}`,
  ].join('\n')
}

export function RequestPreview(props: {
  example: RequestExample
  signals: HeroSignal[]
}) {
  const { t } = useTranslation()
  const [isCopying, setIsCopying] = useState(false)
  const [confirming, setConfirming] = useState(false)
  const active = useRef(false)
  useLayoutEffect(() => {
    active.current = true
    return () => {
      active.current = false
    }
  }, [])
  const destination = new URL(props.example.endpoint)
  const needsConfirmation =
    destination.origin !== window.location.origin ||
    (destination.protocol !== 'https:' &&
      !['localhost', '127.0.0.1', '[::1]'].includes(destination.hostname))
  const previewCurl = buildCurlCommand({
    endpoint: props.example.endpoint,
    apiKey: props.example.displayKey,
    model: props.example.model,
  })
  const handleCopyRequest = async () => {
    if (!props.example.ready || !props.example.keyId || isCopying) return

    setIsCopying(true)
    try {
      const result = await fetchTokenKey(props.example.keyId)
      // The preview is keyed to its owner, key, endpoint and model. A late
      // response belongs to the closed preview, not to the next session.
      if (!active.current) return
      const key = result.success && result.data?.key ? result.data.key : ''
      if (!key) {
        toast.error(result.message || t('Failed to copy to clipboard'))
        return
      }

      const realCurl = buildCurlCommand({
        endpoint: props.example.endpoint,
        apiKey: `sk-${key}`,
        model: props.example.model,
      })
      const copied = await copyToClipboard(realCurl)
      if (copied) {
        toast.success(t('Copied to clipboard'))
      } else {
        toast.error(t('Failed to copy to clipboard'))
      }
    } catch {
      toast.error(t('Failed to copy to clipboard'))
    } finally {
      setIsCopying(false)
    }
  }

  return (
    <section
      aria-label={t('First API request')}
      className='bg-muted/60 min-w-0 rounded-lg p-4 sm:p-5'
    >
      <div className='flex flex-wrap items-center justify-between gap-3'>
        <div className='flex min-w-0 items-center gap-2'>
          <TerminalSquare
            className='text-primary size-5 shrink-0'
            aria-hidden
          />
          <div className='min-w-0 [overflow-wrap:anywhere]'>
            <h4 className='text-sm font-semibold'>{t('First API request')}</h4>
            <div className='text-muted-foreground text-xs'>
              {props.example.keyId
                ? props.example.keyName
                : t('Create an API key to unlock the real request')}
            </div>
          </div>
        </div>
        {props.example.ready && (
          <Button
            variant='outline'
            size='sm'
            className='h-auto min-h-9 max-w-full gap-1.5 px-3 text-xs whitespace-normal'
            disabled={isCopying}
            onClick={() => {
              if (needsConfirmation) setConfirming(true)
              else void handleCopyRequest()
            }}
          >
            <Copy data-icon='inline-start' />
            {isCopying ? t('Loading') : t('Copy curl with full API key')}
          </Button>
        )}
        {!props.example.keyId && (
          <Button size='sm' variant='outline' render={<Link to='/keys' />}>
            {t('Create API Key')}
          </Button>
        )}
      </div>

      {confirming && (
        <ConfirmDialog
          open={confirming}
          onOpenChange={setConfirming}
          title={t('Copy curl with full API key')}
          desc={
            <span className='wrap-anywhere'>
              {t(
                'Running this command sends your full API key to {{origin}}. Only continue if you trust this destination.',
                { origin: destination.origin }
              )}
            </span>
          }
          handleConfirm={() => {
            setConfirming(false)
            void handleCopyRequest()
          }}
        />
      )}
      <pre
        tabIndex={0}
        aria-label={t('First API request')}
        className='bg-card focus-visible:ring-ring my-3 max-w-full overflow-x-auto rounded-md border p-3 font-mono text-xs leading-6 outline-none focus-visible:ring-2'
      >
        <code>{previewCurl}</code>
      </pre>
      <dl className='grid gap-2 border-t pt-3 text-xs'>
        {props.signals.map((signal) => (
          <div
            key={signal.label}
            className='flex flex-wrap items-center justify-between gap-x-3 gap-y-1'
          >
            <dt className='text-muted-foreground flex items-center gap-2'>
              <signal.icon className='size-3.5' aria-hidden />
              {signal.label}
            </dt>
            <dd className='font-medium [overflow-wrap:anywhere]'>
              {signal.value}
            </dd>
          </div>
        ))}
      </dl>
    </section>
  )
}
