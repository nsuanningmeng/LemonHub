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
import { BookOpen } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { useStatus } from '@/hooks/use-status'
import { useTopNavLinks } from '@/hooks/use-top-nav-links'
import { isHttpUrl } from '@/lib/content-format'

import { resolveGatewayUrl } from '../../lib/gateway-url'
import { HeroTerminalDemo } from '../hero-terminal-demo'

export function HowItWorks() {
  const { t } = useTranslation()
  const { status } = useStatus()
  const docs = useTopNavLinks()
    .find((link) => link.title === t('Docs'))
    ?.href.trim()
  const docsLabel = (
    <>
      <BookOpen aria-hidden className='size-4' />
      {t('Docs')}
    </>
  )
  const docsClass =
    'text-primary mt-6 inline-flex min-h-10 items-center gap-2 text-sm font-semibold underline-offset-4 hover:underline'
  const steps = [
    t('Choose a model and check its price.'),
    t('Create an API key in the console.'),
    t('Set LEMONHUB_API_KEY and replace your-model with the model ID.'),
  ]
  return (
    <section
      aria-labelledby='workflow-title'
      className='mx-auto grid max-w-7xl items-center gap-8 px-4 py-12 sm:px-6 md:grid-cols-[.9fr_1.1fr] lg:gap-14 lg:px-8 lg:py-20'
    >
      <div className='min-w-0'>
        <div className='carbon-kicker mb-2'>{t('Quick start')}</div>
        <h2
          id='workflow-title'
          className='text-2xl leading-tight font-bold tracking-tight text-balance sm:text-3xl lg:text-4xl'
        >
          {t('Your first API request')}
        </h2>
        <ol className='mt-6 space-y-3'>
          {steps.map((step, index) => (
            <li
              key={step}
              className='carbon-plate flex items-start gap-3 p-3.5 text-sm leading-relaxed'
            >
              <span className='bg-primary/10 text-primary carbon-mono grid size-6 shrink-0 place-content-center rounded-md text-xs font-semibold tabular-nums'>
                {index + 1}
              </span>
              <span className='text-foreground/90'>{step}</span>
            </li>
          ))}
        </ol>
        {docs && isHttpUrl(docs) && (
          <a
            className={docsClass}
            href={docs}
            target='_blank'
            rel='noopener noreferrer'
          >
            {docsLabel}
          </a>
        )}
        {docs?.startsWith('/') && !docs.startsWith('//') && (
          <Link className={docsClass} to={docs}>
            {docsLabel}
          </Link>
        )}
      </div>
      <HeroTerminalDemo serverUrl={resolveGatewayUrl(status?.server_address)} />
    </section>
  )
}
