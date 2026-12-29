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
import { ArrowUpRight } from 'lucide-react'
import { memo, useId, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { getLobeIcon } from '@/lib/lobe-icon'

import { DEFAULT_TOKEN_UNIT, FILTER_ALL, QUOTA_TYPES } from '../constants'
import {
  getDynamicDisplayGroupRatio,
  getDynamicPricingSummary,
  getExpressionBillingLabel,
} from '../lib/dynamic-price'
import { getModelQuotaType, parseTags } from '../lib/filters'
import { formatPrice, formatRequestPrice } from '../lib/price'
import type { PricingModel, TokenUnit } from '../types'
import { ModelBillingModeBadge } from './model-billing-mode-badge'
import {
  ModelPerfBadge,
  type ModelPerfBadgeData,
  type ModelPerfBadgeProps,
} from './model-perf-badge'

export interface ModelCardProps {
  model: PricingModel
  onClick: () => void
  priceRate?: number
  usdExchangeRate?: number
  tokenUnit?: TokenUnit
  showRechargePrice?: boolean
  selectedGroup?: string
  perf?: ModelPerfBadgeData
  perfStatus?: ModelPerfBadgeProps['status']
}

export const ModelCard = memo(function ModelCard(props: ModelCardProps) {
  const { t } = useTranslation()
  const modelLabel = useId()
  const tokenUnit = props.tokenUnit ?? DEFAULT_TOKEN_UNIT
  const priceRate = props.priceRate ?? 1
  const usdExchangeRate = props.usdExchangeRate ?? 1
  const showRechargePrice = props.showRechargePrice ?? false
  const isTokenBased = getModelQuotaType(props.model) === QUOTA_TYPES.TOKEN
  const tokenUnitLabel = tokenUnit === 'K' ? '1K' : '1M'
  const tags = parseTags(props.model.tags)
  const groups = props.model.enable_groups || []
  const modelIconKey = props.model.icon || props.model.vendor_icon
  const modelIcon = modelIconKey ? getLobeIcon(modelIconKey, 28) : null
  const initial = props.model.model_name?.charAt(0).toUpperCase() || '?'
  const isDynamicPricing =
    props.model.billing_mode === 'tiered_expr' &&
    Boolean(props.model.billing_expr)
  const hasCachedPrice = isTokenBased && props.model.cache_ratio != null
  const dynamicSummary = isDynamicPricing
    ? getDynamicPricingSummary(props.model, {
        tokenUnit,
        showRechargePrice,
        priceRate,
        usdExchangeRate,
        groupRatioMultiplier: getDynamicDisplayGroupRatio(
          props.model,
          props.selectedGroup
        ),
      })
    : null

  const primaryGroup =
    props.selectedGroup &&
    props.selectedGroup !== FILTER_ALL &&
    groups.includes(props.selectedGroup)
      ? props.selectedGroup
      : undefined
  const bottomTags = tags.slice(0, 2)
  const hiddenCount = Math.max(tags.length - 2, 0)

  const priceLabel =
    'text-muted-foreground min-w-0 text-xs leading-5 wrap-anywhere'
  const priceValue =
    'text-foreground block text-base leading-6 font-semibold tabular-nums'
  let priceSummary: ReactNode
  let showUnit = isTokenBased
  if (dynamicSummary) {
    const visibleEntries = [
      ...dynamicSummary.primaryEntries,
      ...dynamicSummary.secondaryEntries.filter(
        (entry) => entry.field === 'cacheReadPrice'
      ),
    ]
    showUnit =
      isTokenBased &&
      !dynamicSummary.isSpecialExpression &&
      visibleEntries.length > 0
    if (dynamicSummary.isSpecialExpression) {
      priceSummary = (
        <span className='text-amber-700 dark:text-amber-300'>
          {t('Special billing expression')}
        </span>
      )
    } else if (visibleEntries.length > 0) {
      priceSummary = (
        <>
          {visibleEntries.map((entry) => (
            <span key={entry.key} className={priceLabel}>
              {t(entry.shortLabel)}{' '}
              <span className={priceValue}>{entry.formatted}</span>
            </span>
          ))}
        </>
      )
    } else {
      priceSummary = (
        <span className='text-muted-foreground text-sm'>
          {t(getExpressionBillingLabel(props.model.billing_expr || ''))}
        </span>
      )
    }
  } else if (isTokenBased) {
    const fields = [
      { type: 'input', label: t('Input') },
      { type: 'output', label: t('Output') },
      { type: 'cache', label: t('Cached') },
    ] as const
    priceSummary = fields.map((field) => {
      if (field.type === 'cache' && !hasCachedPrice) return null
      const price = formatPrice(
        props.model,
        field.type,
        tokenUnit,
        showRechargePrice,
        priceRate,
        usdExchangeRate,
        props.selectedGroup
      )
      return (
        <span key={field.type} className={priceLabel}>
          {field.label} <span className={priceValue}>{price}</span>
        </span>
      )
    })
  } else {
    const price = formatRequestPrice(
      props.model,
      showRechargePrice,
      priceRate,
      usdExchangeRate,
      props.selectedGroup
    )
    priceSummary = (
      <span className={priceLabel}>
        {t('Per request')} <span className={priceValue}>{price}</span>
      </span>
    )
  }

  return (
    <article
      aria-labelledby={modelLabel}
      className='group bg-card hover:border-primary/50 relative flex min-w-0 flex-col rounded-lg border p-4 transition-colors motion-reduce:transition-none sm:p-6'
    >
      <div className='flex items-start gap-3'>
        <span
          aria-hidden
          className='text-primary mt-0.5 flex size-8 shrink-0 items-center justify-center font-semibold'
        >
          {modelIcon || initial}
        </span>
        <div className='min-w-0 flex-1'>
          <h2
            id={modelLabel}
            className='text-base leading-snug font-semibold tracking-tight [overflow-wrap:anywhere] sm:text-lg'
          >
            <button
              type='button'
              onClick={props.onClick}
              className='relative z-10 text-start wrap-anywhere underline-offset-4 hover:underline'
            >
              {props.model.model_name}
            </button>
          </h2>
          <div className='text-muted-foreground mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs wrap-anywhere'>
            {props.model.vendor_name && <span>{props.model.vendor_name}</span>}
            <ModelBillingModeBadge model={props.model} />
          </div>
        </div>
        <CopyButton
          value={props.model.model_name}
          tooltip={t('Copy model name')}
          className='text-muted-foreground hover:text-foreground relative z-10 size-9'
        />
      </div>

      {props.model.description && (
        <p className='text-muted-foreground mt-3 line-clamp-2 text-sm leading-relaxed wrap-anywhere'>
          {props.model.description}
        </p>
      )}

      <div className='text-muted-foreground mt-2 flex flex-1 flex-wrap items-start gap-x-3 gap-y-1 text-xs leading-5 wrap-anywhere'>
        {primaryGroup && <span>{primaryGroup}</span>}
        {Array.from(bottomTags, (item) => (
          <span key={item}>{item}</span>
        ))}
        {hiddenCount > 0 && <span>+{hiddenCount}</span>}
      </div>

      <div className='mt-4 flex flex-wrap items-end gap-x-4 gap-y-2 sm:gap-x-6'>
        {priceSummary}
        {showUnit && (
          <span className='text-muted-foreground ml-auto text-xs leading-6'>
            / {tokenUnitLabel}
          </span>
        )}
      </div>

      <div className='mt-4 flex flex-wrap items-center justify-between gap-2 border-t pt-3'>
        <ModelPerfBadge perf={props.perf} status={props.perfStatus} />
        <button
          type='button'
          aria-describedby={modelLabel}
          onClick={props.onClick}
          className='text-primary focus-visible:after:ring-ring ml-auto inline-flex min-h-9 items-center gap-1.5 text-sm font-medium after:absolute after:inset-0 after:rounded-lg focus-visible:outline-none focus-visible:after:ring-2'
        >
          {t('Details')}
          <ArrowUpRight className='size-4 motion-safe:transition-transform motion-safe:group-hover:translate-x-0.5 motion-safe:group-hover:-translate-y-0.5' />
        </button>
      </div>
    </article>
  )
})
