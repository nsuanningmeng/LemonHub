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
import { createFileRoute, redirect } from '@tanstack/react-router'
import { z } from 'zod'

import { mcpRequestPattern } from '@/features/auth/lib/mcp-consent-return'
import { McpConsent } from '@/features/mcp/consent'
import { useAuthStore } from '@/stores/auth-store'

// The router imports route definitions when the document boots, before SPA
// navigation. Consent must render under the headers of its own HTML response.
const loadedConsentDocument = window.location.pathname === '/mcp-consent'

export const Route = createFileRoute('/mcp-consent')({
  validateSearch: z.object({
    request: z.string().regex(mcpRequestPattern).optional().catch(undefined),
  }),
  beforeLoad: ({ search }) => {
    if (window.self !== window.top || !search.request) return
    const returnPath = `/mcp-consent?request=${search.request}`
    const { auth } = useAuthStore.getState()
    if (!auth.user || !auth.accessToken) {
      throw redirect({
        to: '/sign-in',
        search: { redirect: returnPath },
        replace: true,
        reloadDocument: true,
      })
    }
    if (!loadedConsentDocument) {
      throw redirect({ href: returnPath, replace: true, reloadDocument: true })
    }
  },
  component: ConsentRoute,
})

function ConsentRoute() {
  const { request } = Route.useSearch()
  return <McpConsent request={request} />
}
