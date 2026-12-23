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

export function Features() {
  const { t } = useTranslation()
  return (
    <section className='mx-auto grid max-w-7xl min-w-0 gap-4 px-4 pb-16 sm:grid-cols-2 sm:px-6 lg:grid-cols-[1.2fr_1fr_1fr] lg:px-8 lg:pb-24'>
      <div className='carbon-deck-surface flex min-w-0 flex-col justify-between gap-6 rounded-2xl border p-6 sm:col-span-2 lg:col-span-1'>
        <div className='space-y-1.5'>
          <div className='text-xs font-medium text-(--carbon-deck-muted)'>
            {t('Compatible Clients')}
          </div>
          <h2 className='text-xl font-bold tracking-tight text-(--carbon-deck-foreground) sm:text-2xl'>
            {t('Supported Applications')}
          </h2>
        </div>
        <div className='flex flex-wrap items-center gap-3'>
          <a
            className='inline-flex min-h-9 items-center gap-2 rounded-lg border border-white/15 bg-white/5 px-3 py-1.5 text-sm font-semibold text-(--carbon-deck-foreground) transition-[background-color,border-color,translate,scale] duration-180 ease-[cubic-bezier(0.22,1,0.36,1)] hover:border-white/30 hover:bg-white/14 motion-safe:hover:-translate-y-0.5 motion-safe:active:scale-[0.97]'
            href='https://cherry-ai.com'
            target='_blank'
            rel='noopener noreferrer'
          >
            <CherryStudio size={20} aria-hidden />
            Cherry Studio
            <ArrowUpRight aria-hidden className='size-3.5 opacity-75' />
          </a>
          <a
            className='inline-flex min-h-9 items-center gap-2 rounded-lg border border-white/15 bg-white/5 px-3 py-1.5 text-sm font-semibold text-(--carbon-deck-foreground) transition-[background-color,border-color,translate,scale] duration-180 ease-[cubic-bezier(0.22,1,0.36,1)] hover:border-white/30 hover:bg-white/14 motion-safe:hover:-translate-y-0.5 motion-safe:active:scale-[0.97]'
            href='https://ccswitch.io'
            target='_blank'
            rel='noopener noreferrer'
          >
            CC Switch
            <ArrowUpRight aria-hidden className='size-3.5 opacity-75' />
          </a>
        </div>
      </div>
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
          className='group carbon-plate carbon-plate-interactive flex min-w-0 flex-col justify-between gap-4 p-6 motion-safe:active:scale-[0.99]'
        >
          <div className='flex items-center justify-between'>
            <span className='bg-primary/10 text-primary group-hover:bg-primary group-hover:text-primary-foreground flex size-9 items-center justify-center rounded-lg transition-colors duration-200'>
              <Icon aria-hidden className='size-4' />
            </span>
            <ArrowUpRight
              aria-hidden
              className='text-muted-foreground group-hover:text-primary size-4 motion-safe:transition-[transform,color] motion-safe:duration-200 motion-safe:group-hover:translate-x-0.5 motion-safe:group-hover:-translate-y-0.5'
            />
          </div>
          <div className='space-y-1.5'>
            <h2 className='text-lg font-semibold'>{title}</h2>
            <p className='text-muted-foreground text-sm leading-relaxed'>
              {detail}
            </p>
          </div>
        </Link>
      ))}
    </section>
  )
}
