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
import { useQueryClient } from '@tanstack/react-query'
import { isAxiosError } from 'axios'
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { CopyButton } from '@/components/copy-button'
import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  useMcpConnections,
  isActiveMcpConnection,
  type ActiveMcpConnection,
  type McpConnection,
} from '@/features/profile/hooks/use-mcp-connections'
import { toIntlLocale } from '@/i18n/languages'
import { api } from '@/lib/api'

import {
  dashboardApiScope,
  McpCredentialForm,
  type McpCredentialRequest,
  type McpCredentialPatch,
} from './mcp-credential-form'
import { McpSurveySetup } from './mcp-survey-setup'
import { McpToolLabel } from './mcp-tool-label'

export function McpCredentialsDialog(props: {
  ownerId: number
  canManageSurveys: boolean
  onClose: () => void
}) {
  const { t, i18n } = useTranslation()
  const client = useQueryClient()
  const issuing = useRef(false)
  const [activityMode, setActivityMode] = useState(false)
  const [target, setTarget] = useState<McpConnection>()
  const [draft, setDraft] = useState<ActiveMcpConnection>()
  const [conflicted, setConflicted] = useState(false)
  const [revoking, setRevoking] = useState(false)
  const query = useMcpConnections(props.ownerId)
  const editing = query.data?.credentials.some(
    (record) => record.id === draft?.id && isActiveMcpConnection(record)
  )
    ? draft
    : undefined
  const showActivities = props.canManageSurveys && activityMode
  const endpoint = query.data?.oauth_resource
  const clientId = query.data?.oauth_client_id
  const configured = !!(endpoint && clientId)
  const refresh = () =>
    client.invalidateQueries({ queryKey: ['mcp-credentials', props.ownerId] })

  async function create(request: McpCredentialRequest) {
    if (issuing.current || !configured) return false
    issuing.current = true
    try {
      const { data } = await api.post('/api/mcp-credentials/', request)
      if (!data.success) return false
      toast.success(t('Connection created.'))
      await refresh()
      return true
    } catch {
      return false
    } finally {
      issuing.current = false
    }
  }

  async function update(request: McpCredentialPatch) {
    if (!editing || issuing.current) return
    issuing.current = true
    try {
      const { data } = await api.patch<{
        success: boolean
        data?: { reauthorization_required: boolean }
      }>(`/api/mcp-credentials/${editing.id}`, request)
      if (!data.success) return
      toast.success(
        data.data?.reauthorization_required
          ? t('Connection updated. Reconnect your agent to authorize it again.')
          : t('Connection updated.')
      )
      setDraft(undefined)
      await refresh()
    } catch (error) {
      if (isAxiosError(error) && error.response?.status === 409) {
        setConflicted(true)
        await refresh()
      }
    } finally {
      issuing.current = false
    }
  }

  async function reload() {
    const current = editing
    if (!current) return false
    const result = await query.refetch()
    if (!result.isSuccess) return false
    const latest = result.data.credentials.find(
      (item) => item.id === current.id
    )
    const editable =
      latest && isActiveMcpConnection(latest) ? latest : undefined
    setDraft((previous) => (previous === current ? editable : previous))
    setConflicted(false)
    return true
  }

  async function revoke() {
    if (!target || revoking) return
    setRevoking(true)
    try {
      const { data } = await api.delete(`/api/mcp-credentials/${target.id}`)
      if (!data.success) return
      setTarget(undefined)
      await refresh()
    } catch {
      // The shared HTTP client displays the error. Leave the confirmation open for retry.
    } finally {
      setRevoking(false)
    }
  }

  return (
    <>
      <Dialog
        open
        onOpenChange={(open) => {
          if (!open && !issuing.current) props.onClose()
        }}
        title={t('MCP connections')}
        description={t(
          'Create a connection with the tools your agent needs, then enter the server URL and client ID in its OAuth settings.'
        )}
        bodyClassName='space-y-5'
      >
        {configured && (
          <>
            <div className='space-y-1.5'>
              <Label htmlFor='mcp-endpoint'>{t('MCP server URL')}</Label>
              <div className='flex items-center gap-2'>
                <Input id='mcp-endpoint' readOnly value={endpoint} />
                <CopyButton value={endpoint} aria-label={t('Copy URL')} />
              </div>
            </div>
            <div className='space-y-1.5'>
              <Label htmlFor='mcp-client-id'>{t('OAuth Client ID')}</Label>
              <div className='flex items-center gap-2'>
                <Input id='mcp-client-id' readOnly value={clientId} />
                <CopyButton value={clientId} aria-label={t('Copy client ID')} />
              </div>
            </div>
          </>
        )}
        {query.isSuccess && !configured && (
          <p role='status'>
            {t('OAuth client registration is not configured.')}
          </p>
        )}
        {query.isPending && <p role='status'>{t('Loading...')}</p>}
        {query.isError && (
          <div role='alert' className='flex items-center gap-3'>
            {t('Failed to load')}
            <Button
              variant='outline'
              size='sm'
              onClick={() => void query.refetch()}
            >
              {t('Retry')}
            </Button>
          </div>
        )}
        {query.data && (
          <>
            {configured && !showActivities && !editing && (
              <McpCredentialForm
                tools={query.data.available_tools}
                onCreate={create}
              />
            )}
            {props.canManageSurveys && !editing && (
              <Button
                variant='outline'
                size='sm'
                onClick={() => {
                  if (!issuing.current) setActivityMode(!activityMode)
                }}
              >
                {showActivities ? t('Back') : t('Temporary activities')}
              </Button>
            )}
            {showActivities && (
              <section hidden={!!editing}>
                <McpSurveySetup
                  tools={query.data.available_tools}
                  onCreate={configured ? create : undefined}
                />
              </section>
            )}
            <section className='space-y-2'>
              <h3 className='text-sm font-medium'>{t('OAuth connections')}</h3>
              {query.data.credentials.length === 0 && (
                <p className='text-muted-foreground text-sm'>
                  {t('No MCP connections')}
                </p>
              )}
              {query.data.credentials.map((credential) => {
                if (editing && editing.id === credential.id) {
                  return (
                    <McpCredentialForm
                      key={`${editing.id}-${editing.revision}`}
                      connection={editing}
                      tools={query.data.available_tools}
                      conflicted={
                        conflicted || editing.revision !== credential.revision
                      }
                      onUpdate={update}
                      onReload={reload}
                      onCancel={() => setDraft(undefined)}
                    />
                  )
                }
                return (
                  <div
                    key={credential.id}
                    className='flex items-start justify-between gap-2 rounded-lg border p-3'
                  >
                    <div className='min-w-0 space-y-1 text-sm'>
                      <p className='font-medium break-words'>
                        {credential.name}
                      </p>
                      {!credential.oauth_enabled && (
                        <p>{t('Legacy token disabled')}</p>
                      )}
                      <p className='text-muted-foreground'>
                        {t('Expires at {{time}}', {
                          time: new Date(
                            credential.expires_at * 1000
                          ).toLocaleString(
                            toIntlLocale(i18n.resolvedLanguage || i18n.language)
                          ),
                        })}
                      </p>
                      {showActivities && !!credential.survey_campaign_id && (
                        <p>
                          {t('Survey campaign ID')} ·{' '}
                          {credential.survey_campaign_id}
                        </p>
                      )}
                      <ul className='space-y-1 text-sm'>
                        {credential.scopes.map((tool) => (
                          <li
                            key={tool}
                            className={
                              tool === dashboardApiScope
                                ? 'font-semibold'
                                : undefined
                            }
                          >
                            <McpToolLabel tool={tool} />
                          </li>
                        ))}
                      </ul>
                    </div>
                    <div className='flex flex-wrap gap-2'>
                      {isActiveMcpConnection(credential) && (
                        <Button
                          size='sm'
                          variant='outline'
                          aria-label={t('Edit {{name}}', {
                            name: credential.name,
                          })}
                          disabled={!!editing}
                          onClick={() => {
                            if (issuing.current) return
                            setConflicted(false)
                            setDraft(credential)
                          }}
                        >
                          {t('Edit')}
                        </Button>
                      )}
                      <Button
                        size='sm'
                        variant='outline'
                        onClick={() => setTarget(credential)}
                      >
                        {t('Revoke')}
                      </Button>
                    </div>
                  </div>
                )
              })}
            </section>
          </>
        )}
      </Dialog>
      <ConfirmDialog
        open={!!target}
        onOpenChange={(open) => {
          if (!open && !revoking) setTarget(undefined)
        }}
        title={t('Revoke MCP connection?')}
        desc={t('Agents using {{name}} will lose access immediately.', {
          name: target?.name,
        })}
        confirmText={t('Revoke')}
        handleConfirm={() => void revoke()}
        isLoading={revoking}
        destructive
      />
    </>
  )
}
