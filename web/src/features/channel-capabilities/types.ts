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
import { z } from 'zod'

const whole = (min: number, max: number) =>
  z
    .int('Enter a whole number in the allowed range.')
    .min(min, 'Enter a whole number in the allowed range.')
    .max(max, 'Enter a whole number in the allowed range.')

export const settingsSchema = z.object({
  enabled: z.boolean(),
  probes_enabled: z.boolean(),
  // Older servers omit these switches. Do not invent a preference on save.
  gemini_only: z.boolean().optional(),
  gemini_defaults: z.boolean().optional(),
  daily_tokens: whole(0, 100000000),
  channel_daily_tokens: whole(0, 100000000),
  cooldown_hours: whole(1, 720),
  anomaly_threshold: whole(2, 100),
})
export type Settings = z.infer<typeof settingsSchema>

export const protocolNames = {
  chat: 'Chat Completions',
  responses: 'Responses',
  claude: 'Claude Messages',
  gemini: 'Gemini',
}

const tokenLimit = whole(0, 2000000)
const emptyChecks = {
  require_json: false,
  required_text: '',
  forbidden_text: '',
  reply_language: '',
  required_tool: '',
} as const

export const profileSchema = z
  .object({
    config_version: z.int().positive().optional(),
    channel_id: z.int().positive('Select a channel'),
    model: z.string().trim().min(1, 'Select a model').max(255),
    protocol: z.enum(['chat', 'responses', 'claude', 'gemini']),
    key_index: z.int().nonnegative().optional(),
    strategy: z.enum(['monitor', 'auto', 'reject', 'reroute', 'trim']),
    context_limit: tokenLimit,
    reserve_tokens: tokenLimit,
    reinforce_at: tokenLimit,
    reminder: z
      .string()
      .trim()
      .max(1024, 'Limit the reminder to 1,024 characters.'),
    probe_target: whole(1024, 262144),
    auto_probe: z.boolean(),
    initial_probe_mode: z.enum(['health_check', 'on_demand']),
    behavior_mode: z.enum(['auto', 'off', 'custom']),
    require_json: z.boolean(),
    required_text: z.string().trim(),
    forbidden_text: z.string().trim(),
    reply_language: z.enum(['', 'zh', 'en']),
    required_tool: z.string().trim(),
    behavior_retest: z.boolean(),
    locked: z.boolean(),
  })
  .overwrite((p) => {
    if (p.behavior_mode === 'custom') return p
    return {
      ...p,
      ...emptyChecks,
      behavior_retest: p.behavior_mode === 'auto' && p.behavior_retest,
    }
  })
  .refine((p) => p.context_limit === 0 || p.reserve_tokens < p.context_limit, {
    path: ['reserve_tokens'],
    message: 'Reserve fewer tokens than the context limit.',
  })
  .refine((p) => !p.reinforce_at || p.reminder.length > 0, {
    path: ['reminder'],
    message: 'Enter a reminder or set the threshold to zero.',
  })
  .superRefine((p, ctx) => {
    if (p.behavior_mode !== 'custom') return
    if (
      !p.require_json &&
      !p.required_text &&
      !p.forbidden_text &&
      !p.reply_language &&
      !p.required_tool
    ) {
      ctx.addIssue({
        code: 'custom',
        path: ['behavior_mode'],
        message: 'Add at least one custom check.',
      })
    }
    if (p.forbidden_text && p.required_text.includes(p.forbidden_text)) {
      ctx.addIssue({
        code: 'custom',
        path: ['forbidden_text'],
        message: 'Required text cannot contain forbidden text.',
      })
    }
    for (const key of [
      'required_text',
      'forbidden_text',
      'required_tool',
    ] as const) {
      const tool = key === 'required_tool'
      if ([...p[key]].length > (tool ? 64 : 128)) {
        ctx.addIssue({
          code: 'custom',
          path: [key],
          message: tool
            ? 'Use up to 64 characters.'
            : 'Use up to 128 characters.',
        })
      }
      if (p[key].includes('\0')) {
        ctx.addIssue({
          code: 'custom',
          path: [key],
          message: 'Remove null characters.',
        })
      }
    }
  })

