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
import { useQuery } from '@tanstack/react-query'
import { Inbox, ChevronLeft, ChevronRight } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { formatTimestamp } from '@/lib/format'
import { useAuthStore } from '@/stores/auth-store'

import { riskGet } from '../api'
import type { EventFilters, EventPage, RiskEvent } from '../types'
import { Details } from './details'
import { Filters } from './filters'
import { sourceRequestId, useRiskLabels } from './labels'
import { ResultBadge, Scores } from './results'

const pageSize = 15

export function Records(props: { permissions: string[]; upstream?: boolean }) {
  const { t } = useTranslation()
  const labels = useRiskLabels()
  const userId = useAuthStore((state) => state.auth.user?.id)
  const [page, setPage] = useState(1)
  const [filters, setFilters] = useState<EventFilters>({})
  const [selected, setSelected] = useState<{
    event: RiskEvent
    button: HTMLElement
  }>()
  const params = {
    ...filters,
    ...(props.upstream ? { result: 'upstream' } : {}),
    p: page,
    page_size: pageSize,
  }
  const query = useQuery({
    queryKey: ['content-risk', 'events', userId, params],
    queryFn: ({ signal }) => riskGet<EventPage>('/events', params, signal),
    retry: false,
    gcTime: 0,
  })
  const events = query.data?.items ?? []
  const total = query.data?.total ?? 0
  const pages = Math.max(1, Math.ceil(total / pageSize))
  const headers = [
    t('Time'),
    t('User'),
    t('Model and path'),
    t('Result'),
    props.upstream ? t('Safety signal') : t('Risk category and score'),
    props.upstream ? t('Request ID') : t('Violations'),
    t('Disposition'),
    t('Actions'),
  ]

  return (
    <div className='space-y-3'>
      <Filters
        upstream={props.upstream}
        onApply={(next) => {
          setFilters(next)
          setPage(1)
        }}
      />
      <div className='overflow-hidden rounded-xl border'>
        <Table className='min-w-235'>
          <TableHeader className='bg-muted/50'>
            <TableRow>
              {headers.map((label) => (
                <TableHead className='text-muted-foreground px-3' key={label}>
                  {label}
                </TableHead>
              ))}
            </TableRow>
          </TableHeader>
          <TableBody>
            {query.isPending && (
              <TableRow>
                <TableCell colSpan={8} className='text-center'>
                  <span role='status'>{t('Loading...')}</span>
                </TableCell>
              </TableRow>
            )}
            {query.isError && (
              <TableRow>
                <TableCell colSpan={8} className='text-center'>
                  <span role='alert' className='text-destructive'>
                    {t('Unable to load review records')}
                  </span>
                  <Button
                    className='ms-2'
                    variant='outline'
                    onClick={() => void query.refetch()}
                  >
                    {t('Retry')}
                  </Button>
                </TableCell>
              </TableRow>
            )}
            {query.isSuccess && !events.length && (
              <TableRow>
                <TableCell colSpan={8}>
                  <div
                    role='status'
                    className='text-muted-foreground flex flex-col items-center gap-2 py-12'
                  >
                    <Inbox aria-hidden className='size-7' />
                    {props.upstream
                      ? t('No upstream safety signals')
                      : t('No review records found')}
                  </div>
                </TableCell>
              </TableRow>
            )}
            {!query.isError &&
              events.map((event) => {
                const [date, time] = formatTimestamp(event.created_at).split(
                  ' '
                )
                return (
                  <TableRow
                    key={event.id}
                    className='[&_td]:px-3 [&_td]:py-2.5'
                  >
                    <TableCell>
                      {date}
                      <p className='text-muted-foreground'>{time}</p>
                    </TableCell>
                    <TableCell className='max-w-36 wrap-anywhere whitespace-normal'>
                      <p className='font-medium'>{event.username}</p>
                      <p className='text-muted-foreground'>#{event.user_id}</p>
                    </TableCell>
                    <TableCell className='max-w-56 wrap-anywhere whitespace-normal'>
                      {event.model}
                      <p className='text-muted-foreground'>{event.path}</p>
                    </TableCell>
                    <TableCell>
                      <ResultBadge event={event} />
                      <p className='text-muted-foreground mt-1'>
                        {event.sent_at ? t('Forwarded') : t('Not sent')}
                      </p>
                    </TableCell>
                    <TableCell className='max-w-60 wrap-anywhere whitespace-normal'>
                      {props.upstream ? event.reason : <Scores event={event} />}
                    </TableCell>
                    <TableCell className='max-w-48 wrap-anywhere whitespace-normal'>
                      {props.upstream ? sourceRequestId(event) : event.count}
                    </TableCell>
                    <TableCell>
                      {labels.status[event.status] ?? event.status}
                      {event.mail_status !== 'none' && (
                        <p className='text-muted-foreground'>
                          {labels.mail[event.mail_status] ?? event.mail_status}
                        </p>
                      )}
                    </TableCell>
                    <TableCell>
                      <Button
                        variant='outline'
                        size='sm'
                        onClick={(e) =>
                          setSelected({ event, button: e.currentTarget })
                        }
                      >
                        {t('Details')}
                      </Button>
                    </TableCell>
                  </TableRow>
                )
              })}
          </TableBody>
        </Table>
      </div>
      {query.isSuccess && (
        <div className='text-muted-foreground flex flex-wrap items-center justify-between gap-2 text-xs'>
          <span>{t('{{total}} records', { total })}</span>
          <div className='flex items-center gap-2'>
            <span>{t('Page {{page}} of {{pages}}', { page, pages })}</span>
            <Button
              variant='outline'
              size='icon-sm'
              aria-label={t('Previous page')}
              disabled={page <= 1 || query.isFetching}
              onClick={() => setPage(page - 1)}
            >
              <ChevronLeft aria-hidden />
            </Button>
            <Button
              variant='outline'
              size='icon-sm'
              aria-label={t('Next page')}
              disabled={page >= pages || query.isFetching}
              onClick={() => setPage(page + 1)}
            >
              <ChevronRight aria-hidden />
            </Button>
          </div>
        </div>
      )}
      {selected && !query.isError && (
        <Details
          event={selected.event}
          permissions={props.permissions}
          returnFocus={selected.button}
          onClose={() => setSelected(undefined)}
        />
      )}
    </div>
  )
}
