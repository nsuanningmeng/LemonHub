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
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { CopyButton } from '@/components/copy-button'
import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { toIntlLocale } from '@/i18n/languages'
import { api } from '@/lib/api'

import {
  dashboardApiScope,
  McpCredentialForm,
  type McpCredentialRequest,
} from './mcp-credential-form'
import { McpSurveySetup } from './mcp-survey-setup'
import { McpToolLabel } from './mcp-tool-label'

type Credential = {
  id: number
  name: string
  scopes: string[]
  expires_at: number
  survey_campaign_id?: number
}

type CredentialList = {
  credentials: Credential[]
  available_tools: string[]
}

export function McpCredentialsDialog(props: {
  ownerId: number
  canManageSurveys: boolean
  onClose: () => void
}) {
  const { t, i18n } = useTranslation()
  const client = useQueryClient()
  const queryKey = ['mcp-credentials', props.ownerId]
  const issuing = useRef(false)
  const [secret, setSecret] = useState('')
  const [activityMode, setActivityMode] = useState(false)
  const [target, setTarget] = useState<Credential>()
  const [revoking, setRevoking] = useState(false)
  const query = useQuery({
    queryKey,
    queryFn: async ({ signal }): Promise<CredentialList> => {
      const { data } = await api.get('/api/mcp-credentials/', {
        signal,
        disableDuplicate: true,
      })
      if (!data.success || !data.data) throw new Error(t('Failed to load'))
      return data.data
    },
    retry: false,
  })
  const showActivities = props.canManageSurveys && activityMode
  const endpoint = new URL('/mcp', window.location.origin).href
  const refresh = () => client.invalidateQueries({ queryKey })

  async function create(request: McpCredentialRequest) {
    if (issuing.current) return
    issuing.current = true
    try {
      // Keep the one-time bearer token out of the query and mutation caches.
      const { data } = await api.post('/api/mcp-credentials/', request)
      if (data.success) {
        setSecret(data.data.secret)
        void refresh()
      }
    } catch {
      // The shared HTTP client displays the server's error and the form stays open.
    } finally {
      issuing.current = false
    }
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
        title={t('MCP credentials')}
        description={t(
          'Connect using Streamable HTTP and send the token in the Authorization header as Bearer <token>.'
        )}
        bodyClassName='space-y-5'
      >
        <div className='space-y-1.5'>
          <Label htmlFor='mcp-endpoint'>{t('MCP server URL')}</Label>
          <div className='flex items-center gap-2'>
            <Input id='mcp-endpoint' readOnly value={endpoint} />
            <CopyButton value={endpoint} aria-label={t('Copy URL')} />
          </div>
        </div>
        {secret && (
          <div className='space-y-2 rounded-lg border p-3'>
            <Label htmlFor='mcp-secret'>{t('MCP bearer token')}</Label>
            <div className='flex items-center gap-2'>
              <Input
                id='mcp-secret'
                readOnly
                type='password'
                autoComplete='off'
                spellCheck={false}
                value={secret}
              />
              <CopyButton value={secret} aria-label={t('Copy token')} />
            </div>
            <p className='text-muted-foreground text-xs'>
              {t(
                "Save this token now. You won't be able to view it again after closing this dialog."
              )}
            </p>
            <Button variant='outline' size='sm' onClick={() => setSecret('')}>
              {t('Done')}
            </Button>
          </div>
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
        {query.isSuccess && (
          <>
            {!secret && !showActivities && (
              <McpCredentialForm
                tools={query.data.available_tools}
                onCreate={create}
              />
            )}
            {!secret && props.canManageSurveys && (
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
            {!secret && showActivities && (
              <McpSurveySetup
                tools={query.data.available_tools}
                onCreate={create}
              />
            )}
            <section className='space-y-2'>
              <h3 className='text-sm font-medium'>{t('Issued credentials')}</h3>
              {query.data.credentials.length === 0 && (
                <p className='text-muted-foreground text-sm'>
                  {t('No MCP credentials')}
                </p>
              )}
              {query.data.credentials.map((credential) => (
                <div
                  key={credential.id}
                  className='flex items-start justify-between gap-2 rounded-lg border p-3'
                >
                  <div className='min-w-0 space-y-1 text-sm'>
                    <p className='font-medium break-words'>{credential.name}</p>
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
                  <Button
                    size='sm'
                    variant='outline'
                    onClick={() => setTarget(credential)}
                  >
                    {t('Revoke')}
                  </Button>
                </div>
              ))}
            </section>
          </>
        )}
      </Dialog>
      <ConfirmDialog
        open={!!target}
        onOpenChange={(open) => {
          if (!open && !revoking) setTarget(undefined)
        }}
        title={t('Revoke MCP credential?')}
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
