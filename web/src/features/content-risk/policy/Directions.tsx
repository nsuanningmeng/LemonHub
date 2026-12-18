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
import { nanoid } from 'nanoid'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'

import { ErrorTemplate } from './ErrorTemplates'
import { Choice, NumberField, TextField, Toggle } from './Fields'
import { coverageWarning, emptyTemplate } from './lib/validation'
import type { Config, Direction, Policy, Threshold } from './types'

function Thresholds(props: {
  label: string
  score: Threshold
  change: (value: Threshold) => void
}) {
  const { t } = useTranslation()
  const score = props.score
  return (
    <fieldset className='grid gap-2 sm:grid-cols-3'>
      <legend className='mb-2 text-xs font-semibold'>{props.label}</legend>
      <NumberField
        min={0}
        max={1}
        step={0.01}
        label={t('Manual review')}
        value={score.review}
        onChange={(review) => props.change({ ...score, review })}
      />
      <NumberField
        min={0}
        max={1}
        step={0.01}
        label={t('Block')}
        value={score.block}
        onChange={(block) => props.change({ ...score, block })}
      />
      <NumberField
        min={0}
        max={1}
        step={0.01}
        label={t('Automatic penalty')}
        value={score.penalty}
        onChange={(penalty) => props.change({ ...score, penalty })}
      />
    </fieldset>
  )
}

function DirectionEditor(props: {
  cfg: Config
  policy: Policy
  item: Direction
  change: (patch: Partial<Direction>) => void
}) {
  const { t } = useTranslation()
  const d = props.item
  const edit = props.change
  const mode = props.policy.mode === 'split' ? d.provider : props.policy.mode
  const warning = coverageWarning(props.cfg, props.policy, d)
  const labels: Record<string, string> = {
    omni: 'Omni',
    jev: 'Jev',
    dual: t('Both must agree'),
  }
  const illicit =
    d.categories.includes('illicit') || d.categories.includes('illicit/violent')
  return (
    <details className='group min-w-0'>
      <summary className='cursor-pointer text-sm font-medium wrap-anywhere'>
        {d.name} ·{' '}
        <span className='text-muted-foreground font-normal'>
          {d.enabled ? labels[mode] : t('Disabled')}
        </span>
        {d.enabled && warning && (
          <p className='mt-1 text-xs text-amber-600 dark:text-amber-400'>
            {warning}
          </p>
        )}
      </summary>
      <div className='mt-3 space-y-3'>
        <div className='grid items-end gap-3 sm:grid-cols-2'>
          <TextField
            label={t('Name')}
            value={d.name}
            onChange={(name) => edit({ name })}
          />
          <TextField
            label={t('Direction ID')}
            value={d.id}
            onChange={() => {}}
            disabled
          />
          <Toggle
            label={t('Enabled')}
            value={d.enabled}
            onChange={(enabled) => edit({ enabled })}
          />
          {props.policy.mode === 'split' && (
            <Choice
              label={t('Provider')}
              value={d.provider}
              options={Object.entries(labels)}
              onChange={(provider) => edit({ provider })}
            />
          )}
        </div>
        {mode !== 'jev' && (
          <>
            <TextField
              label={t('Omni categories, separated by commas')}
              value={d.categories.join(',')}
              onChange={(s) =>
                edit({
                  categories: s ? s.split(',').map((c) => c.trim()) : [],
                  proxy: false,
                })
              }
            />
            <p className='text-muted-foreground text-xs'>
              {t(
                'Omni has no dedicated cyberattack label. The illicit proxy is for manual review only.'
              )}
            </p>
            {illicit && (
              <Toggle
                label={t('I accept manual review for the illicit proxy')}
                value={d.proxy}
                onChange={(proxy) =>
                  edit({ proxy, auto_penalty: false, action: 'review' })
                }
              />
            )}
            <Thresholds
              label='Omni'
              score={d.omni}
              change={(omni) => edit({ omni })}
            />
          </>
        )}
        {mode !== 'omni' && (
          <>
            <TextField
              label={t('Jev question and instructions')}
              multiline
              value={d.instructions}
              onChange={(instructions) => edit({ instructions })}
            />
            <div className='grid gap-3 sm:grid-cols-2'>
              <TextField
                label={t('Positive examples')}
                multiline
                value={d.positive}
                onChange={(positive) => edit({ positive })}
              />
              <TextField
                label={t('Negative examples')}
                multiline
                value={d.negative}
                onChange={(negative) => edit({ negative })}
              />
            </div>
            <Thresholds
              label='Jev'
              score={d.jev}
              change={(jev) => edit({ jev })}
            />
          </>
        )}
        <div className='grid items-end gap-3 sm:grid-cols-2'>
          <Choice
            label={t('Action')}
            value={d.action}
            options={[
              ['block', t('Block')],
              ['review', t('Manual review')],
            ]}
            disabled={mode !== 'jev' && illicit}
            onChange={(action) => edit({ action, auto_penalty: false })}
          />
          <NumberField
            min={0}
            label={t('Disable threshold for this direction (0 to skip)')}
            value={d.disable_at}
            onChange={(disable_at) => edit({ disable_at })}
          />
          <Toggle
            label={t('Count violations')}
            value={d.count}
            onChange={(count) => edit({ count, auto_penalty: false })}
          />
          <Toggle
            label={t('Automatic penalty')}
            value={d.auto_penalty}
            disabled={
              !d.count || d.action !== 'block' || (mode !== 'jev' && illicit)
            }
            onChange={(auto_penalty) => edit({ auto_penalty })}
          />
        </div>
        <ErrorTemplate
          value={d.error}
          fallback={
            props.policy.error.status ? props.policy.error : props.cfg.error
          }
          onChange={(error) => edit({ error })}
          category={d.name}
          appealUrl={props.cfg.appeal_url}
        />
      </div>
    </details>
  )
}

