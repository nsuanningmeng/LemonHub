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

import { Block, NumberField, TextField, Toggle } from './Fields'
import {
  emptyTemplate,
  templatePreview,
  templateSchema,
} from './lib/validation'
import type { Config, Template } from './types'

export function ErrorTemplate(props: {
  value: Template
  onChange: (value: Template) => void
  fallback?: Template
  category?: string
  appealUrl: string
}) {
  const { t } = useTranslation()
  const error = props.value
  const fallback = props.fallback
  const edit = (patch: Partial<Template>) =>
    props.onChange({ ...error, ...patch })
  return (
    <div className='space-y-3'>
      {fallback && (
        <Toggle
          label={t('Override error response')}
          value={error.status !== 0}
          onChange={(checked) =>
            props.onChange(checked ? fallback : emptyTemplate())
          }
        />
      )}
      {(!fallback || error.status !== 0) && (
        <>
          <div className='grid gap-3 sm:grid-cols-3'>
            <NumberField
              label={t('HTTP status')}
              min={400}
              max={599}
              value={error.status}
              onChange={(status) => edit({ status })}
            />
            <TextField
              label={t('Error code')}
              value={error.code}
              onChange={(code) => edit({ code })}
            />
            <TextField
              label={t('Error type')}
              value={error.type}
              onChange={(type) => edit({ type })}
            />
          </div>
          <TextField
            multiline
            label={t('Error message')}
            value={error.message}
            onChange={(message) => edit({ message })}
          />
          <p className='text-muted-foreground font-mono text-xs'>
            {'{request_id}  {category}  {appeal_url}'}
          </p>
          {templateSchema.safeParse(error).success ? (
            <p className='bg-muted/50 rounded-lg p-3 text-xs wrap-anywhere'>
              {error.status} · {error.code} ·{' '}
              {templatePreview(
                error,
                props.category || t('Category'),
                props.appealUrl
              )}
            </p>
          ) : (
            <p role='alert' className='text-destructive text-xs'>
              {t('Check the response status, code, type and placeholders.')}
            </p>
          )}
        </>
      )}
    </div>
  )
}

export function ErrorTemplates(props: {
  cfg: Config
  edit: (patch: Partial<Config>) => void
}) {
  const { t } = useTranslation()
  const cfg = props.cfg
  const [channelId, setChannelId] = useState('')
  const update = (id: string, template?: Template) => {
    const next = { ...cfg.channel_errors }
    if (template) next[id] = template
    else delete next[id]
    props.edit({ channel_errors: next })
  }
  return (
    <div className='space-y-4'>
      <Block
        title={t('Default block response')}
        description={t(
          'Priority order is channel, direction, policy and then site.'
        )}
      >
        <TextField
          label={t('Appeal URL')}
          value={cfg.appeal_url}
          onChange={(appeal_url) => props.edit({ appeal_url })}
        />
        <ErrorTemplate
          value={cfg.error}
          onChange={(error) => props.edit({ error })}
          appealUrl={cfg.appeal_url}
        />
      </Block>
      <Block title={t('Channel overrides')}>
        <div className='flex items-end gap-2'>
          <TextField
            label={t('Channel ID')}
            value={channelId}
            onChange={setChannelId}
          />
          <Button
            disabled={
              !/^[1-9]\d*$/.test(channelId) || !!cfg.channel_errors[channelId]
            }
            onClick={() => {
              update(channelId, cfg.error)
              setChannelId('')
            }}
          >
            {t('Add')}
          </Button>
        </div>
        {Object.entries(cfg.channel_errors).map(([id, value]) => (
          <div className='space-y-2 border-t pt-3' key={id}>
            <div className='flex items-center justify-between text-sm'>
              {t('Channel')} #{id}
              <Button size='sm' variant='outline' onClick={() => update(id)}>
                {t('Remove')}
              </Button>
            </div>
            <ErrorTemplate
              value={value}
              onChange={(next) => update(id, next)}
              appealUrl={cfg.appeal_url}
            />
          </div>
        ))}
      </Block>
    </div>
  )
}
