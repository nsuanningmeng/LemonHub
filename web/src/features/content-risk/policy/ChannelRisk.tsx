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
import { ShieldCheck } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import type { Channel } from '@/features/channels/types'

import { useRiskStatus } from '../api'
import { useChannelReview } from './api'
import { Choice, QueryError, Toggle } from './Fields'

function ChannelPolicy(props: {
  value: string
  onChange: (value: string) => void
  disabled?: boolean
  keep?: boolean
}) {
  const { t } = useTranslation()
  const status = useRiskStatus()
  const policies = status.data?.policies ?? []
  const choices: [string, string][] = [['', t('Site default')]]
  if (props.keep) choices.unshift(['@keep', t('Keep unchanged')])
  for (const p of policies) choices.push([p.id, p.name])
  if (!choices.some(([id]) => id === props.value)) {
    choices.push([props.value, props.value])
  }
  return (
    <Choice
      label={t('Review policy')}
      options={choices}
      value={props.value}
      disabled={props.disabled || !policies.length}
      onChange={props.onChange}
    />
  )
}

export function ChannelRiskFields(props: {
  enabled: boolean
  policy: string
  disabled: boolean
  onEnabledChange: (next: boolean) => void
  onPolicyChange: (next: string) => void
}) {
  const { t } = useTranslation()
  const status = useRiskStatus()
  return (
    <div className='space-y-2 rounded-lg border p-3'>
      <Toggle
        label={t('Content review')}
        value={props.enabled}
        onChange={props.onEnabledChange}
        disabled={props.disabled}
      />
      {props.enabled && (
        <>
          <ChannelPolicy
            value={props.policy}
            onChange={props.onPolicyChange}
            disabled={props.disabled}
          />
          {status.data?.enabled === false && (
            <p className='text-muted-foreground text-xs'>
              {t('Site review is off')}
            </p>
          )}
          {status.data?.enabled && !status.data.configured && (
            <p className='text-xs text-amber-600'>
              {t(
                'Review enabled, invalid configuration. Requests pass through.'
              )}
            </p>
          )}
        </>
      )}
      <p className='text-muted-foreground text-xs'>
        {t('Account limits and existing keyword rules stay in effect.')}
      </p>
    </div>
  )
}

export function ChannelRiskStatus(props: { channel: Channel }) {
  const { t } = useTranslation()
  const status = useRiskStatus()
  const channel = props.channel
  if (!channel.content_risk_enabled) {
    return (
      <span className='text-muted-foreground text-xs'>{t('Review off')}</span>
    )
  }
  const id = channel.content_risk_policy || status.data?.default_policy
  const policy = status.data?.policies?.find((p) => p.id === id)
  let mode = t('Review enabled')
  if (status.data) {
    mode = t('Synchronous review')
    if (status.data.mode === 'observe') mode = t('Observe only')
    if (!status.data.configured || (status.data.policies && !policy)) {
      mode = t('Review enabled, invalid configuration. Requests pass through.')
    }
    if (!status.data.enabled) mode = t('Site review is off')
  }
  return (
    <span className='text-muted-foreground line-clamp-2 text-xs wrap-anywhere'>
      {mode} · {policy?.name || id || t('Site default')}
    </span>
  )
}

export function BatchChannelRisk(props: {
  ids: number[]
  onSuccess: () => void
}) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const [state, setState] = useState('keep')
  const [policy, setPolicy] = useState('@keep')
  const save = useChannelReview(undefined, () => {
    setOpen(false)
    props.onSuccess()
  })
  return (
    <>
      <Button
        variant='outline'
        className='size-8'
        size='icon'
        title={t('Content review')}
        aria-label={t('Content review')}
        onClick={() => {
          setOpen(true)
          setState('keep')
          setPolicy('@keep')
          save.reset()
        }}
      >
        <ShieldCheck />
      </Button>
      <Dialog
        open={open}
        onOpenChange={setOpen}
        title={t('Content review')}
        description={t('This change affects {{count}} selected channels.', {
          count: props.ids.length,
        })}
        bodyClassName='space-y-3'
        footer={
          <>
            <Button variant='outline' onClick={() => setOpen(false)}>
              {t('Cancel')}
            </Button>
            <Button
              disabled={
                save.isPending ||
                !props.ids.length ||
                (state === 'keep' && policy === '@keep')
              }
              onClick={() =>
                save.mutate({
                  ids: props.ids,
                  content_risk_enabled:
                    state === 'keep' ? undefined : state === 'on',
                  content_risk_policy: policy === '@keep' ? undefined : policy,
                })
              }
            >
              {t('Confirm changes')}
            </Button>
          </>
        }
      >
        <Choice
          label={t('Content review')}
          value={state}
          onChange={setState}
          options={[
            ['keep', t('Keep unchanged')],
            ['on', t('Enabled')],
            ['off', t('Disabled')],
          ]}
        />
        <ChannelPolicy value={policy} onChange={setPolicy} keep />
        <QueryError error={save.error} />
      </Dialog>
    </>
  )
}