export function Directions(props: {
  cfg: Config
  policy: Policy
  change: (directions: Direction[]) => void
}) {
  const { t } = useTranslation()
  const items = props.policy.directions
  const add = (existing?: Direction) => {
    const score = { review: 0.6, block: 0.9, penalty: 0.98 }
    const blank = {
      enabled: false,
      provider: 'jev',
      categories: [],
      proxy: false,
      instructions: '',
      positive: '',
      negative: '',
      omni: score,
      jev: score,
      action: 'review',
      auto_penalty: false,
      count: false,
      disable_at: 0,
      error: emptyTemplate(),
    }
    props.change([
      ...items,
      {
        ...(existing ?? blank),
        id: `rule-${nanoid(10)}`,
        name: existing ? `${existing.name} · ${t('Copy')}` : t('New direction'),
      },
    ])
  }
  const move = (index: number, next: number) => {
    const updated = [...items]
    updated.splice(next, 0, ...updated.splice(index, 1))
    props.change(updated)
  }
  return (
    <div className='space-y-2'>
      {items.map((d, i) => (
        <div key={d.id} className='space-y-3 rounded-lg border p-3'>
          <DirectionEditor
            item={d}
            cfg={props.cfg}
            policy={props.policy}
            change={(patch) =>
              props.change(
                items.map((item) => (item === d ? { ...item, ...patch } : item))
              )
            }
          />
          <div className='flex flex-wrap gap-1'>
            <Button
              size='sm'
              variant='ghost'
              onClick={() => move(i, i - 1)}
              disabled={i === 0}
            >
              {t('Move up')}
            </Button>
            <Button
              size='sm'
              variant='ghost'
              onClick={() => move(i, i + 1)}
              disabled={i === items.length - 1}
            >
              {t('Move down')}
            </Button>
            <Button size='sm' variant='ghost' onClick={() => add(d)}>
              {t('Copy')}
            </Button>
            <Button
              size='sm'
              variant='ghost'
              onClick={() => props.change(items.filter((item) => item !== d))}
            >
              {t('Remove')}
            </Button>
          </div>
        </div>
      ))}
      <Button variant='outline' onClick={() => add()}>
        {t('Add direction')}
      </Button>
    </div>
  )
}
