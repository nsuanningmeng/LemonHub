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
import { RotateCcw, Search, SlidersHorizontal } from 'lucide-react'
import { useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { parseTimestampFromInput } from '@/lib/format'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import type { EventFilters } from '../types'
import { useRiskLabels } from './labels'

const schema = z
  .object({
    search: z.string().trim().max(150),
    result: z.string().optional(),
    site_id: z.string().optional(),
    user_id: z.string().optional(),
    channel_id: z.string().optional(),
    node: z.string().trim().optional(),
    level: z.string().optional(),
    direction: z.string().trim().optional(),
    status: z.string().optional(),
    mail_status: z.string().optional(),
    start: z.string().optional(),
    end: z.string().optional(),
  })
  .refine(
    (values) => !values.start || !values.end || values.start <= values.end,
    { path: ['end'] }
  )

export function Filters(props: {
  onApply: (filters: EventFilters) => void
  upstream?: boolean
}) {
  const { t } = useTranslation()
  const labels = useRiskLabels()
  const canSelectSite = useAuthStore(
    (state) => (state.auth.user?.role ?? 0) >= ROLE.ADMIN
  )
  const [advanced, setAdvanced] = useState(false)
  const form = useForm({ resolver: zodResolver(schema) })
  const submit = form.handleSubmit((values) => {
    const filters: EventFilters = {}
    for (const [key, value] of Object.entries(values)) {
      if (value) {
        filters[key] =
          key === 'start' || key === 'end'
            ? parseTimestampFromInput(value)
            : value
      }
    }
    props.onApply(filters)
  })

  return (
    <form onSubmit={submit} className='space-y-3'>
      <div className='flex flex-wrap items-center gap-2'>
        <label className='relative w-full sm:max-w-xs'>
          <Search
            className='text-muted-foreground absolute start-2.5 top-2 size-4'
            aria-hidden
          />
          <Input
            {...form.register('search')}
            className='ps-8'
            maxLength={150}
            aria-label={t('Search user, request or model')}
            placeholder={t('Search user, request or model')}
          />
        </label>
        {!props.upstream && (
          <NativeSelect {...form.register('result')} aria-label={t('Result')}>
            <NativeSelectOption value=''>{t('All results')}</NativeSelectOption>
            {Object.entries(labels.result).map(([value, label]) => (
              <NativeSelectOption key={value} value={value}>
                {label}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        )}
        <Button
          type='button'
          variant='outline'
          aria-expanded={advanced}
          onClick={() => setAdvanced(!advanced)}
        >
          <SlidersHorizontal aria-hidden />
          {t('More filters')}
        </Button>
        <Button type='submit'>{t('Search')}</Button>
        <Button
          type='button'
          variant='ghost'
          onClick={() => {
            form.reset()
            props.onApply({})
          }}
        >
          <RotateCcw aria-hidden />
          {t('Reset')}
        </Button>
      </div>
      <div
        hidden={!advanced}
        className='grid grid-cols-2 gap-3 rounded-lg border p-3 text-xs md:grid-cols-3 xl:grid-cols-5 [&_label]:grid [&_label]:gap-1.5'
      >
        {canSelectSite && (
          <label>
            {t('Site ID')}
            <Input {...form.register('site_id')} type='number' min='0' />
          </label>
        )}
        <label>
          {t('User ID')}
          <Input {...form.register('user_id')} type='number' min='1' />
        </label>
        <label>
          {t('Channel ID')}
          <Input {...form.register('channel_id')} type='number' min='1' />
        </label>
        <label>
          {t('Moderation node')}
          <Input {...form.register('node')} maxLength={100} />
        </label>
        <label>
          {t('Direction')}
          <Input {...form.register('direction')} maxLength={100} />
        </label>
        {(
          [
            ['level', t('Risk level'), labels.level],
            ['status', t('Disposition'), labels.status],
            ['mail_status', t('Email status'), labels.mail],
          ] as const
        ).map(([field, label, options]) => (
          <label key={field}>
            {label}
            <NativeSelect {...form.register(field)} className='w-full'>
              <NativeSelectOption value=''>{t('All')}</NativeSelectOption>
              {Object.entries(options).map(([value, name]) => (
                <NativeSelectOption key={value} value={value}>
                  {name}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          </label>
        ))}
        <label>
          {t('Start time')}
          <Input {...form.register('start')} type='datetime-local' />
        </label>
        <label>
          {t('End time')}
          <Input
            {...form.register('end')}
            type='datetime-local'
            aria-invalid={!!form.formState.errors.end}
          />
        </label>
      </div>
      {form.formState.errors.end && (
        <p role='alert' className='text-destructive'>
          {t('End time must be after start time')}
        </p>
      )}
    </form>
  )
}
