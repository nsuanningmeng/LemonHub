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
import CherryStudio from '@lobehub/icons/es/CherryStudio/components/Color'
import { Link } from '@tanstack/react-router'
import { ArrowUpRight, ChartNoAxesCombined, KeyRound } from 'lucide-react'
import { useTranslation } from 'react-i18next'

const WIRE_PROTOCOLS = [
  '/v1/chat/completions',
  '/v1/responses',
  '/v1/messages',
  '/v1beta/models',
] as const

export function Features() {
  const { t } = useTranslation()
  return (
    <section className='mx-auto grid max-w-7xl min-w-0 gap-6 px-4 pb-12 sm:px-6 lg:grid-cols-[minmax(0,1.05fr)_minmax(0,1.35fr)] lg:px-8 lg:pb-16'>
      <div className='carbon-deck-surface flex min-w-0 flex-col justify-between gap-6 rounded-lg border p-6'>
        <div className='space-y-3'>
          <div className='space-y-1'>
            <div className='font-mono text-[11px] font-medium tracking-wider text-(--carbon-deck-muted) uppercase'>
              {t('Compatible Clients')}
            </div>
            <h2 className='text-xl font-bold tracking-tight text-(--carbon-deck-foreground) sm:text-2xl'>
              {t('Supported Applications')}
            </h2>
          </div>
          <div className='flex flex-wrap gap-1.5'>
            {WIRE_PROTOCOLS.map((routePath) => (
              <span
                key={routePath}
                className='carbon-mono rounded-sm border border-white/12 bg-white/[0.04] px-2 py-0.5 text-[11px] text-(--carbon-deck-muted)'
              >
                {routePath}
              </span>
            ))}
          </div>
        </div>
        <div className='flex flex-wrap items-center gap-3'>
          <a
            className='inline-flex min-h-9 items-center gap-2 rounded-md border border-white/15 bg-white/5 px-3 py-1.5 text-sm font-medium text-(--carbon-deck-foreground) transition-[background-color,border-color,translate,scale] duration-180 ease-[cubic-bezier(0.22,1,0.36,1)] hover:border-white/30 hover:bg-white/14 motion-safe:hover:-translate-y-0.5 motion-safe:active:scale-[0.97]'
            href='https://cherry-ai.com'
            target='_blank'
            rel='noopener noreferrer'
          >
            <CherryStudio size={16} aria-hidden />
            Cherry Studio
            <ArrowUpRight aria-hidden className='size-3.5 opacity-75' />
          </a>
          <a
            className='inline-flex min-h-9 items-center gap-2 rounded-md border border-white/15 bg-white/5 px-3 py-1.5 text-sm font-medium text-(--carbon-deck-foreground) transition-[background-color,border-color,translate,scale] duration-180 ease-[cubic-bezier(0.22,1,0.36,1)] hover:border-white/30 hover:bg-white/14 motion-safe:hover:-translate-y-0.5 motion-safe:active:scale-[0.97]'
            href='https://ccswitch.io'
            target='_blank'
            rel='noopener noreferrer'
          >
            CC Switch
            <ArrowUpRight aria-hidden className='size-3.5 opacity-75' />
          </a>
        </div>
      </div>

      <div className='carbon-plate grid min-w-0 grid-cols-1 divide-y overflow-hidden sm:grid-cols-2 sm:divide-x sm:divide-y-0'>
        {[
          {
            to: '/keys',
            icon: KeyRound,
            title: t('API Keys'),
            detail: t('Control model access and spending limits for each key.'),
          },
          {
            to: '/usage-logs',
            icon: ChartNoAxesCombined,
            title: t('Usage Logs'),
            detail: t(
              'Track usage, costs and performance with real-time analytics'
            ),
          },
        ].map(({ to, icon: Icon, title, detail }) => (
          <Link
            key={to}
            to={to}
            className='group hover:bg-muted/35 flex min-w-0 flex-col justify-between gap-6 p-6 transition-colors duration-180'
          >
            <div className='flex items-center justify-between'>
              <Icon
                aria-hidden
                className='text-muted-foreground group-hover:text-primary size-5 transition-colors duration-180'
              />
              <ArrowUpRight
                aria-hidden
                className='text-muted-foreground group-hover:text-primary size-4 motion-safe:transition-[transform,color] motion-safe:duration-200 motion-safe:group-hover:translate-x-0.5 motion-safe:group-hover:-translate-y-0.5'
              />
            </div>
            <div className='space-y-2'>
              <h2 className='text-lg font-semibold tracking-tight'>{title}</h2>
              <p className='text-muted-foreground text-sm leading-relaxed'>
                {detail}
              </p>
            </div>
          </Link>
        ))}
      </div>
    </section>
  )
}
