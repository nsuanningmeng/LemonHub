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

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { api } from '@/lib/api'

import {
  McpCredentialForm,
  type McpCredentialRequest,
} from './mcp-credential-form'
import { SurveyEvidenceForm } from './mcp-survey-evidence-form'

const positiveInteger = z
  .string()
  .regex(/^[1-9][0-9]*$/)
  .refine((value) => Number.isSafeInteger(Number(value)))
const campaign = z.object({
  campaign_key: z.string().regex(/^[a-z0-9][a-z0-9_-]{0,63}$/),
  title: z.string().trim().min(1).max(120),
  quota_units: positiveInteger,
  ends_at: z.string().refine((end) => new Date(end).getTime() > Date.now()),
})

export function McpSurveySetup(props: {
  tools: string[]
  onCreate?: (request: McpCredentialRequest) => Promise<boolean>
}) {
  const { t } = useTranslation()
  const [campaignId, setCampaignId] = useState<number>()
  const [existingId, setExistingId] = useState('')
  const [confirmEnd, setConfirmEnd] = useState(false)
  const [ending, setEnding] = useState(false)
  const [endedId, setEndedId] = useState<number>()
  const form = useForm<z.infer<typeof campaign>>({
    resolver: zodResolver(campaign),
    defaultValues: {
      campaign_key: '',
      title: '',
      quota_units: '',
      ends_at: '',
    },
    mode: 'onChange',
  })
  const submit = form.handleSubmit(async (fields) => {
    try {
      const { data } = await api.post<{
        success: boolean
        data: { id: number; ends_at: number; closed_at?: number }
      }>('/api/mcp/survey-campaigns', {
        ...fields,
        quota_units: Number(fields.quota_units),
        ends_at: Math.floor(new Date(fields.ends_at).getTime() / 1000),
      })
      if (!data.success) return
      const record = data.data
      if (!record.closed_at && record.ends_at > Math.floor(Date.now() / 1000)) {
        setCampaignId(record.id)
        setEndedId(undefined)
      } else {
        setEndedId(record.id)
      }
      setExistingId('')
      form.reset()
    } catch {
      // Campaign creation is idempotent for identical input. Retain the form for retry.
    }
  })

  async function endCampaign() {
    if (!campaignId || ending) return
    setEnding(true)
    try {
      const { data } = await api.post(
        `/api/mcp/survey-campaigns/${campaignId}/end`,
        {}
      )
      if (!data.success) return
      setEndedId(campaignId)
      setCampaignId(undefined)
      setConfirmEnd(false)
    } catch {
      // The shared HTTP client displays the error. Keep the confirmation open for retry.
    } finally {
      setEnding(false)
    }
  }

  return (
    <section className='space-y-3'>
      <h3 className='text-sm font-medium'>{t('Survey reward setup')}</h3>
      {endedId && (
        <p role='status'>{t('Campaign {{id}} ended', { id: endedId })}</p>
      )}
      {campaignId ? (
        <>
          <p className='text-sm'>
            {t('Survey campaign ID')} · {campaignId}
          </p>
          <Button
            variant='outline'
            size='sm'
            onClick={() => setCampaignId(undefined)}
          >
            {t('Change campaign')}
          </Button>
          <SurveyEvidenceForm campaignId={campaignId} />
          {props.onCreate && (
            <McpCredentialForm
              tools={props.tools}
              campaignId={campaignId}
              onCreate={props.onCreate}
            />
          )}
          <Button
            variant='destructive'
            size='sm'
            onClick={() => setConfirmEnd(true)}
          >
            {t('End campaign')}
          </Button>
          <ConfirmDialog
            open={confirmEnd}
            onOpenChange={(open) => {
              if (!ending) setConfirmEnd(open)
            }}
            title={t('End campaign?')}
            desc={t(
              'Reward grants for campaign {{id}} will stop immediately.',
              { id: campaignId }
            )}
            confirmText={t('End campaign')}
            handleConfirm={() => void endCampaign()}
            isLoading={ending}
            destructive
          />
        </>
      ) : (
        <>
          <form
            className='space-y-2'
            onSubmit={(event) => {
              event.preventDefault()
              if (!positiveInteger.safeParse(existingId).success) return
              setCampaignId(Number(existingId))
              setEndedId(undefined)
              setExistingId('')
            }}
          >
            <Label htmlFor='mcp-existing-campaign'>
              {t('Survey campaign ID')}
            </Label>
            <Input
              id='mcp-existing-campaign'
              inputMode='numeric'
              pattern='[1-9][0-9]*'
              required
              value={existingId}
              onChange={(event) => setExistingId(event.target.value)}
            />
            <Button
              type='submit'
              variant='outline'
              disabled={
                form.formState.isSubmitting ||
                !positiveInteger.safeParse(existingId).success
              }
            >
              {t('Use campaign')}
            </Button>
          </form>
          <details className='space-y-2 border-t pt-3'>
            <summary className='cursor-pointer text-sm font-medium'>
              {t('Create campaign')}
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
              <Label htmlFor='mcp-campaign-end'>{t('Campaign end time')}</Label>
              <Input
                id='mcp-campaign-end'
                type='datetime-local'
                required
                aria-invalid={!!form.formState.errors.ends_at}
                aria-describedby={
                  form.formState.errors.ends_at
                    ? 'mcp-campaign-end-error'
                    : undefined
                }
                {...form.register('ends_at')}
              />
              {form.formState.errors.ends_at && (
                <p
                  id='mcp-campaign-end-error'
                  className='text-destructive text-sm'
                >
                  {t('Choose a future end time')}
                </p>
              )}
              <Button
                type='submit'
                variant='outline'
                disabled={
                  !form.formState.isValid || form.formState.isSubmitting
                }
              >
                {t('Create campaign')}
              </Button>
            </form>
          </details>
        </>
      )}
    </section>
  )
}
