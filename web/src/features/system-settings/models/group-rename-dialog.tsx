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
import { useId, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { isComposingKeyboardEvent } from '@/lib/keyboard'
import { useAuthStore } from '@/stores/auth-store'

import { renameGroup } from '../api'

const groupQueries = new Set([
  'groups',
  'channels',
  'models',
  'users',
  'keys',
  'api-key',
  'user-groups',
  'token-auto-groups',
  'playground-groups',
  'admin-subscription-plans',
  'pricing',
])

type GroupRenameDialogProps = {
  currentName: string
  initialName: string
  validateName: (name: string) => string
  onClose: () => void
}

export function GroupRenameDialog(props: GroupRenameDialogProps) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const id = useId()
  const [name, setName] = useState(props.initialName)
  const submitting = useRef(false)
  const trimmed = name.trim()

  const rename = useMutation({
    mutationFn: renameGroup,
    onSuccess: async (result, request) => {
      if (!result.success) return
      const auth = useAuthStore.getState().auth
      if (auth.user?.group === request.old_name) {
        auth.setUser({ ...auth.user, group: request.new_name })
      }
      // A failed background refetch keeps the old pricing maps editable.
      // Drop them after commit so Retry can only reload current settings.
      await Promise.all([
        client.resetQueries({ queryKey: ['system-options'], exact: true }),
        client.invalidateQueries({
          predicate: ({ queryKey }) => groupQueries.has(String(queryKey[0])),
        }),
      ])
      if (result.message) toast.warning(result.message)
      else toast.success(t('Renamed successfully'))
      props.onClose()
    },
    onSettled: () => {
      submitting.current = false
    },
  })

  const validationError = trimmed ? props.validateName(trimmed) : ''
  const serverError =
    rename.error ?? (rename.data?.success === false ? rename.data : null)
  const error =
    validationError ||
    (serverError && (serverError.message || t('Rename failed')))
  const disabled = !trimmed || !!validationError || rename.isPending

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !submitting.current) props.onClose()
      }}
      title={t('Rename group')}
      description={t(
        'This immediately updates all channels, users, API keys, auto groups and subscription rules that use this name. Historical records keep the old name.'
      )}
      contentClassName='sm:max-w-lg'
      showCloseButton={!rename.isPending}
      footer={
        <>
          <Button
            variant='outline'
            disabled={rename.isPending}
            onClick={props.onClose}
          >
            {t('Cancel')}
          </Button>
          <Button type='submit' form={id} disabled={disabled}>
            {rename.isPending ? t('Saving...') : t('Rename')}
          </Button>
        </>
      }
    >
      <form
        id={id}
        className='space-y-2'
        onSubmit={(event) => {
          event.preventDefault()
          if (disabled || submitting.current) return
          submitting.current = true
          rename.mutate({ old_name: props.currentName, new_name: trimmed })
        }}
      >
        <dl className='mb-4 flex flex-wrap items-center gap-2 text-sm'>
          <dt className='text-muted-foreground'>{t('Group name')}</dt>
          <dd className='font-medium break-all'>{props.currentName}</dd>
        </dl>
        <Label htmlFor={`${id}-name`}>{t('New group name')}</Label>
        <Input
          id={`${id}-name`}
          value={name}
          autoComplete='off'
          aria-invalid={!!error}
          aria-describedby={error ? `${id}-error` : undefined}
          disabled={rename.isPending}
          onKeyDown={(event) => {
            if (event.key === 'Enter' && isComposingKeyboardEvent(event)) {
              event.preventDefault()
            }
          }}
          onChange={(event) => {
            if (serverError) rename.reset()
            setName(event.target.value)
          }}
        />
        {error && (
          <p
            role='alert'
            id={`${id}-error`}
            className='text-destructive text-sm'
          >
            {error}
          </p>
        )}
      </form>
    </Dialog>
  )
}
