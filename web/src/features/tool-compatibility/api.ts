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

import { api } from '@/lib/api'

import type {
  ToolOverview,
  ChannelTools,
  Settings,
  ToolAction,
  ToolTarget,
} from './types'

const path = '/api/channel/tool-compatibility'
export const toolOverviewKey = ['tool-compatibility'] as const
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

export async function loadToolOverview(signal: AbortSignal) {
  const { data } = await api.get<Envelope<ToolOverview>>(path, {
    ...readConfig,
    signal,
  })
  const result = unwrap(data)
  return {
    ...result,
    history: result.history ?? [],
    channel_usage: result.channel_usage ?? {},
  }
}

export async function saveSettings(
  body: Settings & { expected_settings: Settings }
) {
  unwrap((await api.put<Envelope>(`${path}/settings`, body, config)).data)
}

export async function loadChannelTools(channelId: number, signal: AbortSignal) {
  return unwrap(
    (
      await api.get<Envelope<ChannelTools>>(`${path}/strategies/${channelId}`, {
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
    (await api.post<Envelope>(`${path}/strategies/${channelId}`, body, config))
      .data
  )
}

export function useToolAction<T>(
  mutationFn: (data: T) => Promise<void>,
  success: string,
  close: () => void,
  queryKey: readonly unknown[] = toolOverviewKey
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
