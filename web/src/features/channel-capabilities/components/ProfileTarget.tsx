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
import { useQuery } from '@tanstack/react-query'
import { useMemo, useState } from 'react'
import { useFormContext } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import {
  Combobox,
  ComboboxContent,
  ComboboxEmpty,
  ComboboxInput,
  ComboboxItem,
  ComboboxList,
  ComboboxTrigger,
} from '@/components/ui/combobox'
import {
  FormControl,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { NativeSelect } from '@/components/ui/native-select'
import { useDebounce } from '@/hooks/use-debounce'

import { loadProfileTargets, type ProfileTargetOption } from '../api'
import { protocolNames, type ProfileForm } from '../types'
import { ChannelKeyField } from './ChannelKeyField'

export function ProfileTarget() {
  const { t } = useTranslation()
  const { control, setValue } = useFormContext<ProfileForm>()
  const [selected, setSelected] = useState<ProfileTargetOption | null>(null)
  const [open, setOpen] = useState(false)
  const [search, setSearch] = useState('')
  const keyword = useDebounce(search.trim(), 250)
  const channels = useQuery({
    queryKey: ['capability-targets', keyword],
    queryFn: ({ signal }) => loadProfileTargets(keyword, signal),
    enabled: open,
    retry: false,
    staleTime: 30000,
    gcTime: keyword ? 0 : 30000,
  })
  const models = useMemo(
    () => [
      ...new Set(
        selected?.models
          .split(',')
          .map((m) => m.trim())
          .filter(Boolean)
      ),
    ],
    [selected]
  )
  let noChannels = t('No channels found')
  if (channels.isFetching) noChannels = t('Loading...')
  else if (channels.isError) noChannels = t('Request failed')
  const keys = selected?.channel_info
  return (
    <div className='grid gap-4 sm:grid-cols-2'>
      <FormField
        control={control}
        name='channel_id'
        render={({ field }) => (
          <FormItem className='min-w-0 sm:col-span-2'>
            <FormLabel>{t('Channel')}</FormLabel>
            <Combobox<ProfileTargetOption>
              items={channels.data ?? []}
              value={selected}
              filter={null}
              itemToStringLabel={(channel) =>
                `#${channel.id} · ${channel.name}`
              }
              isItemEqualToValue={(a, b) => a.id === b.id}
              onInputValueChange={(value, details) => {
                if (details.reason === 'input-change') setSearch(value)
              }}
              onOpenChange={(next) => {
                setOpen(next)
                if (!next) setSearch('')
              }}
              onValueChange={(channel) => {
                if (selected?.id === channel?.id) return
                setSelected(channel)
                field.onChange(channel?.id ?? 0)
                setValue('model', '')
                setValue('key_index', undefined)
              }}
            >
              <div className='relative'>
                <FormControl>
                  <ComboboxInput
                    showTrigger={false}
                    placeholder={t('Search by channel name or ID')}
                    className='w-full pr-8'
                  />
                </FormControl>
                <ComboboxTrigger
                  aria-label={t('Select a channel')}
                  className='absolute inset-y-0 right-0 flex w-8 items-center justify-center'
                />
              </div>
              <ComboboxContent>
                <ComboboxEmpty>{noChannels}</ComboboxEmpty>
                <ComboboxList>
                  {(option: ProfileTargetOption) => (
                    <ComboboxItem key={option.id} value={option}>
                      <span className='truncate'>
                        #{option.id} · {option.name}
                      </span>
                    </ComboboxItem>
                  )}
                </ComboboxList>
              </ComboboxContent>
            </Combobox>
            <FormMessage />
          </FormItem>
        )}
      />
      <FormField
        control={control}
        name='model'
        render={({ field }) => (
          <FormItem className='min-w-0 content-start'>
            <FormLabel>{t('Model')}</FormLabel>
            <Combobox<string>
              key={selected?.id}
              disabled={!selected}
              items={models}
              limit={100}
              value={field.value || null}
              onValueChange={(value) => field.onChange(value ?? '')}
            >
              <div className='relative'>
                <FormControl>
                  <ComboboxInput
                    showTrigger={false}
                    placeholder={t('Select a model')}
                    className='w-full pr-8'
                    disabled={!selected}
                  />
                </FormControl>
                <ComboboxTrigger
                  aria-label={t('Select a model')}
                  className='absolute inset-y-0 right-0 flex w-8 items-center justify-center'
                />
              </div>
              <ComboboxContent>
                <ComboboxEmpty>{t('No models found')}</ComboboxEmpty>
                <ComboboxList>
                  {(model: string) => (
                    <ComboboxItem key={model} value={model}>
                      <span className='truncate'>{model}</span>
                    </ComboboxItem>
                  )}
                </ComboboxList>
              </ComboboxContent>
            </Combobox>
            <FormMessage />
          </FormItem>
        )}
      />
      <FormField
        control={control}
        name='protocol'
        render={({ field }) => (
          <FormItem className='min-w-0 content-start'>
            <FormLabel>{t('Request protocol')}</FormLabel>
            <FormControl>
              <NativeSelect className='w-full' {...field}>
                {Object.entries(protocolNames).map(([id, name]) => (
                  <option value={id} key={id}>
                    {name}
                  </option>
                ))}
              </NativeSelect>
            </FormControl>
            <FormMessage />
          </FormItem>
        )}
      />
      {keys && <ChannelKeyField key={selected?.id} keys={keys} />}
    </div>
  )
}
