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
import type { TFunction } from 'i18next'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Button } from '@/components/ui/button'
import { NativeSelect } from '@/components/ui/native-select'
import { formatTimestampToDate } from '@/lib/format'
import { useAuthStore } from '@/stores/auth-store'

import { loadChannelTools, saveToolStrategy, useToolAction } from '../api'
import { protocolNames, type ToolAction, type ToolTarget } from '../types'

function targetLabel(t: TFunction, row: ToolTarget) {
  const floor = row.context_floor
  const next = [8192, 32768, 131072].find((n) => n > floor)
  const band =
    floor.toLocaleString() + (next ? '–' + (next - 1).toLocaleString() : '+')
  return [
    row.upstream_model,
    protocolNames[row.upstream_protocol] ?? t('Unknown'),
    row.stream ? t('Streaming') : t('Non-streaming'),
    `${band} ${t('tokens')}`,
    row.key_fingerprint && `${t('Channel key')} ${row.key_fingerprint}`,
    `#${row.cache_key.slice(0, 10)}`,
  ]
    .filter(Boolean)
    .join(' · ')
}

export function ToolRecords(props: { channelId: number }) {
  const { t } = useTranslation()
  const userId = useAuthStore((s) => s.auth.user?.id)
  const key = ['channel-tools', userId, props.channelId] as const
  const query = useQuery({
    queryKey: key,
    queryFn: ({ signal }) => loadChannelTools(props.channelId, signal),
    retry: false,
    gcTime: 0,
  })
  const [target, setTarget] = useState<ToolTarget>()
  const [action, setAction] = useState<ToolAction>()
  const save = useToolAction(
    saveToolStrategy,
    t('Settings updated successfully'),
    () => setTarget(undefined),
    key
  )
  if (query.isPending) return <p role='status'>{t('Loading...')}</p>
  if (!query.isSuccess) {
    return (
      <p role='alert'>
        {t('Could not load tool compatibility data.')}
        <Button
          type='button'
          size='sm'
          variant='ghost'
          onClick={() => void query.refetch()}
        >
          {t('Retry')}
        </Button>
      </p>
    )
  }
  const { enabled, passthrough, strategies } = query.data
  const actions: Record<ToolAction, string> = {
    auto: t('Resume automatic learning'),
    native: t('Native calls'),
    repair: t('Text repair'),
    prompt: t('Prompt simulation'),
    reset: t('Reset learning'),
  }
  const errors: Record<string, string> = {
    missing_required: t('Required tool missing'),
    invalid_arguments: t('Invalid tool arguments'),
    invalid_call: t('Invalid tool calls'),
    choice_violation: t('Tool choice violated'),
    text_call: t('Tool call returned as text'),
    unsupported: t('Unsupported'),
    options_unsupported: t('Unsupported tool options'),
    timeout: t('Probe timed out'),
  }
  const rows = strategies ?? []
  const now = Date.now() / 1000
  const current = rows.find((row) => row.cache_key === target?.cache_key)
  const changed =
    target &&
    (!current ||
      current.locked !== target.locked ||
      current.strategy !== target.strategy)
  return (
    <section className='mt-2 space-y-2 text-xs'>
      <p>
        {t('Adaptive tool calling')} ·{' '}
        {enabled && !passthrough ? t('Enabled') : t('Disabled')}
        {passthrough && (
          <> · {t('Body passthrough bypasses tool compatibility')}</>
        )}
      </p>
      {rows.length === 0 && <p>{t('No tool strategies recorded')}</p>}
      <ul className='max-h-72 divide-y overflow-y-auto overscroll-contain'>
        {rows.map((row) => {
          const expired = !row.locked && row.expires_at <= now
          const active = enabled && !passthrough && !expired
          const trial =
            active &&
            !row.locked &&
            (row.forced_trial_until ?? 0) > now &&
            row.forced_trial_strategy
          const label =
            row.strategy && row.strategy !== 'unknown'
              ? actions[row.strategy]
              : undefined
          return (
            <li key={row.cache_key} className='space-y-1 py-2 wrap-anywhere'>
              <p className='font-medium'>{targetLabel(t, row)}</p>
              <p>
                {label ?? t('Unknown')}
                {' · '}
                {row.locked ? t('Locked') : t('Auto')}
                {expired && <> · {t('Expired')}</>}
                {' · '}
                {active && (label || trial)
                  ? t('Eligible on matching requests')
                  : t('Inactive')}
              </p>
              {trial && (
                <p>
                  {t(
                    'Required calls without strict mode use {{strategy}} until {{time}}.',
                    {
                      strategy: actions[trial],
                      time: formatTimestampToDate(row.forced_trial_until),
                    }
                  )}
                </p>
              )}
              {!!row.degraded_at && (
                <p>
                  {t('Degraded')} · {formatTimestampToDate(row.degraded_at)} /{' '}
                  {t('Recovery checks passed')} · {row.recoveries ?? 0}
                </p>
              )}
              {row.last_failure && (
                <p className='text-destructive'>
                  {errors[row.last_failure] ?? t('Unknown')} · {t('Failures')}{' '}
                  {row.failures.toLocaleString()}
                </p>
              )}
              <p className='text-muted-foreground'>
                {t('Last observation')} ·{' '}
                {formatTimestampToDate(row.observed_at)}
                {!row.locked && row.expires_at > 0 && (
                  <>
                    {' '}
                    / {t('Expires at')} ·{' '}
                    {formatTimestampToDate(row.expires_at)}
                  </>
                )}
              </p>
              <Button
                type='button'
                variant='outline'
                size='sm'
                aria-label={`${t('Manage strategy')} · ${row.cache_key.slice(0, 10)}`}
                onClick={() => {
                  setAction(undefined)
                  setTarget(row)
                }}
              >
                {t('Manage strategy')}
              </Button>
            </li>
          )
        })}
      </ul>
      {target && (
        <ConfirmDialog
          open
          title={t('Manage strategy')}
          desc={<p className='wrap-anywhere'>{targetLabel(t, target)}</p>}
          onOpenChange={(open) => {
            if (!open && !save.isPending) setTarget(undefined)
          }}
          confirmText={t('Save')}
          isLoading={save.isPending}
          disabled={!action || changed}
          destructive={action === 'reset'}
          handleConfirm={() => {
            if (action && !changed && !save.isPending) {
              save.mutate({
                channelId: props.channelId,
                cache_key: target.cache_key,
                strategy: action,
                expected_strategy: target.strategy,
                expected_locked: target.locked,
              })
            }
          }}
        >
          <NativeSelect
            aria-label={t('Tool strategy')}
            className='w-full'
            value={action ?? ''}
            disabled={save.isPending}
            onChange={(event) => setAction(event.target.value as ToolAction)}
          >
            <option value='' disabled>
              {t('Tool strategy')}
            </option>
            {Object.entries(actions).map(([value, label]) => (
              <option key={value} value={value}>
                {label}
              </option>
            ))}
          </NativeSelect>
          <p className='text-muted-foreground text-xs'>
            {t(
              'Changes may take 30 seconds. Locking stops learning. Reset clears this strategy and keeps probe history and costs.'
            )}
          </p>
          {changed && <p role='alert'>{t('Configuration changed')}</p>}
        </ConfirmDialog>
      )}
    </section>
  )
}

export function ToolStrategies(props: { channelId: number }) {
  const { t } = useTranslation()
  const [expanded, setExpanded] = useState(false)
  return (
    <section className='min-w-0 py-3'>
      <Button
        type='button'
        variant='outline'
        size='sm'
        aria-expanded={expanded}
        className='h-auto max-w-full whitespace-normal'
        onClick={() => setExpanded(!expanded)}
      >
        {t('Channel tool strategies')}
      </Button>
      {expanded && (
        <ToolRecords key={props.channelId} channelId={props.channelId} />
      )}
    </section>
  )
}
