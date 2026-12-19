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
import { ChevronLeft, ChevronRight } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Progress } from '@/components/ui/progress'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { toIntlLocale } from '@/i18n/languages'

import type { OmniKey } from '../hooks/use-omni-usage'

const pageSize = 10

export function OmniKeyUsage(props: {
  rows: OmniKey[]
  unmetered: boolean
  reference: string
  setReference: (value: string) => void
}) {
  const { t, i18n } = useTranslation()
  const [page, setPage] = useState(1)
  const limit = Number(props.reference)
  const valid = Number.isSafeInteger(limit) && limit > 0
  const pages = Math.ceil(props.rows.length / pageSize)
  const current = Math.min(page, pages)
  const start = (current - 1) * pageSize
  const locale = toIntlLocale(i18n.language)
  const { format } = new Intl.NumberFormat(locale)
  const percent = new Intl.NumberFormat(locale, {
    style: 'percent',
    maximumFractionDigits: 4,
  })

  return (
    <>
      <fieldset className='text-muted-foreground mb-3 flex flex-wrap items-center gap-2 text-xs'>
        <label className='text-foreground flex items-center gap-2 font-medium'>
          {t('Reference TPD per key')}
          <Input
            type='number'
            min={1}
            step={1}
            value={props.reference}
            aria-invalid={!valid}
            onChange={(event) => props.setReference(event.target.value)}
            className='h-8 w-32 tabular-nums'
          />
        </label>
        {!valid && (
          <p role='alert' className='text-destructive'>
            {t('Enter a positive whole number')}
          </p>
        )}
        <p>
          {t(
            'Percentages use local tokens and assume one key per organization. Changing this reference does not affect rate limits.'
          )}
        </p>
      </fieldset>
      <Table aria-label={t('Usage by key')}>
        <TableHeader>
          <TableRow>
            <TableHead>{t('Node')}</TableHead>
            <TableHead>{t('API key')}</TableHead>
            <TableHead className='text-end'>{t('Local tokens')}</TableHead>
            <TableHead className='text-end'>
              {t('Reported / estimated')}
            </TableHead>
            <TableHead className='text-end'>{t('Calls / failed')}</TableHead>
            <TableHead className='text-end'>
              {t('Failed tokens (est.)')}
            </TableHead>
            {props.unmetered && (
              <TableHead className='text-end'>
                {t('Unmetered successes')}
              </TableHead>
            )}
          </TableRow>
        </TableHeader>
        <TableBody>
          {props.rows.slice(start, start + pageSize).map((row) => (
            <TableRow key={row.key_id}>
              <TableCell className='max-w-60 min-w-28 wrap-anywhere whitespace-normal'>
                {row.nodes?.join(', ') || '—'}
                {!row.active && (
                  <p className='text-muted-foreground text-xs'>
                    {t('Disabled or removed')}
                  </p>
                )}
              </TableCell>
              <TableCell>
                <code>{row.key_label}</code>
                <p className='text-muted-foreground flex items-center gap-1 text-xs'>
                  <code className='select-all'>{row.key_id}</code>
                  <CopyButton
                    value={row.key_id}
                    tooltip={t('Copy key ID')}
                    className='size-6'
                    iconClassName='size-3'
                  />
                </p>
              </TableCell>
              <TableCell className='min-w-40 space-y-1 text-end'>
                <p className='flex items-baseline justify-between gap-3'>
                  <strong className='font-semibold'>
                    {format(row.tokens)}
                  </strong>
                  {valid && (
                    <small
                      className={
                        row.tokens >= limit
                          ? 'text-destructive'
                          : 'text-muted-foreground'
                      }
                    >
                      {percent.format(row.tokens / limit)}
                    </small>
                  )}
                </p>
                {valid && (
                  <Progress
                    aria-label={`${t('Local tokens')} · ${row.key_label} · ${row.key_id}`}
                    aria-valuetext={percent.format(row.tokens / limit)}
                    value={Math.min(100, (row.tokens * 100) / limit)}
                    className={
                      row.tokens >= limit
                        ? '[&_[data-slot=progress-indicator]]:bg-destructive'
                        : '[&_[data-slot=progress-indicator]]:bg-success'
                    }
                  />
                )}
              </TableCell>
              <TableCell className='text-end'>
                {format(row.reported_tokens)} / {format(row.estimated_tokens)}
              </TableCell>
              <TableCell className='text-end'>
                {format(row.calls)} / {format(row.failed_calls)}
              </TableCell>
              <TableCell className='text-end'>
                {format(row.failed_tokens)}
              </TableCell>
              {props.unmetered && (
                <TableCell className='text-end'>
                  {format(row.uncounted_calls)}
                </TableCell>
              )}
            </TableRow>
          ))}
        </TableBody>
      </Table>
      {pages > 1 && (
        <nav
          aria-label={t('Usage by key')}
          className='mt-2 flex items-center justify-end gap-3'
        >
          <Button
            size='icon-sm'
            variant='outline'
            disabled={current <= 1}
            onClick={() => setPage(current - 1)}
            aria-label={t('Previous page')}
          >
            <ChevronLeft aria-hidden />
          </Button>
          <p
            aria-live='polite'
            className='text-muted-foreground text-xs tabular-nums'
          >
            {t('Page {{current}} of {{total}}', { current, total: pages })}
          </p>
          <Button
            size='icon-sm'
            variant='outline'
            disabled={current >= pages}
            onClick={() => setPage(current + 1)}
            aria-label={t('Next page')}
          >
            <ChevronRight aria-hidden />
          </Button>
        </nav>
      )}
    </>
  )
}
