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
  probes_enabled: z.boolean(),
  gemini_only: z.boolean(),
  daily_tokens: whole(0, 100000000),
  channel_daily_tokens: whole(0, 100000000),
  cooldown_hours: whole(1, 720),
})
export type ProbeSettingsForm = z.infer<typeof settingsSchema>

export interface Settings extends ProbeSettingsForm {
  enabled: boolean
}

export const protocolNames = {
  chat: 'Chat Completions',
  responses: 'Responses',
  claude: 'Claude Messages',
  gemini: 'Gemini',
}

type Protocol = keyof typeof protocolNames

export interface ToolProbe {
  id: number
  channel_id: number
  result: string
  upstream_protocol?: Protocol | ''
  reserved_tokens: number
  tokens: number
  started_at: number
  finished_at: number
  timeout_seconds?: number
}

export interface ToolOverview {
  settings: Settings
  history: ToolProbe[]
  used_tokens: number
  channel_usage: Record<string, number>
}

export type ToolStrategy = 'native' | 'repair' | 'prompt'
export type ToolAction = ToolStrategy | 'auto' | 'reset'

export interface ToolTarget {
  channel_id: number
  cache_key: string
  key_fingerprint?: string
  upstream_model: string
  upstream_protocol: Protocol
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
