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
  CircleCheck,
  Cpu,
  Fingerprint,
  Layers3,
  ShieldCheck,
  TriangleAlert,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { toIntlLocale } from '@/i18n/languages'
import { formatTimestamp, formatTimestampRelative } from '@/lib/format'

import type { RiskStatus } from '../types'
import { storageSize } from './labels'
import { OmniUsage } from './OmniUsage'

export function Overview(props: { status: RiskStatus }) {
  const { t, i18n } = useTranslation()
  const status = props.status
  const metrics = status.metrics
  const engine = status.engine
  const nodes = engine.nodes ?? []
  const offline = nodes.filter((node) => node.open)
  const missing = [...new Set(nodes.flatMap((node) => node.missing ?? []))]
  const outage = offline.length > 0 && offline.length === nodes.length
  const since = Math.min(
    ...offline.map((node) => node.opened_at).filter(Boolean)
  )
  const totals = [
    {
      title: t('Workers'),
      icon: Cpu,
      value: engine.workers,
      capacity: engine.worker_capacity,
      caption: t('In use / capacity'),
    },
    {
      title: t('Queue'),
      icon: Layers3,
      value: engine.queued,
      capacity: engine.queue_capacity,
      caption: `${storageSize(engine.queue_bytes)} / ${storageSize(engine.queue_byte_capacity)}`,
    },
    {
      title: t('Processed'),
      icon: CircleCheck,
      value: engine.processed,
      caption: t('Moderation jobs since startup'),
    },
    {
      title: t('Hash hits'),
      icon: Fingerprint,
      value: metrics.cache_hits ?? 0,
      caption: t('Reused decisions since startup'),
    },
  ]
  const summary = [
    [
      t('Synchronous review'),
      (metrics.pass ?? 0) + (metrics.block ?? 0) + (metrics.review ?? 0),
    ],
    [t('Allowed after timeout'), metrics.timeout],
    [t('Allowed during outage'), metrics.fault],
    [t('Concurrency 429'), metrics.concurrency_limited],
    [t('Rate 429'), metrics.rate_limited],
    [t('Observation'), metrics.observe],
    [t('Uncovered'), metrics.uncovered],
  ] as const

  return (
    <>
      <div className='flex flex-wrap items-center gap-2'>
        <ShieldCheck className='size-4' aria-hidden />
        <span className='font-medium'>{t('Site protection')}</span>
        <Badge variant={status.enabled ? 'default' : 'secondary'}>
          {status.enabled ? t('Enabled') : t('Disabled')}
        </Badge>
        <span className='text-muted-foreground ms-2'>{t('Moderation')}</span>
        {status.enabled && status.configured && (
          <Badge variant='outline'>
            {status.mode === 'block'
              ? t('Synchronous review')
              : t('Observation only')}
          </Badge>
        )}
        {!status.enabled && <Badge variant='secondary'>{t('Disabled')}</Badge>}
        {status.enabled && !status.configured && (
          <Badge variant='destructive'>{t('Configuration error')}</Badge>
        )}
        <span className='text-muted-foreground text-xs'>v{status.version}</span>
        {status.legacy_mode === 'warn' && (
          <span className='text-muted-foreground text-xs'>
            {t('Legacy keyword rules are in warning mode.')}
          </span>
        )}
        {status.legacy && (
          <span className='text-xs text-amber-800 dark:text-amber-300'>
            {t('Legacy keyword rules may still block requests.')}
          </span>
        )}
      </div>
      {status.storage?.evidence_key_ready === false && (
        <p role='alert' className='text-destructive text-xs'>
          {t(
            'Set an evidence encryption key. Without it, flagged requests cannot be saved or counted.'
          )}
        </p>
      )}
      {Boolean(status.storage?.pending_expiry) && (
        <p role='status' className='text-xs text-amber-800 dark:text-amber-300'>
          {t(
            '{{total}} pending records will lose their evidence within a day.',
            { total: status.storage?.pending_expiry }
          )}
        </p>
      )}
      {status.enabled && status.mode === 'observe' && (
        <p className='text-muted-foreground'>
          {t(
            'Observation runs after admission. It cannot block a request before forwarding or apply penalties.'
          )}
        </p>
      )}
      {status.enabled &&
        (!status.configured || offline.length > 0 || missing.length > 0) && (
          <div
            role='alert'
            className='flex gap-2 rounded-lg border border-amber-500/40 bg-amber-500/10 p-3 text-amber-900 dark:text-amber-200'
          >
            <TriangleAlert aria-hidden className='mt-0.5 size-4 shrink-0' />
            <div className='min-w-0 space-y-1 wrap-anywhere'>
              {!status.configured && (
                <p className='font-medium'>
                  {t(
                    'Moderation is enabled but misconfigured. Eligible requests are forwarded.'
                  )}
                </p>
              )}
              {missing.length > 0 && (
                <p>
                  {t('Some moderation directions are unavailable.')}{' '}
                  {missing.join(', ')}
                </p>
              )}
              {offline.length > 0 && (
                <>
                  <p className='font-medium'>
                    {outage
                      ? t(
                          'Moderation unavailable. Eligible requests continue to be forwarded.'
                        )
                      : t('Some moderation nodes are unavailable.')}
                  </p>
                  <p>
                    {offline.map((node) => node.id).join(', ')} ·{' '}
                    {t('Allowed in the last minute')}{' '}
                    {metrics.fault_last_minute ?? 0}
                  </p>
                  {Number.isFinite(since) && (
                    <p>
                      {formatTimestamp(since)} ·{' '}
                      {formatTimestampRelative(
                        since,
                        'seconds',
                        toIntlLocale(i18n.language)
                      )}{' '}
                      · {t('Probing for recovery')}
                    </p>
                  )}
                </>
              )}
            </div>
          </div>
        )}
      {status.engine_visible !== false && (
        <div className='grid grid-cols-2 gap-3 lg:grid-cols-4'>
          {totals.map((item) => (
            <div
              key={item.title}
              className='bg-card flex min-w-0 flex-col gap-1.5 rounded-xl border px-4 py-3'
            >
              <div className='text-muted-foreground flex items-center justify-between gap-2 text-xs font-medium'>
                {item.title}
                <item.icon className='size-4' aria-hidden />
              </div>
              <p className='text-xl font-semibold tracking-tight tabular-nums sm:text-2xl'>
                {item.value.toLocaleString()}
                {item.capacity !== undefined && (
                  <span className='text-muted-foreground ms-1 text-sm font-normal'>
                    / {item.capacity.toLocaleString()}
                  </span>
                )}
              </p>
              <p className='text-muted-foreground text-xs'>{item.caption}</p>
            </div>
          ))}
        </div>
      )}
      <dl className='text-muted-foreground flex flex-wrap gap-x-5 gap-y-2 text-xs'>
        {summary.map(([name, count]) => (
          <div key={name} className='flex items-center gap-1.5'>
            <dt>{name}</dt>
            <dd className='text-foreground font-medium tabular-nums'>
              {count ?? 0}
              {metrics.total > 0 && (
                <span className='text-muted-foreground ms-1 font-normal'>
                  ({(((count ?? 0) * 100) / metrics.total).toFixed(1)}%)
                </span>
              )}
            </dd>
          </div>
        ))}
      </dl>
      {(metrics.omni_current_turn !== undefined ||
        metrics.omni_clipped !== undefined ||
        metrics.omni_full_fallback !== undefined) && (
        <section className='space-y-1 text-xs'>
          <p className='font-medium tabular-nums'>
            {t(
              'Omni · Current turn {{turns}} · Structured input fallback {{fallbacks}} · Clipped {{clipped}} · Before and after selection {{source}} → {{selected}}',
              {
                turns: (metrics.omni_current_turn ?? 0).toLocaleString(),
                fallbacks: (metrics.omni_full_fallback ?? 0).toLocaleString(),
                clipped: (metrics.omni_clipped ?? 0).toLocaleString(),
                source: storageSize(metrics.omni_source_bytes ?? 0),
                selected: storageSize(metrics.omni_selected_bytes ?? 0),
              }
            )}
          </p>
          <p className='text-muted-foreground'>
            {t(
              'Totals for this site on this process since startup. Byte counts do not measure daily token usage.'
            )}
          </p>
        </section>
      )}
      {status.engine_visible === true &&
        status.permissions.includes('policy') &&
        Number.isSafeInteger(status.site_id) &&
        status.site_id >= 0 && (
          <OmniUsage
            key={status.site_id}
            siteId={status.site_id}
            meterErrors={metrics.omni_meter_errors ?? 0}
          />
        )}
    </>
  )
}
