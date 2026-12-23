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
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { FilterTokenBar, type ActiveFilterToken } from '@/components/carbon'
import { DataTablePage, useDataTable } from '@/components/data-table'
import { Skeleton } from '@/components/ui/skeleton'
import { useMediaQuery } from '@/hooks'
import { useTableUrlState } from '@/hooks/use-table-url-state'

import { getSites, searchSites } from '../api'
import { getSiteStatusOptions } from '../constants'
import { useSubSiteColumns } from './sub-site-columns'
import { useSubSite } from './sub-site-provider'

const route = getRouteApi('/_authenticated/sub-site-management/')

export function SubSiteTable() {
  const { t } = useTranslation()
  const columns = useSubSiteColumns()
  const { refreshTrigger } = useSubSite()
  const isMobile = useMediaQuery('(max-width: 640px)')

  const {
    globalFilter,
    onGlobalFilterChange,
    columnFilters,
    onColumnFiltersChange,
    pagination,
    onPaginationChange,
    ensurePageInRange,
  } = useTableUrlState({
    search: route.useSearch(),
    navigate: route.useNavigate(),
    pagination: { defaultPage: 1, defaultPageSize: isMobile ? 10 : 20 },
    globalFilter: { enabled: true, key: 'filter' },
    columnFilters: [{ columnId: 'status', searchKey: 'status', type: 'array' }],
  })

  const { data, isLoading, isFetching } = useQuery({
    queryKey: [
      'sub-sites',
      pagination.pageIndex + 1,
      pagination.pageSize,
      globalFilter,
      refreshTrigger,
    ],
    queryFn: async () => {
      const hasFilter = globalFilter?.trim()
      const params = {
        p: pagination.pageIndex + 1,
        page_size: pagination.pageSize,
      }

      const result = hasFilter
        ? await searchSites({ ...params, keyword: globalFilter })
        : await getSites(params)

      return {
        items: result.data?.items || [],
        total: result.data?.total || 0,
      }
    },
    placeholderData: (previousData) => previousData,
  })

  const sites = data?.items || []

  const { table } = useDataTable({
    data: sites,
    columns,
    enableRowSelection: false,
    columnFilters,
    globalFilter,
    pagination,
    onPaginationChange,
    onGlobalFilterChange,
    onColumnFiltersChange,
    manualPagination: !globalFilter,
    totalCount: data?.total || 0,
    ensurePageInRange,
  })

  const siteStatusOptions = useMemo(() => getSiteStatusOptions(t), [t])

  const activeOnPage = sites.filter((site) => site.status === 1).length
  const lowWalletOnPage = sites.filter(
    (site) =>
      site.wallet_balance <= 0 ||
      (site.wallet_warn_threshold > 0 &&
        site.wallet_balance <= site.wallet_warn_threshold)
  ).length
  const customMarkupOnPage = sites.filter(
    (site) => (site.model_price_rate ?? 10000) > 10000
  ).length

  const activeFilterTokens = useMemo<ActiveFilterToken[]>(() => {
    const tokens: ActiveFilterToken[] = []
    if (globalFilter?.trim()) {
      tokens.push({
        id: 'keyword',
        category: t('Search'),
        value: globalFilter.trim(),
        onRemove: () => onGlobalFilterChange?.(''),
      })
    }
    const statusFilter = columnFilters.find((f) => f.id === 'status')
    if (
      statusFilter &&
      Array.isArray(statusFilter.value) &&
      statusFilter.value.length > 0
    ) {
      const val = String(statusFilter.value[0])
      const match = siteStatusOptions.find((opt) => String(opt.value) === val)
      tokens.push({
        id: 'status',
        category: t('Status'),
        value: match ? match.label : val,
        onRemove: () =>
          onColumnFiltersChange(
            columnFilters.filter((item) => item.id !== 'status')
          ),
      })
    }
    return tokens
  }, [
    columnFilters,
    globalFilter,
    onColumnFiltersChange,
    onGlobalFilterChange,
    siteStatusOptions,
    t,
  ])

  return (
    <div className='flex h-full min-h-0 min-w-0 flex-col gap-3'>
      <section
        aria-label={t('Sub-site overview')}
        className='carbon-plate shrink-0 p-3 sm:px-4'
      >
        <dl className='grid grid-cols-2 gap-2 sm:grid-cols-4'>
          <div className='carbon-inset px-3 py-2'>
            <dt className='text-muted-foreground text-xs'>
              {t('Total sub-sites')}
            </dt>
            <dd className='text-tone-violet-strong carbon-mono mt-0.5 text-base font-semibold tabular-nums'>
              {isLoading ? (
                <Skeleton className='h-5 w-10' />
              ) : (
                (data?.total ?? 0).toLocaleString()
              )}
            </dd>
          </div>
          <div className='carbon-inset px-3 py-2'>
            <dt className='text-muted-foreground text-xs'>
              {t('Active on this page')}
            </dt>
            <dd className='text-tone-teal-strong carbon-mono mt-0.5 text-base font-semibold tabular-nums'>
              {isLoading ? (
                <Skeleton className='h-5 w-10' />
              ) : (
                activeOnPage.toLocaleString()
              )}
            </dd>
          </div>
          <div className='carbon-inset px-3 py-2'>
            <dt className='text-muted-foreground text-xs'>
              {t('Low / depleted wallets')}
            </dt>
            <dd className='text-tone-peach-strong carbon-mono mt-0.5 text-base font-semibold tabular-nums'>
              {isLoading ? (
                <Skeleton className='h-5 w-10' />
              ) : (
                lowWalletOnPage.toLocaleString()
              )}
            </dd>
          </div>
          <div className='carbon-inset px-3 py-2'>
            <dt className='text-muted-foreground text-xs'>
              {t('Custom model markup')}
            </dt>
            <dd className='text-tone-blue-strong carbon-mono mt-0.5 text-base font-semibold tabular-nums'>
              {isLoading ? (
                <Skeleton className='h-5 w-10' />
              ) : (
                customMarkupOnPage.toLocaleString()
              )}
            </dd>
          </div>
        </dl>
      </section>

      {activeFilterTokens.length > 0 && (
        <FilterTokenBar
          tokens={activeFilterTokens}
          onClearAll={() => {
            onGlobalFilterChange?.('')
            onColumnFiltersChange([])
          }}
        />
      )}

      <div className='min-h-0 flex-1'>
        <DataTablePage
          table={table}
          columns={columns}
          isLoading={isLoading}
          isFetching={isFetching}
          emptyTitle={t('No Sub-sites Found')}
          emptyDescription={t(
            'No sub-sites available. Create your first sub-site to get started.'
          )}
          skeletonKeyPrefix='sub-sites-skeleton'
          applyHeaderSize
          toolbarProps={{
            searchPlaceholder: t('Filter by name or ID...'),
            filters: [
              {
                columnId: 'status',
                title: t('Status'),
                options: siteStatusOptions,
                singleSelect: true,
              },
            ],
          }}
        />
      </div>
    </div>
  )
}
