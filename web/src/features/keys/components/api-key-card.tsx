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
import type { Row } from '@tanstack/react-table'
import { ArrowRight, ChevronDown, GitBranch, Layers } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import {
  getCellLabel,
  renderCellContent,
} from '@/components/data-table/layout/card-cell-utils'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'

import type { ApiKey } from '../types'
import { ApiKeyQuota } from './api-key-quota'
import { ApiKeyCell } from './api-keys-cells'
import { DataTableRowActions } from './data-table-row-actions'

const summaryFields = new Set([
  'name',
  'key',
  'select',
  'status',
  'quota',
  'actions',
])

export function ApiKeyCard(props: { row: Row<ApiKey> }) {
  const { t } = useTranslation()
  const key = props.row.original
  const cells = props.row.getVisibleCells()
  const fields = new Map(cells.map((cell) => [cell.column.id, cell]))
  const details = cells.filter((cell) => !summaryFields.has(cell.column.id))
  const status = fields.get('status')
  const select = fields.get('select')
  const title = fields.has('name') ? key.name : t('API Key')

  const autoGroups = (key.auto_groups ?? []).filter(Boolean)
  const scopedModelsCount = key.model_limits_enabled
    ? (key.model_limits ?? '')
        .split(',')
        .map((s) => s.trim())
        .filter(Boolean).length
    : 0

  return (
    <article aria-label={title} className='flex min-w-0 flex-1 flex-col gap-3'>
      <div className='flex items-start gap-2'>
        {select && (
          <div className='hidden min-[641px]:block'>
            {renderCellContent(select)}
          </div>
        )}
        <h2 className='min-w-0 flex-1 text-base leading-6 font-semibold wrap-anywhere'>
          {title}
        </h2>
        {status && renderCellContent(status)}
      </div>

      {fields.has('key') && (
        <div className='carbon-inset px-2.5 py-1'>
          <ApiKeyCell apiKey={key} />
        </div>
      )}

      {/* Surface Routing Topology directly on the card face */}
      <div className='flex flex-wrap items-center gap-1.5 text-xs'>
        {autoGroups.length > 0 ? (
          <div className='bg-primary/[0.06] border-primary/20 flex max-w-full min-w-0 flex-wrap items-center gap-1 rounded-md border px-2 py-1'>
            <GitBranch
              className='text-primary size-3 shrink-0'
              aria-hidden='true'
            />
            {autoGroups.slice(0, 3).map((groupName, idx) => (
              <span
                key={groupName}
                className='inline-flex max-w-full items-center gap-1'
              >
                {idx > 0 && (
                  <ArrowRight
                    className='text-muted-foreground size-2.5 shrink-0'
                    aria-hidden='true'
                  />
                )}
                <span className='carbon-mono truncate font-medium'>
                  #{idx + 1} {groupName}
                </span>
              </span>
            ))}
            {autoGroups.length > 3 && (
              <span className='carbon-mono text-muted-foreground'>
                +{autoGroups.length - 3}
              </span>
            )}
          </div>
        ) : (
          <span className='bg-muted/60 text-muted-foreground inline-flex max-w-full items-center gap-1 rounded-md border px-2 py-0.5'>
            <Layers className='size-3 shrink-0' aria-hidden='true' />
            <span className='carbon-mono truncate'>
              {key.group ? key.group : t('Account default')}
            </span>
          </span>
        )}
        {key.model_limits_enabled && scopedModelsCount > 0 && (
          <span className='text-muted-foreground rounded-md border px-2 py-0.5 text-[11px] tabular-nums'>
            {t('{{count}} models scoped', { count: scopedModelsCount })}
          </span>
        )}
      </div>

      {fields.has('quota') && <ApiKeyQuota apiKey={key} layout='card' />}

      <Collapsible className='mt-auto border-t pt-2'>
        <div className='flex flex-wrap items-center justify-between gap-2'>
          {details.length > 0 && (
            <CollapsibleTrigger className='group/details text-muted-foreground hover:text-foreground focus-visible:ring-ring inline-flex min-h-8 items-center gap-1 rounded-md text-sm font-medium focus-visible:ring-2'>
              {t('Details')}
              <ChevronDown
                aria-hidden='true'
                className='size-4 group-aria-expanded/details:rotate-180 motion-safe:transition-transform'
              />
            </CollapsibleTrigger>
          )}
          <DataTableRowActions row={props.row} />
        </div>
        <CollapsibleContent className='overflow-hidden motion-safe:transition-opacity motion-safe:duration-150 motion-safe:data-[ending-style]:opacity-0 motion-safe:data-[starting-style]:opacity-0'>
          <dl className='grid gap-2 pt-3 text-sm'>
            {details.map((cell) => (
              <div
                key={cell.id}
                className='flex flex-wrap items-center justify-between gap-x-2 gap-y-1'
              >
                <dt className='text-muted-foreground'>{getCellLabel(cell)}</dt>
                <dd className='max-w-full min-w-0 ps-1.5 wrap-anywhere'>
                  {renderCellContent(cell)}
                </dd>
              </div>
            ))}
          </dl>
        </CollapsibleContent>
      </Collapsible>
    </article>
  )
}
