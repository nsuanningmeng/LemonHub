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
import { DialogClose, DialogFooter } from '@/components/ui/dialog'
import { Textarea } from '@/components/ui/textarea'
import { useAuthStore } from '@/stores/auth-store'

import { riskPost } from '../api'
import { WhitelistButton } from '../policy/Whitelist'
import type { EventDetails } from '../types'
import { useRiskLabels } from './labels'

export function Actions(props: {
  permissions: string[]
  detail: EventDetails
}) {
  const { t } = useTranslation()
  const labels = useRiskLabels()
  const event = props.detail.event
  const account = props.detail.account
  const client = useQueryClient()
  const [action, setAction] = useState('')
  const [note, setNote] = useState('')
  const actor = useAuthStore((state) => state.auth.user?.id)
  const canAct =
    props.detail.can_act === true &&
    !!actor &&
    actor !== event.user_id &&
    props.permissions.includes('action')
  const canDecide = event.status === 'pending' || event.status === 'confirmed'
  const punishable =
    canDecide &&
    event.mode === 'block' &&
    event.result !== 'observe_hit' &&
    event.evidence_status === 'saved'
  // Manual confirmation requires an enabled, countable direction hit in
  // the recorded policy. Live policy edits do not change that snapshot.
  const countable =
    !event.rules ||
    event.rules.directions?.some(
      (direction) =>
        direction.enabled &&
        direction.count &&
        event.details?.hits?.includes(direction.id)
    )
  const mutation = useMutation({
    mutationFn: () =>
      riskPost(
        `/events/${event.id}`,
        { action, note: note.trim() },
        { site_id: event.site_id }
      ),
    onSuccess: async () => {
      await client.invalidateQueries({ queryKey: ['content-risk'] })
      setAction('')
      setNote('')
      toast.success(t('Operation successful'))
    },
  })
  const options: string[] = ['note']
  if (canDecide) options.push('false_positive')
  if (event.status === 'confirmed') options.push('revoke')
  if (account.disabled_event_id === event.id) options.push('unban')
  if (punishable && !event.disabled && !account.disabled_event_id) {
    options.push('disable')
  }
  if (punishable && countable && event.status === 'pending') {
    options.push('confirm')
  }
  const canSubmit = canAct && options.includes(action)

  return (
    <DialogFooter className='mx-0 mb-0 max-h-[35dvh] flex-row flex-wrap items-center overflow-y-auto rounded-none'>
      <DialogClose render={<Button variant='outline' />}>
        {t('Close')}
      </DialogClose>
      {props.permissions.includes('whitelist') && (
        <WhitelistButton
          userId={event.user_id}
          username={event.username}
          siteId={event.site_id}
        />
      )}
      {canAct &&
        options.map((value) => (
          <Button
            key={value}
            variant={
              value === 'disable' || value === 'confirm'
                ? 'destructive'
                : 'secondary'
            }
            onClick={() => {
              mutation.reset()
              setAction(value)
            }}
          >
            {labels.action[value]}
          </Button>
        ))}
      <ConfirmDialog
        open={canSubmit}
        title={labels.action[action]}
        desc={
          <>
            <span>
              {event.username} · #{event.user_id} · {t('Site ID')}{' '}
              {event.site_id} · {t('Record')} #{event.id}
            </span>
            {action === 'confirm' && (
              <p className='mt-1'>
                {t(
                  'Confirmation counts this violation and may trigger an automatic account suspension.'
                )}
              </p>
            )}
            {action === 'disable' && (
              <p className='mt-1'>
                {t(
                  'This will suspend the account and invalidate its active sessions.'
                )}
              </p>
            )}
            {action === 'unban' && (
              <p className='mt-1'>
                {t('Only the suspension linked to this record can be lifted.')}
              </p>
            )}
          </>
        }
        onOpenChange={(open) => {
          if (!open && !mutation.isPending) {
            setAction('')
            setNote('')
          }
        }}
        isLoading={mutation.isPending}
        destructive={action === 'confirm' || action === 'disable'}
        disabled={action === 'note' && !note.trim()}
        handleConfirm={() => {
          if (canSubmit && !mutation.isPending) mutation.mutate()
        }}
        confirmText={t('Confirm')}
      >
        <label className='space-y-2 text-sm'>
          {t('Review note')}
          <Textarea
            maxLength={500}
            value={note}
            onChange={(e) => setNote(e.target.value)}
            required={action === 'note'}
          />
        </label>
        {mutation.isError && (
          <p role='alert' className='text-destructive text-xs'>
            {t(
              'Could not update this record. Refresh and verify the account status.'
            )}
          </p>
        )}
      </ConfirmDialog>
    </DialogFooter>
  )
}
