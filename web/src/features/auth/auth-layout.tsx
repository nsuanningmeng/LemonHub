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
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { GatewayIllustration } from '@/components/gateway-illustration'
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
    <div className='bg-card flex min-h-svh min-w-0 flex-col px-2 min-[340px]:px-5 sm:px-8 lg:grid lg:grid-cols-2 lg:grid-rows-[auto_1fr] lg:px-0'>
      <header className='flex min-h-18 min-w-0 items-center justify-between gap-3 sm:min-h-22 lg:px-10'>
        <Link
          to='/'
          aria-label={t('Go to home')}
          title={systemName}
          className='focus-visible:ring-ring flex max-w-full min-w-0 items-center gap-2 rounded-md transition-opacity hover:opacity-80 focus-visible:ring-2'
        >
          {loading ? (
            <Skeleton className='h-8 w-32 max-w-full' />
          ) : (
            <>
              <img
                src={logo}
                alt={t('Logo')}
                className='size-9 shrink-0 object-contain'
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
        <div className='lg:dark:bg-muted flex h-[min(20svh,15rem)] items-center justify-center lg:sticky lg:top-4 lg:h-[calc(100svh-2rem)] lg:rounded-3xl lg:bg-[color-mix(in_oklab,var(--citrus)_15%,var(--background))] lg:p-6'>
          <GatewayIllustration className='max-h-full w-full max-w-2xl' />
        </div>
      </div>

      <div className='my-auto min-w-0 lg:px-10 max-lg:[@media(min-height:48rem)]:mt-0'>
        <main className='mx-auto flex w-full max-w-[25rem] min-w-0 flex-col gap-7 pt-6 pb-14 [overflow-wrap:anywhere] sm:pb-22'>
          <section
            aria-label={t('Authentication')}
            className='flex w-full min-w-0 flex-col gap-7'
          >
            {props.title && (
              <div className='space-y-3'>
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