export type ProfileForm = z.infer<typeof profileSchema>

export const newProfile: ProfileForm = {
  channel_id: 0,
  model: '',
  protocol: 'chat',
  strategy: 'monitor',
  context_limit: 0,
  reserve_tokens: 0,
  reinforce_at: 0,
  reminder: '',
  probe_target: 8192,
  auto_probe: false,
  initial_probe_mode: 'health_check',
  behavior_mode: 'auto',
  ...emptyChecks,
  behavior_retest: false,
  locked: false,
}

export interface BehaviorSummary {
  state: 'insufficient' | 'stable' | 'suspect' | 'degraded'
  samples: number
  failures: number
  skipped: number
  duplicates: number
  last_observed_at: number
  suspect_tokens: number
  baseline_samples: number
  baseline_rate: number
  long_samples: number
  long_rate: number
  reasons: Record<string, number>
  bands: { min_tokens: number; samples: number; failures: number }[]
}

interface ProtocolSelection {
  status: 'ready' | 'unknown' | 'unsupported'
  upstream_protocol?: ProfileForm['protocol']
  probe_ingress?: ProfileForm['protocol']
  source?: 'relay' | 'health_check' | 'probe'
  succeeded_at?: number
  unsupported_at?: number
}

export interface Profile extends ProfileForm {
  id: number
  channel_name: string
  gemini_channel?: boolean
  gemini_default?: boolean
  probe_output_limit?: number
  protocol_selection?: ProtocolSelection
  upstream_model: string
  key_fingerprint: string
  config_version: number
  state: string
  verified_tokens: number
  reliable_tokens?: number
  effective_tokens?: number
  recall_guard_tokens?: number
  recall_guard_until?: number
  protection_action?: string
  protection_reason?: string
  protection_at?: number
  quality?: Partial<
    Record<
      | 'empty'
      | 'reasoning_only'
      | 'interrupted'
      | 'stream_error'
      | 'invalid_tool'
      | 'output_overrun',
      number
    >
  >
  failed_tokens: number
  instruction_tokens: number
  observed_tokens: number
  samples: number
  anomalies: number
  unknown_samples: number
  consecutive: number
  last_observed_at: number
  last_probe_at: number
  running_until: number
  probe_count: number
  probe_boundary?: number
  probe_failures?: number
  probe_retry_at?: number
  probe_step?: number
  probe_misses?: number
  probe_recoveries?: number
  probe_tokens: number
  last_result: string
  behavior?: BehaviorSummary
}

export interface Probe {
  id: number
  profile_id: number
  channel_id: number
  reason: string
  result: string
  upstream_protocol?: ProfileForm['protocol'] | ''
  probe_ingress?: ProfileForm['protocol'] | ''
  protocol_source?: ProtocolSelection['source'] | 'manual' | ''
  diagnostic_only?: boolean
  target: number
  reserved_tokens: number
  tokens: number
  started_at: number
  finished_at: number
  timeout_seconds?: number
  instruction: boolean
  head: boolean
  middle: boolean
  tail: boolean
}

export interface Capabilities {
  settings: Settings
  profiles: Profile[]
  history: Probe[]
  used_today: number
  channel_usage: Record<string, number>
}

export type ToolStrategy = 'native' | 'repair' | 'prompt'
export type ToolAction = ToolStrategy | 'auto' | 'reset'

export interface ToolTarget {
  channel_id: number
  cache_key: string
  key_fingerprint?: string
  upstream_model: string
  upstream_protocol: ProfileForm['protocol']
  stream: boolean
  context_floor: number
  strategy: ToolStrategy | 'unknown' | ''
  forced_trial_strategy?: 'prompt' | 'repair'
  forced_trial_until?: number
  failures: number
  last_failure: string
  observed_at: number
  degraded_at?: number
  recoveries?: number
  expires_at: number
  locked: boolean
}

export interface ChannelTools {
  enabled: boolean
  passthrough: boolean
  strategies: ToolTarget[] | null
}
