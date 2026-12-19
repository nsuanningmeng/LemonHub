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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { formatTimestamp } from '@/lib/format'
import { useAuthStore } from '@/stores/auth-store'

import { riskGet } from '../api'
import type { EventDetails, RiskEvent } from '../types'
import { Actions } from './actions'
import { Evidence } from './evidence'
import { eventTime, sourceRequestId, useRiskLabels } from './labels'
import { OmniOmission, ResultBadge, Scores } from './results'

function EventSummary(props: { detail: EventDetails }) {
  const { t } = useTranslation()
  const labels = useRiskLabels()
  const event = props.detail.event
  const account = props.detail.account
  const scores = event.details?.scores ?? []
  const clippedPass = event.reason === 'omni_clipped'
  const models = [...new Set(scores.map((score) => score.model))].join(', ')
  let reviewMode = '—'
  if (event.mode === 'observe') reviewMode = t('Observation only')
  if (event.mode === 'block') reviewMode = t('Synchronous review')
  const fields = [
    [t('Time'), formatTimestamp(event.created_at)],
    [t('User'), `${event.username} #${event.user_id}`],
    [t('Business model'), event.model],
    [t('Result'), <ResultBadge key='result' event={event} />],
    [t('Risk category and score'), <Scores key='scores' event={event} />],
    [t('Violations'), event.count],
    [t('Disposition'), labels.status[event.status] ?? event.status],
    [t('Email status'), labels.mail[event.mail_status] ?? event.mail_status],
    [t('Level at admission'), labels.level[event.level_before]],
    [t('Review mode'), reviewMode],
    [t('Level after decision'), labels.level[event.level_after]],
    [t('Current risk level'), labels.level[account.level]],
    [t('Admitted at'), eventTime(event.admitted_at)],
    [t('Review started'), eventTime(event.started_at)],
    [t('Decision time'), eventTime(event.decided_at)],
    [t('Deadline'), eventTime(event.deadline)],
    [
      t('Sent upstream'),
      event.sent_at ? eventTime(event.sent_at) : t('Not sent'),
    ],
    [t('Confirmed at'), formatTimestamp(event.confirmed_at)],
    [
      t('Reason'),
      clippedPass ? (
        <OmniOmission
          key='omission'
          scores={scores}
          fallback={t(
            'Omni passed the clipped input without reviewing the middle'
          )}
        />
      ) : (
        event.reason
      ),
    ],
    [t('Channel ID'), event.channel_id],
    [t('Moderation node'), event.node],
    [t('Moderation model'), models],
    [t('Duration'), `${event.duration_ms} ms`],
    [t('Policy'), event.policy ? `${event.policy} · v${event.version}` : '—'],
  ] as const
  return (
    <>
      <dl className='grid grid-cols-2 gap-3 rounded-lg border p-3 text-xs sm:grid-cols-3 lg:grid-cols-4'>
        {fields.map(([label, value]) => (
          <div key={label} className='min-w-0 space-y-1'>
            <dt className='text-muted-foreground'>{label}</dt>
            <dd className='font-medium wrap-anywhere'>
              {value || (value === 0 ? 0 : '—')}
            </dd>
          </div>
        ))}
      </dl>
      {!clippedPass && <OmniOmission scores={scores} />}
      {account.review_unban && (
        <p role='alert' className='text-amber-800 dark:text-amber-300'>
          {t(
            'Recheck the suspension triggered by record {{id}} after correcting the violation count.',
            { id: account.disabled_event_id }
          )}
        </p>
      )}
    </>
  )
}

function Timeline(props: { detail: EventDetails }) {
  const { t } = useTranslation()
  const labels = useRiskLabels()
  const history = props.detail.history ?? []
  const mail = props.detail.mail ?? []
  const delivery: Record<string, string> = {
    warning: t('Warning'),
    disabled: t('Disable account'),
    unban: t('Lift risk suspension'),
  }
  const actions: Record<string, string> = {
    ...labels.action,
    auto_disable: t('Automatic suspension'),
    auto_confirm: t('Automatic confirmation'),
    view: t('Viewed evidence'),
    copy: t('Copied evidence'),
    cleanup: t('Evidence cleanup'),
  }
  return (
    <>
      <section className='space-y-2'>
        <h3 className='font-medium'>{t('Review history')}</h3>
        <ol className='text-muted-foreground space-y-2 text-xs'>
          {!history.length && <li>{t('No review activity yet')}</li>}
          {history.map((log) => (
            <li key={log.id}>
              {formatTimestamp(log.created_at)} ·{' '}
              {log.actor_id ? `#${log.actor_id}` : t('System')} ·{' '}
              <span className='text-foreground'>
                {actions[log.action] ?? log.action}
              </span>
              {log.note && (
                <p className='text-foreground mt-1 wrap-anywhere whitespace-pre-wrap'>
                  {log.note}
                </p>
              )}
            </li>
          ))}
        </ol>
      </section>
      <section className='space-y-2'>
        <h3 className='font-medium'>{t('Delivery history')}</h3>
        <ul className='text-muted-foreground space-y-2 text-xs'>
          {!mail.length && <li>{t('No notifications sent')}</li>}
          {mail.map((log) => (
            <li key={log.id}>
              {formatTimestamp(log.created_at)} ·{' '}
              {log.recipient === 'admin' ? t('Admin') : t('User')} ·{' '}
              {log.kind && `${delivery[log.kind] ?? log.kind} · `}
              {labels.mail[log.status] ?? log.status} · {t('Attempts')}{' '}
              {log.attempts}
            </li>
          ))}
        </ul>
      </section>
    </>
  )
}

