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

import { Dialog } from '@/components/dialog'
import { formatTimestampToDate } from '@/lib/format'

import { protocolSourceLabel, reasonLabels, resultLabels } from '../labels'
import { protocolNames, type Capabilities, type Profile } from '../types'
import { BehaviorHistory } from './BehaviorHistory'
import { ProtectionStatus } from './ProtectionStatus'
import { ProtocolReadout } from './ProtocolReadout'
import { ToolStrategies } from './ToolStrategies'

export function ProfileDetails(props: {
  profile: Profile
  data: Capabilities
  close: () => void
}) {
  const { t } = useTranslation()
  const p = props.profile
  const probes = props.data.history.filter((probe) => probe.profile_id === p.id)
  const results = resultLabels(t)
  const reasons = reasonLabels(t)
  let description = `#${p.channel_id} · ${p.channel_name} / ${p.model} → ${p.upstream_model}`
  if (!p.protocol_selection) description += ` / ${protocolNames[p.protocol]}`
  const remaining = Math.max(
    0,
    Math.min(
      props.data.settings.daily_tokens - props.data.used_today,
      props.data.settings.channel_daily_tokens -
        (props.data.channel_usage[p.channel_id] ?? 0)
    )
  )
  const limit = p.effective_tokens ?? (p.context_limit || p.verified_tokens)
  const stats = [
    [t('Reliable input'), p.reliable_tokens || '—'],
    [t('Context limit (tokens)'), limit || '—'],
    [t('Output reserve (tokens)'), p.reserve_tokens],
    [t('Verified input'), p.verified_tokens || '—'],
    [t('Failed length'), p.failed_tokens || '—'],
    [t('Instructions followed up to'), p.instruction_tokens || '—'],
    [t('Largest observed input'), p.observed_tokens || '—'],
    [t('Passive samples'), p.samples],
    [t('Unusable samples'), p.unknown_samples],
    [t('Anomalies'), p.anomalies],
    [t('Consecutive anomalies'), p.consecutive],
    [t('Last observation'), formatTimestampToDate(p.last_observed_at)],
    [t('Last probe'), formatTimestampToDate(p.last_probe_at)],
    [t('Probe count'), p.probe_count],
    [t('Probe tokens'), p.probe_tokens],
    [
      t('Daily tokens per channel'),
      [
        props.data.channel_usage[p.channel_id] ?? 0,
        props.data.settings.channel_daily_tokens,
      ]
        .map((value) => value.toLocaleString())
        .join(' / '),
    ],
    [t('Available tokens today'), remaining],
    [t('Reminder threshold (tokens)'), p.reinforce_at || t('Disabled')],
  ] as const
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) props.close()
      }}
      title={t('Capability measurements')}
      description={description}
      descriptionClassName='break-all'
    >
      {(p.gemini_default || p.gemini_channel) && (
        <p className='text-muted-foreground mb-3 text-xs'>
          {p.gemini_default
            ? t('Automatic Gemini profile')
            : t('Gemini channel')}
        </p>
      )}
      <ProtectionStatus
        profile={p}
        enabled={props.data.settings.enabled}
        close={props.close}
      />
      <ProtocolReadout profile={p} />
      <dl className='grid grid-cols-2 gap-x-4 gap-y-3 sm:grid-cols-3'>
        {stats.map(([name, value]) => (
          <div className='min-w-0 break-words' key={name}>
            <dt className='text-muted-foreground text-xs'>{name}</dt>
            <dd className='font-medium tabular-nums'>
              {value.toLocaleString()}
            </dd>
          </div>
        ))}
      </dl>
      <ToolStrategies channelId={p.channel_id} />
      <BehaviorHistory
        profile={p}
        threshold={props.data.settings.anomaly_threshold}
      />
      <h3 className='mt-6 font-medium'>{t('Recent probes')}</h3>
      <p className='text-muted-foreground mt-1 mb-3 text-xs'>
        {t(
          'Only the latest 50 probes across all profiles are available. A successful test does not guarantee full recall.'
        )}
      </p>
      {p.probe_failures !== undefined && (
        <section className='mb-3 space-y-1 text-xs tabular-nums'>
          <p>
            {p.probe_failures < 3 && (
              <>
                {t('Failures')} · {p.probe_failures}
                {' / '}
              </>
            )}
            {t('Recall or instruction failures')} · {p.probe_misses ?? 0}
            {' / '}
            {t('Recovery checks passed')} · {p.probe_recoveries ?? 0}
          </p>
          {!!p.probe_boundary && (
            <p>
              {t('Affected range starts at {{tokens}} tokens', {
                tokens: p.probe_boundary.toLocaleString(),
              })}
            </p>
          )}
          {!!p.probe_step && (
            <p>
              {t('Next probe target')} · {p.probe_step.toLocaleString()}{' '}
              {t('tokens')}
            </p>
          )}
          {p.probe_failures >= 3 && (
            <p className='text-destructive'>
              {t(
                'Automatic probes paused. Run a manual probe or reset learning.'
              )}
            </p>
          )}
          {p.probe_failures < 3 &&
            !!p.probe_retry_at &&
            p.probe_retry_at > Date.now() / 1000 && (
              <p>
                {t('Automatic probes paused until {{time}}', {
                  time: formatTimestampToDate(p.probe_retry_at),
                })}
              </p>
            )}
        </section>
      )}
      {!probes.length && (
        <p className='text-muted-foreground rounded-lg border border-dashed p-4 text-center'>
          {t('No recent probes')}
        </p>
      )}
      <ul className='space-y-2'>
        {probes.map((probe) => (
          <li key={probe.id} className='space-y-2 rounded-lg border p-3'>
            <div className='flex flex-wrap justify-between gap-1'>
              <span className='font-medium'>
                {results[probe.result] ?? t('Unknown')} ·{' '}
                {reasons[probe.reason] ?? t('Unknown')}
              </span>
              <span className='text-muted-foreground text-xs'>
                {formatTimestampToDate(probe.started_at)}
              </span>
            </div>
            {(probe.probe_ingress ||
              probe.upstream_protocol ||
              probe.protocol_source) && (
              <p className='text-muted-foreground text-xs'>
                {[
                  probe.probe_ingress &&
                    `${t('Probe ingress')} · ${protocolNames[probe.probe_ingress] ?? t('Unknown')}`,
                  probe.upstream_protocol &&
                    `${t('Upstream protocol')} · ${protocolNames[probe.upstream_protocol] ?? t('Unknown')}`,
                  probe.protocol_source &&
                    `${t('Protocol source')} · ${protocolSourceLabel(t, probe.protocol_source)}`,
                ]
                  .filter(Boolean)
                  .join(' / ')}
              </p>
            )}
            {probe.diagnostic_only && (
              <p className='text-xs'>
                {t(
                  'Diagnostic only. This result does not change request protection thresholds.'
                )}
              </p>
            )}
            <p className='text-muted-foreground text-xs'>
              {t(
                'Target {{target}} · Reserved {{reserved}} · Used {{used}} tokens',
                {
                  target: probe.target.toLocaleString(),
                  reserved: probe.reserved_tokens.toLocaleString(),
                  used: probe.tokens ? probe.tokens.toLocaleString() : '—',
                }
              )}
            </p>
            {probe.finished_at > probe.started_at && (
              <p className='text-muted-foreground text-xs'>
                {t('Probe duration · {{seconds}} s', {
                  seconds: probe.finished_at - probe.started_at,
                })}
              </p>
            )}
            {!!probe.timeout_seconds && (
              <p className='text-muted-foreground text-xs'>
                {t('Timeout per attempt · {{seconds}} s', {
                  seconds: probe.timeout_seconds,
                })}
              </p>
            )}
            {['ok', 'instruction', 'recall', 'head_loss', 'truncated'].includes(
              probe.result
            ) && (
              <div className='flex flex-wrap gap-2'>
                {(
                  [
                    [t('Instruction'), probe.instruction],
                    [t('Start'), probe.head],
                    [t('Middle'), probe.middle],
                    [t('End'), probe.tail],
                  ] as const
                ).map(([label, passed]) => (
                  <span
                    key={label}
                    className={
                      passed
                        ? 'text-success text-xs'
                        : 'text-destructive text-xs'
                    }
                  >
                    {label} · {passed ? t('Passed') : t('Failed')}
                  </span>
                ))}
              </div>
            )}
          </li>
        ))}
      </ul>
    </Dialog>
  )
}
