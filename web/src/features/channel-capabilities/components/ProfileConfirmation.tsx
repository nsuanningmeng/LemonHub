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
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'

import { automaticProtocolNotice, firstProbeLabel } from '../labels'
import { minimumProbeBudget, resetsBehavior } from '../policy'
import type { Profile, ProfileForm } from '../types'

export function ProfileConfirmation(props: {
  profile?: Profile
  scopeNote: string
  showOutputHint: boolean
  policy: ProfileForm
  close: () => void
  save: () => void
}) {
  const { t } = useTranslation()
  const policy = props.policy
  const paid = (policy.auto_probe || policy.behavior_retest) && !policy.locked
  return (
    <ConfirmDialog
      open
      onOpenChange={(open) => {
        if (!open) props.close()
      }}
      className='max-h-[calc(100dvh-2rem)] overflow-y-auto'
      title={t('Confirm Changes')}
      confirmText={t('Save')}
      desc={
        <div className='space-y-2'>
          {props.profile?.gemini_default && (
            <p>
              {t(
                'Saving this automatic Gemini profile switches it to manual management.'
              )}
            </p>
          )}
          {paid && props.scopeNote && (
            <p className='font-medium'>{props.scopeNote}</p>
          )}
          {props.profile?.state === 'stale' && (
            <p>
              {t(
                'Saving binds this profile to the current route and resets its measurements.'
              )}
            </p>
          )}
          {resetsBehavior(props.profile, policy) && (
            <p>
              {t(
                'Changing passive checks clears the instruction history for this profile.'
              )}
            </p>
          )}
          {(policy.strategy !== 'monitor' || policy.reinforce_at > 0) && (
            <p>
              {t(
                'This policy can change or block normal requests for the selected profile.'
              )}
            </p>
          )}
          {policy.auto_probe && !policy.locked && (
            <>
              <p>
                {t(
                  'Automatic probes may incur upstream charges when paid probes are enabled.'
                )}
              </p>
              <p className='font-medium'>
                {t('First probe trigger')} ·{' '}
                {firstProbeLabel(t, policy.initial_probe_mode)}
              </p>
            </>
          )}
          {policy.behavior_retest && !policy.locked && (
            <p>
              {t(
                'Instruction retests can incur charges even with automatic probes off. They use the same paid probe switch, budgets and cooldown. No user conversation is replayed.'
              )}
            </p>
          )}
          {paid && (!props.profile || props.profile.protocol_selection) && (
            <p>
              {automaticProtocolNotice(t)}{' '}
              {t('Errors never trigger paid retries on another protocol.')}
            </p>
          )}
          {paid && (
            <p className='font-medium'>
              {t(
                'At the full target length, each probe needs a budget of at least {{tokens}} tokens.',
                {
                  tokens: minimumProbeBudget(
                    policy.probe_target,
                    props.profile?.probe_output_limit
                  ).toLocaleString(),
                }
              )}
            </p>
          )}
          {paid && props.showOutputHint && (
            <p>
              {t(
                'Some Gemini models reserve up to 256 output tokens per response, including thinking tokens.'
              )}
            </p>
          )}
        </div>
      }
      handleConfirm={props.save}
    />
  )
}