export function Details(props: {
  event: RiskEvent
  returnFocus: HTMLElement
  permissions: string[]
  onClose: () => void
}) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(true)
  const [expanded, setExpanded] = useState(false)
  const userId = useAuthStore((state) => state.auth.user?.id)
  const item = props.event
  const query = useQuery({
    queryKey: ['content-risk', 'detail', userId, item.site_id, item.id],
    queryFn: async ({ signal }) => {
      const data = await riskGet<EventDetails>(
        `/events/${item.id}`,
        { site_id: item.site_id },
        signal
      )
      if (
        data.event.id !== item.id ||
        data.event.site_id !== item.site_id ||
        data.event.user_id !== item.user_id
      ) {
        throw new Error(t('Unable to load record details'))
      }
      return data
    },
    gcTime: 0,
    retry: false,
  })
  const detail = query.data
  return (
    <Dialog
      open={open}
      onOpenChange={setOpen}
      onOpenChangeComplete={(visible) => {
        if (!visible) props.onClose()
      }}
    >
      <DialogContent
        finalFocus={() => props.returnFocus}
        className='flex h-dvh max-h-dvh w-full max-w-full flex-col gap-0 overflow-hidden rounded-none p-0 sm:h-auto sm:max-h-[92dvh] sm:max-w-5xl sm:rounded-xl'
      >
        <DialogHeader className='border-b p-4 pe-12'>
          <DialogTitle>
            {t('Risk record details')} #{item.id}
          </DialogTitle>
          <DialogDescription className='wrap-anywhere'>
            {t('Site ID')} {item.site_id} · {t('Request ID')}{' '}
            {sourceRequestId(item)} · {item.path}
          </DialogDescription>
        </DialogHeader>
        <div className='min-h-0 flex-1 space-y-4 overflow-y-auto p-4 sm:flex-auto'>
          {query.isPending && <p role='status'>{t('Loading...')}</p>}
          {query.isError && (
            <div role='alert'>
              {t('Unable to load record details')}{' '}
              <Button variant='outline' onClick={() => void query.refetch()}>
                {t('Retry')}
              </Button>
            </div>
          )}
          {detail && !query.isError && (
            <>
              <EventSummary detail={detail} />
              <Evidence
                event={detail.event}
                allowed={open && props.permissions.includes('evidence')}
              />
              <details
                onToggle={(e) => setExpanded(e.currentTarget.open)}
                className='border-y py-3'
              >
                <summary className='cursor-pointer font-medium'>
                  {t('Category scores and metadata')}
                </summary>
                {expanded && (
                  <>
                    <p className='text-muted-foreground mt-2 text-xs'>
                      {detail.event.details?.scores?.some(
                        (score) =>
                          score.omni_current_turn || score.omni_omitted_bytes
                      )
                        ? t(
                            'Byte offsets refer to the input before clipping. Scores with omni_current_turn set to true use the extracted turn. Other scores use the structured input.'
                          )
                        : t(
                            'Positions refer to byte ranges in the structured moderation input.'
                          )}
                    </p>
                    <pre className='bg-muted/60 mt-2 rounded-lg p-3 text-xs wrap-anywhere whitespace-pre-wrap'>
                      {JSON.stringify(
                        {
                          details: detail.event.details,
                          rules: detail.event.rules,
                        },
                        null,
                        2
                      )}
                    </pre>
                  </>
                )}
              </details>
              <Timeline detail={detail} />
            </>
          )}
        </div>
        {detail && !query.isError && (
          <Actions detail={detail} permissions={props.permissions} />
        )}
      </DialogContent>
    </Dialog>
  )
}
