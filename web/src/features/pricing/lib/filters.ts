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
  SORT_OPTIONS,
  normalizeSortOption,
  FILTER_ALL,
  QUOTA_TYPES,
  QUOTA_TYPE_VALUES,
  ENDPOINT_TYPES,
  type SortOption,
  type QuotaTypeOption,
} from '../constants'
import type { ModelOrder, PricingModel } from '../types'
import { classifyBillingQuotaType } from './billing-expr'
import { getDynamicPricingSummary } from './dynamic-price'
import { isTokenBasedModel } from './model-helpers'
import { calculateTokenPrice } from './price'

// ----------------------------------------------------------------------------
// Filter Utilities
// ----------------------------------------------------------------------------

/**
 * Filter models by search query
 */
export function filterBySearch(
  models: PricingModel[],
  query: string
): PricingModel[] {
  const lowerQuery = query.trim().toLowerCase()
  if (!lowerQuery) return models

  return models.filter(
    (m) =>
      m.model_name?.toLowerCase().includes(lowerQuery) ||
      m.description?.toLowerCase().includes(lowerQuery) ||
      m.tags?.toLowerCase().includes(lowerQuery) ||
      m.supported_endpoint_types?.some((type) =>
        type.toLowerCase().includes(lowerQuery)
      ) ||
      m.vendor_name?.toLowerCase().includes(lowerQuery)
  )
}

/**
 * Filter models by vendor
 */
export function filterByVendor(
  models: PricingModel[],
  vendor: string
): PricingModel[] {
  if (vendor === FILTER_ALL) return models
  return models.filter((m) => m.vendor_name === vendor)
}

/**
 * Filter models by group
 */
export function filterByGroup(
  models: PricingModel[],
  group: string
): PricingModel[] {
  if (group === FILTER_ALL) return models
  return models.filter((m) => m.enable_groups?.includes(group))
}

/** Active pricing category shared by catalog filters and their counts. */
export function getModelQuotaType(
  model: PricingModel
): Exclude<QuotaTypeOption, 'all'> | undefined {
  if (model.billing_mode === 'tiered_expr' && model.billing_expr) {
    const category = classifyBillingQuotaType(model.billing_expr)
    if (category) return category
  }
  // Keep the existing category for expressions outside the display parser's
  // supported grammar; catalog filtering must not reinterpret their billing.
  if (model.quota_type === QUOTA_TYPE_VALUES.TOKEN) return QUOTA_TYPES.TOKEN
  if (model.quota_type === QUOTA_TYPE_VALUES.REQUEST) return QUOTA_TYPES.REQUEST
  return undefined
}

/** Filter models by the active pricing configuration. */
export function filterByQuotaType(
  models: PricingModel[],
  quotaType: string
): PricingModel[] {
  if (quotaType === QUOTA_TYPES.ALL) return models
  return models.filter((model) => getModelQuotaType(model) === quotaType)
}

/**
 * Filter models by endpoint type
 */
export function filterByEndpointType(
  models: PricingModel[],
  endpointType: string
): PricingModel[] {
  if (endpointType === ENDPOINT_TYPES.ALL) return models
  return models.filter((m) =>
    m.supported_endpoint_types?.some((type) => type.trim() === endpointType)
  )
}

type SortPriceKind = 'input' | 'output' | 'request'

const PRICE_SORTS: Partial<
  Record<SortOption, { kind: SortPriceKind; dir: 1 | -1 }>
> = {
  [SORT_OPTIONS.INPUT_PRICE_LOW]: { kind: 'input', dir: 1 },
  [SORT_OPTIONS.INPUT_PRICE_HIGH]: { kind: 'input', dir: -1 },
  [SORT_OPTIONS.OUTPUT_PRICE_LOW]: { kind: 'output', dir: 1 },
  [SORT_OPTIONS.OUTPUT_PRICE_HIGH]: { kind: 'output', dir: -1 },
  [SORT_OPTIONS.REQUEST_PRICE_LOW]: { kind: 'request', dir: 1 },
  [SORT_OPTIONS.REQUEST_PRICE_HIGH]: { kind: 'request', dir: -1 },
}

