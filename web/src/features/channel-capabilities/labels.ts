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
import type { TFunction } from 'i18next'

import type { StatusVariant } from '@/components/status-badge'

import {
  protocolNames,
  type Probe,
  type Profile,
  type ProfileForm,
} from './types'

export function probeScopeLabel(t: TFunction, geminiOnly: boolean) {
  return geminiOnly ? t('Gemini channels only') : t('All channel types')
}

export function geminiDefaultsNotice(t: TFunction) {
  return t(
    'If capability settings have never been saved, the first automatically created Gemini profile enables paid probes for Gemini channels only. This also applies after an upgrade. Budgets per UTC day are 65,536 tokens site-wide and 16,384 per channel. Saved switches and zero budgets take precedence.'
  )
}

export function behaviorStatus(
  t: TFunction,
  profile: Profile
): [string, StatusVariant] {
  if (profile.behavior_mode === 'off') return [t('Disabled'), 'neutral']
  switch (profile.behavior?.state) {
    case 'stable':
      return [t('Stable'), 'success']
    case 'suspect':
      return [t('Possible decline'), 'warning']
    case 'degraded':
      return [t('Lower compliance'), 'danger']
    default:
      return [t('Insufficient data'), 'neutral']
  }
}

export function stateLabels(
  t: TFunction
): Record<string, [string, StatusVariant]> {
  return {
    unknown: [t('Not tested'), 'neutral'],
    normal: [t('Normal'), 'success'],
    suspect: [t('Suspected anomaly'), 'warning'],
    pending: [t('Retest pending'), 'warning'],
    degraded: [t('Degraded'), 'danger'],
    recovery: [t('Possible recovery'), 'info'],
    unstable: [t('Unstable'), 'purple'],
    insufficient: [t('Insufficient data'), 'neutral'],
    stale: [t('Configuration changed'), 'warning'],
  }
}

export function strategyLabels(
  t: TFunction
): Record<ProfileForm['strategy'], string> {
  return {
    monitor: t('Monitor only'),
    auto: t('Automatic protection'),
    reject: t('Reject oversized requests'),
    reroute: t('Try another channel'),
    trim: t('Trim older messages'),
  }
}

export function resultLabels(t: TFunction): Record<string, string> {
  return {
    changed: t('Configuration changed'),
    running: t('Running'),
    ok: t('Passed'),
    overflow: t('Context overflow'),
    instruction: t('Instruction missed'),
    recall: t('Recall incomplete'),
    head_loss: t('Start of input lost'),
    truncated: t('Probable input truncation'),
    output_overrun: t('Reported output exceeds the limit'),
    native: t('Native calls'),
    repair: t('Text repair'),
    prompt: t('Prompt simulation'),
    baseline: t('Baseline failed'),
    protocol_unsupported: t('Unsupported protocol'),
    rate_limited: t('Rate Limited'),
    timeout: t('Probe timed out'),
    upstream_error: t('Upstream error'),
    auth_error: t('Authentication failed'),
    model_unavailable: t('Model unavailable'),
    error: t('Probe failed'),
    expired: t('Expired'),
  }
}

export function protocolSourceLabel(
  t: TFunction,
  source: Probe['protocol_source']
) {
  switch (source) {
    case 'relay':
      return t('Routed request')
    case 'health_check':
      return t('Channel health check')
    case 'probe':
      return t('Probe')
    case 'manual':
      return t('Manual')
    default:
      return t('Unknown')
  }
}

export function upstreamLabel(
  t: TFunction,
  selection: NonNullable<Profile['protocol_selection']>
) {
  if (selection.status === 'unsupported') return t('Unsupported protocol')
  if (selection.status === 'unknown') return t('Awaiting a compatible response')
  return selection.upstream_protocol
    ? (protocolNames[selection.upstream_protocol] ?? t('Unknown'))
    : t('Unknown')
}

export function automaticProtocolNotice(t: TFunction) {
  return t(
    'Automatic probes wait for a successful response on a compatible protocol for this model and route.'
  )
}

export function reasonLabels(t: TFunction): Record<string, string> {
  return {
    initial: t('First probe'),
    health_check: t('Channel health check'),
    manual: t('Manual'),
    anomaly: t('Anomaly'),
    recovery: t('Recovery check'),
    behavior: t('Instruction retest'),
  }
}

export function firstProbeLabel(
  t: TFunction,
  mode: ProfileForm['initial_probe_mode']
) {
  return mode === 'health_check'
    ? t('After a successful channel check')
    : t('After the first observed request')
}
