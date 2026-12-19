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
import { t } from 'i18next'
import { z } from 'zod'

import type { Config, Direction, Policy, Template } from '../types'

const identifier = z.string().regex(/^[\w.-]{1,64}$/)
const quota = z.number().int().positive().max(1_000_000)
export const limitsSchema = z.discriminatedUnion('mode', [
  // Disabled admission accepts an empty profile from older API clients.
  z.object({ mode: z.literal('disabled') }),
  z.object({
    mode: z.enum(['single', 'redis']),
    business: quota,
    review: quota,
    rate: quota,
    burst: quota,
  }),
])
const thresholds = z
  .object({
    review: z.number().min(0),
    block: z.number(),
    penalty: z.number().max(1),
  })
  .refine((v) => v.review <= v.block && v.block <= v.penalty)

export const templateSchema = z.object({
  status: z.number().int().min(400).max(599),
  code: identifier,
  type: identifier,
  message: z
    .string()
    .refine(
      (v) => v.trim().length > 0 && new TextEncoder().encode(v).length <= 2048
    )
    .refine(
      (v) =>
        !/[{}]/.test(
          v.replaceAll(/\{(?:request_id|category|appeal_url)\}/g, '')
        )
    ),
})

export function validatePolicy(config: Config): string | undefined {
  const positive = [
    config.wait_ms,
    config.background_ms,
    config.window_hours,
    config.watch_minutes,
    config.high_minutes,
    config.high_at,
    config.disable_at,
    config.retention_days,
    config.max_storage_bytes,
    config.cleanup_minutes,
    config.low_water,
    config.high_water,
    config.workers,
    config.queue,
    config.queue_bytes,
    config.max_bytes,
    config.failures,
    config.min_samples,
    config.cooldown_sec,
    config.probe_concurrency,
    config.recovery,
  ]
  if (
    !positive.every((n) => Number.isSafeInteger(n) && n > 0) ||
    !Number.isSafeInteger(config.min_free_bytes) ||
    config.min_free_bytes < 0 ||
    config.max_bytes > config.queue_bytes
  ) {
    return t(
      'Check timeouts, capacities, recovery settings and storage limits.'
    )
  }
  if (
    config.high_at <= 1 ||
    config.disable_at <= config.high_at ||
    config.watch_minutes > config.high_minutes ||
    config.low_water >= config.high_water ||
    config.high_water > 100
  ) {
    return t(
      'Review escalation thresholds, risk durations and storage watermarks.'
    )
  }
  if (
    ![
      config.limits,
      ...Object.values(config.groups),
      ...Object.values(config.users),
    ].every((value) => limitsSchema.safeParse(value).success)
  ) {
    return t('All account limits must be positive integers.')
  }
  if (
    !templateSchema.safeParse(config.error).success ||
    !Object.values(config.channel_errors).every(
      (value) => templateSchema.safeParse(value).success
    )
  ) {
    return t('Check the response status, code, type and placeholders.')
  }
  const warn = config.warn_at ?? 0
  if (!Number.isSafeInteger(warn) || warn < 0 || warn >= config.disable_at) {
    return t('The warning threshold must be below the suspension threshold.')
  }
  for (const message of [
    config.warning_message,
    config.disabled_message,
    config.unban_message,
  ]) {
    if (
      message &&
      (new TextEncoder().encode(message).length > 1024 ||
        /[{}]/.test(
          message.replaceAll(
            /\{(?:site_id|event_id|category|count|time|appeal_url)\}/g,
            ''
          )
        ))
    ) {
      return t('Check notification placeholders and template length.')
    }
  }
  if (!config.enabled) return
  for (const p of config.policies) {
    if (p.error.status !== 0 && !templateSchema.safeParse(p.error).success) {
      return t('Invalid policy response template')
    }
    for (const d of p.directions) {
      if (d.error.status !== 0 && !templateSchema.safeParse(d.error).success) {
        return t('Invalid direction response template')
      }
      if (!d.enabled) continue
      if (
        !thresholds.safeParse(d.omni).success ||
        !thresholds.safeParse(d.jev).success
      ) {
        return [d.name, t('Use 0 ≤ review ≤ block ≤ penalty ≤ 1.')].join(' · ')
      }
    }
  }
}

export function normalizePolicy(cfg: Config): Config {
  return {
    ...cfg,
    users: cfg.users ?? {},
    groups: cfg.groups ?? {},
    channel_errors: cfg.channel_errors ?? {},
    nodes: (cfg.nodes ?? []).map((n) => ({
      ...n,
      keys: n.keys ?? [],
      extensions: n.extensions ?? [],
    })),
    policies: (cfg.policies ?? []).map((p) => ({
      ...p,
      nodes: p.nodes ?? [],
      directions: (p.directions ?? []).map((d) => ({
        ...d,
        categories: d.categories ?? [],
      })),
    })),
  }
}

export function emptyTemplate(): Template {
  return { status: 0, code: '', type: '', message: '' }
}

export function templatePreview(
  value: Template,
  category: string,
  appealUrl: string
): string {
  return value.message.replaceAll(
    /\{(request_id|category|appeal_url)\}/g,
    (_, key: string) => {
      if (key === 'category') return category
      if (key === 'appeal_url') return appealUrl
      return 'req-0001'
    }
  )
}

export function canLimitOmni(policy: Policy): boolean {
  const providers = new Set(
    policy.directions
      .filter((d) => d.enabled)
      .map((d) => (policy.mode === 'split' ? d.provider : policy.mode))
  )
  return providers.has('omni') && !providers.has('dual')
}

export function coverageWarning(cfg: Config, p: Policy, d: Direction) {
  const nodes = cfg.nodes.filter(
    (n) => n.enabled && p.nodes.includes(n.id) && n.keys.some((k) => k.trim())
  )
  const mode = p.mode === 'split' ? d.provider : p.mode
  if (
    mode !== 'omni' &&
    (!nodes.some((n) => n.provider === 'jev') || !d.instructions.trim())
  ) {
    return t('Jev needs an active node and a question.')
  }
  if (mode === 'jev') return
  if (!nodes.some((n) => n.provider === 'omni') || !d.categories.length) {
    return t('Select an active Omni node and supported categories.')
  }
  if (
    d.categories.some((c) => c === 'illicit' || c === 'illicit/violent') &&
    !d.proxy
  ) {
    return t('Confirm the limitations of the illicit proxy.')
  }
}
