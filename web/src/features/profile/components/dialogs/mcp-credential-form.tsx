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
import { zodResolver } from '@hookform/resolvers/zod'
import { useId } from 'react'
import { Controller, useForm, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import type { ActiveMcpConnection } from '@/features/profile/hooks/use-mcp-connections'
import dayjs from '@/lib/dayjs'
import { parseTimestampFromInput } from '@/lib/format'

import { McpToolLabel } from './mcp-tool-label'

export const dashboardApiScope = 'dashboard_admin_api'
const surveyRewardScope = 'survey_reward_grant'

// Go trims Unicode White_Space and measures the remaining name in code points.
function trimConnectionName(name: string) {
  return name.replaceAll(/^\p{White_Space}+|\p{White_Space}+$/gu, '')
}

const credentialForm = z.object({
  name: z
    .string()
    .transform(trimConnectionName)
    .refine(
      (value) =>
        !!value &&
        value.length <= 160 &&
        [...value].length <= 80 &&
        !/[\p{Cc}\p{Cs}]/u.test(value)
    ),
  days: z.number().int().min(1).max(90),
  expires: z.string(),
  scopes: z
    .array(z.string())
    .min(1)
    .refine(
      (scopes) => !scopes.includes(dashboardApiScope) || scopes.length === 1
    ),
})

type Fields = z.infer<typeof credentialForm>

export type McpCredentialRequest = {
  name: string
  scopes: string[]
  expires_at: number
  survey_campaign_id?: number
}

export type McpCredentialPatch = Partial<
  Pick<McpCredentialRequest, 'name' | 'scopes' | 'expires_at'>
> & { base_revision: string }

type FormProps = { tools: string[] } & (
  | {
      connection?: undefined
      campaignId?: number
      onCreate: (request: McpCredentialRequest) => Promise<boolean>
    }
  | {
      connection: ActiveMcpConnection
      conflicted: boolean
      onCancel: () => void
      onReload: () => Promise<boolean>
      onUpdate: (request: McpCredentialPatch) => Promise<void>
    }
)

export function McpCredentialForm(props: FormProps) {
  const { t } = useTranslation()
  const formId = useId()
  const connection = props.connection
  const campaignId = props.connection
    ? props.connection.survey_campaign_id
    : props.campaignId
  const initialExpiration = connection
    ? dayjs.unix(connection.expires_at).format('YYYY-MM-DDTHH:mm:ss')
    : ''
  const form = useForm<Fields>({
    resolver: zodResolver(credentialForm),
    defaultValues: {
      name: connection?.name ?? '',
      days: 30,
      expires: initialExpiration,
      scopes: connection?.scopes ?? (campaignId ? [surveyRewardScope] : []),
    },
    mode: 'onChange',
  })
  const [name, scopes, expires] = useWatch({
    control: form.control,
    name: ['name', 'scopes', 'expires'],
  })
  const expiration = parseTimestampFromInput(expires)
  // Preserve the original Unix timestamp when a local time occurs twice at DST end.
  const expiryChanged =
    !!connection &&
    expires !== initialExpiration &&
    expiration !== connection.expires_at
  const scopesChanged =
    !!connection &&
    (scopes.length !== connection.scopes.length ||
      scopes.some((scope) => !connection.scopes.includes(scope)))
  const nameChanged =
    !!connection &&
    name !== connection.name &&
    trimConnectionName(name) !== connection.name
  const now = Math.floor(Date.now() / 1000)
  const invalidExpiry =
    expiryChanged && !(expiration > now && expiration <= now + 90 * 86400)
  const tools = [...new Set([...props.tools, ...(connection?.scopes ?? [])])]
  const busy = form.formState.isSubmitting
  async function submit(fields: Fields) {
    if (props.connection) {
      if (
        props.conflicted ||
        invalidExpiry ||
        !(nameChanged || scopesChanged || expiryChanged)
      ) {
        return
      }
      await props.onUpdate({
        base_revision: props.connection.revision,
        ...(nameChanged && { name: fields.name }),
        ...(scopesChanged && { scopes: fields.scopes }),
        ...(expiryChanged && { expires_at: expiration }),
      })
      return
    }
    const saved = await props.onCreate({
      name: fields.name,
      scopes: fields.scopes,
      expires_at: Math.floor(Date.now() / 1000) + fields.days * 86400,
      ...(campaignId && { survey_campaign_id: campaignId }),
    })
    if (saved) form.reset()
  }

  return (
    <form
      onSubmit={form.handleSubmit(submit)}
      className='space-y-3 rounded-lg border p-3'
    >
      {connection && !!campaignId && (
        <p className='text-sm'>
          {t('Survey campaign ID')} · {campaignId}
        </p>
      )}
      <div className='grid gap-3 sm:grid-cols-2'>
        <div className='space-y-1.5'>
          <Label htmlFor={`${formId}-mcp-name`}>{t('Name')}</Label>
          <Input
            id={`${formId}-mcp-name`}
            autoComplete='off'
            maxLength={160}
            aria-invalid={!!form.formState.errors.name}
            aria-describedby={
              form.formState.errors.name ? `${formId}-name-error` : undefined
            }
            required
            {...form.register('name')}
          />
          {form.formState.errors.name && (
            <p id={`${formId}-name-error`} className='text-destructive text-sm'>
              {t('Use 1 to 80 printable characters for the credential name.')}
            </p>
          )}
        </div>
        <div className='space-y-1.5'>
          {connection ? (
            <>
              <Label htmlFor={`${formId}-mcp-expiry`}>{t('Expires at')}</Label>
              <Input
                id={`${formId}-mcp-expiry`}
                type='datetime-local'
                step={1}
                required
                min={
                  expiryChanged
                    ? dayjs.unix(now + 1).format('YYYY-MM-DDTHH:mm:ss')
                    : undefined
                }
                max={
                  expiryChanged
                    ? dayjs.unix(now + 90 * 86400).format('YYYY-MM-DDTHH:mm:ss')
                    : undefined
                }
                aria-invalid={invalidExpiry}
                aria-describedby={
                  invalidExpiry ? `${formId}-expiry-error` : undefined
                }
                {...form.register('expires')}
              />
              {invalidExpiry && (
                <p
                  id={`${formId}-expiry-error`}
                  className='text-destructive text-sm'
                >
                  {t(
                    'Choose a credential expiration time within the next 90 days.'
                  )}
                </p>
              )}
            </>
          ) : (
            <>
              <Label htmlFor={`${formId}-mcp-days`}>
                {t('Validity (days)')}
              </Label>
              <Input
                id={`${formId}-mcp-days`}
                type='number'
                min={1}
                max={90}
                required
                {...form.register('days', { valueAsNumber: true })}
              />
            </>
          )}
        </div>
      </div>
      <fieldset className='space-y-2'>
        <legend className='text-sm font-medium'>{t('Allowed tools')}</legend>
        <Controller
          control={form.control}
          name='scopes'
          render={({ field }) => (
            <>
              <div className='grid max-h-44 grid-cols-1 gap-2 overflow-auto px-1 py-1 sm:grid-cols-2'>
                {!!campaignId && (
                  <label className='flex items-center gap-2 text-sm'>
                    <Checkbox checked disabled />
                    <McpToolLabel tool={surveyRewardScope} />
                  </label>
                )}
                {tools
                  .filter(
                    (tool) =>
                      tool !== dashboardApiScope && tool !== surveyRewardScope
                  )
                  .map((tool) => (
                    <label
                      key={tool}
                      className='flex items-center gap-2 text-sm break-words'
                    >
                      <Checkbox
                        checked={field.value.includes(tool)}
                        disabled={
                          !props.tools.includes(tool) &&
                          !field.value.includes(tool)
                        }
                        onCheckedChange={(checked) => {
                          const remaining = field.value.filter(
                            (value) =>
                              value !== dashboardApiScope && value !== tool
                          )
                          field.onChange(
                            checked ? [...remaining, tool] : remaining
                          )
                        }}
                      />
                      <McpToolLabel tool={tool} />
                    </label>
                  ))}
              </div>
              {!campaignId && tools.includes(dashboardApiScope) && (
                <div className='border-destructive/40 space-y-1.5 rounded-lg border p-3'>
                  <label className='flex items-center gap-2 text-sm font-semibold'>
                    <Checkbox
                      checked={field.value.includes(dashboardApiScope)}
                      disabled={
                        !props.tools.includes(dashboardApiScope) &&
                        !field.value.includes(dashboardApiScope)
                      }
                      aria-describedby={`${formId}-mcp-dashboard-access-details`}
                      onCheckedChange={(checked) =>
                        field.onChange(checked ? [dashboardApiScope] : [])
                      }
                    />
                    <McpToolLabel tool={dashboardApiScope} />
                  </label>
                  <p
                    id={`${formId}-mcp-dashboard-access-details`}
                    className='text-sm'
                  >
                    {t(
                      'Selecting this replaces individual tools. The agent can read and change site data through reviewed dashboard operations available to your account.'
                    )}
                  </p>
                </div>
              )}
            </>
          )}
        />
      </fieldset>
      {(expiryChanged || scopesChanged) && (
        <p role='status' className='text-sm'>
          {t(
            'Changing the allowed tools or expiration requires the agent to reconnect and authorize again.'
          )}
        </p>
      )}
      {props.connection && props.conflicted && (
        <div role='alert' className='flex items-center gap-2 text-sm'>
          {t('This connection changed. Reload its settings before saving.')}
          <Button
            type='button'
            size='sm'
            variant='outline'
            disabled={busy}
            onClick={async () => {
              if (await props.onReload()) form.reset()
            }}
          >
            {t('Reload settings')}
          </Button>
        </div>
      )}
      <div className='flex gap-2'>
        <Button
          type='submit'
          disabled={
            !form.formState.isValid ||
            busy ||
            invalidExpiry ||
            (props.connection &&
              (props.conflicted ||
                !(nameChanged || scopesChanged || expiryChanged)))
          }
        >
          {props.connection ? t('Save changes') : t('Create MCP connection')}
        </Button>
        {props.connection && (
          <Button
            type='button'
            variant='outline'
            onClick={props.onCancel}
            disabled={busy}
          >
            {t('Cancel')}
          </Button>
        )}
      </div>
    </form>
  )
}
