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
import { useFormContext, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import {
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { NativeSelect } from '@/components/ui/native-select'

import { firstProbeLabel } from '../labels'
import type { ProfileForm } from '../types'
import { NumberField, ToggleField } from './Fields'

export function ProbeFields(props: { scopeNote: string }) {
  const { t } = useTranslation()
  const { control } = useFormContext<ProfileForm>()
  const [locked, behavior, automatic] = useWatch({
    control,
    name: ['locked', 'behavior_mode', 'auto_probe'],
  })
  return (
    <fieldset className='space-y-4 rounded-xl border p-4'>
      <legend className='px-1 text-sm font-medium'>{t('Active probes')}</legend>
      {props.scopeNote && (
        <p className='text-muted-foreground text-xs'>{props.scopeNote}</p>
      )}
      <NumberField
        control={control}
        name='probe_target'
        min={1024}
        max={262144}
        label={t('Target input (tokens)')}
        description={t('Choose a test length from 1,024 to 262,144 tokens.')}
      />
      <ToggleField
        control={control}
        name='auto_probe'
        label={t('Automatic probes')}
        disabled={locked}
        description={t(
          'Allow the first probe and retests for token anomalies or recovery.'
        )}
      />
      {automatic && (
        <FormField
          control={control}
          name='initial_probe_mode'
          render={({ field }) => (
            <FormItem>
              <FormLabel>{t('First probe trigger')}</FormLabel>
              <FormControl>
                <NativeSelect className='w-full' {...field} disabled={locked}>
                  <option value='health_check'>
                    {firstProbeLabel(t, 'health_check')}
                  </option>
                  <option value='on_demand'>
                    {firstProbeLabel(t, 'on_demand')}
                  </option>
                </NativeSelect>
              </FormControl>
              <FormDescription className='text-xs'>
                {field.value === 'health_check'
                  ? t(
                      'Each successful check of an enabled channel can queue one independent probe. This includes scheduled checks and single or bulk tests by admins with channel.sensitive_write. Channels excluded from automatic testing are skipped. User traffic never triggers the first probe.'
                    )
                  : t(
                      'The first regular request can queue a separate background probe.'
                    )}{' '}
                {t(
                  'Probes share token budgets and a cooldown. Only one probe can run per profile at a time.'
                )}
              </FormDescription>
              <FormMessage />
            </FormItem>
          )}
        />
      )}
      {behavior !== 'off' && (
        <ToggleField
          control={control}
          name='behavior_retest'
          label={t('Retest instruction declines')}
          disabled={locked}
          description={t(
            'Optional paid check with synthetic data only. Skipped if the affected range starts above the target input.'
          )}
        />
      )}
      <ToggleField
        control={control}
        name='locked'
        label={t('Lock measurements')}
        description={t(
          'Keep learned limits and block all probes for this profile.'
        )}
      />
    </fieldset>
  )
}
