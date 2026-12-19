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

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Form } from '@/components/ui/form'

import { saveSettings, useCapabilityAction } from '../api'
import { geminiDefaultsNotice, probeScopeLabel } from '../labels'
import { settingsSchema, type Settings } from '../types'
import { NumberField, ToggleField } from './Fields'

export function SettingsDialog(props: {
  settings: Settings
  close: () => void
}) {
  const { t } = useTranslation()
  const [confirmation, setConfirmation] = useState<Settings>()
  const form = useForm<Settings>({
    resolver: zodResolver(settingsSchema),
    defaultValues: props.settings,
  })
  const save = useCapabilityAction(
    saveSettings,
    t('Settings updated successfully'),
    props.close
  )

  function submit(settings: Settings) {
    if (
      settings.enabled &&
      settings.probes_enabled &&
      settings.daily_tokens > 0 &&
      settings.channel_daily_tokens > 0
    ) {
      setConfirmation(settings)
      return
    }
    save.mutate(settings)
  }

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !save.isPending) props.close()
      }}
      title={t('Monitoring and budgets')}
      description={t(
        'Settings apply to all registered profiles. Passive monitoring makes no additional requests.'
      )}
      contentClassName='sm:max-w-xl'
      footer={
        <>
          <Button
            variant='outline'
            disabled={save.isPending}
            onClick={props.close}
          >
            {t('Cancel')}
          </Button>
          <Button
            type='submit'
            form='capability-settings'
            disabled={save.isPending}
          >
            {t('Save Settings')}
          </Button>
        </>
      }
    >
      <Form {...form}>
        <form
          id='capability-settings'
          noValidate
          onSubmit={form.handleSubmit(submit)}
          className='space-y-5'
        >
          <ToggleField
            control={form.control}
            name='enabled'
            label={t('Monitoring and protection')}
            description={t(
              'Turning this off pauses context monitoring, protection and all paid probes. Adaptive tool calling still learns from live traffic on enabled channels.'
            )}
          />
          {props.settings.gemini_defaults !== undefined && (
            <ToggleField
              control={form.control}
              name='gemini_defaults'
              label={t('Automatically create Gemini profiles')}
              description={t(
                'New Gemini profiles use automatic protection. Successful channel checks can trigger staged probes up to 11,264 tokens. Turning this off stops new profiles only.'
              )}
            />
          )}
          <div className='space-y-4 rounded-xl border p-4'>
            <ToggleField
              control={form.control}
              name='probes_enabled'
              label={t('Allow paid probes')}
              description={t(
                'Applies to both manual and automatic probes. Upstream providers may charge for synthetic requests.'
              )}
            />
            {props.settings.gemini_only !== undefined && (
              <ToggleField
                control={form.control}
                name='gemini_only'
                label={t('Limit paid probes to Gemini channels')}
                description={t(
                  'Channel type determines eligibility for manual probes, automatic probes and retests across all protocols and model aliases.'
                )}
              />
            )}
            <div className='grid gap-4 sm:grid-cols-2'>
              <NumberField
                control={form.control}
                name='daily_tokens'
                label={t('Daily token budget')}
                max={100000000}
              />
              <NumberField
                control={form.control}
                name='channel_daily_tokens'
                label={t('Daily tokens per channel')}
                max={100000000}
              />
            </div>
            <p className='text-muted-foreground text-xs'>
              {props.settings.gemini_defaults !== undefined && (
                <>{geminiDefaultsNotice(t)} </>
              )}
              {t(
                'Both budgets reset at midnight UTC. Set either budget to zero to block probes.'
              )}
            </p>
            <p className='text-muted-foreground text-xs'>
              {t(
                'Context and tool probes share both token budgets and up to 64 jobs per UTC day, including up to 8 per channel. Each job can send two upstream requests.'
              )}
            </p>
          </div>
          <div className='grid gap-4 sm:grid-cols-2'>
            <NumberField
              control={form.control}
              name='cooldown_hours'
              label={t('Probe cooldown (hours)')}
              min={1}
              max={720}
              description={t('Also applies to manual probes.')}
            />
            <NumberField
              control={form.control}
              name='anomaly_threshold'
              label={t('Anomaly threshold')}
              min={2}
              max={100}
              description={t('Repeated anomalies before a retest.')}
            />
          </div>
        </form>
      </Form>
      {confirmation && (
        <ConfirmDialog
          open
          onOpenChange={(open) => {
            if (!open) setConfirmation(undefined)
          }}
          title={t('Allow paid probes?')}
          desc={
            <>
              {confirmation.gemini_only !== undefined && (
                <p className='text-foreground mb-2 font-medium'>
                  {probeScopeLabel(t, confirmation.gemini_only)}
                </p>
              )}
              <p>
                {t(
                  'Daily limits are {{total}} tokens site-wide and {{channel}} per channel. Manual probes, automatic probes and retests share both budgets.',
                  {
                    total: confirmation.daily_tokens.toLocaleString(),
                    channel: confirmation.channel_daily_tokens.toLocaleString(),
                  }
                )}
              </p>
              {props.settings.gemini_only &&
                confirmation.gemini_only === false && (
                  <p className='text-destructive mt-2'>
                    {t(
                      'Existing profiles on other channel types with automatic probes or retests enabled may now incur charges.'
                    )}
                  </p>
                )}
            </>
          }
          confirmText={t('Save Settings')}
          handleConfirm={() => {
            setConfirmation(undefined)
            save.mutate(confirmation)
          }}
        />
      )}
    </Dialog>
  )
}
