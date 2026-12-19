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
import { RotateCcw } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { getLobeIcon } from '@/lib/lobe-icon'
import { cn } from '@/lib/utils'

import { ENDPOINT_TYPES, FILTER_ALL, getEndpointTypeLabels } from '../constants'
import { parseTags } from '../lib/filters'
import type { PricingGroups, PricingModel, PricingVendor } from '../types'
import { CatalogBillingFilter } from './catalog-billing-filter'
import { FilterSection, type FilterOption } from './catalog-filter-section'
import { GroupSelector } from './group-selector'

export interface PricingSidebarProps {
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
  onClearFilters: () => void
  className?: string
}

function countBy(
  models: PricingModel[],
  predicate: (model: PricingModel) => boolean
): number {
  return models.reduce((count, model) => count + (predicate(model) ? 1 : 0), 0)
}

export function PricingSidebar(props: PricingSidebarProps) {
  const { t } = useTranslation()

  const vendorOptions: FilterOption[] = [
    {
      value: FILTER_ALL,
      label: t('All Vendors'),
      count: props.models.length,
    },
    ...props.vendors
      .map((vendor) => ({
        value: vendor.name,
        label: vendor.name,
        count: countBy(
          props.models,
          (model) => model.vendor_name === vendor.name
        ),
        icon: vendor.icon ? getLobeIcon(vendor.icon, 14) : undefined,
      }))
      .filter((vendor) => vendor.count > 0),
  ]

  const tagOptions: FilterOption[] = [
    {
      value: FILTER_ALL,
      label: t('All Tags'),
      count: props.models.length,
    },
    ...props.tags.map((tag) => ({
      value: tag,
      label: tag,
      count: countBy(props.models, (model) =>
        parseTags(model.tags)
          .map((item) => item.toLowerCase())
          .includes(tag.toLowerCase())
      ),
    })),
  ]

  // Preserve the built-in order, then append custom types from visible models.
  const endpointLabels = new Map(Object.entries(getEndpointTypeLabels(t)))
  const endpointCounts = new Map<string, number>([
    [ENDPOINT_TYPES.ALL, props.models.length],
  ])
  for (const model of props.models) {
    const types = new Set(
      model.supported_endpoint_types?.map((type) => type.trim())
    )
    for (const value of types) {
      if (!value || value === ENDPOINT_TYPES.ALL) continue
      if (!endpointLabels.has(value)) endpointLabels.set(value, value)
      endpointCounts.set(value, (endpointCounts.get(value) ?? 0) + 1)
    }
  }
  const endpointOptions: FilterOption[] = [...endpointLabels]
    .filter(([value]) => endpointCounts.has(value))
    .map(([value, label]) => ({
      value,
      label,
      count: endpointCounts.get(value),
    }))

  return (
    <aside
      aria-label={t('Catalog filters')}
      className={cn('min-w-0', props.className)}
    >
      <div className='mb-2 flex min-h-9 items-center justify-between gap-2'>
        <h2 className='text-foreground text-base font-semibold'>
          {t('Filter')}
        </h2>
        <Button
          type='button'
          variant='ghost'
          size='sm'
          onClick={props.onClearFilters}
          disabled={!props.hasActiveFilters}
          className='h-9 gap-1.5 px-2 text-sm'
        >
          <RotateCcw className='size-3.5' />
          {t('Reset')}
        </Button>
      </div>

      {props.hasActiveFilters && (
        <Badge variant='secondary' className='mb-3'>
          {t('Filters active')}
        </Badge>
      )}

      <div className='space-y-1'>
        {props.groups.length > 0 && (
          <div className='border-b pb-4'>
            <h3 className='py-2.5 text-sm font-semibold'>{t('Groups')}</h3>
            <GroupSelector
              compact
              groups={props.groups}
              models={props.models}
              groupRatios={props.groupRatios}
              usableGroup={props.usableGroup}
              value={props.groupFilter}
              onChange={props.onGroupChange}
            />
          </div>
        )}
        <FilterSection
          defaultOpen
          title={t('All Vendors')}
          value={props.vendorFilter}
          options={vendorOptions}
          onChange={props.onVendorChange}
        />
        <FilterSection
          title={t('Model Tags')}
          value={props.tagFilter}
          options={tagOptions}
          onChange={props.onTagChange}
        />
        <CatalogBillingFilter
          collapsible
          models={props.models}
          value={props.quotaTypeFilter}
          onChange={props.onQuotaTypeChange}
        />
        <FilterSection
          title={t('Endpoint Type')}
          value={props.endpointTypeFilter}
          options={endpointOptions}
          onChange={props.onEndpointTypeChange}
        />
      </div>
    </aside>
  )
}
