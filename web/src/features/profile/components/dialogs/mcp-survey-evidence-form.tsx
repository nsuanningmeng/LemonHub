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
import { useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { api } from '@/lib/api'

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

export function SurveyEvidenceForm(props: { campaignId: number }) {
  const { t } = useTranslation()
  const [importedCount, setImportedCount] = useState(0)
  const form = useForm({
    defaultValues: { records: '' },
  })
  const submit = form.handleSubmit(async ({ records }) => {
    setImportedCount(0)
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
      form.setError('records', { type: 'validate' })
      return
    }
    try {
      const { data } = await api.post(
        `/api/mcp/survey-campaigns/${props.campaignId}/evidence`,
        body,
        { headers: { 'Content-Type': 'application/json' } }
      )
      if (!data.success) return
      form.reset({ records: '' })
      setImportedCount(entries.length)
    } catch {
      // Preserve the operator's input. The HTTP client displays the server error.
    }
  })
  return (
    <form onSubmit={submit} className='space-y-2 border-t pt-3'>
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
        readOnly={form.formState.isSubmitting}
        {...form.register('records')}
      />
      {form.formState.errors.records && (
        <p role='alert' className='text-destructive text-sm'>
          {t('Enter 1 to 200 verified records in the JSON format shown.')}
        </p>
      )}
      <Button
        type='submit'
        variant='outline'
        disabled={form.formState.isSubmitting}
      >
        {t('Import verified records')}
      </Button>
      {importedCount > 0 && (
        <p role='status' className='text-sm'>
          {t('Imported {{count}} verified records for campaign {{id}}.', {
            count: importedCount,
            id: props.campaignId,
          })}
        </p>
      )}
    </form>
  )
}
