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
import { z } from 'zod'

import { useAuthStore } from '@/stores/auth-store'

import { riskGet } from '../api'

const earliestDate = '1970-01-01'
const utcDate = z.iso.date()
const count = z.int().nonnegative()
const counts = z.object({
  tokens: count,
  reported_tokens: count,
  estimated_tokens: count,
  calls: count,
  reported_calls: count,
  failed_calls: count,
  failed_tokens: count,
  uncounted_calls: count,
})
const keyUsage = counts.extend({
  key_id: z.string().regex(/^[a-f0-9]{16}$/),
  key_label: z.string().regex(/^\*{4}(?:[A-Za-z0-9_-]{4})?$/),
  nodes: z.array(z.string()).nullable(),
  active: z.boolean(),
})
const dailyUsage = z.object({
  date: utcDate,
  keys: z.array(keyUsage).nullable(),
  total: counts,
})
export type OmniDay = z.infer<typeof dailyUsage>
export type OmniKey = z.infer<typeof keyUsage>

export function useOmniUsage(siteId: number, selectedDate?: string) {
  const user = useAuthStore((state) => state.auth.user)
  const session = useAuthStore((state) => state.auth.session?.sid)
  const today = new Date().toISOString().slice(0, 10)
  const date = selectedDate ?? today
  const validDate =
    date >= earliestDate && date <= today && utcDate.safeParse(date).success
  const params = {
    site_id: siteId,
    ...(selectedDate && { date: selectedDate }),
  }
  const query = useQuery({
    queryKey: [
      'content-risk',
      'omni-usage',
      user?.id,
      user?.role,
      session,
      user?.permissions?.admin_permissions?.content_risk,
      params,
      date,
    ],
    enabled: validDate && !!user,
    retry: false,
    gcTime: 0,
    staleTime: 0,
    refetchInterval: selectedDate === undefined ? 30_000 : false,
    refetchIntervalInBackground: false,
    refetchOnWindowFocus: false,
    queryFn: async ({ signal }) => {
      try {
        // Admit only masked labels and short IDs to the client cache.
        const data = dailyUsage.parse(
          await riskGet('/omni-usage', params, signal)
        )
        return selectedDate && data.date !== selectedDate ? null : data
      } catch {
        // Replace the last successful result on denial, including on refetch.
        return null
      }
    },
  })
  return { query, today, earliestDate, validDate }
}
