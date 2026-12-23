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
import { VStack } from '@astryxdesign/core/VStack'
import { useQuery } from '@tanstack/react-query'
import { getRouteApi } from '@tanstack/react-router'
import { KeyRound } from 'lucide-react'
import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { FilterTokenBar, type ActiveFilterToken } from '@/components/carbon'
import {
  DISABLED_ROW_DESKTOP,
  DISABLED_ROW_MOBILE,
  DataTablePage,
  useDebouncedColumnFilter,
  useDataTable,
} from '@/components/data-table'
import { ErrorState } from '@/components/error-state'
import { Input } from '@/components/ui/input'
import { useTableUrlState } from '@/hooks/use-table-url-state'

import { getApiKeys, searchApiKeys } from '../api'
import {
  API_KEY_STATUS,
  API_KEY_STATUS_OPTIONS,
  ERROR_MESSAGES,
} from '../constants'
import { getApiKeyEffectiveStatus, type ApiKeyStatus } from '../types'
import { ApiKeyCard } from './api-key-card'
import { useApiKeysColumns } from './api-keys-columns'
import { ApiKeysOverview } from './api-keys-overview'
import { ApiKeysPrimaryButtons } from './api-keys-primary-buttons'
import { useApiKeys } from './api-keys-provider'
import { ClientIntegrationWorkbench } from './client-integration-workbench'
import { DataTableBulkActions } from './data-table-bulk-actions'

const route = getRouteApi('/_authenticated/keys/')
const API_KEYS_COLUMN_VISIBILITY_STORAGE_KEY = 'api-keys:column-visibility'

