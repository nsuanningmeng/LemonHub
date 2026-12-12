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
import { Check } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { cn } from '@/lib/utils'

import { SETUP_STEPS } from '../steps'

export function SetupProgress(props: { currentStep: number }) {
  const { t } = useTranslation()

  return (
    <div className='bg-muted/70 min-w-0 rounded-t-2xl p-5 sm:p-8 md:rounded-s-2xl md:rounded-tr-none lg:p-10'>
      <h1 className='text-lg font-semibold tracking-tight md:text-2xl'>
        {t('System setup wizard')}
      </h1>
      <ol
        aria-label={t('System setup wizard')}
        className='mt-4 flex justify-between gap-2 md:mt-9 md:flex-col md:gap-6'
      >
        {SETUP_STEPS.map((step, index) => {
          const active = props.currentStep === index
          const completed = props.currentStep > index
          return (
            <li
              key={step.titleKey}
              aria-current={active ? 'step' : undefined}
              className={cn(
                'flex min-w-0 items-center gap-3 text-sm',
                active
                  ? 'text-foreground font-semibold'
                  : 'text-muted-foreground'
              )}
            >
              <span
                aria-hidden='true'
                className={cn(
                  'grid size-8 shrink-0 place-items-center rounded-full text-sm font-semibold tabular-nums motion-safe:transition-colors',
                  active && 'bg-(--citrus) text-(--citrus-ink)',
                  completed && 'bg-primary text-primary-foreground',
                  !active && !completed && 'border-input bg-card border'
                )}
              >
                {completed ? <Check className='size-4' /> : index + 1}
              </span>
              <span className='sr-only md:not-sr-only'>{t(step.titleKey)}</span>
            </li>
          )
        })}
      </ol>
    </div>
  )
}
