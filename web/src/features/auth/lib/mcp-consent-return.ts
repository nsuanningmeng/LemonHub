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
const mcpReturnKey = 'mcp_consent_login_return'
export const mcpRequestPattern = /^[A-Za-z0-9_-]{43}$/

export function isMcpConsentReturn(value: unknown): value is string {
  return (
    typeof value === 'string' &&
    /^\/mcp-consent\?request=[A-Za-z0-9_-]{43}$/.test(value)
  )
}

// Only keep the local consent destination and a digest of the website login
// state. The cookie that authenticates the MCP request stays HttpOnly.
async function loginStateDigest(state: string) {
  const digest = await crypto.subtle.digest(
    'SHA-256',
    new TextEncoder().encode(state)
  )
  return btoa(String.fromCharCode(...new Uint8Array(digest)))
}

export async function rememberMcpConsentReturn(
  target: unknown,
  loginState: string
) {
  try {
    sessionStorage.removeItem(mcpReturnKey)
    if (!loginState || !isMcpConsentReturn(target)) return
    const digest = await loginStateDigest(loginState)
    sessionStorage.setItem(mcpReturnKey, JSON.stringify({ target, digest }))
  } catch {
    // A browser that blocks tab storage can reconnect after sign-in.
  }
}

export async function takeMcpConsentReturn(
  loginState: string
): Promise<string | undefined> {
  try {
    const saved = sessionStorage.getItem(mcpReturnKey)
    if (!saved || !loginState) return
    sessionStorage.removeItem(mcpReturnKey)
    const { target, digest } = JSON.parse(saved)
    if (
      isMcpConsentReturn(target) &&
      digest === (await loginStateDigest(loginState))
    ) {
      return target
    }
  } catch {
    // A missing or unreadable handoff falls back to the usual login destination.
  }
}
