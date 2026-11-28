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
import { Controller, useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'

export const dashboardApiScope = 'dashboard_admin_api'

const credentialForm = z
  .object({
    name: z.string().trim().min(1).max(80),
    days: z.number().int().min(1).max(90),
    scopes: z
      .array(z.string())
      .min(1)
      .refine(
        (scopes) => !scopes.includes(dashboardApiScope) || scopes.length === 1
      ),
    campaign: z.string(),
  })
  .refine(
    (values) =>
      !values.scopes.includes('survey_reward_grant') ||
      (/^[1-9]\d*$/.test(values.campaign) &&
        Number.isSafeInteger(Number(values.campaign))),
    { path: ['campaign'] }
  )

type Fields = z.infer<typeof credentialForm>

export type McpCredentialRequest = {
  name: string
  scopes: string[]
  expires_at: number
  survey_campaign_id?: number
}

export function McpCredentialForm(props: {
  tools: string[]
  onCreate: (request: McpCredentialRequest) => Promise<void>
}) {
  const { t } = useTranslation()
  const form = useForm<Fields>({
    resolver: zodResolver(credentialForm),
    defaultValues: { name: '', days: 30, scopes: [], campaign: '' },
    mode: 'onChange',
  })
  const scopes = form.watch('scopes')
  const needsCampaign = scopes.includes('survey_reward_grant')

  async function create(fields: Fields) {
    await props.onCreate({
      name: fields.name,
      scopes: fields.scopes,
      expires_at: Math.floor(Date.now() / 1000) + fields.days * 86400,
      ...(fields.scopes.includes('survey_reward_grant') && {
        survey_campaign_id: Number(fields.campaign),
      }),
    })
  }

  return (
    <form
      onSubmit={form.handleSubmit(create)}
      className='space-y-3 rounded-lg border p-3'
    >
      <div className='grid gap-3 sm:grid-cols-2'>
        <div className='space-y-1.5'>
          <Label htmlFor='mcp-name'>{t('Name')}</Label>
          <Input
            id='mcp-name'
            autoComplete='off'
            maxLength={80}
            required
            {...form.register('name')}
          />
        </div>
        <div className='space-y-1.5'>
          <Label htmlFor='mcp-days'>{t('Validity (days)')}</Label>
          <Input
            id='mcp-days'
            type='number'
            min={1}
            max={90}
            required
            {...form.register('days', { valueAsNumber: true })}
          />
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
                {props.tools
                  .filter((tool) => tool !== dashboardApiScope)
                  .map((tool) => (
                    <label
                      key={tool}
                      className='flex items-center gap-2 font-mono text-xs break-all'
                    >
                      <Checkbox
                        checked={field.value.includes(tool)}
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
                      {tool}
                    </label>
                  ))}
              </div>
              {props.tools.includes(dashboardApiScope) && (
                <div className='border-destructive/40 space-y-1.5 rounded-lg border p-3'>
                  <label className='flex items-center gap-2 text-sm font-semibold'>
                    <Checkbox
                      checked={field.value.includes(dashboardApiScope)}
                      aria-describedby='mcp-dashboard-access-details'
                      onCheckedChange={(checked) =>
                        field.onChange(checked ? [dashboardApiScope] : [])
                      }
                    />
                    {t('Extended dashboard API access (high privilege)')}
                  </label>
                  <p id='mcp-dashboard-access-details' className='text-sm'>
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
      {needsCampaign && (
        <div className='space-y-1.5'>
          <Label htmlFor='mcp-campaign'>{t('Survey campaign ID')}</Label>
          <Input
            id='mcp-campaign'
            inputMode='numeric'
            pattern='[1-9][0-9]*'
            required
            {...form.register('campaign')}
          />
        </div>
      )}
      <Button
        type='submit'
        disabled={!form.formState.isValid || form.formState.isSubmitting}
      >
        {t('Create MCP credential')}
      </Button>
    </form>
  )
}
