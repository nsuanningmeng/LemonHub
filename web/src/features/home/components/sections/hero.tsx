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
import { ArrowRight, PlugZap, Terminal } from 'lucide-react'
import { motion, useReducedMotion } from 'motion/react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import {
  buildClientPreviewSnippet,
  CopyFeedbackButton,
  saveOnboardingIntent,
  type OnboardingClientId,
} from '@/components/carbon'
import { CopyButton } from '@/components/copy-button'
import { buttonVariants } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { getRegistrationOptions } from '@/features/auth/lib/registration-options'
import { useStatus } from '@/hooks/use-status'
import { useTopNavLinks } from '@/hooks/use-top-nav-links'
import { DEFAULT_SYSTEM_NAME, resolveSystemName } from '@/lib/constants'
import { cn } from '@/lib/utils'

import { resolveGatewayUrl } from '../../lib/gateway-url'

const HERO_CLIENTS: ReadonlyArray<{ id: OnboardingClientId; label: string }> = [
  { id: 'claude-code', label: 'Claude Code' },
  { id: 'codex', label: 'Codex CLI' },
  { id: 'cursor', label: 'Cursor' },
  { id: 'python', label: 'Python' },
  { id: 'curl', label: 'cURL' },
]

export function Hero(props: { isAuthenticated: boolean }) {
  const { t } = useTranslation()
  const shouldReduce = useReducedMotion()
  const { status } = useStatus()
  const pricing = useTopNavLinks().find((link) => link.href === '/pricing')
  const canRegister = getRegistrationOptions(status).enabled
  const access = canRegister ? '/sign-up' : '/sign-in'
  const siteTitle = resolveSystemName(status?.system_name)
  const badge =
    status?.home_badge?.trim() ||
    (Number(status?.site_id) > 0 || siteTitle !== DEFAULT_SYSTEM_NAME
      ? siteTitle
      : undefined)
  const gatewayOrigin = resolveGatewayUrl(status?.server_address)
  const endpoint = `${gatewayOrigin}/v1`

  const [selectedClient, setSelectedClient] =
    useState<OnboardingClientId>('claude-code')
  const [targetModel, setTargetModel] = useState('claude-sonnet-4-6')

  const snippet = useMemo(
    () =>
      buildClientPreviewSnippet({
        client: selectedClient,
        origin: gatewayOrigin,
        model: targetModel.trim() || 'claude-sonnet-4-6',
      }),
    [gatewayOrigin, selectedClient, targetModel]
  )

  const handleSaveOnboarding = () => {
    saveOnboardingIntent({
      client: selectedClient,
      model: targetModel.trim() || 'claude-sonnet-4-6',
    })
  }

  return (
    <section
      aria-labelledby='home-title'
      className='mx-auto grid max-w-7xl items-center gap-8 px-4 pt-10 pb-8 sm:px-6 sm:pt-14 lg:grid-cols-[minmax(0,1.05fr)_minmax(0,0.95fr)] lg:gap-10 lg:px-8 lg:py-14'
    >
      <div className='min-w-0 text-center lg:text-start'>
        {badge ? (
          <p className='text-primary mb-3 inline-flex items-center rounded-full border px-3 py-1 font-mono text-xs font-semibold tracking-wide wrap-anywhere'>
            {badge}
          </p>
        ) : (
          <div className='carbon-kicker mb-3'>{t('Multi-model API')}</div>
        )}
        <h1
          id='home-title'
          className='text-[clamp(2rem,8.2vw,4.15rem)] leading-[1.1] font-[780] tracking-[-0.035em] text-balance wrap-anywhere lg:text-[clamp(2.4rem,4.5vw,4.15rem)]'
        >
          <span className='block'>
            {status?.home_title_line1?.trim() || t('One API.')}
          </span>{' '}
          <span className='text-primary block'>
            {status?.home_title_line2?.trim() || t('Many AI models.')}
          </span>
        </h1>
        <p className='text-muted-foreground mx-auto mt-5 max-w-[31rem] text-base leading-relaxed text-pretty lg:mx-0 lg:mt-6 lg:text-lg'>
          {t(
            'Compare model prices, connect with one API key, and track usage and costs in one place.'
          )}
        </p>
        <div className='mt-6 flex flex-wrap justify-center gap-3 lg:mt-8 lg:justify-start'>
          {pricing && (
            <Link
              to={pricing.requiresAuth ? '/sign-in' : '/pricing'}
              search={
                pricing.requiresAuth ? { redirect: '/pricing' } : undefined
              }
              className={cn(
                buttonVariants({ size: 'lg' }),
                'group h-11 gap-2 px-4 text-sm font-semibold lg:px-5'
              )}
            >
              {t('Models & pricing')}
              <ArrowRight
                aria-hidden
                className='size-4 motion-safe:transition-transform motion-safe:group-hover:translate-x-1'
              />
            </Link>
          )}
          <Link
            to={props.isAuthenticated ? '/dashboard' : access}
            className={cn(
              buttonVariants({
                size: 'lg',
                variant: pricing ? 'outline' : 'default',
              }),
              'h-11 gap-2 px-4 text-sm lg:px-5',
              pricing && 'bg-card'
            )}
          >
            <Terminal aria-hidden className='size-4' />
            {props.isAuthenticated ? t('Console') : t('Start building')}
          </Link>
        </div>

        <div className='carbon-plate mx-auto mt-6 inline-flex max-w-full min-w-0 items-center gap-2 px-3 py-1.5 text-xs lg:mx-0'>
          <span className='carbon-kicker shrink-0'>{t('Base URL')}</span>
          <code
            className='carbon-mono min-w-0 truncate text-xs font-medium select-all'
            title={endpoint}
          >
            {endpoint}
          </code>
          <CopyButton
            value={endpoint}
            aria-label={t('Copy API address')}
            className='size-7 shrink-0'
          />
        </div>
      </div>

      {/* Live Interactive Client Onboarding Console */}
      <div className='carbon-deck-surface min-w-0 overflow-hidden rounded-2xl border shadow-lg'>
        <div className='flex flex-wrap items-center justify-between gap-2 border-b border-white/10 px-4 py-3 sm:px-5'>
          <div className='flex items-center gap-2'>
            <span className='flex size-6 shrink-0 items-center justify-center rounded-md border border-white/15 bg-white/5 text-(--carbon-signal)'>
              <PlugZap className='size-3.5' aria-hidden='true' />
            </span>
            <span className='text-xs font-semibold text-(--carbon-deck-foreground)'>
              {t('Quick Client Setup')}
            </span>
          </div>
          <CopyFeedbackButton
            value={snippet.code}
            label={t('Click to copy')}
            copiedLabel={t('Copied')}
            size='xs'
            variant='deck'
          />
        </div>

        <div className='space-y-3.5 p-4 sm:p-5'>
          <div className='flex flex-wrap gap-1.5'>
            {HERO_CLIENTS.map((item) => {
              const active = selectedClient === item.id
              return (
                <button
                  key={item.id}
                  type='button'
                  aria-pressed={active}
                  onClick={() => setSelectedClient(item.id)}
                  className={cn(
                    'focus-visible:ring-ring relative min-h-7 rounded-md border px-2.5 py-1 text-xs font-medium transition-[color,border-color,background-color,scale] duration-180 ease-[cubic-bezier(0.22,1,0.36,1)] outline-none focus-visible:ring-2 motion-safe:active:scale-[0.96] motion-reduce:transition-none',
                    active
                      ? 'border-(--carbon-signal) font-semibold text-(--carbon-signal-ink)'
                      : 'border-white/12 bg-white/5 text-(--carbon-deck-muted) hover:border-white/25 hover:bg-white/10 hover:text-white'
                  )}
                >
                  {active &&
                    (shouldReduce ? (
                      <span
                        aria-hidden='true'
                        className='pointer-events-none absolute inset-0 rounded-[calc(var(--radius-md)-1px)] bg-(--carbon-signal)'
                      />
                    ) : (
                      <motion.span
                        aria-hidden='true'
                        layoutId='hero-client-pill'
                        transition={{
                          type: 'spring',
                          stiffness: 460,
                          damping: 33,
                        }}
                        className='pointer-events-none absolute inset-0 rounded-[calc(var(--radius-md)-1px)] bg-(--carbon-signal) shadow-xs'
                      />
                    ))}
                  <span className='relative z-10'>{item.label}</span>
                </button>
              )
            })}
          </div>

          <div className='flex flex-wrap items-center gap-2'>
            <span className='text-xs text-(--carbon-deck-muted)'>
              {t('Target model')}
            </span>
            <Input
              aria-label={t('Target model')}
              value={targetModel}
              onChange={(event) => setTargetModel(event.target.value)}
              placeholder='claude-sonnet-4-6'
              spellCheck={false}
              autoComplete='off'
              className='carbon-mono h-8 min-w-0 flex-1 border-white/15 bg-black/35 text-xs text-(--carbon-deck-foreground) placeholder:text-white/40'
            />
          </div>

          <motion.pre
            key={selectedClient}
            initial={shouldReduce ? false : { opacity: 0.35, y: 5 }}
            animate={{ opacity: 1, y: 0 }}
            transition={{ duration: 0.2, ease: [0.22, 1, 0.36, 1] }}
            className='max-w-full overflow-x-auto rounded-xl border border-white/10 bg-black/40 p-3.5 font-mono text-xs leading-5 text-(--carbon-deck-foreground)'
          >
            <code>{snippet.code}</code>
          </motion.pre>

          <div className='flex flex-wrap items-center justify-between gap-2 border-t border-white/10 pt-3'>
            <motion.span
              key={selectedClient}
              initial={shouldReduce ? false : { opacity: 0.4 }}
              animate={{ opacity: 1 }}
              transition={{ duration: 0.18 }}
              className='text-xs text-(--carbon-deck-muted)'
            >
              {t(snippet.hintKey)}
            </motion.span>
            <Link
              to={props.isAuthenticated ? '/keys' : '/sign-in'}
              search={props.isAuthenticated ? undefined : { redirect: '/keys' }}
              onClick={handleSaveOnboarding}
              className='group inline-flex min-h-8 items-center gap-1.5 rounded-lg bg-(--carbon-signal) px-3 py-1.5 text-xs font-semibold text-(--carbon-signal-ink) transition-[background-color,color,translate,scale,box-shadow] duration-180 ease-[cubic-bezier(0.22,1,0.36,1)] hover:bg-white motion-safe:hover:-translate-y-0.5 motion-safe:active:scale-[0.96] motion-reduce:transition-none'
            >
              <span>{t('Configure with my API key')}</span>
              <ArrowRight
                className='size-3.5 motion-safe:transition-transform motion-safe:duration-180 motion-safe:group-hover:translate-x-0.5'
                aria-hidden='true'
              />
            </Link>
          </div>
        </div>
      </div>
    </section>
  )
}
