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

import { cn } from '@/lib/utils'

import {
  getExpressionBillingLabel,
  isDynamicPricingModel,
} from '../lib/dynamic-price'
import { isTokenBasedModel } from '../lib/model-helpers'
import type { PricingModel } from '../types'

interface ModelBillingModeBadgeProps {
  model: PricingModel
  className?: string
}

export function ModelBillingModeBadge(props: ModelBillingModeBadgeProps) {
  const { t } = useTranslation()
  let labelKey = 'Per Request'
  if (isDynamicPricingModel(props.model)) {
    labelKey = getExpressionBillingLabel(props.model.billing_expr || '')
  } else if (isTokenBasedModel(props.model)) {
    labelKey = 'Token-based'
  }

  return (
    <span
      className={cn(
        'inline-flex max-w-full items-center rounded-md px-2 py-1 text-xs font-medium wrap-anywhere whitespace-normal',
        labelKey === 'Token-based' && 'bg-accent text-accent-foreground',
        labelKey === 'Per Request' && 'bg-muted text-foreground',
        labelKey === 'Dynamic Pricing' &&
          'bg-amber-100 text-amber-950 dark:bg-amber-950 dark:text-amber-100',
        props.className
      )}
    >
      {t(labelKey)}
    </span>
  )
}
