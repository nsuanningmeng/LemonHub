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
import { useQueryClient } from '@tanstack/react-query'
import { useForm, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import * as z from 'zod'

import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'

import {
  SettingsForm,
  SettingsSwitchContent,
  SettingsSwitchItem,
} from '../components/settings-form-layout'
import { SettingsPageFormActions } from '../components/settings-page-context'
import { SettingsSection } from '../components/settings-section'
import { useUpdateOption } from '../hooks/use-update-option'

const sensitiveSchema = z.object({
  CheckSensitiveEnabled: z.boolean(),
  CheckSensitiveOnPromptEnabled: z.boolean(),
  SensitiveWordsWarnOnlyEnabled: z.boolean(),
  SensitiveWordsWholeWordEnabled: z.boolean(),
  SensitiveWords: z.string().optional(),
})

type SensitiveFormValues = z.infer<typeof sensitiveSchema>

type SensitiveWordsSectionProps = {
  defaultValues: SensitiveFormValues
}

export function SensitiveWordsSection({
  defaultValues,
}: SensitiveWordsSectionProps) {
  const { t } = useTranslation()
  const updateOption = useUpdateOption()
  const queryClient = useQueryClient()
  const form = useForm<SensitiveFormValues>({
    resolver: zodResolver(sensitiveSchema),
    values: defaultValues,
    resetOptions: { keepDirtyValues: true },
  })

  const [enabled, inspect, warn, words] = useWatch({
    control: form.control,
    name: [
      'CheckSensitiveEnabled',
      'CheckSensitiveOnPromptEnabled',
      'SensitiveWordsWarnOnlyEnabled',
      'SensitiveWords',
    ],
  })
  let effect = t('Prompt keyword checks will be off.')
  if (enabled && inspect && words?.trim()) {
    effect = warn
      ? t(
          'Matches will generate a server warning and continue to the normal checks.'
        )
      : t(
          'Matches will be blocked before AI review, including for accounts on the review whitelist.'
        )
  }

  const onSubmit = async (values: SensitiveFormValues) => {
    // Each option is committed separately. Apply opt-outs first and enable
    // enforcement only after all requested matching rules have been stored.
    const updates: (keyof SensitiveFormValues)[] = [
      'SensitiveWordsWholeWordEnabled',
      'SensitiveWords',
    ]
    if (values.SensitiveWordsWarnOnlyEnabled) {
      updates.unshift('SensitiveWordsWarnOnlyEnabled')
    } else {
      updates.push('SensitiveWordsWarnOnlyEnabled')
    }
    for (const key of [
      'CheckSensitiveEnabled',
      'CheckSensitiveOnPromptEnabled',
    ] as const) {
      if (values[key]) updates.push(key)
      else updates.unshift(key)
    }

    let saved = false
    try {
      for (const key of updates) {
        if (values[key] === defaultValues[key]) continue
        await updateOption.mutateAsync({ key, value: values[key] ?? '' })
        saved = true
      }
    } finally {
      if (saved) {
        await queryClient.invalidateQueries({
          queryKey: ['content-risk', 'status'],
        })
      }
    }
  }

  return (
    <SettingsSection title={t('Sensitive Words')}>
      <Form {...form}>
        <SettingsForm onSubmit={form.handleSubmit(onSubmit)}>
          <SettingsPageFormActions
            onSave={form.handleSubmit(onSubmit)}
            isSaving={form.formState.isSubmitting || updateOption.isPending}
            saveLabel='Save sensitive words'
          />
          <div className='space-y-4'>
            <FormField
              control={form.control}
              name='CheckSensitiveEnabled'
              render={({ field }) => (
                <SettingsSwitchItem>
                  <SettingsSwitchContent>
                    <FormLabel>{t('Enable filtering')}</FormLabel>
                    <FormDescription>
                      {t(
                        'This list is independent of AI review and account limits.'
                      )}
                    </FormDescription>
                  </SettingsSwitchContent>
                  <FormControl>
                    <Switch
                      checked={field.value}
                      onCheckedChange={field.onChange}
                    />
                  </FormControl>
                </SettingsSwitchItem>
              )}
            />

            <FormField
              control={form.control}
              name='CheckSensitiveOnPromptEnabled'
              render={({ field }) => (
                <SettingsSwitchItem>
                  <SettingsSwitchContent>
                    <FormLabel>{t('Inspect user prompts')}</FormLabel>
                    <FormDescription>
                      {t(
                        'When enabled, prompts are scanned before reaching upstream models.'
                      )}
                    </FormDescription>
                  </SettingsSwitchContent>
                  <FormControl>
                    <Switch
                      checked={field.value}
                      onCheckedChange={field.onChange}
                    />
                  </FormControl>
                </SettingsSwitchItem>
              )}
            />
            <FormField
              control={form.control}
              name='SensitiveWordsWarnOnlyEnabled'
              render={({ field }) => (
                <SettingsSwitchItem>
                  <SettingsSwitchContent>
                    <FormLabel>{t('Warn only on keyword matches')}</FormLabel>
                    <FormDescription>
                      {t('Keyword warnings never count as content violations.')}
                    </FormDescription>
                  </SettingsSwitchContent>
                  <FormControl>
                    <Switch
                      checked={field.value}
                      onCheckedChange={field.onChange}
                    />
                  </FormControl>
                </SettingsSwitchItem>
              )}
            />
            <p role='status' className='text-muted-foreground text-sm'>
              {effect}
            </p>
          </div>

          <FormField
            control={form.control}
            name='SensitiveWordsWholeWordEnabled'
            render={({ field }) => (
              <SettingsSwitchItem>
                <SettingsSwitchContent>
                  <FormLabel>
                    {t('Match English keywords as whole words')}
                  </FormLabel>
                  <FormDescription>
                    {t(
                      'When enabled, keywords containing only A-Z letters must match whole words. Other keywords still match substrings.'
                    )}
                  </FormDescription>
                </SettingsSwitchContent>
                <FormControl>
                  <Switch
                    checked={field.value}
                    onCheckedChange={field.onChange}
                  />
                </FormControl>
              </SettingsSwitchItem>
            )}
          />

          <FormField
            control={form.control}
            name='SensitiveWords'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Blocked keywords')}</FormLabel>
                <FormControl>
                  <Textarea
                    rows={12}
                    placeholder={t('Enter one keyword per line')}
                    {...field}
                  />
                </FormControl>
                <FormDescription>
                  {t(
                    'Matching ignores case. By default, keywords also match inside longer words.'
                  )}{' '}
                  {t(
                    'Each line represents one keyword. Leave blank to disable the list but keep the switch states.'
                  )}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )}
          />
        </SettingsForm>
      </Form>
    </SettingsSection>
  )
}
