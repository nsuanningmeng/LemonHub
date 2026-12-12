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
import Claude from '@lobehub/icons/es/Claude/components/Mono'
import DeepSeek from '@lobehub/icons/es/DeepSeek/components/Mono'
import Gemini from '@lobehub/icons/es/Gemini/components/Mono'
import Grok from '@lobehub/icons/es/Grok/components/Mono'
import Meta from '@lobehub/icons/es/Meta/components/Mono'
import Mistral from '@lobehub/icons/es/Mistral/components/Mono'
import OpenAI from '@lobehub/icons/es/OpenAI/components/Mono'
import Qwen from '@lobehub/icons/es/Qwen/components/Mono'
import { Link } from '@tanstack/react-router'
import { Pause, Play } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { useTopNavLinks } from '@/hooks/use-top-nav-links'

const providers = [
  { icon: OpenAI, name: 'OpenAI', vendor: 'OpenAI' },
  { icon: Claude, name: 'Claude', vendor: 'Anthropic' },
  { icon: Gemini, name: 'Gemini', vendor: 'Google' },
  { icon: DeepSeek, name: 'DeepSeek', vendor: 'DeepSeek' },
  { icon: Qwen, name: 'Qwen', vendor: 'Alibaba' },
  { icon: Mistral, name: 'Mistral AI', vendor: 'Mistral' },
  { icon: Meta, name: 'Meta', vendor: 'Meta' },
  { icon: Grok, name: 'Grok', vendor: 'xAI' },
]

export function ProviderStrip(props: {
  paused: boolean
  stationary: boolean
  onToggle: () => void
}) {
  const { t } = useTranslation()
  const pricing = useTopNavLinks().find((link) => link.href === '/pricing')
  const Control = props.paused ? Play : Pause
  const label = props.paused ? t('Resume animation') : t('Pause animation')
  return (
    <div className='border-border bg-card flex justify-center border-y'>
      <div className='mx-auto flex w-full max-w-7xl items-center gap-3 px-4 py-6 sm:px-6 lg:px-8 lg:py-8'>
        <div className='provider-strip min-w-0 flex-1 overflow-hidden'>
          <div className='provider-track flex w-max'>
            {(props.stationary ? [0] : [0, 1]).map((index) => (
              <ul
                key={index}
                aria-hidden={index === 1}
                className='flex shrink-0 items-center'
              >
                {providers.map(({ icon: Icon, name, vendor }) => {
                  const label = (
                    <>
                      <Icon aria-hidden size={28} />
                      {name}
                    </>
                  )
                  return (
                    <li
                      key={name}
                      className='text-foreground/75 px-6 text-lg font-semibold tracking-tight sm:px-9 sm:text-xl'
                    >
                      {pricing ? (
                        <Link
                          className='hover:text-primary flex min-h-10 items-center gap-2 rounded-sm focus-visible:outline-2'
                          to={pricing.requiresAuth ? '/sign-in' : '/pricing'}
                          search={
                            pricing.requiresAuth
                              ? {
                                  redirect: `/pricing?vendor=${encodeURIComponent(vendor)}`,
                                }
                              : { vendor }
                          }
                          aria-label={t('Browse {{provider}} models', {
                            provider: name,
                          })}
                          tabIndex={index === 1 ? -1 : undefined}
                          onMouseDown={
                            index === 1
                              ? (event) => event.preventDefault()
                              : undefined
                          }
                          preload={false}
                        >
                          {label}
                        </Link>
                      ) : (
                        <span className='flex min-h-10 items-center gap-2'>
                          {label}
                        </span>
                      )}
                    </li>
                  )
                })}
              </ul>
            ))}
          </div>
        </div>
        {!props.stationary && (
          <Button
            className='text-muted-foreground size-9 rounded-full motion-reduce:hidden'
            variant='outline'
            size='icon'
            onClick={props.onToggle}
            aria-label={label}
            title={label}
          >
            <Control aria-hidden strokeWidth={2.5} className='size-3.5' />
          </Button>
        )}
      </div>
    </div>
  )
}
