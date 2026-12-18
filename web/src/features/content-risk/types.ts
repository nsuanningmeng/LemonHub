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
import type { Policy, ReviewResult } from './policy/types'

export type NodeStatus = {
  missing?: string[]
  id: string
  group: string
  model: string
  open: boolean
  opened_at: number
  last_probe: number
  recovered_at: number
  active: number
  calls: number
  errors: number
  probes: number
  rps: number
  tps: number
  reason: string
}

export type RiskStatus = {
  default_policy?: string
  policies?: { id: string; name: string }[] | null
  site_id: number
  permissions: string[]
  enabled: boolean
  mode: 'observe' | 'block'
  version: number
  configured: boolean
  legacy: boolean
  legacy_mode?: 'off' | 'warn' | 'enforce'
  engine_visible?: boolean
  engine: {
    workers: number
    worker_capacity: number
    queued: number
    queue_capacity: number
    queue_bytes: number
    queue_byte_capacity: number
    processed: number
    rejected: number
    nodes: NodeStatus[] | null
  }
  metrics: Record<string, number>
  storage: {
    pending_expiry?: number
    evidence_key_ready?: boolean
    used_bytes: number
    free_bytes: number
    last_cleanup: number
    last_deleted: number
    missing_count: number
  } | null
}

export type RiskAccount = {
  user_id: number
  site_id: number
  count: number
  level: string
  level_since: number
  level_until: number
  disabled_event_id: number
  review_unban: boolean
  version: number
}

export type EventDetails = {
  can_act: boolean
  event: RiskEvent
  history:
    | {
        id: number
        actor_id: number
        action: string
        note: string
        created_at: number
      }[]
    | null
  mail:
    | {
        id: number
        recipient: string
        kind?: string
        status: string
        attempts: number
        created_at: number
      }[]
    | null
  account: RiskAccount
}

export type EventPage = {
  items: RiskEvent[] | null
  total: number
}

export type RiskEvent = {
  id: number
  site_id: number
  user_id: number
  username: string
  request_id: string
  channel_id: number
  model: string
  path: string
  mode: string
  policy: string
  version: number
  exemption_version: number
  result: string
  reason: string
  node: string
  direction: string
  duration_ms: number
  created_at: number
  admitted_at: number
  started_at: number
  deadline: number
  decided_at: number
  sent_at: number
  details: ReviewResult
  rules?: Policy
  count: number
  status: string
  evidence_status: string
  evidence_reason: string
  evidence_bytes: number
  mail_status: string
  confirmed_at: number
  level_before: string
  level_after: string
  disabled: boolean
}

export type EventFilters = Record<string, string | number>
