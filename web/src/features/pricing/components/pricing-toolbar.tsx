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
import {
  ArrowUpDown,
  Check,
  SlidersHorizontal,
  Grid2X2,
  Table2,
} from 'lucide-react'
import { useCallback } from 'react'
import { useTranslation } from 'react-i18next'

import {
  sideDrawerContentClassName,
  sideDrawerFormClassName,
  sideDrawerHeaderClassName,
} from '@/components/drawer-layout'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
  SheetTrigger,
  SheetClose,
  SheetFooter,
} from '@/components/ui/sheet'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { cn } from '@/lib/utils'

import {
  VIEW_MODES,
  getSortLabels,
  type SortOption,
  type ViewMode,
} from '../constants'
import type {
  PricingGroups,
  PricingModel,
  PricingVendor,
  TokenUnit,
} from '../types'
import { GroupSelector } from './group-selector'
import { PricingSidebar } from './pricing-sidebar'
import { VendorSwitcher } from './vendor-switcher'

type SegmentOption = {
  value: string
  label?: string
  icon?: React.ComponentType<{ className?: string }>
  tooltip?: string
}

export interface PricingToolbarProps {
  filteredCount: number
  totalCount?: number
  sortBy: string
  onSortChange: (value: string) => void
  tokenUnit: TokenUnit
  onTokenUnitChange: (value: TokenUnit) => void
  showRechargePrice: boolean
  onRechargePriceChange: (value: boolean) => void
  viewMode: ViewMode
  onViewModeChange: (value: ViewMode) => void
  quotaTypeFilter: string
  endpointTypeFilter: string
  vendorFilter: string
  groupFilter: string
  tagFilter: string
  onQuotaTypeChange: (value: string) => void
  onEndpointTypeChange: (value: string) => void
  onVendorChange: (value: string) => void
  onGroupChange: (value: string) => void
  onTagChange: (value: string) => void
  vendors: PricingVendor[]
  groups: string[]
  groupRatios?: Record<string, number>
  usableGroup?: PricingGroups
  tags: string[]
  models: PricingModel[]
  hasActiveFilters: boolean
  activeFilterCount: number
  onClearFilters: () => void
}

function SegmentedControl(props: {
  options: SegmentOption[]
  value: string
  onChange: (value: string) => void
  ariaLabel: string
}) {
  return (
    <div
      role='group'
      aria-label={props.ariaLabel}
      className='bg-muted inline-flex min-h-10 max-w-full flex-wrap items-center rounded-lg p-0.5'
    >
      {props.options.map((option) => {
        const Icon = option.icon
        const isActive = option.value === props.value
        const button = (
          <button
            key={option.value}
            type='button'
            onClick={() => props.onChange(option.value)}
            aria-pressed={isActive}
            aria-label={option.label ?? option.tooltip}
            className={cn(
              'inline-flex min-h-9 items-center justify-center rounded-md text-[13px] font-medium transition-colors motion-reduce:transition-none',
              Icon && !option.label ? 'w-10' : 'gap-1.5 px-2.5',
              isActive
                ? 'bg-card text-foreground shadow-sm'
                : 'text-muted-foreground hover:text-foreground'
            )}
          >
            {Icon && <Icon className='size-4' />}
            {option.label}
          </button>
        )

        if (!option.tooltip) {
          return button
        }

        return (
          <Tooltip key={option.value}>
            <TooltipTrigger render={button} />
            <TooltipContent side='bottom' className='text-xs'>
              {option.tooltip}
            </TooltipContent>
          </Tooltip>
        )
      })}
    </div>
  )
}

