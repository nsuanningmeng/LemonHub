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
import { zodResolver } from '@hookform/resolvers/zod'
import { useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import {
  Form,
  FormControl,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { NativeSelect } from '@/components/ui/native-select'
import { Textarea } from '@/components/ui/textarea'

import { saveProfile, useCapabilityAction } from '../api'
import { strategyLabels } from '../labels'
import { outsideProbeScope, resetsBehavior } from '../policy'
import {
  newProfile,
  profileSchema,
  protocolNames,
  type Profile,
  type ProfileForm,
} from '../types'
import { BehaviorFields } from './BehaviorFields'
import { NumberField } from './Fields'
import { ProbeFields } from './ProbeFields'
import { ProfileConfirmation } from './ProfileConfirmation'
import { ProfileTarget } from './ProfileTarget'

export function ProfileEditor(props: {
  profile?: Profile
  geminiOnly?: boolean
  close: () => void
}) {
  const { t } = useTranslation()
  const profile = props.profile
  let scopeNote = ''
  if (profile && outsideProbeScope(props.geminiOnly, profile)) {
    scopeNote = props.geminiOnly
      ? t(
          'This channel cannot run paid probes under the current Gemini-only setting. Saved probe options may take effect if the scope changes.'
        )
      : t('This channel is outside the paid probe scope')
  } else if (props.geminiOnly) {
    scopeNote = t('Gemini channels only')
  }
  const form = useForm<ProfileForm>({
    resolver: zodResolver(profileSchema),
    defaultValues: profile
      ? {
          ...newProfile,
          ...profile,
          behavior_mode: profile.behavior_mode || 'auto',
          initial_probe_mode: profile.initial_probe_mode || 'on_demand',
        }
      : newProfile,
  })
  const [confirmation, setConfirmation] = useState<ProfileForm>()
  const save = useCapabilityAction(
    saveProfile,
    t('Capability profile saved'),
    props.close
  )
  const strategy = form.watch('strategy')
  const reinforce = form.watch('reinforce_at') > 0
  const [limit, reserve, target] = form.watch([
    'context_limit',
    'reserve_tokens',
    'probe_target',
  ])
  const learnedWindow =
    strategy === 'auto' ? profile?.reliable_tokens : profile?.verified_tokens
  const noInputRoom = limit === 0 && reserve >= (learnedWindow || target)
  const stale = profile?.state === 'stale'
  const description = profile
    ? `#${profile.channel_id} · ${profile.channel_name} / ${profile.model} / ${protocolNames[profile.protocol]}`
    : t('Choose the channel, model and protocol used by incoming requests.')

  function submit(body: ProfileForm) {
    if (
      stale ||
      profile?.gemini_default ||
      body.strategy !== 'monitor' ||
      body.reinforce_at > 0 ||
      resetsBehavior(profile, body) ||
      ((body.auto_probe || body.behavior_retest) && !body.locked)
    ) {
      setConfirmation(body)
      return
    }
    save.mutate({ id: profile?.id, body })
  }
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !save.isPending) props.close()
      }}
      title={
        profile ? t('Edit capability profile') : t('Add capability profile')
      }
      description={description}
      descriptionClassName='break-all'
      footer={
        <>
          <Button
            variant='outline'
            onClick={props.close}
            disabled={save.isPending}
          >
            {t('Cancel')}
          </Button>
          <Button
            type='submit'
            form='capability-profile'
            disabled={save.isPending}
          >
            {t('Save')}
          </Button>
        </>
      }
    >
      <Form {...form}>
        <form
          id='capability-profile'
          noValidate
          className='space-y-5'
          onSubmit={form.handleSubmit(submit)}
        >
          {!profile && <ProfileTarget />}
          {stale && (
            <p className='text-destructive'>
              {t(
                'Saving binds this profile to the current route and resets its measurements.'
              )}
            </p>
          )}
          <BehaviorFields />
          <fieldset className='space-y-4 rounded-xl border p-4'>
            <legend className='px-1 text-sm font-medium'>
              {t('Request protection')}
            </legend>
            <FormField
              control={form.control}
              name='strategy'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>
                    {t('When the context limit is exceeded')}
                  </FormLabel>
                  <FormControl>
                    <NativeSelect className='w-full' {...field}>
                      {Object.entries(strategyLabels(t)).map(([key, label]) => (
                        <option key={key} value={key}>
                          {label}
                        </option>
                      ))}
                    </NativeSelect>
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />
            {strategy === 'auto' && (
              <p className='text-muted-foreground text-xs'>
                {t(
                  'After repeated context loss or above a manual limit, try another channel in the same group, then trim older plain-text turns if safe. Otherwise reject the request.'
                )}
              </p>
            )}
            {strategy === 'reroute' && (
              <p className='text-muted-foreground text-xs'>
                {t(
                  'Rerouting requires a compatible channel in the same group with a known limit. Oversized requests are rejected if no eligible channel is available.'
                )}
              </p>
            )}
            {strategy === 'trim' && (
              <p className='text-destructive text-xs'>
                {t(
                  'Trimming can discard conversation history. Requests that cannot be trimmed safely are rejected.'
                )}
              </p>
            )}
            <div className='grid gap-4 sm:grid-cols-2'>
              <NumberField
                control={form.control}
                name='context_limit'
                max={2000000}
                label={t('Context limit (tokens)')}
                description={
                  strategy === 'auto'
                    ? t(
                        'Zero uses the reliable length only after repeated failures at longer inputs.'
                      )
                    : t('Zero uses the verified length when available.')
                }
              />
              <NumberField
                control={form.control}
                name='reserve_tokens'
                max={2000000}
                label={t('Output reserve (tokens)')}
                description={t(
                  'Larger requested output limits take precedence.'
                )}
              />
            </div>
            {noInputRoom && (
              <p role='alert' className='text-destructive text-xs'>
                {t(
                  'The output reserve may leave no room for input. Reduce it or set a larger context limit before enforcing this policy.'
                )}
              </p>
            )}
            <NumberField
              control={form.control}
              name='reinforce_at'
              max={2000000}
              label={t('Reminder threshold (tokens)')}
              description={
                strategy === 'auto'
                  ? t(
                      'Zero disables manual reminders. With passive checks on, automatic protection may still repeat a simple JSON or language instruction.'
                    )
                  : t(
                      'Zero disables reminders. This setting also applies when monitoring only.'
                    )
              }
            />
            {(reinforce || !!profile?.reminder) && (
              <FormField
                control={form.control}
                name='reminder'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Instruction reminder')}</FormLabel>
                    <FormControl>
                      <Textarea
                        {...field}
                        maxLength={1024}
                        placeholder={t(
                          'Use a short reminder without sensitive information.'
                        )}
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
            )}
          </fieldset>
          <ProbeFields scopeNote={scopeNote} />
        </form>
      </Form>
      {confirmation && (
        <ProfileConfirmation
          profile={profile}
          scopeNote={scopeNote}
          showOutputHint={
            profile
              ? profile.probe_output_limit === 256
              : props.geminiOnly !== undefined
          }
          policy={confirmation}
          close={() => setConfirmation(undefined)}
          save={() => {
            setConfirmation(undefined)
            save.mutate({ id: profile?.id, body: confirmation })
          }}
        />
      )}
    </Dialog>
  )
}
