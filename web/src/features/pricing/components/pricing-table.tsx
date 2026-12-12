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
import type { Row, PaginationState } from '@tanstack/react-table'
import { memo, useState, useCallback } from 'react'
import { useTranslation } from 'react-i18next'

import {
  DataTablePagination,
  DataTableRow,
  DataTableView,
  useDataTable,
} from '@/components/data-table'
import { cn } from '@/lib/utils'

import { DEFAULT_PRICING_PAGE_SIZE, DEFAULT_TOKEN_UNIT } from '../constants'
import type { PricingModel, TokenUnit } from '../types'
import { usePricingColumns } from './pricing-columns'

// Keep the name and price side by side even on narrow phones. Additional
// fields remain available in model details at every viewport size.
const columnLayout: Record<string, string> = {
  model_name: 'w-[55%] sm:w-[40%] md:w-[29%] xl:w-[20%]',
  price: 'md:w-[24%] xl:w-[16%]',
  quota_type: 'hidden md:table-cell',
  cached_price: 'hidden sm:table-cell',
  vendor_name: 'hidden md:table-cell',
  tags: 'hidden xl:table-cell',
  supported_endpoint_types: 'hidden xl:table-cell',
  enable_groups: 'hidden lg:table-cell',
}

function columnClassName(columnId: string, kind: 'header' | 'cell') {
  return cn(
    columnLayout[columnId],
    'wrap-anywhere whitespace-normal',
    kind === 'header' && 'text-muted-foreground font-medium'
  )
}

export interface PricingTableProps {
  models: PricingModel[]
  isLoading?: boolean
  priceRate?: number
  usdExchangeRate?: number
  tokenUnit?: TokenUnit
  showRechargePrice?: boolean
  selectedGroup?: string
  onModelClick?: (modelName: string) => void
}

export const PricingTable = memo(function PricingTable(
  props: PricingTableProps
) {
  const { t } = useTranslation()
  const {
    models,
    isLoading = false,
    priceRate = 1,
    usdExchangeRate = 1,
    tokenUnit = DEFAULT_TOKEN_UNIT,
    showRechargePrice = false,
    selectedGroup,
    onModelClick,
  } = props

  const [pagination, setPagination] = useState<PaginationState>({
    pageIndex: 0,
    pageSize: DEFAULT_PRICING_PAGE_SIZE,
  })

  const columns = usePricingColumns({
    tokenUnit,
    priceRate,
    usdExchangeRate,
    showRechargePrice,
    selectedGroup,
    onModelClick,
  })

  const { table } = useDataTable({
    data: models,
    columns,
    pageCount: Math.ceil(models.length / pagination.pageSize),
    pagination,
    onPaginationChange: setPagination,
    manualPagination: false,
    withFilteredRowModel: false,
    withSortedRowModel: false,
    withFacetedRowModel: false,
  })

  const handleRowClick = useCallback(
    (model: PricingModel) => {
      onModelClick?.(model.model_name)
    },
    [onModelClick]
  )

  return (
    <div className='motion-safe:animate-in motion-safe:fade-in min-w-0 space-y-4 motion-safe:duration-200'>
      <DataTableView
        table={table}
        tableContainerClassName='bg-card rounded-xl'
        isLoading={isLoading}
        emptyTitle={t('No Models Found')}
        emptyDescription={t('No models match your current filters.')}
        skeletonKeyPrefix='pricing-skeleton'
        tableClassName='table-fixed'
        getColumnClassName={columnClassName}
        renderRow={(row: Row<PricingModel>) => (
          <DataTableRow
            key={row.id}
            row={row}
            cellRenderColumns={columns}
            getColumnClassName={columnClassName}
            tabIndex={onModelClick ? 0 : undefined}
            className='hover:bg-muted/30 focus-visible:ring-ring cursor-pointer transition-colors focus-visible:ring-2 focus-visible:outline-none focus-visible:ring-inset'
            onKeyDown={(event) => {
              if (event.target !== event.currentTarget || !onModelClick) return
              if (event.key === 'Enter' || event.key === ' ') {
                event.preventDefault()
                handleRowClick(row.original)
              }
            }}
            onClick={() => handleRowClick(row.original)}
          />
        )}
      />

      {!isLoading && models.length > 0 && <DataTablePagination table={table} />}
    </div>
  )
})
