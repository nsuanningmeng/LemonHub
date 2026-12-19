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
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { getLobeIcon } from '@/lib/lobe-icon'

import { FILTER_ALL } from '../constants'
import type { PricingVendor, PricingModel } from '../types'

interface VendorSwitcherProps {
  models: PricingModel[]
  vendors: PricingVendor[]
  value: string
  onChange: (value: string) => void
}

export function VendorSwitcher(props: VendorSwitcherProps) {
  const { t } = useTranslation()
  const availableVendors = useMemo(() => {
    const enabled = new Set(props.models.map((model) => model.vendor_name))
    return props.vendors.filter((vendor) => enabled.has(vendor.name))
  }, [props.models, props.vendors])

  if (!availableVendors.length) return null

  return (
    <div
      role='group'
      aria-label={t('Vendor')}
      className='flex min-w-0 basis-full flex-wrap items-center gap-2 sm:flex-1'
    >
      <button
        type='button'
        onClick={() => props.onChange(FILTER_ALL)}
        aria-label={t('All Vendors')}
        aria-pressed={props.value === FILTER_ALL}
        className='bg-card text-foreground hover:bg-muted aria-pressed:border-primary/35 aria-pressed:bg-accent aria-pressed:text-accent-foreground inline-flex min-h-10 items-center rounded-full border px-4 text-sm font-medium transition-colors motion-reduce:transition-none'
      >
        <span className='sm:hidden'>{t('All')}</span>
        <span className='hidden sm:inline'>{t('All Vendors')}</span>
      </button>
      {availableVendors.map((vendor) => (
        <button
          key={vendor.id}
          type='button'
          onClick={() => props.onChange(vendor.name)}
          aria-label={vendor.name}
          title={vendor.name}
          aria-pressed={vendor.name === props.value}
          className='bg-card hover:bg-muted aria-pressed:border-primary/35 aria-pressed:bg-accent aria-pressed:text-accent-foreground inline-flex min-h-10 max-w-full min-w-0 items-center gap-1.5 rounded-full border px-3 py-1 text-sm font-medium transition-colors motion-reduce:transition-none sm:gap-2 sm:px-4'
        >
          {vendor.icon && (
            <span aria-hidden className='shrink-0'>
              {getLobeIcon(vendor.icon, 17)}
            </span>
          )}
          <span className='min-w-0 wrap-anywhere'>{vendor.name}</span>
        </button>
      ))}
    </div>
  )
}
