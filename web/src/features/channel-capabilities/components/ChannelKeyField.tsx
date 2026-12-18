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
import { useState } from 'react'
import { useFormContext } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  FormControl,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { NativeSelect } from '@/components/ui/native-select'

import type { ProfileTargetOption } from '../api'
import type { ProfileForm } from '../types'

const pageSize = 100

export function ChannelKeyField(props: {
  keys: NonNullable<ProfileTargetOption['channel_info']>
}) {
  const { t } = useTranslation()
  const { control } = useFormContext<ProfileForm>()
  const [start, setStart] = useState(0)
  const size = props.keys.multi_key_size
  const end = Math.min(size, start + pageSize)
  return (
    <FormField
      control={control}
      name='key_index'
      render={({ field }) => {
        const choices = Array.from(
          { length: end - start },
          (_, offset) => start + offset
        )
        // Keep the selected key available while browsing another page.
        if (field.value !== undefined && !choices.includes(field.value)) {
          choices.unshift(field.value)
        }
        return (
          <FormItem className='min-w-0 sm:col-span-2'>
            <FormLabel>{t('Channel key')}</FormLabel>
            <FormControl>
              <NativeSelect
                className='w-full'
                {...field}
                value={field.value ?? ''}
                onChange={(event) =>
                  field.onChange(
                    event.target.value === ''
                      ? undefined
                      : Number(event.target.value)
                  )
                }
              >
                <option value=''>{t('All keys')}</option>
                {choices.map((index) => (
                  <option
                    key={index}
                    value={index}
                    disabled={
                      (props.keys.multi_key_status_list?.[index] ?? 1) !== 1
                    }
                  >
                    #{index + 1}
                  </option>
                ))}
              </NativeSelect>
            </FormControl>
            {size > pageSize && (
              <div className='flex flex-wrap items-center justify-between gap-2 text-xs'>
                <span>
                  {start + 1}–{end} / {size}
                </span>
                <div className='flex items-center gap-2'>
                  <Button
                    type='button'
                    variant='outline'
                    size='sm'
                    disabled={start === 0}
                    onClick={() => setStart(start - pageSize)}
                  >
                    {t('Previous')}
                  </Button>
                  <Button
                    type='button'
                    variant='outline'
                    size='sm'
                    disabled={end === size}
                    onClick={() => setStart(end)}
                  >
                    {t('Next')}
                  </Button>
                </div>
              </div>
            )}
            <FormMessage />
          </FormItem>
        )
      }}
    />
  )
}
