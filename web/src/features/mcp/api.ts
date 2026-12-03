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
import { api } from '@/lib/api'

type ConsentPreview = {
  client_id: string
  resource: string
  redirect_uri: string
  scope: string
}

export async function previewMcpConsent(request: string, signal: AbortSignal) {
  const { data } = await api.post<{
    success: boolean
    data?: ConsentPreview
  }>('/api/mcp/oauth/preview', { request }, { signal, skipErrorHandler: true })
  if (!data.success || !data.data || data.data.scope !== 'mcp') {
    throw new Error('Invalid OAuth request')
  }
  return data.data
}

export type McpConsentDecision =
  | { approve: true; credential_id: number; credential_revision: string }
  | { approve: false }

export async function submitMcpConsent(
  request: string,
  decision: McpConsentDecision,
  registeredUri: string
) {
  const { data } = await api.post<{
    success: boolean
    data?: { redirect_uri: string }
  }>(
    '/api/mcp/oauth/consent',
    { request, ...decision },
    { skipErrorHandler: true }
  )
  if (!data.success || !data.data?.redirect_uri) {
    throw new Error('OAuth decision rejected')
  }
  const registered = new URL(registeredUri)
  const callback = new URL(data.data.redirect_uri)
  const query = new URLSearchParams(callback.search)
  for (const key of ['code', 'error', 'state', 'iss']) query.delete(key)
  query.sort()
  registered.searchParams.sort()
  if (
    query.toString() !== registered.searchParams.toString() ||
    callback.protocol !== 'https:' ||
    callback.origin !== registered.origin ||
    callback.pathname !== registered.pathname ||
    callback.username ||
    callback.password ||
    callback.hash
  ) {
    throw new Error('Invalid OAuth callback')
  }
  return callback
}
