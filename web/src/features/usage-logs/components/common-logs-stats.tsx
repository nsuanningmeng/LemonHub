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
import { getRouteApi } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'

import { Skeleton } from '@/components/ui/skeleton'
import { formatLogQuota } from '@/lib/format'

import { getLogStats, getUserLogStats } from '../api'
import { DEFAULT_LOG_STATS } from '../constants'
import { buildApiParams } from '../lib/utils'
import { useLogsViewScope, useUsageLogsContext } from './usage-logs-provider'

const route = getRouteApi('/_authenticated/usage-logs/$section')

export function CommonLogsStats() {
  const { t } = useTranslation()
  const { isAdminView: isAdmin, viewerId } = useLogsViewScope()
  const searchParams = route.useSearch()
  const { sensitiveVisible } = useUsageLogsContext()

  const { data: stats, isLoading } = useQuery({
    queryKey: ['usage-logs-stats', isAdmin, viewerId, searchParams],
    queryFn: async () => {
      const params = buildApiParams({
        page: 1,
        pageSize: 1,
        searchParams,
        columnFilters: [],
        isAdmin,
      })

      const result = isAdmin
        ? await getLogStats(params)
        : await getUserLogStats(params)

      return result.success
        ? result.data || DEFAULT_LOG_STATS
        : DEFAULT_LOG_STATS
    },
    placeholderData: (previousData, previousQuery) => {
      const [, admin, account] = previousQuery?.queryKey ?? []
      return admin === isAdmin && account === viewerId
        ? previousData
        : undefined
    },
  })

  const metrics = [
    {
      label: t('Usage'),
      value: sensitiveVisible ? formatLogQuota(stats?.quota || 0) : '••••',
      tone: 'text-tone-violet-strong',
    },
    {
      label: t('RPM'),
      value: stats?.rpm || 0,
      tone: 'text-tone-teal-strong',
    },
    {
      label: t('TPM'),
      value: stats?.tpm || 0,
      tone: 'text-tone-blue-strong',
    },
  ]

  return (
    <dl
      className='flex min-w-0 flex-wrap items-center gap-2 sm:gap-2.5'
      aria-busy={isLoading}
    >
      {metrics.map((metric) => (
        <div
          key={metric.label}
          className='carbon-inset flex min-w-22 flex-1 items-baseline justify-between gap-2.5 px-2.5 py-1.5 sm:flex-initial'
        >
          <dt className='text-muted-foreground font-mono text-[11px] font-medium uppercase'>
            {metric.label}
          </dt>
          <dd
            className={`carbon-mono text-sm font-semibold tracking-tight wrap-anywhere tabular-nums sm:text-base ${metric.tone}`}
          >
            {isLoading ? (
              <Skeleton className='h-5 w-14 max-w-full' />
            ) : (
              metric.value
            )}
          </dd>
        </div>
      ))}
    </dl>
  )
}
