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
import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'

import { riskPost } from '../api'
import { OmniOmission } from '../components/results'
import { Directions } from './Directions'
import { ErrorTemplate } from './ErrorTemplates'
import {
  Block,
  Choice,
  Metadata,
  QueryError,
  TextField,
  Toggle,
} from './Fields'
import { canLimitOmni } from './lib/validation'
import type { Config, Policy, ReviewResult } from './types'

function PolicyTest(props: { cfg: Config; policy: Policy; siteId: number }) {
  const { t } = useTranslation()
  const [sample, setSample] = useState('')
  const test = useMutation({
    gcTime: 0,
    mutationFn: async () => {
      const response = await riskPost<ReviewResult>(
        '/test',
        { input: sample, config: props.cfg, policy: props.policy.id },
        { site_id: props.siteId }
      )
      return { response, directions: props.policy.directions }
    },
  })
  return (
    <Block
      title={t('Test policy')}
      description={t(
        'Use synthetic examples only. Tests send the sample to selected nodes without penalties or emails.'
      )}
    >
      <TextField
        multiline
        label={t('Test sample')}
        value={sample}
        onChange={(value) => {
          setSample(value)
          test.reset()
        }}
        disabled={test.isPending}
      />
      <Button
        disabled={test.isPending || !sample.trim()}
        variant='outline'
        onClick={() => test.mutate()}
      >
        {test.isPending ? t('Testing...') : t('Run test')}
      </Button>
      <QueryError error={test.error} />
      <OmniOmission scores={test.data?.response.scores} />
      {test.data && (
        <Metadata
          value={{
            ...test.data.response,
            thresholds: test.data.directions
              .filter((d) => d.enabled)
              .map((d) => ({
                id: d.id,
                omni: d.omni,
                jev: d.jev,
                action: d.action,
              })),
          }}
        />
      )}
    </Block>
  )
}

export function Policies(props: {
  cfg: Config
  edit: (patch: Partial<Config>) => void
  siteId: number
}) {
  const { t } = useTranslation()
  const cfg = props.cfg
  const scopeHint = useId()
  const [id, setId] = useState(cfg.default_policy)
  const policy = cfg.policies.find((p) => p.id === id) ?? cfg.policies[0]
  const options = cfg.policies.map<[string, string]>((p) => [p.id, p.name])
  if (!policy) return null
  const canLimit = canLimitOmni(policy)
  const edit = (patch: Partial<Policy>) =>
    props.edit({
      policies: cfg.policies.map((p) =>
        p === policy ? { ...p, ...patch } : p
      ),
    })
  return (
    <div className='space-y-4'>
      <Block title={t('Review policies')}>
        <div className='grid items-end gap-3 sm:grid-cols-2'>
          <Choice
            label={t('Site default')}
            value={cfg.default_policy}
            options={options}
            onChange={(default_policy) => props.edit({ default_policy })}
          />
          <Choice
            label={t('Editing policy')}
            value={policy.id}
            options={options}
            onChange={setId}
          />
          <TextField
            label={t('Name')}
            value={policy.name}
            onChange={(name) => edit({ name })}
          />
          <Choice
            label={t('Model assignment')}
            value={policy.mode}
            options={[
              ['omni', t('Omni only')],
              ['jev', t('Jev only')],
              ['split', t('By direction')],
              ['dual', t('Both must agree')],
            ]}
            onChange={(mode) => edit({ mode })}
          />
        </div>
        <div className='flex flex-wrap items-center gap-2'>
          <code className='text-muted-foreground mr-auto text-xs'>
            {policy.id}
          </code>
          <Button
            size='sm'
            variant='outline'
            onClick={() => {
              const next = {
                ...policy,
                id: `policy-${nanoid(10)}`,
                name: `${policy.name} · ${t('Copy')}`,
              }
              props.edit({ policies: [...cfg.policies, next] })
              setId(next.id)
            }}
          >
            {t('Duplicate policy')}
          </Button>
          <Button
            size='sm'
            variant='outline'
            disabled={policy.id === cfg.default_policy}
            onClick={() => {
              props.edit({ policies: cfg.policies.filter((p) => p !== policy) })
              setId(cfg.default_policy)
            }}
          >
            {t('Remove policy')}
          </Button>
        </div>
        <div className='grid gap-3 sm:grid-cols-2'>
          {cfg.nodes.map((n) => (
            <Toggle
              key={n.id}
              label={`${n.name} · ${n.enabled ? t('Enabled') : t('Disabled')}`}
              value={policy.nodes.includes(n.id)}
              onChange={(value) =>
                edit({
                  nodes: value
                    ? [...policy.nodes, n.id]
                    : policy.nodes.filter((node) => node !== n.id),
                })
              }
            />
          ))}
        </div>
        <section className='space-y-1'>
          <Toggle
            label={t('Limit Omni to the current user turn')}
            value={canLimit && !!policy.omni_current_turn}
            disabled={!canLimit}
            describedBy={scopeHint}
            onChange={(omni_current_turn) => edit({ omni_current_turn })}
          />
          <p
            id={scopeHint}
            className='text-muted-foreground text-xs leading-relaxed'
          >
            {canLimit ? (
              <>
                {t(
                  'Omni groups consecutive user messages and adds brief context for continuations. If it cannot identify the turn, it uses the structured input.'
                )}{' '}
                {t(
                  'Omitting earlier messages, system instructions and tools saves tokens but can hide risks. Jev and policies requiring both models to agree still use the full input.'
                )}
                <br />
                {t(
                  'Omni reviews all retained text in chunks of up to 12,000 characters, usually with 128 characters of overlap. Node byte limits can reduce the chunk size. Up to 4 chunks run in parallel.'
                )}{' '}
                {t(
                  'Above 262,144 characters, Omni keeps 131,072 characters at each end and may miss risks in the middle. A match on clipped input can block the request but cannot trigger an automatic penalty on its own.'
                )}
              </>
            ) : (
              t(
                'Available when at least one active direction uses Omni and none require both models to agree.'
              )
            )}
          </p>
        </section>
        <ErrorTemplate
          value={policy.error}
          fallback={cfg.error}
          appealUrl={cfg.appeal_url}
          onChange={(error) => edit({ error })}
        />
      </Block>
      <Block
        title={t('Review directions')}
        description={t('Use 0 ≤ review ≤ block ≤ penalty ≤ 1.')}
      >
        <Directions
          cfg={cfg}
          policy={policy}
          change={(directions) => edit({ directions })}
        />
      </Block>
      <PolicyTest
        key={policy.id}
        cfg={cfg}
        policy={policy}
        siteId={props.siteId}
      />
    </div>
  )
}