export function ApiKeysTable() {
  const { t } = useTranslation()
  const { refreshTrigger } = useApiKeys()
  const [now, setNow] = useState(() => Date.now())
  const columns = useApiKeysColumns(now)

  useEffect(() => {
    const intervalId = window.setInterval(() => {
      setNow(Date.now())
    }, 30_000)

    return () => window.clearInterval(intervalId)
  }, [])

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
    pagination: { defaultPage: 1, defaultPageSize: 20 },
    globalFilter: { enabled: true, key: 'filter' },
    columnFilters: [
      { columnId: 'status', searchKey: 'status', type: 'array' },
      { columnId: '_tokenSearch', searchKey: 'token', type: 'string' },
    ],
  })

  const {
    value: tokenFilter,
    inputValue: tokenFilterInput,
    setInputValue: setTokenFilterInput,
  } = useDebouncedColumnFilter({
    columnFilters,
    columnId: '_tokenSearch',
    onColumnFiltersChange,
  })
  const statusValue = columnFilters.find(
    (filter) => filter.id === 'status'
  )?.value
  const selectedStatus = Array.isArray(statusValue)
    ? Number(statusValue[0])
    : Number.NaN
  const status = [1, 2, 3, 4].includes(selectedStatus)
    ? (selectedStatus as ApiKeyStatus)
    : undefined
  const shouldSearch = Boolean(globalFilter?.trim() || tokenFilter.trim())

  // eslint-disable-next-line @tanstack/query/exhaustive-deps
  const { data, isLoading, isFetching, isError, error, refetch } = useQuery({
    queryKey: [
      'keys',
      pagination.pageIndex + 1,
      pagination.pageSize,
      globalFilter,
      tokenFilter,
      refreshTrigger,
      status,
    ],
    queryFn: async () => {
      const result = shouldSearch
        ? await searchApiKeys({
            keyword: globalFilter,
            token: tokenFilter,
            p: pagination.pageIndex + 1,
            size: pagination.pageSize,
            status,
          })
        : await getApiKeys({
            p: pagination.pageIndex + 1,
            size: pagination.pageSize,
            status,
          })

      if (!result.success) {
        throw new Error(
          result.message ||
            t(
              shouldSearch
                ? ERROR_MESSAGES.SEARCH_FAILED
                : ERROR_MESSAGES.LOAD_FAILED
            )
        )
      }

      return {
        items: result.data?.items || [],
        total: result.data?.total || 0,
      }
    },
    placeholderData: (previousData) => previousData,
  })

  const apiKeys = data?.items || []

  const { table } = useDataTable({
    data: apiKeys,
    columns,
    enableRowSelection: true,
    getRowId: (row) => String(row.id),
    columnFilters,
    columnVisibilityStorageKey: API_KEYS_COLUMN_VISIBILITY_STORAGE_KEY,
    globalFilter,
    pagination,
    globalFilterFn: () => true,
    onPaginationChange,
    onGlobalFilterChange,
    onColumnFiltersChange,
    manualPagination: true,
    manualFiltering: true,
    totalCount: data?.total || 0,
    ensurePageInRange,
  })

  const isFiltered = shouldSearch || status !== undefined

  const activeFilterTokens = useMemo<ActiveFilterToken[]>(() => {
    const tokens: ActiveFilterToken[] = []
    if (globalFilter?.trim()) {
      tokens.push({
        id: 'name',
        category: t('Name'),
        value: globalFilter.trim(),
        onRemove: () => onGlobalFilterChange?.(''),
      })
    }
    if (tokenFilter.trim()) {
      tokens.push({
        id: 'token',
        category: t('API key'),
        value: tokenFilter.trim(),
        onRemove: () => {
          setTokenFilterInput('')
          onColumnFiltersChange(
            columnFilters.filter((item) => item.id !== '_tokenSearch')
          )
        },
      })
    }
    if (status !== undefined) {
      const statusOption = API_KEY_STATUS_OPTIONS.find(
        (opt) => Number(opt.value) === status
      )
      tokens.push({
        id: 'status',
        category: t('Status'),
        value: statusOption ? t(statusOption.label) : String(status),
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
    setTokenFilterInput,
    status,
    t,
    tokenFilter,
  ])

  const handleClearAllFilters = () => {
    onGlobalFilterChange?.('')
    setTokenFilterInput('')
    onColumnFiltersChange([])
  }

  return (
    <VStack gap={4} className='min-w-0'>
      {!isError && (
        <>
          <ApiKeysOverview
            keys={apiKeys}
            total={data?.total ?? 0}
            isLoading={isLoading}
            filtered={isFiltered}
          />
          <ClientIntegrationWorkbench keys={apiKeys} isLoading={isLoading} />
        </>
      )}
      {activeFilterTokens.length > 0 && (
        <FilterTokenBar
          tokens={activeFilterTokens}
          onClearAll={handleClearAllFilters}
          clearAllLabel={t('Reset filters')}
          ariaLabel={t('Active key filters')}
        />
      )}
      <DataTablePage
        table={table}
        columns={columns}
        isLoading={isLoading}
        isFetching={isFetching}
        error={
          isError ? (
            <ErrorState
              title={t(ERROR_MESSAGES.LOAD_FAILED)}
              description={error.message}
              onRetry={() => void refetch()}
            />
          ) : undefined
        }
        emptyTitle={t('No API Keys Found')}
        emptyDescription={
          isFiltered
            ? t('No keys match these filters. Try another name, key or status.')
            : t(
                'Create your first key to connect an app to your model workspace.'
              )
        }
        emptyIcon={<KeyRound aria-hidden='true' className='size-6' />}
        emptyAction={!isFiltered ? <ApiKeysPrimaryButtons /> : undefined}
        fixedHeight={false}
        defaultViewMode='card'
        enableCardView
        viewModeStorageKey='api-keys:view-mode'
        cardGridClassName='grid grid-cols-[repeat(auto-fill,minmax(min(100%,19.5rem),1fr))] items-start gap-3 sm:gap-4 [&>[data-slot=data-table-card]]:carbon-plate [&>[data-slot=data-table-card]]:min-w-0 [&>[data-slot=data-table-card]]:p-4'
        renderCard={(row) => <ApiKeyCard row={row} />}
        getColumnClassName={(id) =>
          id === 'select' ? 'max-[641px]:hidden' : undefined
        }
        skeletonKeyPrefix='api-keys-skeleton'
        applyHeaderSize
        toolbarProps={{
          searchPlaceholder: t('Filter by name...'),
          searchDebounceMs: 500,
          additionalSearch: (
            <Input
              placeholder={t('API key')}
              aria-label={t('API key')}
              value={tokenFilterInput}
              onChange={(e) => setTokenFilterInput(e.target.value)}
              className='w-full sm:w-40 @3xl/content:w-50 @5xl/content:w-60'
            />
          ),
          filters: [
            {
              columnId: 'status',
              title: t('Status'),
              options: API_KEY_STATUS_OPTIONS,
              singleSelect: true,
            },
          ],
        }}
        getRowClassName={(row, { isMobile }) => {
          if (
            getApiKeyEffectiveStatus(row.original) === API_KEY_STATUS.ENABLED
          ) {
            return
          }
          return isMobile ? DISABLED_ROW_MOBILE : DISABLED_ROW_DESKTOP
        }}
        bulkActions={<DataTableBulkActions table={table} />}
      />
    </VStack>
  )
}
