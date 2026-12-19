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
import { useFormContext } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import {
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { NativeSelect } from '@/components/ui/native-select'

import type { ProfileForm } from '../types'
import { ToggleField } from './Fields'

export function BehaviorFields() {
  const { t } = useTranslation()
  const form = useFormContext<ProfileForm>()
  const mode = form.watch('behavior_mode')
  const automatic = form.watch('strategy') === 'auto'
  const guardEnabled =
    automatic && form.watch('context_limit') === 0 && !form.watch('locked')

  return (
    <fieldset className='space-y-4 rounded-xl border p-4'>
      <legend className='px-1 text-sm font-medium'>
        {t('Instruction following')}
      </legend>
      <FormField
        control={form.control}
        name='behavior_mode'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Passive checks')}</FormLabel>
            <FormControl>
              <NativeSelect className='w-full' {...field}>
                <option value='auto'>
                  {t('Detect explicit instructions')}
                </option>
                <option value='custom'>{t('Custom checks')}</option>
                <option value='off'>{t('Disabled')}</option>
              </NativeSelect>
            </FormControl>
            {mode !== 'off' && (
              <FormDescription className='text-xs'>
                {automatic
                  ? t(
                      'After a confirmed decline, automatic protection can reinforce explicit constraints.'
                    )
                  : t(
                      'Check replies locally at no extra token cost. Results alone never change or block requests.'
                    )}{' '}
                {mode === 'auto'
                  ? t(
                      'Detect unconditional system instructions in English or Chinese for JSON, exact text, language and tool use.'
                    )
                  : t(
                      'Only set rules that apply to every reply. Use public markers and tool names. Never enter secrets or user content.'
                    )}
                {guardEnabled && mode === 'auto' && (
                  <>
                    {' '}
                    {t(
                      'Repeated failures to recall distinct markers can reroute or block that user’s long requests for up to 24 hours.'
                    )}
                  </>
                )}
              </FormDescription>
            )}
            <FormMessage />
          </FormItem>
        )}
      />
      {mode === 'custom' && (
        <>
          <ToggleField
            control={form.control}
            name='require_json'
            label={t('Require valid JSON')}
          />
          <div className='grid gap-4 sm:grid-cols-2'>
            {(
              [
                ['required_text', t('Required text')],
                ['forbidden_text', t('Forbidden text')],
                ['required_tool', t('Required tool name')],
              ] as const
            ).map(([key, label]) => (
              <FormField
                key={key}
                control={form.control}
                name={key}
                render={({ field }) => (
                  <FormItem className='min-w-0 content-start'>
                    <FormLabel>{label}</FormLabel>
                    <FormControl>
                      <Input {...field} autoComplete='off' spellCheck={false} />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
            ))}
            <FormField
              control={form.control}
              name='reply_language'
              render={({ field }) => (
                <FormItem className='min-w-0 content-start'>
                  <FormLabel>{t('Reply language')}</FormLabel>
                  <FormControl>
                    <NativeSelect className='w-full' {...field}>
                      <option value=''>{t('No restriction')}</option>
                      <option value='zh'>{t('Chinese')}</option>
                      <option value='en'>{t('English')}</option>
                    </NativeSelect>
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />
          </div>
        </>
      )}
    </fieldset>
  )
}
