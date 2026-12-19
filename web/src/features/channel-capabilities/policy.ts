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
import type { Profile, ProfileForm } from './types'

// The server omits guards when the policy is inactive. A snapshot can
// outlive the earliest expiry while the next measurement is pending.
export function activeRecallGuard(profile: Profile) {
  const tokens = profile.recall_guard_tokens ?? 0
  const until = profile.recall_guard_until ?? 0
  if (tokens > 0 && until > Date.now() / 1000) return { tokens, until }
}

// A refresh reads every profile. Slow down while monitoring large installations
// and return to the idle interval as soon as the last active lease expires.
export function capabilityRefreshInterval(
  profiles: ReadonlyArray<Pick<Profile, 'running_until'>> | undefined,
  now = Date.now() / 1000,
  autoCreate = false
) {
  if (!profiles || (!profiles.length && !autoCreate)) return false
  if (!profiles.some((profile) => profile.running_until > now)) {
    return 120000
  }
  return Math.min(60000, Math.max(10000, profiles.length * 100))
}

// Protocol and model aliases do not identify the upstream channel type.
export function outsideProbeScope(
  geminiOnly: boolean | undefined,
  profile: Profile
) {
  return (
    (geminiOnly === true || profile.gemini_default === true) &&
    profile.gemini_channel !== true
  )
}

// Both the baseline and long sample reserve output. Legacy servers use 128.
export function minimumProbeBudget(target: number, outputLimit = 128) {
  return Math.ceil((target + 512) * 1.25) + 2 * outputLimit
}

export function resetsBehavior(
  profile: Profile | undefined,
  policy: ProfileForm
) {
  if (!profile || profile.behavior_mode === 'off') return false
  if ((profile.behavior_mode || 'auto') !== policy.behavior_mode) return true
  if (policy.behavior_mode !== 'custom') return false
  return (
    profile.require_json !== policy.require_json ||
    profile.required_text !== policy.required_text ||
    profile.forbidden_text !== policy.forbidden_text ||
    profile.reply_language !== policy.reply_language ||
    profile.required_tool !== policy.required_tool
  )
}
