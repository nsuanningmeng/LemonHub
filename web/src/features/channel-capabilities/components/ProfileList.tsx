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
import { LockKeyhole, Pencil, Search, Trash2 } from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { NativeSelect } from '@/components/ui/native-select'

import {
  behaviorStatus,
  firstProbeLabel,
  resultLabels,
  stateLabels,
  strategyLabels,
  upstreamLabel,
} from '../labels'
import { activeRecallGuard, outsideProbeScope } from '../policy'
import { protocolNames, type Profile } from '../types'

export type ProfileAction = 'details' | 'edit' | 'delete' | 'probe'

const pageSize = 20

export function ProfileList(props: {
  profiles: Profile[]
  geminiOnly?: boolean
  open: (type: ProfileAction, profile: Profile) => void
}) {
  const { t } = useTranslation()
  const [filter, setFilter] = useState('')
  const [state, setState] = useState('')
  const [offset, setOffset] = useState(0)
  const states = stateLabels(t)
  const results = resultLabels(t)
  const strategies = strategyLabels(t)
  const keyword = filter.trim().toLowerCase()
  const matches = useMemo(() => {
    if (!state && !keyword) return props.profiles
    return props.profiles.filter((p) => {
      const guarded = state === 'guard' && activeRecallGuard(p)
      const behaviorMatch =
        p.behavior_mode !== 'off' && state === `behavior:${p.behavior?.state}`
      const qualityMatch =
        state.startsWith('quality:') &&
        Object.entries(p.quality ?? {}).some(
          ([key, value]) => state === `quality:${key}` && value > 0
        )
      if (
        state &&
        !guarded &&
        p.state !== state &&
        !behaviorMatch &&
        !qualityMatch
      ) {
        return false
      }
      if (!keyword) return true
      return [
        p.channel_name,
        p.channel_id,
        p.model,
        p.upstream_model,
        protocolNames[p.protocol],
        p.protocol_selection?.upstream_protocol
          ? protocolNames[p.protocol_selection.upstream_protocol]
          : '',
        p.key_fingerprint,
      ].some((value) => String(value).toLowerCase().includes(keyword))
    })
  }, [props.profiles, state, keyword])
  const page = Math.min(
    offset,
    Math.max(0, Math.ceil(matches.length / pageSize) - 1)
  )
  const visible = matches.slice(page * pageSize, (page + 1) * pageSize)
  return (
    <section className='space-y-3'>
      <div className='flex flex-wrap items-center gap-2'>
        <h3 className='mr-auto text-sm font-semibold'>
          {t('Capability profiles')} · {matches.length}
        </h3>
        <div className='relative min-w-40 flex-1 sm:max-w-xs'>
          <Search
            className='text-muted-foreground absolute top-2.5 left-2.5 size-3.5'
            aria-hidden
          />
          <Input
            type='search'
            className='ps-8'
            aria-label={t('Search channel or model')}
            placeholder={t('Search channel or model')}
            value={filter}
            onChange={(event) => {
              setFilter(event.target.value)
              setOffset(0)
            }}
          />
        </div>
        <NativeSelect
          className='max-w-full'
          aria-label={t('Status')}
          value={state}
          onChange={(event) => {
            setState(event.target.value)
            setOffset(0)
          }}
        >
          <option value=''>{t('All statuses')}</option>
          {Object.entries(states).map(([key, [label]]) => (
            <option key={key} value={key}>
              {label}
            </option>
          ))}
          <optgroup label={t('Instruction following')}>
            <option value='guard'>{t('Temporary protection by user')}</option>
            <option value='behavior:suspect'>{t('Possible decline')}</option>
            <option value='behavior:degraded'>{t('Lower compliance')}</option>
          </optgroup>
          <optgroup label={t('Response quality')}>
            <option value='quality:empty'>{t('Empty replies')}</option>
            <option value='quality:reasoning_only'>
              {t('Reasoning only')}
            </option>
            <option value='quality:interrupted'>{t('Abnormal endings')}</option>
            <option value='quality:stream_error'>{t('Stream errors')}</option>
            <option value='quality:invalid_tool'>
              {t('Invalid tool calls')}
            </option>
            <option value='quality:output_overrun'>
              {t('Reported output exceeds the limit')}
            </option>
          </optgroup>
        </NativeSelect>
      </div>
      <ul className='divide-y overflow-hidden rounded-xl border'>
        {visible.map((p) => {
          const [label, variant] = states[p.state] ?? states.unknown
          const [behavior, behaviorVariant] = behaviorStatus(t, p)
          const running = p.running_until > Date.now() / 1000
          const restricted = outsideProbeScope(props.geminiOnly, p)
          const unsupported = p.protocol_selection?.status === 'unsupported'
          let probeHint: string | undefined
          if (restricted) {
            probeHint = t('This channel is outside the paid probe scope')
          } else if (unsupported) {
            probeHint = t(
              'A successful response on a compatible protocol is required before probing can resume.'
            )
          }
          return (
            <li
              key={p.id}
              className='grid min-w-0 items-center gap-3 p-4 text-sm xl:grid-cols-[minmax(10rem,1fr)_minmax(22rem,1.65fr)_auto]'
            >
              <div className='min-w-0'>
                <div className='flex items-center gap-1.5'>
                  <span className='truncate font-medium' title={p.model}>
                    {p.model}
                  </span>
                  {p.locked && (
                    <LockKeyhole
                      className='text-muted-foreground size-3.5 shrink-0'
                      aria-label={t('Locked')}
                    />
                  )}
                </div>
                <p
                  className='text-muted-foreground truncate text-xs'
                  title={p.channel_name}
                >
                  #{p.channel_id} · {p.channel_name} ·{' '}
                  {protocolNames[p.protocol]}
                </p>
                {p.protocol_selection && (
                  <p className='text-muted-foreground text-xs'>
                    {t('Upstream protocol')} ·{' '}
                    {upstreamLabel(t, p.protocol_selection)}
                  </p>
                )}
                {p.key_fingerprint && (
                  <p className='text-muted-foreground truncate font-mono text-xs'>
                    {p.key_fingerprint}
                  </p>
                )}
                {(p.gemini_default || p.gemini_channel) && (
                  <p className='text-muted-foreground text-xs'>
                    {p.gemini_default
                      ? t('Automatic Gemini profile')
                      : t('Gemini channel')}
                  </p>
                )}
              </div>
              <dl className='grid grid-cols-2 gap-3 tabular-nums sm:grid-cols-3'>
                <div>
                  <dt className='text-muted-foreground text-xs'>
                    {t('Verified input')}
                  </dt>
                  <dd>
                    {p.verified_tokens
                      ? p.verified_tokens.toLocaleString()
                      : '—'}
                  </dd>
                </div>
                <div>
                  <dt className='text-muted-foreground text-xs'>
                    {t('Passive samples')}
                  </dt>
                  <dd>{p.samples.toLocaleString()}</dd>
                </div>
                <div className='col-span-2 sm:col-span-1'>
                  <dt className='text-muted-foreground text-xs'>
                    {t('Request protection')}
                  </dt>
                  <dd>
                    {strategies[p.strategy]}
                    {!!p.effective_tokens && p.strategy !== 'monitor' && (
                      <>
                        {' '}
                        · {p.effective_tokens.toLocaleString()} {t('tokens')}
                      </>
                    )}
                    {p.reinforce_at > 0 && <> · {t('Reminder')}</>}
                    {activeRecallGuard(p) && (
                      <p className='text-muted-foreground text-xs'>
                        {t('Temporary protection by user')}
                      </p>
                    )}
                  </dd>
                </div>
              </dl>
              <div className='flex flex-wrap items-center gap-1.5'>
                <Button
                  variant='outline'
                  size='sm'
                  onClick={() => props.open('details', p)}
                >
                  {t('Details')}
                </Button>
                <Button
                  variant='secondary'
                  size='sm'
                  disabled={running || restricted || unsupported}
                  title={probeHint}
                  onClick={() => props.open('probe', p)}
                >
                  {running ? t('Running') : t('Run probe')}
                </Button>
                <Button
                  variant='ghost'
                  size='icon-sm'
                  aria-label={t('Edit')}
                  title={t('Edit')}
                  disabled={running}
                  onClick={() => props.open('edit', p)}
                >
                  <Pencil aria-hidden />
                </Button>
                <Button
                  variant='ghost'
                  size='icon-sm'
                  aria-label={t('Delete')}
                  title={t('Delete')}
                  disabled={running}
                  onClick={() => props.open('delete', p)}
                >
                  <Trash2 aria-hidden />
                </Button>
              </div>
              <div className='text-muted-foreground flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1 text-xs xl:col-span-3'>
                <StatusBadge variant={variant} label={label} copyable={false} />
                <StatusBadge
                  type='text'
                  variant={behaviorVariant}
                  label={t('Instruction following · {{state}}', {
                    state: behavior,
                  })}
                  copyable={false}
                />
                {p.last_result && (
                  <span>
                    {t('Last probe')} · {results[p.last_result] ?? t('Unknown')}
                  </span>
                )}
                {restricted && (
                  <p>{t('This channel is outside the paid probe scope')}</p>
                )}
                {p.auto_probe && !p.locked && !restricted && !unsupported && (
                  <span>
                    {t('First probe')} ·{' '}
                    {firstProbeLabel(t, p.initial_probe_mode)}
                  </span>
                )}
                {!restricted &&
                  !unsupported &&
                  p.behavior_retest &&
                  p.behavior_mode !== 'off' &&
                  !p.locked && <span>{t('Retest instruction declines')}</span>}
                {p.anomalies > 0 && (
                  <span>
                    {t('Anomalies')} · {p.anomalies.toLocaleString()}
                  </span>
                )}
              </div>
            </li>
          )
        })}
        {!visible.length && (
          <li className='text-muted-foreground p-8 text-center text-sm'>
            {t('No results found')}
          </li>
        )}
      </ul>
      {matches.length > pageSize && (
        <div className='flex items-center justify-end gap-2 text-sm'>
          <Button
            variant='outline'
            size='sm'
            disabled={page === 0}
            onClick={() => setOffset(page - 1)}
          >
            {t('Previous')}
          </Button>
          {page + 1} / {Math.ceil(matches.length / pageSize)}
          <Button
            variant='outline'
            size='sm'
            disabled={(page + 1) * pageSize >= matches.length}
            onClick={() => setOffset(page + 1)}
          >
            {t('Next')}
          </Button>
        </div>
      )}
    </section>
  )
}
