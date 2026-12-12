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
import type { ColumnDef } from '@tanstack/react-table'
import { useTranslation } from 'react-i18next'

import { getLobeIcon } from '@/lib/lobe-icon'

import { DEFAULT_TOKEN_UNIT } from '../constants'
import {
  getDynamicDisplayGroupRatio,
  getDynamicPricingSummary,
  getExpressionBillingLabel,
} from '../lib/dynamic-price'
import { parseTags } from '../lib/filters'
import { isTokenBasedModel } from '../lib/model-helpers'
import { formatPrice, formatRequestPrice } from '../lib/price'
import type { PricingModel, TokenUnit } from '../types'
import { ModelBillingModeBadge } from './model-billing-mode-badge'

// ----------------------------------------------------------------------------
// Pricing Table Columns
// ----------------------------------------------------------------------------

export interface PricingColumnsOptions {
  tokenUnit?: TokenUnit
  priceRate?: number
  usdExchangeRate?: number
  showRechargePrice?: boolean
  selectedGroup?: string
  onModelClick?: (modelName: string) => void
}

function metadata(items: string[] | undefined) {
  return (
    <span className='text-muted-foreground block text-xs leading-relaxed wrap-anywhere whitespace-normal'>
      {items?.join(', ') || '—'}
    </span>
  )
}

