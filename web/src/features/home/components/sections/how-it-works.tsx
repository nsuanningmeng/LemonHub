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
    'text-primary mt-7 inline-flex min-h-10 items-center gap-2 font-semibold underline-offset-4 hover:underline'
  const steps = [
    t('Choose a model and check its price.'),
    t('Create an API key in the console.'),
    t('Set LEMONHUB_API_KEY and replace your-model with the model ID.'),
  ]
  return (
    <section
      aria-labelledby='workflow-title'
      className='mx-auto grid max-w-7xl items-center gap-9 px-4 py-14 sm:px-6 md:grid-cols-[.9fr_1.1fr] lg:gap-16 lg:px-8 lg:py-24'
    >
      <div className='min-w-0'>
        <h2
          id='workflow-title'
          className='text-3xl leading-tight font-bold tracking-tight text-balance sm:text-4xl lg:text-[2.75rem]'
        >
          {t('Your first API request')}
        </h2>
        <ol className='mt-8 space-y-5'>
          {steps.map((step, index) => (
            <li
              key={step}
              className='text-muted-foreground flex items-start gap-3 leading-7'
            >
              <span className='bg-secondary text-secondary-foreground grid size-7 shrink-0 place-content-center rounded-full text-sm font-semibold tabular-nums'>
                {index + 1}
              </span>
              {step}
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
