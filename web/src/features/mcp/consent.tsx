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
import { useQuery } from '@tanstack/react-query'
import { isAxiosError } from 'axios'
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader } from '@/components/ui/card'
import { mcpRequestPattern } from '@/features/auth/lib/mcp-consent-return'
import { McpCredentialsDialog } from '@/features/profile/components/dialogs/mcp-credentials-dialog'
import { McpToolLabel } from '@/features/profile/components/dialogs/mcp-tool-label'
import {
  type ActiveMcpConnection,
  isActiveMcpConnection,
  useMcpConnections,
} from '@/features/profile/hooks/use-mcp-connections'
import { toIntlLocale } from '@/i18n/languages'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import {
  type McpConsentDecision,
  previewMcpConsent,
  submitMcpConsent,
} from './api'

export function McpConsent(props: { request?: string }) {
  const request = props.request
  const { t } = useTranslation()
  const user = useAuthStore((state) => state.auth.user)
  if (window.self !== window.top) {
    return (
      <main role='alert'>
        {t('Open this authorization page in its own tab.')}
      </main>
    )
  }
  if (!request || !mcpRequestPattern.test(request)) {
    return (
      <main role='alert'>
        {t(
          'This authorization request is invalid or has expired. Reconnect from your agent.'
        )}
      </main>
    )
  }
  if (!user || (user.role !== ROLE.ADMIN && user.role !== ROLE.SUPER_ADMIN)) {
    return <main role='alert'>{t('Permission denied')}</main>
  }
  return (
    <main className='mx-auto w-full max-w-xl px-4 py-10'>
      <Card>
        <CardHeader>
          <h1 className='text-xl font-semibold'>{t('Authorize MCP access')}</h1>
          <p className='text-muted-foreground text-sm'>
            {t('Signed in as {{username}}', { username: user.username })}
          </p>
        </CardHeader>
        <CardContent className='space-y-5'>
          <ConsentForm
            key={`${request}:${user.id}`}
            request={request}
            ownerId={user.id}
            isRoot={user.role === ROLE.SUPER_ADMIN}
          />
        </CardContent>
      </Card>
    </main>
  )
}