export function usePricingColumns(
  options: PricingColumnsOptions = {}
): ColumnDef<PricingModel>[] {
  const { t } = useTranslation()
  const {
    tokenUnit = DEFAULT_TOKEN_UNIT,
    priceRate = 1,
    usdExchangeRate = 1,
    showRechargePrice = false,
    selectedGroup,
  } = options

  const tokenUnitLabel = tokenUnit === 'K' ? '1K' : '1M'

  return [
    // Model column
    {
      accessorKey: 'model_name',
      meta: { label: t('Model') },
      header: t('Model'),
      enableSorting: false,
      cell: ({ row }) => {
        const model = row.original
        const modelIconKey = model.icon || model.vendor_icon
        const modelIcon = modelIconKey ? getLobeIcon(modelIconKey, 20) : null

        return (
          <div className='flex max-w-full min-w-0 items-center gap-2'>
            {modelIcon && (
              <span className='hidden shrink-0 min-[360px]:block' aria-hidden>
                {modelIcon}
              </span>
            )}
            {options.onModelClick ? (
              <button
                className='hover:text-primary text-left text-sm font-semibold wrap-anywhere whitespace-normal'
                type='button'
                onClick={(event) => {
                  event.stopPropagation()
                  options.onModelClick?.(model.model_name)
                }}
              >
                {model.model_name}
              </button>
            ) : (
              <span className='text-sm font-semibold wrap-anywhere whitespace-normal'>
                {model.model_name}
              </span>
            )}
          </div>
        )
      },
      minSize: 240,
    },

    // Type column
    {
      accessorKey: 'quota_type',
      header: t('Type'),
      cell: ({ row }) => (
        <ModelBillingModeBadge model={row.original} className='-ml-1.5' />
      ),
      size: 110,
      enableSorting: false,
    },

    // Price column
    {
      accessorKey: 'price',
      meta: { label: t('Price') },
      header: t('Price'),
      cell: ({ row }) => {
        const model = row.original
        const dynamicSummary = getDynamicPricingSummary(model, {
          tokenUnit,
          showRechargePrice,
          priceRate,
          usdExchangeRate,
          groupRatioMultiplier: getDynamicDisplayGroupRatio(
            model,
            selectedGroup
          ),
        })

        if (dynamicSummary) {
          if (dynamicSummary.isSpecialExpression) {
            return (
              <div className='max-w-full min-w-0'>
                <div className='text-xs font-medium text-amber-700 dark:text-amber-300'>
                  {t('Special billing expression')}
                </div>
                <div className='text-muted-foreground text-[11px]'>
                  {t('Unable to parse structured pricing')}
                </div>
              </div>
            )
          }

          const primaryEntries = dynamicSummary.primaryEntries.slice(0, 2)
          if (primaryEntries.length === 0) {
            return (
              <span className='text-muted-foreground text-xs'>
                {t(getExpressionBillingLabel(model.billing_expr || ''))}
              </span>
            )
          }

          return (
            <div className='max-w-full min-w-0'>
              <span className='text-sm font-medium tabular-nums'>
                {primaryEntries.map((entry, index) => (
                  <span key={entry.key}>
                    {index > 0 && (
                      <span className='text-muted-foreground mx-1'>/</span>
                    )}
                    {entry.formatted}
                  </span>
                ))}
              </span>
              <div className='text-muted-foreground flex flex-wrap gap-x-2 text-xs'>
                <span>
                  {t('Prices shown per {{unit}} tokens', {
                    unit: tokenUnitLabel,
                  })}
                </span>
                {dynamicSummary.tierCount > 1 && (
                  <span>
                    {t('{{count}} tiers', { count: dynamicSummary.tierCount })}
                  </span>
                )}
              </div>
            </div>
          )
        }

        const isTokenBased = isTokenBasedModel(model)

        if (isTokenBased) {
          const inputPrice = formatPrice(
            model,
            'input',
            tokenUnit,
            showRechargePrice,
            priceRate,
            usdExchangeRate,
            selectedGroup
          )
          const outputPrice = formatPrice(
            model,
            'output',
            tokenUnit,
            showRechargePrice,
            priceRate,
            usdExchangeRate,
            selectedGroup
          )

          return (
            <div className='max-w-full min-w-0'>
              <span className='text-sm font-medium tabular-nums'>
                {inputPrice}
                <span className='text-muted-foreground mx-1'>/</span>
                <wbr />
                {outputPrice}
              </span>
              <div className='text-muted-foreground text-xs'>
                / {tokenUnitLabel} tokens
              </div>
            </div>
          )
        }

        const price = formatRequestPrice(
          model,
          showRechargePrice,
          priceRate,
          usdExchangeRate,
          selectedGroup
        )

        return (
          <div className='max-w-full min-w-0'>
            <span className='text-sm font-medium tabular-nums'>{price}</span>
            <div className='text-muted-foreground text-xs'>
              / {t('request')}
            </div>
          </div>
        )
      },
      size: 180,
      enableSorting: false,
    },

    // Cached price column (Vercel AI Gateway style)
    {
      id: 'cached_price',
      header: t('Cached'),
      cell: ({ row }) => {
        const model = row.original
        const dynamicSummary = getDynamicPricingSummary(model, {
          tokenUnit,
          showRechargePrice,
          priceRate,
          usdExchangeRate,
          groupRatioMultiplier: getDynamicDisplayGroupRatio(
            model,
            selectedGroup
          ),
        })

        if (dynamicSummary) {
          if (dynamicSummary.isSpecialExpression) {
            return (
              <span className='text-muted-foreground text-xs'>
                {t('Special billing expression')}
              </span>
            )
          }

          const cacheEntry = dynamicSummary.entries.find(
            (entry) => entry.field === 'cacheReadPrice'
          )
          if (!cacheEntry) {
            return <span className='text-muted-foreground/30 text-xs'>—</span>
          }

          return (
            <div className='max-w-full min-w-0'>
              <span className='text-sm font-medium tabular-nums'>
                {cacheEntry.formatted}
              </span>
              <div className='text-muted-foreground text-xs'>
                / {tokenUnitLabel}
              </div>
            </div>
          )
        }

        const isTokenBased = isTokenBasedModel(model)

        if (!isTokenBased || model.cache_ratio == null) {
          return <span className='text-muted-foreground/30 text-xs'>—</span>
        }

        const cachedPrice = formatPrice(
          model,
          'cache',
          tokenUnit,
          showRechargePrice,
          priceRate,
          usdExchangeRate,
          selectedGroup
        )

        return (
          <div className='max-w-full min-w-0'>
            <span className='text-sm font-medium tabular-nums'>
              {cachedPrice}
            </span>
            <div className='text-muted-foreground text-xs'>
              / {tokenUnitLabel}
            </div>
          </div>
        )
      },
      size: 110,
      enableSorting: false,
    },

    {
      accessorKey: 'vendor_name',
      header: t('Vendor'),
      cell: ({ row }) => (
        <span className='text-sm wrap-anywhere whitespace-normal'>
          {row.original.vendor_name || '—'}
        </span>
      ),
      enableSorting: false,
    },
    {
      accessorKey: 'tags',
      header: t('Tags'),
      cell: ({ row }) => metadata(parseTags(row.original.tags)),
      enableSorting: false,
    },
    {
      accessorKey: 'supported_endpoint_types',
      header: t('Endpoints'),
      cell: ({ row }) => metadata(row.original.supported_endpoint_types),
      enableSorting: false,
    },
    {
      accessorKey: 'enable_groups',
      header: t('Groups'),
      cell: ({ row }) =>
        metadata(
          row.original.enable_groups?.map((group) =>
            group === 'auto' ? t('Auto') : group || t('User Group')
          )
        ),
      enableSorting: false,
    },
  ]
}
