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
              'Turn off to pause monitoring, probes and request protection.'
            )}
          />
          <div className='space-y-4 rounded-xl border p-4'>
            <ToggleField
              control={form.control}
              name='probes_enabled'
              label={t('Allow paid probes')}
              description={t(
                'Applies to both manual and automatic probes. Upstream providers may charge for synthetic requests.'
              )}
            />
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
              {t(
                'Both budgets reset at midnight UTC. Set either budget to zero to block probes.'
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
          desc={t(
            'Daily limits are {{total}} tokens across all channels and {{channel}} tokens per channel. Both automatic probes and instruction retests can spend this budget.',
            {
              total: confirmation.daily_tokens.toLocaleString(),
              channel: confirmation.channel_daily_tokens.toLocaleString(),
            }
          )}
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