function ConsentForm(props: {
  request: string
  ownerId: number
  isRoot: boolean
}) {
  const { t, i18n } = useTranslation()
  const [selection, setSelection] = useState<
    Pick<ActiveMcpConnection, 'id' | 'revision'> | 'changed'
  >()
  const [managing, setManaging] = useState(false)
  const locked = useRef(false)
  const [submitting, setSubmitting] = useState(false)
  const [failed, setFailed] = useState(false)
  const preview = useQuery({
    queryKey: ['mcp-consent', props.ownerId, props.request],
    queryFn: ({ signal }) => previewMcpConsent(props.request, signal),
    retry: false,
    gcTime: 0,
  })
  const connections = useMcpConnections(props.ownerId, preview.isSuccess)
  const ready =
    preview.isSuccess &&
    connections.isSuccess &&
    connections.data.oauth_client_id === preview.data.client_id &&
    connections.data.oauth_resource === preview.data.resource
  const activeConnections =
    connections.data?.credentials.filter(isActiveMcpConnection) ?? []
  const selected =
    selection && selection !== 'changed'
      ? activeConnections.find(
          (item) =>
            item.id === selection.id && item.revision === selection.revision
        )
      : undefined
  if (ready && selection && selection !== 'changed' && !selected) {
    // A later cache refresh must not revive an invalidated radio choice.
    setSelection('changed')
  }

  async function decide(approve: boolean) {
    if (locked.current || managing || !preview.data) return
    let decision: McpConsentDecision = { approve: false }
    if (approve) {
      if (!ready || connections.isFetching || !selected) return
      if (!isActiveMcpConnection(selected)) {
        setSelection('changed')
        return
      }
      decision = {
        approve: true,
        credential_id: selected.id,
        credential_revision: selected.revision,
      }
    }
    locked.current = true
    setSubmitting(true)
    try {
      const callback = await submitMcpConsent(
        props.request,
        decision,
        preview.data.redirect_uri
      )
      window.location.replace(callback.href)
    } catch (error) {
      if (
        approve &&
        isAxiosError<{ error: string }>(error) &&
        error.response?.status === 409 &&
        error.response.data?.error === 'credential_changed'
      ) {
        setSelection('changed')
        const refreshed = await connections.refetch()
        if (refreshed.isSuccess) {
          locked.current = false
          setSubmitting(false)
          return
        }
      }
      setFailed(true)
    }
  }

  if (failed) {
    return (
      <p role='alert'>
        {t('Authorization could not be completed. Reconnect from your agent.')}
      </p>
    )
  }
  if (
    preview.isError ||
    connections.isError ||
    (connections.isSuccess && preview.isSuccess && !ready)
  ) {
    return (
      <p role='alert'>
        {t(
          'This authorization request is invalid or has expired. Reconnect from your agent.'
        )}
      </p>
    )
  }
  if (!ready) return <p role='status'>{t('Loading...')}</p>

  return (
    <>
      <dl className='space-y-2 text-sm'>
        <div>
          <dt className='font-medium'>{t('OAuth Client ID')}</dt>
          <dd className='break-all' dir='auto'>
            {preview.data.client_id}
          </dd>
        </div>
        <div>
          <dt className='font-medium'>{t('MCP server URL')}</dt>
          <dd className='break-all' dir='ltr'>
            {preview.data.resource}
          </dd>
        </div>
        <div>
          <dt className='font-medium'>{t('Callback URL')}</dt>
          <dd className='break-all' dir='ltr'>
            {preview.data.redirect_uri}
          </dd>
        </div>
      </dl>
      <fieldset className='space-y-2' disabled={submitting || managing}>
        <legend className='mb-2 font-semibold'>
          {t('Choose a connection to authorize')}
        </legend>
        {activeConnections.map((item) => (
          <label key={item.id} className='flex items-baseline gap-2'>
            <input
              type='radio'
              name='mcp-connection'
              value={item.id}
              checked={item.id === selected?.id}
              onChange={() =>
                setSelection({ id: item.id, revision: item.revision })
              }
            />
            <span className='break-words'>{item.name}</span>
          </label>
        ))}
        {activeConnections.length === 0 && (
          <p>
            {t(
              'Create an MCP connection to choose which tools this application can use.'
            )}
          </p>
        )}
        <Button
          type='button'
          variant='outline'
          size='sm'
          disabled={submitting}
          onClick={() => setManaging(true)}
        >
          {t('Manage MCP connections')}
        </Button>
      </fieldset>
      {selection === 'changed' && (
        <p role='status'>
          {t(
            'This connection changed. Select it again to review its current permissions.'
          )}
        </p>
      )}
      {selected && (
        <div className='rounded-md border p-3'>
          <h2 className='mb-2 font-semibold'>{t('Allowed tools')}</h2>
          <ul className='space-y-2'>
            {selected.scopes.map((scope) => (
              <li key={scope}>
                <McpToolLabel tool={scope} />
              </li>
            ))}
          </ul>
          {!!selected.survey_campaign_id && (
            <p>
              {t('Survey campaign ID')} · {selected.survey_campaign_id}
            </p>
          )}
          <p className='text-muted-foreground mt-2 text-sm'>
            {t('Expires at {{time}}', {
              time: new Date(selected.expires_at * 1000).toLocaleString(
                toIntlLocale(i18n.resolvedLanguage || i18n.language)
              ),
            })}
          </p>
        </div>
      )}
      <div className='flex flex-wrap justify-end gap-2'>
        <Button
          variant='outline'
          disabled={submitting || managing}
          onClick={() => void decide(false)}
        >
          {t('Deny access')}
        </Button>
        <Button
          disabled={
            submitting || managing || connections.isFetching || !selected
          }
          onClick={() => void decide(true)}
        >
          {t('Authorize')}
        </Button>
      </div>
      {managing && (
        <McpCredentialsDialog
          ownerId={props.ownerId}
          canManageSurveys={props.isRoot}
          onClose={() => {
            void connections.refetch()
            setManaging(false)
          }}
        />
      )}
    </>
  )
}
