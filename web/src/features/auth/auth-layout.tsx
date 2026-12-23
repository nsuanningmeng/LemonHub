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
import { KeyRound, ShieldCheck, TerminalSquare } from 'lucide-react'
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { LanguageSwitcher } from '@/components/language-switcher'
import { NavLinkItem } from '@/components/layout/components/nav-link-item'
import { ThemeSwitch } from '@/components/theme-switch'
import { Skeleton } from '@/components/ui/skeleton'
import { useStatus } from '@/hooks/use-status'
import { useSystemConfig } from '@/hooks/use-system-config'
import { useTopNavLinks } from '@/hooks/use-top-nav-links'
import { resolveDocsUrl } from '@/lib/content-format'

type AuthLayoutProps = {
  title?: string
  description?: ReactNode
  children: ReactNode
}

export function AuthLayout(props: AuthLayoutProps) {
  const { t } = useTranslation()
  const { systemName, logo, loading } = useSystemConfig()

  const { status } = useStatus()
  const docsUrl = resolveDocsUrl(
    typeof status?.docs_link === 'string' ? status.docs_link : undefined
  )
  const supportLinks = useTopNavLinks().filter((link) => {
    if (link.requiresAuth || link.disabled) return false
    if (link.href === '/pricing' || link.href === '/contact') {
      return !link.external
    }
    return link.external && link.href === docsUrl
  })

  return (
    <div className='bg-background flex min-h-svh min-w-0 flex-col px-2 min-[340px]:px-5 sm:px-8 lg:grid lg:grid-cols-[minmax(0,1fr)_minmax(0,1.02fr)] lg:grid-rows-[auto_1fr] lg:px-0'>
      <header className='flex min-h-18 min-w-0 items-center justify-between gap-3 sm:min-h-22 lg:px-10'>
        <Link
          to='/'
          aria-label={t('Go to home')}
          title={systemName}
          className='focus-visible:ring-ring flex max-w-full min-w-0 items-center gap-2.5 rounded-md transition-opacity hover:opacity-85 focus-visible:ring-2'
        >
          {loading ? (
            <Skeleton className='h-8 w-32 max-w-full' />
          ) : (
            <>
              <img
                src={logo}
                alt={t('Logo')}
                className='bg-card size-9 shrink-0 rounded-lg border object-contain p-1'
              />
              <span className='min-w-0'>
                <span className='block min-w-0 truncate text-xl font-bold tracking-tight md:[overflow-wrap:anywhere]'>
                  {systemName}
                </span>
                <span className='text-muted-foreground block truncate font-mono text-xs'>
                  {window.location.host}
                </span>
              </span>
            </>
          )}
        </Link>
        <div className='flex shrink-0 items-center gap-1'>
          <LanguageSwitcher />
          <ThemeSwitch />
        </div>
      </header>

      <div
        data-slot='auth-illustration'
        aria-hidden='true'
        className='mt-auto hidden min-w-0 lg:col-start-2 lg:row-span-2 lg:row-start-1 lg:mt-0 lg:block lg:p-4 lg:ps-0 [@media(min-height:48rem)]:block'
      >
        <div className='carbon-deck-surface relative flex h-auto flex-col justify-between gap-3 overflow-hidden rounded-2xl border p-4 lg:sticky lg:top-4 lg:h-[calc(100svh-2rem)] lg:gap-0 lg:rounded-3xl lg:p-8'>
          <div className='pointer-events-none absolute inset-x-0 top-0 h-px bg-gradient-to-r from-transparent via-(--carbon-signal)/60 to-transparent' />

          <div className='flex items-center justify-between gap-2 border-b border-white/10 pb-3 lg:pb-4'>
            <span className='text-xs font-medium text-(--carbon-deck-muted)'>
              {t('API Platform')}
            </span>
            <span className='rounded-full border border-white/15 bg-white/8 px-2.5 py-0.5 text-[11px] font-medium text-(--carbon-deck-foreground)'>
              {t('Multi-model API')}
            </span>
          </div>

          <div className='space-y-1.5 lg:my-auto lg:space-y-4'>
            <div className='space-y-1 lg:space-y-2'>
              <div className='truncate font-mono text-xs text-(--carbon-signal)'>
                {window.location.origin}/v1
              </div>
              <div className='text-base leading-snug font-semibold tracking-tight text-(--carbon-deck-foreground) lg:text-2xl'>
                {t('One account for mainstream AI models')}
              </div>
              <p className='hidden max-w-md text-sm leading-relaxed text-(--carbon-deck-muted) lg:block'>
                {t(
                  'Connect popular coding tools and SDKs with one API address, clear pricing, and detailed usage records.'
                )}
              </p>
            </div>

            <div className='hidden grid-cols-1 gap-2.5 pt-2 lg:grid'>
              {[
                {
                  icon: TerminalSquare,
                  tag: t('Compatible Tools'),
                  text: 'Claude Code · Codex CLI · Cursor · Cherry Studio · OpenAI / Anthropic / Gemini SDK',
                },
                {
                  icon: KeyRound,
                  tag: t('Flexible API Keys'),
                  text: t(
                    'Set model scope, spending limits, and expiry for each key'
                  ),
                },
                {
                  icon: ShieldCheck,
                  tag: t('Clear Billing'),
                  text: t(
                    'View token counts, latency, and cost for every request'
                  ),
                },
              ].map((spec) => (
                <div
                  key={spec.tag}
                  className='flex items-start gap-3 rounded-xl border border-white/10 bg-white/[0.04] p-3.5'
                >
                  <span className='mt-0.5 flex size-7 shrink-0 items-center justify-center rounded-md border border-white/10 bg-white/5 text-(--carbon-signal)'>
                    <spec.icon className='size-3.5' />
                  </span>
                  <div className='min-w-0'>
                    <div className='text-xs font-semibold text-(--carbon-deck-foreground)'>
                      {spec.tag}
                    </div>
                    <div className='mt-0.5 text-xs leading-relaxed text-(--carbon-deck-muted)'>
                      {spec.text}
                    </div>
                  </div>
                </div>
              ))}
            </div>
          </div>

          <div className='hidden items-center justify-between gap-2 border-t border-white/10 pt-3 font-mono text-[11px] text-(--carbon-deck-muted) lg:flex'>
            <span>{window.location.host}</span>
            <span className='text-(--carbon-signal)'>HTTPS</span>
          </div>
        </div>
      </div>

      <div className='my-auto min-w-0 lg:px-10 max-lg:[@media(min-height:48rem)]:mt-0'>
        <main className='mx-auto flex w-full max-w-[26rem] min-w-0 flex-col gap-6 pt-6 pb-14 [overflow-wrap:anywhere] sm:pb-22'>
          <section
            aria-label={t('Authentication')}
            className='flex w-full min-w-0 flex-col gap-6'
          >
            {props.title && (
              <div className='space-y-2.5'>
                <h1 className='text-3xl font-semibold tracking-tight text-balance sm:text-4xl'>
                  {props.title}
                </h1>
                {props.description && (
                  <div className='text-muted-foreground [&_a]:text-primary space-y-2 text-sm leading-relaxed [&_a]:font-semibold [&_a]:underline-offset-4 hover:[&_a]:underline'>
                    {props.description}
                  </div>
                )}
              </div>
            )}
            {props.children}
          </section>
          {supportLinks.length > 0 && (
            <nav
              aria-label={t('Resources')}
              className='flex flex-wrap gap-x-5 gap-y-2 border-t pt-4'
            >
              {supportLinks.map((link) => (
                <NavLinkItem
                  key={link.href}
                  link={
                    link.href === '/pricing'
                      ? { ...link, title: 'Explore models' }
                      : link
                  }
                  className='text-muted-foreground text-sm underline-offset-4 hover:underline'
                />
              ))}
            </nav>
          )}
        </main>
      </div>
    </div>
  )
}
