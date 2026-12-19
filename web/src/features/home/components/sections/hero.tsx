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
import { ArrowRight, Terminal } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { GatewayIllustration } from '@/components/gateway-illustration'
import { buttonVariants } from '@/components/ui/button'
import { getRegistrationOptions } from '@/features/auth/lib/registration-options'
import { useStatus } from '@/hooks/use-status'
import { useTopNavLinks } from '@/hooks/use-top-nav-links'
import { DEFAULT_SYSTEM_NAME, resolveSystemName } from '@/lib/constants'
import { cn } from '@/lib/utils'

import { resolveGatewayUrl } from '../../lib/gateway-url'

export function Hero(props: { isAuthenticated: boolean }) {
  const { t } = useTranslation()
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
  const endpoint = `${resolveGatewayUrl(status?.server_address)}/v1`
  return (
    <section
      aria-labelledby='home-title'
      className='mx-auto grid max-w-7xl items-center gap-3 px-4 pt-10 pb-5 sm:px-6 sm:pt-16 md:grid-cols-2 md:gap-0 md:py-14 lg:px-8 lg:py-12'
    >
      <div className='min-w-0 text-center md:text-start'>
        {badge && (
          <p className='text-primary mb-4 text-base font-semibold wrap-anywhere'>
            {badge}
          </p>
        )}
        <h1
          id='home-title'
          className='text-[clamp(2rem,9vw,4.5rem)] leading-[1.14] font-[780] tracking-[-0.035em] text-balance wrap-anywhere md:text-[clamp(2.25rem,5.3vw,4.5rem)]'
        >
          <span className='block'>
            {status?.home_title_line1?.trim() || t('One API.')}
          </span>{' '}
          <span className='relative isolate inline-block max-w-full'>
            {status?.home_title_line2?.trim() || t('Many AI models.')}
            <svg
              className='absolute -bottom-[.09em] left-0 -z-10 h-[.26em] w-full text-(--citrus) dark:opacity-50'
              aria-hidden='true'
              viewBox='0 0 480 20'
              preserveAspectRatio='none'
            >
              <path
                d='M3 14Q195 -7 463 7Q490 10 472 15Q202 8 11 20Z'
                fill='currentColor'
              />
            </svg>
          </span>
        </h1>
        <p className='text-muted-foreground mx-auto mt-6 max-w-[29rem] text-base leading-relaxed text-pretty md:mx-0 lg:mt-8 lg:text-lg'>
          {t(
            'Compare model prices, connect with one API key, and track usage and costs in one place.'
          )}
        </p>
        <div className='mt-7 flex flex-wrap justify-center gap-3 md:justify-start lg:mt-9'>
          {pricing && (
            <Link
              to={pricing.requiresAuth ? '/sign-in' : '/pricing'}
              search={
                pricing.requiresAuth ? { redirect: '/pricing' } : undefined
              }
              className={cn(
                buttonVariants({ size: 'lg' }),
                'group h-12 gap-2 px-3.5 text-sm font-semibold lg:gap-3 lg:px-5 lg:text-base'
              )}
            >
              {t('Models & pricing')}
              <ArrowRight
                aria-hidden
                className='size-[18px] motion-safe:transition-transform motion-safe:group-hover:translate-x-1'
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
              'h-12 gap-2 px-3.5 text-sm lg:px-5 lg:text-base',
              pricing && 'bg-card'
            )}
          >
            <Terminal aria-hidden className='size-[18px]' />
            {props.isAuthenticated ? t('Console') : t('Start building')}
          </Link>
        </div>
        <div className='text-muted-foreground mt-5 flex min-w-0 items-center justify-center gap-1.5 text-sm md:justify-start'>
          <span className='shrink-0 font-medium'>{t('Base URL')}</span>
          <code
            className='min-w-0 truncate font-mono text-[.8125rem] select-all'
            title={endpoint}
          >
            {endpoint}
          </code>
          <CopyButton
            value={endpoint}
            aria-label={t('Copy API address')}
            className='size-9'
          />
        </div>
      </div>
      <GatewayIllustration className='home-gateway mx-auto block w-full max-w-[26rem] md:max-w-none' />
    </section>
  )
}
