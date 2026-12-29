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
import { formatLogQuota, formatNumber } from '@/lib/format'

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
      primary: true,
    },
    {
      label: t('RPM'),
      value: formatNumber(stats?.rpm || 0),
      primary: false,
    },
    {
      label: t('TPM'),
      value: formatNumber(stats?.tpm || 0),
      primary: false,
    },
  ]

  return (
    <dl
      className='carbon-inset inline-grid max-w-full min-w-0 grid-cols-3 divide-x py-2'
      aria-busy={isLoading}
    >
      {metrics.map((metric) => (
        <div
          key={metric.label}
          className='flex min-w-0 flex-wrap items-baseline justify-between gap-2 px-3'
        >
          <dt className='text-muted-foreground font-mono text-[11px] font-medium uppercase'>
            {metric.label}
          </dt>
          <dd
            className={
              metric.primary
                ? 'text-primary carbon-mono text-sm font-semibold tracking-tight wrap-anywhere tabular-nums sm:text-base'
                : 'text-foreground carbon-mono text-sm font-semibold tracking-tight wrap-anywhere tabular-nums sm:text-base'
            }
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
