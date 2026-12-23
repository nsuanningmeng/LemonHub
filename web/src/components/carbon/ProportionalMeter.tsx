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
import { cn } from '@/lib/utils'

export interface MeterSegment {
  id: string
  label: string
  value: number
  formattedValue: string
  tone?: 'primary' | 'citrus' | 'info' | 'warning' | 'muted'
}

export interface ProportionalMeterProps {
  segments: MeterSegment[]
  total?: number
  ariaLabel: string
  showLegend?: boolean
  className?: string
}

const TONE_BG: Record<NonNullable<MeterSegment['tone']>, string> = {
  primary: 'bg-primary',
  citrus: 'bg-[var(--carbon-signal)]',
  info: 'bg-info',
  warning: 'bg-warning',
  muted: 'bg-muted-foreground/35',
}

export function ProportionalMeter(props: ProportionalMeterProps) {
  const positiveSegments = props.segments.filter((item) => item.value > 0)
  const computedSum = positiveSegments.reduce(
    (sum, item) => sum + item.value,
    0
  )
  const denominator =
    props.total && props.total > computedSum ? props.total : computedSum

  return (
    <div className={cn('flex min-w-0 flex-col gap-2', props.className)}>
      <div
        role='img'
        aria-label={props.ariaLabel}
        className='carbon-meter-track gap-0.5'
      >
        {denominator > 0 &&
          positiveSegments.map((segment) => {
            const pct = Math.max(
              2,
              Math.min(100, (segment.value / denominator) * 100)
            )
            const tone = segment.tone ?? 'primary'
            return (
              <div
                key={segment.id}
                style={{ width: `${pct}%` }}
                className={cn(
                  'carbon-meter-segment first:rounded-s-full last:rounded-e-full',
                  TONE_BG[tone]
                )}
              />
            )
          })}
      </div>

      {props.showLegend !== false && props.segments.length > 0 && (
        <div className='flex flex-wrap items-center gap-x-4 gap-y-1 text-xs'>
          {props.segments.map((segment) => {
            const tone = segment.tone ?? 'primary'
            return (
              <div
                key={segment.id}
                className='inline-flex min-w-0 items-center gap-1.5'
              >
                <span
                  aria-hidden='true'
                  className={cn('size-2 shrink-0 rounded-xs', TONE_BG[tone])}
                />
                <span className='text-muted-foreground truncate'>
                  {segment.label}
                </span>
                <span className='carbon-mono text-foreground font-semibold'>
                  {segment.formattedValue}
                </span>
              </div>
            )
          })}
        </div>
      )}
    </div>
  )
}
