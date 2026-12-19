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

import { saveSettings, useToolAction } from '../api'
import { settingsSchema, type ProbeSettingsForm, type Settings } from '../types'
import { NumberField, ToggleField } from './Fields'

export function SettingsDialog(props: {
  settings: Settings
  close: () => void
}) {
  const { t } = useTranslation()
  // Keep both original switches for the server's concurrency check, even
  // when the legacy values disagree and the form shows a single switch.
  const [original] = useState(props.settings)
  const changed = (Object.keys(original) as (keyof Settings)[]).some(
    (key) => original[key] !== props.settings[key]
  )
  const [confirmation, setConfirmation] = useState<Settings>()
  const form = useForm<ProbeSettingsForm>({
    resolver: zodResolver(settingsSchema),
    defaultValues: {
      ...original,
      // Both persisted switches must be on before a paid probe can run.
      probes_enabled: original.enabled && original.probes_enabled,
    },
  })
  const save = useToolAction(
    saveSettings,
    t('Settings updated successfully'),
    props.close
  )

  function submit(values: ProbeSettingsForm) {
    if (changed || save.isPending) return
    const settings = { ...values, enabled: values.probes_enabled }
    if (
      settings.probes_enabled &&
      settings.daily_tokens > 0 &&
      settings.channel_daily_tokens > 0
    ) {
      setConfirmation(settings)
      return
    }
    save.mutate({ ...settings, expected_settings: original })
  }

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !save.isPending) props.close()
      }}
      title={t('Paid tool probes')}
      description={t(
        'Probes may incur upstream charges. When probes are off, channels with adaptive tool calling enabled still learn from live requests.'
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
            form='tool-probe-settings'
            disabled={changed || save.isPending}
          >
            {t('Save Settings')}
          </Button>
        </>
      }
    >
      <Form {...form}>
        <form
          id='tool-probe-settings'
          noValidate
          onSubmit={form.handleSubmit(submit)}
          className='space-y-5'
        >
          {changed && <p role='alert'>{t('Configuration changed')}</p>}
          <ToggleField
            control={form.control}
            name='probes_enabled'
            label={t('Allow paid probes')}
          />
          <ToggleField
            control={form.control}
            name='gemini_only'
            label={t('Limit paid probes to Gemini channels')}
          />
          <fieldset className='grid gap-4 sm:grid-cols-2'>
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
          </fieldset>
          <p className='text-muted-foreground text-xs'>
            {t(
              'Both budgets reset at midnight UTC. Set either budget to zero to block probes.'
            )}{' '}
            {t(
              'Up to 64 tool probes can run per UTC day, with up to 8 per channel and two upstream requests per probe.'
            )}
          </p>
          <NumberField
            control={form.control}
            name='cooldown_hours'
            label={t('Probe cooldown (hours)')}
            min={1}
            max={720}
          />
        </form>
      </Form>
      {confirmation && !changed && (
        <ConfirmDialog
          open
          onOpenChange={(open) => {
            if (!open) setConfirmation(undefined)
          }}
          title={t('Allow paid probes?')}
          desc={
            <>
              <p className='text-foreground mb-2 font-medium'>
                {confirmation.gemini_only
                  ? t('Gemini channels only')
                  : t('All channel types')}
              </p>
              <p>
                {t(
                  'Daily limits are {{total}} tokens site-wide and {{channel}} per channel.',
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
                      'Channels of other types with adaptive tool calling enabled may now incur probe charges.'
                    )}
                  </p>
                )}
            </>
          }
          confirmText={t('Save Settings')}
          handleConfirm={() => {
            setConfirmation(undefined)
            save.mutate({ ...confirmation, expected_settings: original })
          }}
        />
      )}
    </Dialog>
  )
}
