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

import { Badge } from '@/components/ui/badge'

import type { Score } from '../policy/types'
import type { RiskEvent } from '../types'
import { useRiskLabels } from './labels'

export function OmniOmission(props: { scores?: Score[]; fallback?: string }) {
  const { t } = useTranslation()
  // All retained chunks report the same gap in the original input.
  const bytes = props.scores?.find(
    (s) => s.provider === 'omni' && (s.omni_omitted_bytes ?? 0) > 0
  )?.omni_omitted_bytes
  if (!bytes) return props.fallback ?? null
  return (
    <p className='text-xs font-medium text-amber-800 tabular-nums dark:text-amber-300'>
      {t('Omni skipped {{bytes}} bytes in the middle of the input.', {
        bytes: bytes.toLocaleString(),
      })}
    </p>
  )
}

export function ResultBadge(props: { event: RiskEvent }) {
  const labels = useRiskLabels()
  const value = props.event.result
  if (value === 'block') {
    return <Badge variant='destructive'>{labels.result.block}</Badge>
  }
  if (value === 'pass') {
    return (
      <Badge className='bg-emerald-500/10 text-emerald-800 dark:text-emerald-300'>
        {labels.result.pass}
      </Badge>
    )
  }
  return (
    <Badge className='bg-amber-500/10 text-amber-900 dark:text-amber-300'>
      {labels.result[value] ?? value}
    </Badge>
  )
}

export function Scores(props: { event: RiskEvent }) {
  const scores = props.event.details?.scores ?? []
  if (!scores.length) return <span>{props.event.direction || '—'}</span>
  const selected = new Map<string, number>()
  for (const score of scores) {
    const name = [score.direction, score.provider].filter(Boolean).join(' · ')
    selected.set(name, Math.max(selected.get(name) ?? 0, score.value))
  }
  return (
    <ul className='space-y-1'>
      {Array.from(selected, ([name, value]) => (
        <li key={name} className='flex items-baseline justify-between gap-2'>
          <span className='wrap-anywhere'>{name}</span>
          <span className='font-mono'>{value.toFixed(3)}</span>
        </li>
      ))}
    </ul>
  )
}
