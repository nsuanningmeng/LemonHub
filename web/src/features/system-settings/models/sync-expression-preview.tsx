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
import { Fragment } from 'react'
import { useTranslation } from 'react-i18next'

import {
  BILLING_PRICING_VARS,
  parseTiersFromExpr,
} from '@/features/pricing/lib/billing-expr'
import {
  getCachePriceLabels,
  getTierCachePricingMode,
} from '@/features/pricing/lib/cache-pricing'
import { formatTierCondition } from '@/features/pricing/lib/pricing-description'

type SyncExpressionPreviewProps = {
  expression: string
  modelName: string
}

export function SyncExpressionPreview({
  expression,
  modelName,
}: SyncExpressionPreviewProps) {
  const { t } = useTranslation()
  const tiers = parseTiersFromExpr(expression)
  const mode = getTierCachePricingMode(tiers, modelName)
  // The source formula also contains any request multipliers. Keep it intact
  // even when its base token prices can be displayed separately.
  const formula = (
    <code className='block text-xs break-all whitespace-pre-wrap'>
      {expression}
    </code>
  )
  if (!tiers.length) return formula
  return (
    <article className='max-h-[min(60vh,32rem)] space-y-2 overflow-y-auto text-xs break-words'>
      <strong>{t('USD price per 1M tokens.')}</strong>
      {tiers.map((tier, index) => {
        const label = tier.label || `${t('Tier')} ${index + 1}`
        const condition = formatTierCondition(tier, t, true)
        return (
          <section
            key={JSON.stringify([label, tier.conditionText])}
            aria-label={label}
            className='border-t pt-2'
          >
            <strong>{label}</strong>
            {condition && <p>{condition}</p>}
            <dl className='grid grid-cols-[1fr_auto] gap-x-2 tabular-nums'>
              {BILLING_PRICING_VARS.map((variable) => {
                const field = variable.field
                if (!field || !tier.configuredPriceFields?.includes(field)) {
                  return null
                }
                return (
                  <Fragment key={field}>
                    <dt>{t(getCachePriceLabels(variable, mode).shortLabel)}</dt>
                    <dd className='text-right'>${String(tier[field])}</dd>
                  </Fragment>
                )
              })}
            </dl>
          </section>
        )
      })}
      {formula}
    </article>
  )
}
