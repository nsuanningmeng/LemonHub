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
export type Limits = {
  mode: string
  business: number
  review: number
  rate: number
  burst: number
}
export type Template = {
  status: number
  code: string
  type: string
  message: string
}
export type Config = {
  version: number
  enabled: boolean
  mode: string
  wait_ms: number
  background_ms: number
  limits: Limits
  groups: Record<string, Limits>
  users: Record<string, Limits>
  default_policy: string
  policies: Policy[]
  nodes: RiskNode[]
  error: Template
  channel_errors: Record<string, Template>
  appeal_url: string
  workers: number
  queue: number
  queue_bytes: number
  max_bytes: number
  failures: number
  min_samples: number
  cooldown_sec: number
  probe_concurrency: number
  recovery: number
  window_hours: number
  watch_minutes: number
  high_minutes: number
  high_at: number
  disable_at: number
  auto_disable: boolean
  warn_at?: number
  warning_message?: string
  disabled_message?: string
  unban_message?: string
  notify_user: boolean
  admin_email: string
  retention_days: number
  max_storage_bytes: number
  min_free_bytes: number
  cleanup_minutes: number
  high_water: number
  low_water: number
}
export type RiskNode = {
  id: string
  name: string
  enabled: boolean
  provider: string
  base_url: string
  model: string
  keys: string[]
  group: string
  concurrency: number
  timeout_ms: number
  weight: number
  context: number
  rpm: number
  tpm: number
  extensions: string[]
}
export type Policy = {
  id: string
  name: string
  mode: string
  omni_current_turn?: boolean
  nodes: string[]
  directions: Direction[]
  error: Template
}
export type Direction = {
  id: string
  name: string
  enabled: boolean
  provider: string
  categories: string[]
  proxy: boolean
  instructions: string
  positive: string
  negative: string
  omni: Threshold
  jev: Threshold
  action: string
  auto_penalty: boolean
  count: boolean
  disable_at: number
  error: Template
}
export type Threshold = {
  review: number
  block: number
  penalty: number
}
export type Score = {
  omni_current_turn?: boolean
  omni_omitted_bytes?: number
  direction: string
  node: string
  model: string
  provider: string
  category: string
  value: number
  start: number
  end: number
}
export type ReviewResult = {
  result: string
  reason: string
  direction: string
  scores: Score[]
  hits: string[]
  penalties: string[]
  missing: string[]
  duration_ms: number
}

export type ConfigResponse = {
  site_id: number
  config: Config
  draft?: Config | null
  versions: { version: number; actor_id: number; created_at: number }[] | null
  channels: number
  legacy_channels: number
  users: number
}

export type WhitelistEntry = {
  user_id: number
  site_id: number
  username: string
  reason: string
  expires_at: number
  actor_id: number
  updated_at: number
  version: number
  status: 'active' | 'expired' | 'revoked'
}
export type WhitelistPage = {
  items: WhitelistEntry[] | null
  total: number
  site_id: number
}
export type Audit = {
  id: number
  actor_id: number
  user_id: number
  created_at: number
  action: string
  before: string
  after: string
  reason: string
}
export type UserOption = { id: number; username: string; site_id: number }
