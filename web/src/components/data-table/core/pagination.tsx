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
import type { Table } from '@tanstack/react-table'
import {
  ChevronLeft as ChevronLeftIcon,
  ChevronRight as ChevronRightIcon,
  ChevronsLeft as DoubleArrowLeftIcon,
  ChevronsRight as DoubleArrowRightIcon,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { toIntlLocale } from '@/i18n/languages'
import { cn, getPageNumbers } from '@/lib/utils'

type DataTablePaginationProps<TData> = {
  table: Table<TData>
}

const PAGE_SIZE_OPTIONS = [10, 20, 30, 40, 50, 100] as const
const PAGE_SIZE_SELECT_ITEMS = PAGE_SIZE_OPTIONS.map((pageSize) => ({
  value: `${pageSize}`,
  label: pageSize,
}))

export function DataTablePagination<TData>({
  table,
}: DataTablePaginationProps<TData>) {
  const { t, i18n } = useTranslation()
  const pagination = table.getState().pagination
  const currentPage = pagination.pageIndex + 1
  const pageSize = pagination.pageSize
  const totalPages = table.getPageCount()
  const totalRows = table.getRowCount()
  const locale = toIntlLocale(i18n.language)
  const firstRow =
    totalRows > 0 ? Math.min(pagination.pageIndex * pageSize + 1, totalRows) : 0
  const lastRow = Math.min(currentPage * pageSize, totalRows)
  const pageNumbers = getPageNumbers(currentPage, totalPages)

  return (
    <nav
      aria-label={t('Table pagination')}
      className='@container/pagination flex w-full min-w-0 flex-wrap'
    >
      <div className='flex w-full min-w-0 flex-wrap items-center justify-between gap-x-3 gap-y-2'>
        <div className='flex items-center gap-2 @lg/pagination:gap-4'>
          <p className='text-muted-foreground text-xs whitespace-nowrap tabular-nums'>
            {totalRows === 0 ? (
              t('No records')
            ) : (
              <>
                <span className='sr-only @lg/pagination:not-sr-only'>
                  {t('{{first}}–{{last}} of {{total}}', {
                    first: firstRow.toLocaleString(locale),
                    last: lastRow.toLocaleString(locale),
                    total: totalRows.toLocaleString(locale),
                  })}
                </span>
                <span aria-hidden='true' className='@lg/pagination:hidden'>
                  {t('Total')} <span>{totalRows.toLocaleString(locale)}</span>
                </span>
              </>
            )}
          </p>

          <div className='flex shrink-0 items-center gap-1.5 @lg/pagination:gap-2'>
            <p className='text-muted-foreground hidden text-sm font-medium whitespace-nowrap @2xl/pagination:block'>
              {t('Rows per page')}
            </p>
            <Select
              items={PAGE_SIZE_SELECT_ITEMS}
              value={`${pageSize}`}
              onValueChange={(value) => {
                table.setPageSize(Number(value))
              }}
            >
              <SelectTrigger
                aria-label={t('Rows per page')}
                className='text-foreground h-8 min-w-16 font-medium tabular-nums'
              >
                <SelectValue placeholder={pageSize} />
              </SelectTrigger>
              <SelectContent side='top' alignItemWithTrigger={false}>
                <SelectGroup>
                  {PAGE_SIZE_OPTIONS.map((pageSize) => (
                    <SelectItem key={pageSize} value={`${pageSize}`}>
                      {pageSize}
                    </SelectItem>
                  ))}
                </SelectGroup>
              </SelectContent>
            </Select>
          </div>
        </div>
        <div className='ms-auto flex max-w-full flex-wrap items-center justify-end gap-1 @lg/pagination:gap-1.5'>
          <Button
            variant='ghost'
            className='text-muted-foreground hover:text-foreground disabled:text-muted-foreground/50 size-8 p-0 @max-lg/pagination:hidden'
            onClick={() => table.setPageIndex(0)}
            disabled={!table.getCanPreviousPage()}
          >
            <span className='sr-only'>{t('Go to first page')}</span>
            <DoubleArrowLeftIcon className='h-4 w-4' />
          </Button>
          <Button
            variant='ghost'
            className='text-muted-foreground hover:text-foreground disabled:text-muted-foreground/50 size-8 p-0'
            onClick={() => table.previousPage()}
            disabled={!table.getCanPreviousPage()}
          >
            <span className='sr-only'>{t('Go to previous page')}</span>
            <ChevronLeftIcon className='h-4 w-4' />
          </Button>

          <span className='min-w-0 text-center text-xs tabular-nums @lg/pagination:hidden'>
            {t('Page {{current}} of {{total}}', {
              current: Math.min(currentPage, totalPages),
              total: totalPages,
            })}
          </span>

          {pageNumbers.map((pageNumber, index) => (
            <div
              key={
                pageNumber === '...'
                  ? `before-${pageNumbers[index + 1]}`
                  : pageNumber
              }
              className='flex items-center @max-lg/pagination:hidden'
            >
              {pageNumber === '...' ? (
                <span className='text-muted-foreground/60 px-0.5 text-sm @lg/pagination:px-1'>
                  ...
                </span>
              ) : (
                <Button
                  aria-current={currentPage === pageNumber ? 'page' : undefined}
                  aria-label={t('Go to page {{page}}', { page: pageNumber })}
                  variant='ghost'
                  className={cn(
                    'h-8 min-w-8 px-2 tabular-nums',
                    currentPage === pageNumber
                      ? 'bg-(--citrus) text-(--citrus-ink) hover:bg-(--citrus) hover:text-(--citrus-ink) font-semibold'
                      : 'text-muted-foreground hover:text-foreground'
                  )}
                  onClick={() => table.setPageIndex((pageNumber as number) - 1)}
                >
                  {pageNumber}
                </Button>
              )}
            </div>
          ))}

          <Button
            variant='ghost'
            className='text-muted-foreground hover:text-foreground disabled:text-muted-foreground/50 size-8 p-0'
            onClick={() => table.nextPage()}
            disabled={!table.getCanNextPage()}
          >
            <span className='sr-only'>{t('Go to next page')}</span>
            <ChevronRightIcon className='h-4 w-4' />
          </Button>
          <Button
            variant='ghost'
            className='text-muted-foreground hover:text-foreground disabled:text-muted-foreground/50 size-8 p-0 @max-lg/pagination:hidden'
            onClick={() => table.setPageIndex(table.getPageCount() - 1)}
            disabled={!table.getCanNextPage()}
          >
            <span className='sr-only'>{t('Go to last page')}</span>
            <DoubleArrowRightIcon className='h-4 w-4' />
          </Button>
        </div>
      </div>
    </nav>
  )
}
