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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'

import { AccountUsage } from './AccountUsage'
import { Block, Choice, NumberField, TextField } from './Fields'
import { useAdmissionModes } from './lib/use-admission-modes'
import type { Config, Limits } from './types'

function LimitFields(props: {
  limits: Limits
  change: (limits: Limits) => void
}) {
  const { t } = useTranslation()
  const limits = props.limits
  const modes = useAdmissionModes()
  const edit = (patch: Partial<Limits>) => props.change({ ...limits, ...patch })
  return (
    <div className='space-y-3'>
      <Choice
        label={t('Admission backend')}
        value={limits.mode}
        options={Object.entries(modes)}
        onChange={(mode) => edit({ mode })}
      />
      <div className='grid grid-cols-2 gap-3 lg:grid-cols-4'>
        <NumberField
          label={t('Business in flight')}
          value={limits.business}
          onChange={(business) => edit({ business })}
        />
        <NumberField
          label={t('Review in flight')}
          value={limits.review}
          onChange={(review) => edit({ review })}
        />
        <NumberField
          label={t('Requests per second')}
          value={limits.rate}
          onChange={(rate) => edit({ rate })}
        />
        <NumberField
          label={t('Burst capacity')}
          value={limits.burst}
          onChange={(burst) => edit({ burst })}
        />
      </div>
    </div>
  )
}

function LimitOverrides(props: {
  type: 'users' | 'groups'
  cfg: Config
  edit: (patch: Partial<Config>) => void
}) {
  const { t } = useTranslation()
  const [input, setInput] = useState('')
  const id = input.trim()
  const values = props.cfg[props.type]
  const update = (key: string, limits?: Limits) => {
    const next = { ...values }
    if (limits) next[key] = limits
    else delete next[key]
    props.edit({ [props.type]: next })
  }
  const isUser = props.type === 'users'
  return (
    <Block title={isUser ? t('User overrides') : t('Group overrides')}>
      <div className='flex items-end gap-2'>
        <TextField
          label={isUser ? 'UID' : t('Group')}
          value={input}
          onChange={setInput}
        />
        <Button
          disabled={!id || id in values || (isUser && !/^[1-9]\d*$/.test(id))}
          onClick={() => {
            update(id, props.cfg.limits)
            setInput('')
          }}
        >
          {t('Add')}
        </Button>
      </div>
      {Object.entries(values).map(([key, value]) => (
        <div className='space-y-2 border-t pt-3' key={key}>
          <div className='flex items-center justify-between text-sm'>
            {isUser ? 'UID' : t('Group')} · {key}
            <Button size='sm' variant='outline' onClick={() => update(key)}>
              {t('Remove')}
            </Button>
          </div>
          <LimitFields
            limits={value}
            change={(limits) => update(key, limits)}
          />
        </div>
      ))}
    </Block>
  )
}

export function Admission(props: {
  cfg: Config
  edit: (patch: Partial<Config>) => void
  siteId: number
}) {
  const { t } = useTranslation()
  const cfg = props.cfg
  const [peak, setPeak] = useState(0)
  const [seconds, setSeconds] = useState(1)
  return (
    <div className='space-y-4'>
      <Block
        title={t('Account limits')}
        description={t(
          'User overrides take precedence over group and site defaults. Calibrate against measured peaks before enabling limits.'
        )}
      >
        <LimitFields
          limits={cfg.limits}
          change={(limits) => props.edit({ limits })}
        />
        <div className='grid gap-3 sm:grid-cols-2'>
          <NumberField
            label={t('Estimated peak requests per second')}
            value={peak}
            min={0}
            onChange={setPeak}
          />
          <NumberField
            label={t('Peak duration (seconds)')}
            value={seconds}
            onChange={setSeconds}
          />
        </div>
        {peak > 0 && seconds > 0 && (
          <p className='text-muted-foreground text-xs'>
            {t(
              'Estimated rate 429 floor for a full bucket, excluding concurrency and overrides'
            )}{' '}
            ·{' '}
            {cfg.limits.mode === 'disabled'
              ? 0
              : Math.max(
                  0,
                  100 *
                    (1 -
                      (cfg.limits.burst + cfg.limits.rate * seconds) /
                        (peak * seconds))
                ).toFixed(2)}
            %
          </p>
        )}
      </Block>
      <AccountUsage
        siteId={props.siteId}
        onOverride={(id) =>
          props.edit({
            users: { ...cfg.users, [id]: cfg.users[id] ?? cfg.limits },
          })
        }
      />
      <LimitOverrides type='users' {...props} />
      <LimitOverrides type='groups' {...props} />
    </div>
  )
}
