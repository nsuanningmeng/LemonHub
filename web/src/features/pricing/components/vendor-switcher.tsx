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
import { cn } from '@/lib/utils'

import { FILTER_ALL, MAX_FILTER_ITEMS } from '../constants'
import type { PricingVendor, PricingModel } from '../types'

interface VendorSwitcherProps {
  models: PricingModel[]
  vendors: PricingVendor[]
  value: string
  onChange: (value: string) => void
}

export function VendorSwitcher(props: VendorSwitcherProps) {
  const { t } = useTranslation()
  const shortcuts = useMemo(() => {
    const enabled = new Set(props.models.map((model) => model.vendor_name))
    const vendors = props.vendors.filter((vendor) => enabled.has(vendor.name))
    const visible = vendors.slice(0, MAX_FILTER_ITEMS)
    const selected = vendors.find((vendor) => vendor.name === props.value)
    if (selected && !visible.includes(selected)) {
      visible[MAX_FILTER_ITEMS - 1] = selected
    }
    return visible
  }, [props.models, props.vendors, props.value])

  if (!shortcuts.length) return null

  return (
    <div
      role='group'
      aria-label={t('Vendor')}
      className='flex min-w-0 flex-1 flex-wrap items-center gap-2'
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
      {shortcuts.map((vendor, index) => (
        <button
          key={vendor.id}
          type='button'
          onClick={() => props.onChange(vendor.name)}
          aria-label={vendor.name}
          title={vendor.name}
          aria-pressed={vendor.name === props.value}
          className={cn(
            'bg-card hover:bg-muted inline-flex min-h-10 min-w-0 items-center gap-2 rounded-full border px-4 py-1 text-sm font-medium transition-colors aria-pressed:border-primary/35 aria-pressed:bg-accent aria-pressed:text-accent-foreground motion-reduce:transition-none',
            vendor.icon && 'max-sm:size-10 max-sm:justify-center max-sm:px-0',
            index >= 2 && 'hidden aria-pressed:inline-flex md:inline-flex'
          )}
        >
          {vendor.icon && (
            <span aria-hidden className='shrink-0'>
              {getLobeIcon(vendor.icon, 17)}
            </span>
          )}
          <span
            className={cn('wrap-anywhere', vendor.icon && 'max-sm:sr-only')}
          >
            {vendor.name}
          </span>
        </button>
      ))}
    </div>
  )
}
