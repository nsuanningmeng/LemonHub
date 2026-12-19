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
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { formatTimestampToDate } from '@/lib/format'

import { runProbe, useCapabilityAction } from '../api'
import { minimumProbeBudget, outsideProbeScope } from '../policy'
import { protocolNames, type Capabilities, type Profile } from '../types'
import { ProtocolReadout } from './ProtocolReadout'

export function ProbeDialog(props: {
  profile: Profile
  data: Capabilities
  close: () => void
}) {
  const { t } = useTranslation()
  const profile = props.profile
  const [reviewedVersion] = useState(profile.config_version)
  const { settings, channel_usage, used_today } = props.data
  const now = Date.now() / 1000
  const next = profile.last_probe_at + settings.cooldown_hours * 3600
  const remaining = Math.max(
    0,
    Math.min(
      settings.daily_tokens - used_today,
      settings.channel_daily_tokens - (channel_usage[profile.channel_id] ?? 0)
    )
  )
  const minimum = minimumProbeBudget(
    profile.probe_target,
    profile.probe_output_limit
  )
  const run = useCapabilityAction(runProbe, t('Probe queued'), props.close)
  // Consecutive activation events can arrive before React Query publishes isPending.
  const submitted = useRef(false)
  let blocked = ''
  if (outsideProbeScope(settings.gemini_only, profile)) {
    blocked = t('This channel is outside the paid probe scope')
  } else if (
    !settings.enabled ||
    !settings.probes_enabled ||
    !settings.daily_tokens ||
    !settings.channel_daily_tokens
  ) {
    blocked = t('Enable paid probes and set both budgets in settings first.')
  } else if (profile.locked) {
    blocked = t('Unlock this profile to run a probe.')
  } else if (profile.state === 'stale') {
    blocked = t('Review and save the changed configuration first.')
  } else if (profile.config_version !== reviewedVersion) {
    blocked = t(
      'This profile changed. Reopen the dialog to review the updated probe cost.'
    )
  } else if (profile.protocol_selection?.status === 'unsupported') {
    blocked = t(
      'A successful response on a compatible protocol is required before probing can resume.'
    )
  } else if (profile.running_until > now) {
    blocked = t('A probe is already running.')
  } else if (profile.last_probe_at && next > now) {
    blocked = t('Next probe available at {{time}}.', {
      time: formatTimestampToDate(next),
    })
  } else if (minimum > remaining) {
    blocked = t('Insufficient budget for this probe.')
  }
  return (
    <ConfirmDialog
      open
      onOpenChange={(open) => {
        if (!open && !run.isPending) props.close()
      }}
      title={t('Run a paid probe?')}
      className='max-h-[calc(100dvh-2rem)] max-w-[calc(100vw-2rem)] overflow-y-auto sm:max-w-md'
      desc={
        <div className='space-y-3'>
          <p className='text-foreground break-all'>
            #{profile.channel_id} · {profile.channel_name} / {profile.model}
            {!profile.protocol_selection && (
              <> / {protocolNames[profile.protocol]}</>
            )}
          </p>
          <ProtocolReadout profile={profile} manual />
          <p>
            {t(
              'A short baseline and a synthetic input test may incur upstream charges. No user conversation is sent.'
            )}
          </p>
          <dl className='grid grid-cols-[1fr_auto] gap-2 rounded-lg border p-3 tabular-nums'>
            <dt>{t('Target input (tokens)')}</dt>
            <dd>{profile.probe_target.toLocaleString()}</dd>
            {profile.probe_output_limit !== undefined && (
              <>
                <dt>{t('Probe output limit per response')}</dt>
                <dd>{profile.probe_output_limit.toLocaleString()}</dd>
              </>
            )}
            <dt>{t('Estimated reservation')}</dt>
            <dd>≥ {minimum.toLocaleString()}</dd>
            <dt>{t('Available tokens today')}</dt>
            <dd>{remaining.toLocaleString()}</dd>
          </dl>
          {profile.probe_output_limit === 256 && (
            <p>
              {t(
                'Some Gemini models reserve up to 256 output tokens per response, including thinking tokens.'
              )}
            </p>
          )}
          {blocked && (
            <p role='alert' className='text-destructive'>
              {blocked}
            </p>
          )}
        </div>
      }
      disabled={!!blocked}
      isLoading={run.isPending}
      confirmText={t('Run probe')}
      handleConfirm={() => {
        if (blocked || submitted.current) return
        submitted.current = true
        run.mutate(
          { id: profile.id, config_version: reviewedVersion },
          {
            onError: () => {
              submitted.current = false
            },
          }
        )
      }}
    />
  )
}
