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

import type { Profile, ProfileForm } from './types'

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
    baseline: t('Baseline failed'),
    error: t('Probe failed'),
    expired: t('Expired'),
  }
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
