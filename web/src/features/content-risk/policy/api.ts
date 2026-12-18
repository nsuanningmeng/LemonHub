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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { t } from 'i18next'
import { toast } from 'sonner'

import { channelsQueryKeys } from '@/features/channels/lib/channel-actions'
import { useAuthStore } from '@/stores/auth-store'

import { riskGet, riskPost } from '../api'
import type { ConfigResponse } from './types'

export function usePolicyQuery<T>(
  path: string,
  params: object,
  enabled = true
) {
  const user = useAuthStore((s) => s.auth.user)
  const session = useAuthStore((s) => s.auth.session?.sid)
  const query = useQuery({
    queryKey: [
      'content-risk',
      path,
      user?.id,
      user?.role,
      session,
      user?.permissions?.admin_permissions?.content_risk,
      params,
    ],
    queryFn: ({ signal }) => riskGet<T>(path, params, signal),
    gcTime: 0,
    retry: false,
    enabled,
  })
  return enabled && !query.isError ? query : { ...query, data: undefined }
}

export function usePolicyConfig(siteId?: number, enabled = true) {
  return usePolicyQuery<ConfigResponse>('/config', { site_id: siteId }, enabled)
}

export function useChannelReview(siteId?: number, onSuccess?: () => void) {
  const client = useQueryClient()
  return useMutation({
    mutationFn: (payload: {
      ids?: number[]
      legacy?: boolean
      content_risk_enabled?: boolean
      content_risk_policy?: string
    }) => riskPost('/channels', payload, { site_id: siteId }),
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: channelsQueryKeys.all })
      void client.invalidateQueries({ queryKey: ['content-risk'] })
      toast.success(t('Channel review settings updated'))
      onSuccess?.()
    },
  })
}
