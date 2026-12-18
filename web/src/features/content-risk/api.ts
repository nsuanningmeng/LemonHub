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
import { t } from 'i18next'

import { canViewContentRisk } from '@/lib/admin-permissions'
import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import type { RiskStatus } from './types'

type Response<T> = { success: boolean; data: T; message?: string }

function unwrap<T>(body: Response<T>): T {
  if (!body.success) throw new Error(body.message || t('Request failed'))
  return body.data
}

export async function riskGet<T>(
  path: string,
  params?: object,
  signal?: AbortSignal
): Promise<T> {
  const { data } = await api.get<Response<T>>(`/api/content-risk${path}`, {
    params,
    signal,
    disableDuplicate: Boolean(signal),
    // These readers handle failures inline. Unmount cancellation is silent.
    skipErrorHandler: Boolean(signal),
  })
  return unwrap(data)
}

export async function riskPost<T>(
  path: string,
  data?: unknown,
  params?: object
): Promise<T> {
  let response: Response<T>
  try {
    response = (
      await api.post<Response<T>>(`/api/content-risk${path}`, data, { params })
    ).data
  } catch {
    // Query error handlers must never receive an Axios request config that
    // contains a node credential, policy test sample or private review note.
    throw new Error(t('Request failed'))
  }
  return unwrap(response)
}

export function useRiskStatus(refresh = false) {
  const user = useAuthStore((state) => state.auth.user)
  const session = useAuthStore((state) => state.auth.session?.sid)
  const allowed = canViewContentRisk(user)
  const query = useQuery({
    queryKey: [
      'content-risk',
      'status',
      user?.id,
      user?.role,
      session,
      user?.permissions?.admin_permissions?.content_risk,
    ],
    enabled: allowed,
    gcTime: 0,
    queryFn: async ({ signal }) => {
      const status = await riskGet<RiskStatus>('/status', undefined, signal)
      // A successful envelope alone does not authorize any controls.
      if (
        !Array.isArray(status?.permissions) ||
        !status.permissions.every(
          (permission) => typeof permission === 'string'
        )
      ) {
        throw new Error(t('Request failed'))
      }
      return status
    },
    staleTime: 10_000,
    refetchInterval: refresh ? 30_000 : false,
    retry: false,
  })
  // A disabled query or failed revalidation can still hold old permissions.
  return allowed && !query.isError ? query : { ...query, data: undefined }
}