/** Base USD prices from the same validated coefficients the cards display. */
function getSortPrice(
  model: PricingModel,
  kind: SortPriceKind
): number | undefined {
  const summary = getDynamicPricingSummary(model, { tokenUnit: 'M' })
  let price: number | undefined
  if (summary) {
    // Unknown expressions have no sortable price. Never fall back to legacy
    // ratios for a model whose billing contract is an expression.
    if (kind === 'request') return undefined
    const field = kind === 'input' ? 'inputPrice' : 'outputPrice'
    if (summary.tier?.configuredPriceFields?.includes(field)) {
      price = Number(summary.tier[field])
    }
  } else if (kind === 'request') {
    price = isTokenBasedModel(model) ? undefined : model.model_price
  } else if (isTokenBasedModel(model)) {
    price = calculateTokenPrice(model, kind, 1)
  }
  return typeof price === 'number' && Number.isFinite(price) && price >= 0
    ? price
    : undefined
}

/** Sort by the requested price kind, with unavailable prices last in either direction. */
export function sortModels(
  models: PricingModel[],
  sortBy: string,
  modelOrder?: ModelOrder
): PricingModel[] {
  const sorted = [...models]
  const normalizedSort = normalizeSortOption(sortBy)
  const priceSort = PRICE_SORTS[normalizedSort]
  if (priceSort) {
    const price = new Map(
      sorted.map((model) => [model, getSortPrice(model, priceSort.kind)])
    )
    sorted.sort((a, b) => {
      const priceA = price.get(a)
      const priceB = price.get(b)
      if (priceA === undefined || priceB === undefined) {
        return Number(priceA === undefined) - Number(priceB === undefined)
      }
      return priceSort.dir * (priceA - priceB)
    })
  } else if (
    normalizedSort === 'recommended' ||
    normalizedSort === 'requests' ||
    normalizedSort === 'tokens'
  ) {
    const order = modelOrder?.[normalizedSort] ?? []
    const rank = new Map(order.map((name, index) => [name, index]))
    sorted.sort(
      (a, b) =>
        (rank.get(a.model_name) ?? order.length) -
          (rank.get(b.model_name) ?? order.length) ||
        a.model_name.localeCompare(b.model_name)
    )
  } else if (normalizedSort === SORT_OPTIONS.NAME) {
    sorted.sort((a, b) =>
      (a.model_name || '').localeCompare(b.model_name || '')
    )
  }
  return sorted
}

/**
 * Apply all filters and sorting to models
 */
export function filterAndSortModels(
  models: PricingModel[],
  filters: {
    search: string
    vendor: string
    group: string
    quotaType: string
    endpointType: string
    tag: string
    sortBy: string
    modelOrder?: ModelOrder
  }
): PricingModel[] {
  let result = filterBySearch(models, filters.search)
  result = filterByVendor(result, filters.vendor)
  result = filterByGroup(result, filters.group)
  result = filterByQuotaType(result, filters.quotaType)
  result = filterByEndpointType(result, filters.endpointType)
  result = filterByTag(result, filters.tag)
  result = sortModels(result, filters.sortBy, filters.modelOrder)

  return result
}

/**
 * Parse tags from comma-separated string
 */
export function parseTags(tagsString?: string): string[] {
  if (!tagsString) return []
  return tagsString
    .split(/[,;|\s]+/)
    .map((t) => t.trim())
    .filter(Boolean)
}

/**
 * Extract all unique tags from models
 */
export function extractAllTags(models: PricingModel[]): string[] {
  const tagSet = new Set<string>()

  models.forEach((model) => {
    if (model.tags) {
      const tags = parseTags(model.tags)
      tags.forEach((tag) => {
        tagSet.add(tag.toLowerCase())
      })
    }
  })

  return [...tagSet].sort((a, b) => a.localeCompare(b))
}

/**
 * Filter models by tag
 */
export function filterByTag(
  models: PricingModel[],
  tag: string
): PricingModel[] {
  if (tag === FILTER_ALL) return models

  const tagLower = tag.toLowerCase()
  return models.filter((m) => {
    if (!m.tags) return false
    const modelTags = parseTags(m.tags).map((t) => t.toLowerCase())
    return modelTags.includes(tagLower)
  })
}
