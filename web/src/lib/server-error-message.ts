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
const serverErrorMessageKeys = {
  'mcp.oauth_not_configured': 'OAuth client registration is not configured.',
  'mcp.admin_session_required':
    'Sign in as a main-site administrator to manage MCP credentials.',
  'common.invalid_id': 'Invalid ID',
  'common.invalid_params': 'Invalid parameters',
  'common.forbidden': 'Permission denied',
  'common.operation_failed': 'Operation failed',
  'mcp.survey_inactive': 'This campaign is inactive.',
  'mcp.survey_deadline_required': 'A campaign end time is required.',
  'mcp.survey_conflict':
    'The campaign or survey evidence conflicts with an existing record.',
  'mcp.survey_unavailable': 'The campaign or eligible account is unavailable.',
  'mcp.survey_invalid': 'The campaign details or survey evidence are invalid.',
  'mcp.authorization_changed': 'Your account permissions have changed.',
  'mcp.authentication_unavailable':
    'Authentication is temporarily unavailable.',
  'mcp.credential_list_failed': 'Could not load MCP credentials.',
  'mcp.credential_create_failed': 'Could not create the MCP credential.',
  'mcp.credential_changed':
    'This connection changed. Reload its settings before saving.',
  'mcp.credential_update_failed': 'Could not update the MCP connection.',
  'mcp.credential_revoke_failed': 'Could not revoke the MCP credential.',
  'mcp.credential_name':
    'Use 1 to 80 printable characters for the credential name.',
  'mcp.credential_expiry':
    'Choose a credential expiration time within the next 90 days.',
  'mcp.credential_scopes': 'Select permitted MCP tools without duplicates.',
  'mcp.credential_campaign':
    'A reward credential requires an active campaign and root access.',
  'mcp.credential_limit': 'The MCP credential limit has been reached.',
  'token.quota_conflict':
    'The API key balance changed. Refresh before trying again.',
  'token.cache_unconfirmed':
    'API key settings were saved, but the cache refresh could not be confirmed. Refresh to check the current settings.',
  'redemption.edit_unavailable':
    'A used code cannot be edited. A refunded code cannot be reactivated, and a purchased code retains its original face value.',
  'redemption.increase_face_value':
    'Increase the face value per code. Its procurement cost rounds to zero at the current price.',
  'redemption.void_before_delete':
    'Void this purchased code to refund its procurement cost before deleting it.',
  'redemption.already_refunded':
    'This code’s procurement cost has already been refunded.',
  AUTH_SESSION_LIMIT:
    'Too many active login sessions. On a device where you are already signed in, open Login sessions and use “Sign out other sessions” to revoke them. If you cannot access a signed-in device, reset your password to sign out all sessions.',
  AUTH_SESSION_ISSUANCE_LIMIT:
    'Too many login sessions were created recently. Please wait for the rolling window to pass, then try again.',
  TELEGRAM_BIND_DISABLED: 'Telegram binding is disabled.',
  TELEGRAM_BIND_INVALID_REQUEST:
    'The Telegram authorization request is invalid or expired.',
  TELEGRAM_BIND_FLOW_INVALID:
    'This Telegram binding request has expired or has already been used.',
  TELEGRAM_BIND_SESSION_INVALID:
    'The login session that started this Telegram binding is no longer valid.',
  TELEGRAM_BIND_ALREADY_BOUND: 'This Telegram account is already bound.',
  TELEGRAM_BIND_USER_DELETED: 'This user account no longer exists.',
  TELEGRAM_BIND_USER_DISABLED: 'This user account is disabled.',
  TELEGRAM_BIND_INTERNAL_ERROR: 'Telegram binding failed. Please try again.',
} as const

function isRecord(value: unknown): value is Record<string, unknown> {
  return Boolean(value) && typeof value === 'object'
}

function serverErrorPayload(value: unknown): Record<string, unknown> | null {
  if (!isRecord(value)) return null

  const response = value.response
  if (isRecord(response) && isRecord(response.data)) {
    return response.data
  }
  return value
}

export function getServerErrorMessageKey(value: unknown): string | null {
  const payload = serverErrorPayload(value)
  if (!payload || typeof payload.code !== 'string') return null

  return (
    serverErrorMessageKeys[
      payload.code as keyof typeof serverErrorMessageKeys
    ] ?? null
  )
}
