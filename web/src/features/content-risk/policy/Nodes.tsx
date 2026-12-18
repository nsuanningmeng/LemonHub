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
import { useMutation } from '@tanstack/react-query'
import { nanoid } from 'nanoid'
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Button } from '@/components/ui/button'

import { riskPost } from '../api'
import {
  Block,
  Choice,
  NumberField,
  QueryError,
  TextField,
  Toggle,
} from './Fields'
import type { Config, RiskNode } from './types'

function defaultNode(provider: string): RiskNode {
  const omni = provider === 'omni'
  return {
    id: `${provider}-${nanoid(10)}`,
    name: omni ? 'OpenAI Omni' : 'TypeSafe Jev',
    provider,
    enabled: false,
    base_url: omni ? 'https://api.openai.com' : 'https://api.typesafe.ai',
    model: omni ? 'omni-moderation-latest' : 'jev-1.16.0',
    keys: [],
    group: omni ? 'openai' : 'typesafe',
    concurrency: 8,
    timeout_ms: 3000,
    weight: 1,
    context: omni ? 8192 : 32000,
    rpm: 0,
    tpm: 0,
    extensions: [],
  }
}

function KeyPool(props: { keys: string[]; setKeys: (keys: string[]) => void }) {
  const { t } = useTranslation()
  const count = props.keys.length
  // Never expose credential text as a React key.
  const slots = useMemo(
    () => Array.from({ length: count }, () => nanoid()),
    [count]
  )
  return (
    <div className='space-y-2'>
      <div className='flex items-center justify-between text-sm'>
        {t('API key pool')}
        <Button
          size='sm'
          variant='outline'
          onClick={() => props.setKeys([...props.keys, ''])}
        >
          {t('Add key')}
        </Button>
      </div>
      {props.keys.map((key, i) => (
        <div key={slots[i]} className='flex items-end gap-2'>
          {/^\*{4}.{0,4}$/u.test(key) ? (
            <code className='bg-muted flex-1 rounded-lg p-2 text-xs'>
              {key}
            </code>
          ) : (
            <TextField
              className='flex-1'
              label={t('New key')}
              value={key}
              secret
              onChange={(value) => {
                // The server treats this prefix as a request to reuse a key.
                // Never accept it from a password field or display pasted data.
                if (value.startsWith('****')) {
                  toast.error(t('New API keys cannot start with ****.'))
                  return
                }
                props.setKeys(
                  props.keys.map((item, j) => (j === i ? value : item))
                )
              }}
            />
          )}
          <Button
            size='sm'
            variant='outline'
            onClick={() => props.setKeys(props.keys.filter((_, j) => j !== i))}
          >
            {t('Remove')}
          </Button>
        </div>
      ))}
      <p className='text-muted-foreground text-xs'>
        {t(
          'Remove all keys before changing the endpoint or provider. All keys share the quota group.'
        )}
      </p>
    </div>
  )
}

