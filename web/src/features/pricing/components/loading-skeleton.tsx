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
import { useTranslation } from 'react-i18next'

import { Skeleton } from '@/components/ui/skeleton'

import { VIEW_MODES, type ViewMode } from '../constants'

export interface LoadingSkeletonProps {
  viewMode?: ViewMode
}

export function LoadingSkeleton(props: LoadingSkeletonProps) {
  const { t } = useTranslation()
  const viewMode = props.viewMode ?? VIEW_MODES.CARD

  return (
    <div
      className='space-y-6'
      role='status'
      aria-busy='true'
      aria-label={t('Loading models')}
    >
      <div className='flex flex-wrap gap-2'>
        {['a', 'b', 'c', 'd'].map((id) => (
          <Skeleton key={id} className='h-9 w-24 rounded-md' />
        ))}
      </div>
      <Skeleton className='h-10 w-full rounded-md' />
      {viewMode === VIEW_MODES.TABLE ? (
        <TableContentSkeleton />
      ) : (
        <CardContentSkeleton />
      )}
    </div>
  )
}

function CardContentSkeleton() {
  return (
    <div className='grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3'>
      {['first', 'second', 'third', 'fourth', 'fifth', 'sixth'].map((id) => (
        <div
          key={id}
          className='bg-card min-w-0 space-y-4 rounded-lg border p-6'
        >
          <div className='flex items-center gap-3'>
            <Skeleton className='size-8 shrink-0 rounded-md' />
            <div className='min-w-0 flex-1 space-y-2'>
              <Skeleton className='h-5 w-2/3' />
              <Skeleton className='h-3 w-1/3' />
            </div>
          </div>
          <Skeleton className='h-10 w-full' />
          <Skeleton className='h-12 w-3/4' />
          <Skeleton className='h-8 w-full' />
        </div>
      ))}
    </div>
  )
}

function TableContentSkeleton() {
  return (
    <div className='space-y-4'>
      <div className='bg-card divide-y rounded-lg border'>
        {['header', 'first', 'second', 'third', 'fourth', 'fifth', 'sixth'].map(
          (id) => (
            <div
              key={id}
              className='grid grid-cols-[2fr_1fr_1fr] gap-4 px-4 py-5 md:grid-cols-[2fr_1fr_1fr_1fr_1fr]'
            >
              <Skeleton className='h-5' />
              <Skeleton className='h-5' />
              <Skeleton className='h-5' />
              <Skeleton className='hidden h-5 md:block' />
              <Skeleton className='hidden h-5 md:block' />
            </div>
          )
        )}
      </div>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <Skeleton className='h-5 w-32' />
        <Skeleton className='h-8 w-36' />
      </div>
    </div>
  )
}