export function PricingToolbar(props: PricingToolbarProps) {
  const { t } = useTranslation()
  const sortLabels = getSortLabels(t)

  const handleTokenUnitChange = useCallback(
    (value: string) => props.onTokenUnitChange(value as TokenUnit),
    [props]
  )

  const handleViewModeChange = useCallback(
    (value: string) => props.onViewModeChange(value as ViewMode),
    [props]
  )

  const handleRechargePriceChange = useCallback(
    (value: string) => props.onRechargePriceChange(value === 'recharge'),
    [props]
  )

  return (
    <div className='mb-5 flex flex-col gap-4'>
      <GroupSelector
        groups={props.groups}
        models={props.models}
        groupRatios={props.groupRatios}
        usableGroup={props.usableGroup}
        value={props.groupFilter}
        onChange={props.onGroupChange}
      />
      <Sheet>
        <div className='flex flex-wrap items-start justify-between gap-2 border-b pb-4'>
          <VendorSwitcher
            models={props.models}
            vendors={props.vendors}
            value={props.vendorFilter}
            onChange={props.onVendorChange}
          />
          <SheetTrigger
            render={
              <Button
                type='button'
                variant='outline'
                aria-label={t('Filter')}
                className='bg-card ms-auto h-10 gap-2 rounded-full px-4'
              />
            }
          >
            <SlidersHorizontal className='size-4' />
            {t('Filter')}
            {props.activeFilterCount > 0 && (
              <Badge className='size-5 justify-center rounded-full p-0 text-xs'>
                {props.activeFilterCount}
              </Badge>
            )}
          </SheetTrigger>
        </div>
        <SheetContent
          side='right'
          className={sideDrawerContentClassName('sm:max-w-md')}
        >
          <SheetHeader className={sideDrawerHeaderClassName('pr-12 sm:pr-12')}>
            <SheetTitle>{t('Filter')}</SheetTitle>
            <SheetDescription>
              {t('Filter models by provider, group, type, endpoint, and tags.')}
            </SheetDescription>
          </SheetHeader>
          <div className={sideDrawerFormClassName('gap-0')}>
            <PricingSidebar
              quotaTypeFilter={props.quotaTypeFilter}
              endpointTypeFilter={props.endpointTypeFilter}
              vendorFilter={props.vendorFilter}
              groupFilter={props.groupFilter}
              tagFilter={props.tagFilter}
              onQuotaTypeChange={props.onQuotaTypeChange}
              onEndpointTypeChange={props.onEndpointTypeChange}
              onVendorChange={props.onVendorChange}
              onGroupChange={props.onGroupChange}
              onTagChange={props.onTagChange}
              vendors={props.vendors}
              groups={props.groups}
              groupRatios={props.groupRatios}
              usableGroup={props.usableGroup}
              tags={props.tags}
              models={props.models}
              hasActiveFilters={props.hasActiveFilters}
              onClearFilters={props.onClearFilters}
            />
          </div>
          <SheetFooter className='flex-row items-center justify-between gap-3 border-t'>
            <span
              className='text-muted-foreground text-sm tabular-nums'
              aria-live='polite'
            >
              {props.filteredCount.toLocaleString()}{' '}
              {props.filteredCount === 1 ? t('model') : t('models')}
            </span>
            <SheetClose render={<Button className='h-10 px-6' />}>
              {t('Done')}
            </SheetClose>
          </SheetFooter>
        </SheetContent>
      </Sheet>
      <div className='flex flex-wrap items-center justify-between gap-3'>
        <div className='flex flex-wrap items-center gap-3'>
          <div
            aria-live='polite'
            aria-atomic='true'
            className='text-muted-foreground inline-flex items-baseline gap-1.5 text-sm'
          >
            <strong className='text-foreground text-lg tabular-nums'>
              {props.filteredCount.toLocaleString()}
            </strong>
            {props.totalCount != null &&
              props.filteredCount !== props.totalCount && (
                <span className='tabular-nums'>
                  / {props.totalCount.toLocaleString()}
                </span>
              )}
            {props.filteredCount === 1 ? t('model') : t('models')}
          </div>
          {props.hasActiveFilters && (
            <Button
              variant='link'
              size='sm'
              onClick={props.onClearFilters}
              className='px-0'
            >
              {t('Clear filters')}
            </Button>
          )}
        </div>

        <div className='contents md:flex md:max-w-full md:flex-wrap md:items-center md:gap-2'>
          <div className='flex max-w-full flex-wrap items-center gap-2 max-md:order-last max-md:w-full'>
            <SegmentedControl
              options={[
                { value: 'standard', label: t('Standard') },
                { value: 'recharge', label: t('Recharge') },
              ]}
              value={props.showRechargePrice ? 'recharge' : 'standard'}
              onChange={handleRechargePriceChange}
              ariaLabel={t('Price display mode')}
            />
            <SegmentedControl
              options={[
                { value: 'M', label: '/1M' },
                { value: 'K', label: '/1K' },
              ]}
              value={props.tokenUnit}
              onChange={handleTokenUnitChange}
              ariaLabel={t('Token unit')}
            />
            <DropdownMenu modal={false}>
              <DropdownMenuTrigger
                render={
                  <Button
                    type='button'
                    variant='outline'
                    size='sm'
                    className='bg-card h-auto min-h-10 max-w-full gap-1.5 px-3 text-start text-[13px] whitespace-normal'
                  />
                }
              >
                <ArrowUpDown className='size-3.5' />
                <span>
                  {sortLabels[props.sortBy as SortOption] || t('Sort')}
                </span>
              </DropdownMenuTrigger>
              <DropdownMenuContent
                align='end'
                className='w-64 max-w-[calc(100vw-2rem)]'
              >
                {Object.entries(sortLabels).map(([value, label]) => (
                  <DropdownMenuItem
                    key={value}
                    onClick={() => props.onSortChange(value)}
                    className='gap-2'
                  >
                    <Check
                      className={cn(
                        'size-4 shrink-0',
                        props.sortBy === value ? 'opacity-100' : 'opacity-0'
                      )}
                    />
                    {label}
                  </DropdownMenuItem>
                ))}
              </DropdownMenuContent>
            </DropdownMenu>
          </div>

          <SegmentedControl
            options={[
              {
                value: VIEW_MODES.CARD,
                icon: Grid2X2,
                tooltip: t('Card view'),
              },
              {
                value: VIEW_MODES.TABLE,
                icon: Table2,
                tooltip: t('Table view'),
              },
            ]}
            value={props.viewMode}
            onChange={handleViewModeChange}
            ariaLabel={t('View mode')}
          />
        </div>
      </div>
    </div>
  )
}
