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
import { useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { api } from '@/lib/api'

const positiveInteger = z
  .string()
  .regex(/^[1-9][0-9]*$/)
  .refine((value) => Number.isSafeInteger(Number(value)))
const campaign = z.object({
  campaign_key: z.string().regex(/^[a-z0-9][a-z0-9_-]{0,63}$/),
  title: z.string().trim().min(1).max(120),
  quota_units: positiveInteger,
})
const evidence = z
  .array(
    z.strictObject({
      user_id: z.number().int().positive(),
      submission_id: z
        .string()
        .min(1)
        .max(128)
        .refine((id) => id.trim() === id && !/\p{Cc}/u.test(id)),
      previously_credited: z.boolean(),
    })
  )
  .min(1)
  .max(200)
const evidenceByteLimit = 256 * 1024
const example =
  '[{"user_id":123,"submission_id":"A17","previously_credited":false}]'

function SurveyEvidenceForm(props: { campaignId: string }) {
  const { t } = useTranslation()
  const [status, setStatus] = useState('')
  const form = useForm({
    defaultValues: { campaignId: props.campaignId, records: '' },
  })
  const submit = form.handleSubmit(async ({ campaignId, records }) => {
    setStatus('')
    if (!positiveInteger.safeParse(campaignId).success) {
      form.setError('campaignId', { message: t('Invalid campaign ID') })
      return
    }
    let entries: z.infer<typeof evidence>
    // Preserve the original JSON numeric tokens for the server's integer checks.
    // Re-encoding parsed user IDs would silently round precision-losing input.
    const body = `{"entries":${records}}`
    try {
      if (new TextEncoder().encode(body).length > evidenceByteLimit) {
        throw new RangeError()
      }
      entries = evidence.parse(JSON.parse(records))
    } catch {
      form.setError('records', {
        message: t('Enter 1 to 200 verified records in the JSON format shown.'),
      })
      return
    }
    try {
      const { data } = await api.post(
        `/api/mcp/survey-campaigns/${campaignId}/evidence`,
        body,
        { headers: { 'Content-Type': 'application/json' } }
      )
      if (!data.success) return
      form.reset({ campaignId, records: '' })
      setStatus(
        t('Imported {{count}} verified records for campaign {{id}}.', {
          count: entries.length,
          id: campaignId,
        })
      )
    } catch {
      // Preserve the operator's input. The HTTP client displays the server error.
    }
  })
  return (
    <form onSubmit={submit} className='space-y-2 border-t pt-3'>
      <Label htmlFor='mcp-evidence-campaign'>{t('Survey campaign ID')}</Label>
      <Input
        id='mcp-evidence-campaign'
        inputMode='numeric'
        required
        {...form.register('campaignId')}
      />
      {form.formState.errors.campaignId && (
        <p role='alert'>{form.formState.errors.campaignId.message}</p>
      )}
      <Label htmlFor='mcp-evidence'>{t('Verified records (JSON)')}</Label>
      <p className='text-muted-foreground text-xs' id='mcp-evidence-help'>
        {t(
          'Verify each account and submission against your survey records. Set previously_credited to true for rewards already paid.'
        )}
      </p>
      <Textarea
        id='mcp-evidence'
        aria-describedby='mcp-evidence-help'
        aria-invalid={!!form.formState.errors.records}
        className='font-mono text-xs'
        placeholder={example}
        spellCheck={false}
        autoComplete='off'
        maxLength={evidenceByteLimit}
        required
        {...form.register('records')}
      />
      {form.formState.errors.records && (
        <p role='alert' className='text-destructive text-sm'>
          {form.formState.errors.records.message}
        </p>
      )}
      <Button
        type='submit'
        variant='outline'
        disabled={form.formState.isSubmitting}
      >
        {t('Import verified records')}
      </Button>
      {status && (
        <p role='status' className='text-sm'>
          {status}
        </p>
      )}
    </form>
  )
}

export function McpSurveySetup() {
  const { t } = useTranslation()
  const [createdId, setCreatedId] = useState('')
  const form = useForm<z.infer<typeof campaign>>({
    resolver: zodResolver(campaign),
    defaultValues: { campaign_key: '', title: '', quota_units: '' },
    mode: 'onChange',
  })
  const submit = form.handleSubmit(async (fields) => {
    try {
      const { data } = await api.post('/api/mcp/survey-campaigns', {
        ...fields,
        quota_units: Number(fields.quota_units),
      })
      if (data.success) setCreatedId(String(data.data.id))
    } catch {
      // Campaign creation is idempotent for identical input. Retain the form for retry.
    }
  })
  return (
    <details className='space-y-3 rounded-lg border p-3'>
      <summary className='cursor-pointer text-sm font-medium'>
        {t('Survey reward setup')}
      </summary>
      <form onSubmit={submit} className='space-y-2'>
        <Label htmlFor='mcp-campaign-key'>{t('Campaign key')}</Label>
        <Input
          id='mcp-campaign-key'
          placeholder='survey-2026'
          pattern='[a-z0-9][a-z0-9_\-]{0,63}'
          autoCapitalize='off'
          maxLength={64}
          required
          {...form.register('campaign_key')}
        />
        <Label htmlFor='mcp-campaign-title'>{t('Title')}</Label>
        <Input
          id='mcp-campaign-title'
          maxLength={120}
          required
          {...form.register('title')}
        />
        <Label htmlFor='mcp-campaign-amount'>
          {t('Fixed reward per user (internal wallet units)')}
        </Label>
        <Input
          id='mcp-campaign-amount'
          inputMode='numeric'
          pattern='[1-9][0-9]*'
          required
          {...form.register('quota_units')}
        />
        <Button
          type='submit'
          variant='outline'
          disabled={!form.formState.isValid || form.formState.isSubmitting}
        >
          {t('Create campaign')}
        </Button>
        {createdId && (
          <p className='text-sm' role='status'>
            {t('Survey campaign ID')} · {createdId}
          </p>
        )}
      </form>
      <SurveyEvidenceForm key={createdId} campaignId={createdId} />
    </details>
  )
}