function NodeEditor(props: {
  node: RiskNode
  change: (patch: Partial<RiskNode>) => void
  remove: () => void
  test: () => void
  pending: boolean
}) {
  const { t } = useTranslation()
  const n = props.node
  const edit = props.change
  return (
    <details className='rounded-lg border p-3'>
      <summary className='cursor-pointer text-sm font-medium wrap-anywhere'>
        {n.name} ·{' '}
        <span className='text-muted-foreground font-normal'>
          {n.model} · {n.enabled ? t('Enabled') : t('Disabled')} ·{' '}
          {n.keys.length} {t('Keys')}
        </span>
      </summary>
      <div className='mt-4 space-y-4'>
        <div className='grid items-end gap-3 sm:grid-cols-2 xl:grid-cols-3'>
          <TextField
            label={t('Name')}
            value={n.name}
            onChange={(name) => edit({ name })}
          />
          <TextField
            label={t('Node ID')}
            value={n.id}
            onChange={() => {}}
            disabled
          />
          <Toggle
            label={t('Enabled')}
            value={n.enabled}
            onChange={(enabled) => edit({ enabled })}
          />
          <Choice
            label={t('Provider')}
            value={n.provider}
            disabled={n.keys.length > 0}
            options={[
              ['omni', 'Omni'],
              ['jev', 'Jev'],
            ]}
            onChange={(provider) => {
              const defaults = defaultNode(provider)
              const previous = defaultNode(n.provider)
              edit({
                provider,
                base_url: defaults.base_url,
                model: defaults.model,
                name: n.name === previous.name ? defaults.name : n.name,
                group: n.group === previous.group ? defaults.group : n.group,
                context:
                  n.context === previous.context ? defaults.context : n.context,
                extensions: [],
              })
            }}
          />
          <TextField
            label={t('Base URL')}
            value={n.base_url}
            disabled={n.keys.length > 0}
            onChange={(base_url) => edit({ base_url })}
          />
          <TextField
            label={t('Model')}
            value={n.model}
            onChange={(model) => edit({ model })}
          />
          <TextField
            label={t('Quota group')}
            value={n.group}
            onChange={(group) => edit({ group })}
          />
          <NumberField
            min={0}
            label='RPM'
            value={n.rpm}
            onChange={(rpm) => edit({ rpm })}
          />
          <NumberField
            min={0}
            label='TPM'
            value={n.tpm}
            onChange={(tpm) => edit({ tpm })}
          />
          <NumberField
            label={t('Concurrency')}
            value={n.concurrency}
            onChange={(concurrency) => edit({ concurrency })}
          />
          <NumberField
            label={t('Weight')}
            value={n.weight}
            onChange={(weight) => edit({ weight })}
          />
          <NumberField
            label={t('Timeout (ms)')}
            value={n.timeout_ms}
            onChange={(timeout_ms) => edit({ timeout_ms })}
          />
          <NumberField
            label={t('Context tokens')}
            min={256}
            value={n.context}
            onChange={(context) => edit({ context })}
          />
          {n.provider === 'omni' && (
            <TextField
              label={t('Verified extension categories')}
              value={n.extensions.join(',')}
              onChange={(v) => edit({ extensions: v ? v.split(',') : [] })}
            />
          )}
        </div>
        <KeyPool keys={n.keys} setKeys={(keys) => edit({ keys })} />
        <div className='flex flex-wrap justify-end gap-2'>
          <Button variant='outline' onClick={props.remove}>
            {t('Remove node')}
          </Button>
          <Button
            disabled={
              props.pending ||
              !n.keys.length ||
              n.keys.some((key) => !key.trim())
            }
            onClick={props.test}
          >
            {t('Test connection')}
          </Button>
        </div>
      </div>
    </details>
  )
}

export function Nodes(props: {
  cfg: Config
  edit: (patch: Partial<Config>) => void
  siteId: number
}) {
  const { t } = useTranslation()
  const nodes = props.cfg.nodes
  const probe = useMutation({
    gcTime: 0,
    mutationFn: (node: string) =>
      riskPost('/test', { node, config: props.cfg }, { site_id: props.siteId }),
    onSuccess: () => toast.success(t('Connection successful')),
  })
  return (
    <Block
      title={t('Review nodes')}
      description={t(
        'Only selected nodes receive review inputs. Connection tests use a synthetic sample.'
      )}
    >
      {nodes.map((node, i) => (
        <NodeEditor
          key={node.id}
          node={node}
          change={(patch) =>
            props.edit({
              nodes: nodes.map((n, j) => (i === j ? { ...n, ...patch } : n)),
            })
          }
          remove={() =>
            props.edit({
              nodes: nodes.filter((_, j) => i !== j),
              policies: props.cfg.policies.map((p) => ({
                ...p,
                nodes: p.nodes.filter((id) => id !== node.id),
              })),
            })
          }
          test={() => probe.mutate(node.id)}
          pending={probe.isPending}
        />
      ))}
      <QueryError error={probe.error} />
      <div className='flex flex-wrap gap-2'>
        {['omni', 'jev'].map((provider) => (
          <Button
            key={provider}
            variant='outline'
            onClick={() =>
              props.edit({ nodes: [...nodes, defaultNode(provider)] })
            }
          >
            {t('Add node')} · {provider === 'omni' ? 'Omni' : 'Jev'}
          </Button>
        ))}
      </div>
    </Block>
  )
}
