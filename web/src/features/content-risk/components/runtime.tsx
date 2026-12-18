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
import {
  Table,
  TableHeader,
  TableRow,
  TableHead,
  TableBody,
  TableCell,
} from '@/components/ui/table'
import { formatTimestamp } from '@/lib/format'

import type { RiskStatus } from '../types'
import { storageSize } from './labels'
import { Maintenance } from './maintenance'

export function Runtime(props: { status: RiskStatus }) {
  const { t } = useTranslation()
  const status = props.status
  const metrics = status.metrics
  const nodes = status.engine.nodes ?? []
  const storage = status.storage
  const counters = [
    [t('Total requests'), metrics.total],
    [t('Moderation passed'), metrics.pass],
    [t('Awaiting review'), metrics.review],
    [t('Blocked by moderation'), metrics.block],
    [t('Allowed after timeout'), metrics.timeout],
    [t('Allowed during outage'), metrics.fault],
    [t('Allowed in the last minute'), metrics.fault_last_minute],
    [t('Cancelled'), metrics.cancelled],
    [t('Observation'), metrics.observe],
    [t('Flagged in observation'), metrics.observe_hit],
    [t('Exempt requests'), metrics.exempt],
    [t('Moderation disabled'), metrics.off],
    [
      t('Account 429'),
      (metrics.concurrency_limited ?? 0) + (metrics.rate_limited ?? 0),
    ],
    [t('Business admission failures'), metrics.business_error],
    [t('Requests sent upstream'), metrics.sent],
    [t('Upstream errors'), metrics.upstream_errors],
    ...(status.engine_visible !== false
      ? [[t('Rejected moderation jobs'), status.engine.rejected] as const]
      : []),
    [t('Hash hits'), metrics.cache_hits],
    [t('Cache entries'), metrics.cache_entries],
    [t('Storage errors'), metrics.storage_errors],
  ] as const
  return (
    <div className='space-y-4'>
      {status.engine_visible !== false && (
        <>
          <div>
            <h3 className='font-medium'>{t('Moderation nodes')}</h3>
            <p className='text-muted-foreground mt-1 text-xs'>
              {t(
                'Counters cover this gateway since startup. Token rates may be estimated.'
              )}
            </p>
          </div>
          <div className='overflow-hidden rounded-lg border'>
            <Table>
              <TableHeader className='bg-muted/50'>
                <TableRow>
                  {[
                    t('Node'),
                    t('Breaker'),
                    t('Affected directions'),
                    t('In flight'),
                    'RPS',
                    'TPS',
                    t('Calls'),
                    t('Errors'),
                    t('Probes'),
                    t('Last probe'),
                    t('Recovered at'),
                  ].map((name) => (
                    <TableHead key={name}>{name}</TableHead>
                  ))}
                </TableRow>
              </TableHeader>
              <TableBody>
                {nodes.map((node) => (
                  <TableRow key={node.id}>
                    <TableCell>
                      {node.id}
                      <p className='text-muted-foreground'>
                        {node.model} · {node.group}
                      </p>
                    </TableCell>
                    <TableCell>
                      <Badge variant={node.open ? 'destructive' : 'secondary'}>
                        {node.open ? t('Open circuit') : t('Closed circuit')}
                      </Badge>
                      {node.reason && <p>{node.reason}</p>}
                    </TableCell>
                    <TableCell>{node.missing?.join(', ') || '—'}</TableCell>
                    <TableCell>{node.active}</TableCell>
                    <TableCell>{node.rps.toFixed(1)}</TableCell>
                    <TableCell>{node.tps.toFixed(1)}</TableCell>
                    <TableCell>{node.calls}</TableCell>
                    <TableCell>{node.errors}</TableCell>
                    <TableCell>{node.probes}</TableCell>
                    <TableCell>{formatTimestamp(node.last_probe)}</TableCell>
                    <TableCell>{formatTimestamp(node.recovered_at)}</TableCell>
                  </TableRow>
                ))}
                {!nodes.length && (
                  <TableRow>
                    <TableCell
                      colSpan={11}
                      className='text-muted-foreground text-center'
                    >
                      {t('No node activity yet')}
                    </TableCell>
                  </TableRow>
                )}
              </TableBody>
            </Table>
          </div>
        </>
      )}
      <div className='grid gap-4 lg:grid-cols-2'>
        <div className='space-y-4 rounded-xl border p-4'>
          <h3 className='font-medium'>{t('Moderation latency (ms)')}</h3>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>{t('Mode')}</TableHead>
                <TableHead>P50</TableHead>
                <TableHead>P95</TableHead>
                <TableHead>P99</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {[
                [t('Synchronous review'), 'wait'],
                [t('Background jobs'), 'background'],
              ].map(([name, key]) => (
                <TableRow key={key}>
                  <TableCell>{name}</TableCell>
                  {[50, 95, 99].map((p) => (
                    <TableCell key={p}>
                      {metrics[`${key}_p${p}`] ?? '—'}
                    </TableCell>
                  ))}
                </TableRow>
              ))}
            </TableBody>
          </Table>
          {storage && (
            <>
              <h3 className='font-medium'>{t('Evidence storage')}</h3>
              <dl className='grid gap-2 text-xs'>
                {[
                  [t('Reserved space'), storageSize(storage.used_bytes)],
                  [t('Free disk space'), storageSize(storage.free_bytes)],
                  [t('Evidence not saved'), storage.missing_count],
                  [t('Last cleanup'), formatTimestamp(storage.last_cleanup)],
                  [t('Deleted in last cleanup'), storage.last_deleted],
                ].map(([label, value]) => (
                  <div key={label} className='flex justify-between gap-2'>
                    <dt className='text-muted-foreground'>{label}</dt>
                    <dd>{value}</dd>
                  </div>
                ))}
              </dl>
            </>
          )}
        </div>
        <dl className='grid grid-cols-2 gap-x-6 gap-y-3 rounded-xl border p-4 text-xs'>
          {counters.map(([name, value]) => (
            <div
              className='flex items-baseline justify-between gap-1'
              key={name}
            >
              <dt className='text-muted-foreground'>{name}</dt>
              <dd className='font-medium tabular-nums'>{value ?? 0}</dd>
            </div>
          ))}
        </dl>
      </div>
      <Maintenance permissions={status.permissions} />
    </div>
  )
}
