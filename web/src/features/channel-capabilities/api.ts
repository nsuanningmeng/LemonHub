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
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { isAxiosError } from 'axios'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import type { Channel } from '@/features/channels/types'
import { api } from '@/lib/api'

import type {
  Capabilities,
  ChannelTools,
  Profile,
  ProfileForm,
  Settings,
  ToolAction,
  ToolTarget,
} from './types'

const path = '/api/channel/capabilities'
export const capabilityKey = ['channel-capabilities'] as const
const config = { skipBusinessError: true, skipErrorHandler: true }
// React Query deduplicates within this module. Its abort signal must not
// cancel a shared request on the regular channel management page.
const readConfig = { ...config, disableDuplicate: true, timeout: 30000 }
interface Envelope<T = unknown> {
  success: boolean
  data: T
  message?: string
}

function unwrap<T>(response: Envelope<T>) {
  if (!response.success) throw new Error(response.message)
  return response.data
}

export async function loadCapabilities(signal: AbortSignal) {
  const { data } = await api.get<Envelope<Capabilities>>(path, {
    ...readConfig,
    signal,
  })
  const result = unwrap(data)
  return {
    ...result,
    profiles: result.profiles ?? [],
    history: result.history ?? [],
    channel_usage: result.channel_usage ?? {},
  }
}

export async function loadProfileTargets(keyword: string, signal: AbortSignal) {
  const { data } = await api.get<Envelope<{ items: Channel[] }>>(
    keyword ? '/api/channel/search' : '/api/channel',
    {
      ...readConfig,
      signal,
      params: {
        p: 1,
        page_size: 50,
        tag_mode: false,
        keyword: keyword || undefined,
      },
    }
  )
  // Keep only picker data in memory. Channel settings may contain large prompts.
  return (unwrap(data)?.items ?? []).map(
    ({ id, name, models, channel_info: info }) => ({
      id,
      name,
      models,
      channel_info: info?.is_multi_key
        ? {
            multi_key_size: info.multi_key_size,
            multi_key_status_list: info.multi_key_status_list,
          }
        : undefined,
    })
  )
}

export type ProfileTargetOption = Awaited<
  ReturnType<typeof loadProfileTargets>
>[number]

export async function saveSettings(body: Settings) {
  unwrap((await api.put<Envelope>(`${path}/settings`, body, config)).data)
}

export async function saveProfile({
  id,
  body,
}: {
  id?: number
  body: ProfileForm
}) {
  if (id === undefined) {
    unwrap((await api.post<Envelope>(path, body, config)).data)
    return
  }
  const {
    channel_id: _channel,
    model: _model,
    protocol: _protocol,
    key_index: _key,
    ...policy
  } = body
  unwrap((await api.put<Envelope>(`${path}/${id}`, policy, config)).data)
}

export async function deleteProfile(id: number) {
  unwrap((await api.delete<Envelope>(`${path}/${id}`, config)).data)
}

export async function resetProfile(
  profile: Pick<Profile, 'id' | 'config_version'>
) {
  unwrap(
    (
      await api.post<Envelope>(
        `${path}/${profile.id}/reset`,
        { config_version: profile.config_version },
        config
      )
    ).data
  )
}

export async function loadChannelTools(channelId: number, signal: AbortSignal) {
  return unwrap(
    (
      await api.get<Envelope<ChannelTools>>(`${path}/tools/${channelId}`, {
        ...readConfig,
        signal,
      })
    ).data
  )
}

export async function saveToolStrategy(change: {
  channelId: number
  cache_key: string
  strategy: ToolAction
  expected_strategy: ToolTarget['strategy']
  expected_locked: boolean
}) {
  const { channelId, ...body } = change
  unwrap(
    (await api.post<Envelope>(`${path}/tools/${channelId}`, body, config)).data
  )
}

export async function runProbe(probe: Pick<Profile, 'id' | 'config_version'>) {
  const body = { config_version: probe.config_version }
  unwrap(
    (await api.post<Envelope>(`${path}/${probe.id}/probe`, body, config)).data
  )
}

export function useCapabilityAction<T>(
  mutationFn: (data: T) => Promise<void>,
  success: string,
  close: () => void,
  queryKey: readonly unknown[] = capabilityKey
) {
  const { t } = useTranslation()
  const client = useQueryClient()
  return useMutation({
    mutationFn,
    retry: false,
    onSuccess: () => {
      toast.success(success)
      close()
    },
    onError: (error) => {
      const reason = isAxiosError<Envelope>(error)
        ? error.response?.data?.message
        : error.message
      toast.error(reason || t('Request failed'))
    },
    onSettled: () => client.invalidateQueries({ queryKey }),
  })
}
