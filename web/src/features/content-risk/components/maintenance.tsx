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
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'

import { riskPost } from '../api'

type Operation = 'cache' | 'cleanup'

export function Maintenance(props: { permissions: string[] }) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const [operation, setOperation] = useState<Operation>()
  const [site, setSite] = useState('0')
  const [policy, setPolicy] = useState('')
  const canClean = props.permissions.includes('cleanup')
  const canPurge = props.permissions.includes('policy')
  const mutation = useMutation({
    mutationFn: (action: Operation) =>
      riskPost<{ count: number }>(
        `/${action}`,
        { policy: policy.trim() },
        { site_id: Number(site) }
      ),
    onSuccess: (result) => {
      void client.invalidateQueries({ queryKey: ['content-risk', 'status'] })
      setOperation(undefined)
      toast.success(
        `${t('Operation successful')} · ${t('{{total}} records', { total: result.count })}`
      )
    },
  })
  if (!canClean && !canPurge) return null
  const confirmTitle =
    operation === 'cache'
      ? t('Invalidate cached decisions')
      : t('Clean up evidence')
  const effect =
    operation === 'cache'
      ? t(
          'Requests will be reviewed again. This may increase moderation traffic.'
        )
      : t(
          'Expired evidence and, under storage pressure, older evidence will be permanently deleted.'
        )
  return (
    <div className='flex flex-wrap items-end gap-3 rounded-xl border p-4'>
      <label className='flex flex-col gap-1 text-xs'>
        {t('Site ID')}
        <Input
          type='number'
          min={0}
          required
          value={site}
          onChange={(e) => setSite(e.target.value)}
          className='w-28'
        />
      </label>
      {canPurge && (
        <>
          <label className='flex flex-col gap-1 text-xs'>
            {t('Policy ID')}
            <Input
              value={policy}
              maxLength={120}
              onChange={(e) => setPolicy(e.target.value)}
              placeholder={t('All policies')}
            />
          </label>
          <Button variant='outline' onClick={() => setOperation('cache')}>
            {t('Invalidate cached decisions')}
          </Button>
        </>
      )}
      {canClean && (
        <Button variant='destructive' onClick={() => setOperation('cleanup')}>
          {t('Clean up evidence')}
        </Button>
      )}
      <ConfirmDialog
        open={Boolean(operation)}
        onOpenChange={(open) => {
          if (!open && !mutation.isPending) setOperation(undefined)
        }}
        title={confirmTitle}
        desc={
          <>
            {t('Site ID')} {site}
            {operation === 'cache' && (
              <span> · {policy.trim() || t('All policies')}</span>
            )}
            <p className='mt-2'>{effect}</p>
          </>
        }
        handleConfirm={() => {
          if (operation) mutation.mutate(operation)
        }}
        destructive
        isLoading={mutation.isPending}
        disabled={
          !site || !Number.isSafeInteger(Number(site)) || Number(site) < 0
        }
      />
    </div>
  )
}
