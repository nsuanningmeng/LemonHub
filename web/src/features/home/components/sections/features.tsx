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
      <div className='bg-secondary text-secondary-foreground flex min-w-0 flex-col justify-between gap-8 rounded-2xl p-6 sm:col-span-2 lg:col-span-1'>
        <h2 className='text-2xl font-bold tracking-tight'>
          {t('Supported Applications')}
        </h2>
        <div className='flex flex-wrap items-center gap-x-6 gap-y-3'>
          <a
            className='flex min-h-10 items-center gap-1.5 font-semibold underline-offset-4 hover:underline'
            href='https://cherry-ai.com'
            target='_blank'
            rel='noopener noreferrer'
          >
            <CherryStudio size={24} aria-hidden />
            Cherry Studio
            <ArrowUpRight aria-hidden className='size-4' />
          </a>
          <a
            className='flex min-h-10 items-center gap-1.5 font-semibold underline-offset-4 hover:underline'
            href='https://ccswitch.io'
            target='_blank'
            rel='noopener noreferrer'
          >
            CC Switch
            <ArrowUpRight aria-hidden className='size-4' />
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
          className='group bg-card hover:border-primary flex min-w-0 flex-col gap-3 rounded-2xl border p-6 transition-colors'
        >
          <div className='text-primary flex items-center justify-between'>
            <Icon aria-hidden className='size-6' />
            <ArrowUpRight
              aria-hidden
              className='size-5 motion-safe:transition-transform motion-safe:group-hover:translate-x-0.5 motion-safe:group-hover:-translate-y-0.5'
            />
          </div>
          <h2 className='mt-4 text-xl font-semibold'>{title}</h2>
          <p className='text-muted-foreground text-sm leading-relaxed'>
            {detail}
          </p>
        </Link>
      ))}
    </section>
  )
}
