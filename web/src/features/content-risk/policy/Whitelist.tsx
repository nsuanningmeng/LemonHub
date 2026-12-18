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
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { ShieldCheck } from 'lucide-react'
import { useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { z } from 'zod'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Textarea } from '@/components/ui/textarea'
import { formatTimestampToDate as formatDate } from '@/lib/format'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { riskPost, useRiskStatus } from '../api'
import { AuditHistory } from './AccountSearch'
import { usePolicyQuery } from './api'
import { Choice, QueryError } from './Fields'
import type { WhitelistEntry, WhitelistPage } from './types'

type Target = {
  siteId?: number
  userId: number
  username: string
  targetRole?: number
  compact?: boolean
}

const changeSchema = z
  .object({
    action: z.enum(['timed', 'permanent', 'revoke']),
    reason: z.string().trim().min(1).max(500),
    date: z.string(),
  })
  .refine(
    (data) => data.action !== 'timed' || Date.parse(data.date) > Date.now(),
    { path: ['date'] }
  )
type Change = z.infer<typeof changeSchema>

export function WhitelistStatus(props: { item?: WhitelistEntry }) {
  const { t } = useTranslation()
  const item = props.item
  if (!item) return <span>{t('No exemption')}</span>
  const status = {
    active: t('Active'),
    expired: t('Expired'),
    revoked: t('Revoked'),
  }
  return (
    <span className='text-xs'>
      {status[item.status]} ·{' '}
      {item.expires_at ? formatDate(item.expires_at) : t('Permanent')}
    </span>
  )
}

function WhitelistEditor(
  props: Target & { close: () => void; canEdit: boolean }
) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const query = usePolicyQuery<WhitelistPage>('/whitelist', {
    site_id: props.siteId,
    user_id: props.userId,
  })
  const entry = query.data?.items?.find((item) => item.user_id === props.userId)
  const form = useForm<Change>({
    resolver: zodResolver(changeSchema),
    defaultValues: { action: 'timed', reason: '', date: '' },
  })
  const [pending, setPending] = useState<(Change & { version: number }) | null>(
    null
  )
  const siteId = query.data?.site_id ?? props.siteId
  const save = useMutation({
    mutationFn: (data: Change & { version: number }) =>
      riskPost(
        '/whitelist',
        {
          user_id: props.userId,
          version: data.version,
          reason: data.reason,
          expires_at:
            data.action === 'timed'
              ? Math.floor(Date.parse(data.date) / 1000)
              : 0,
          permanent: data.action === 'permanent',
          revoke: data.action === 'revoke',
        },
        { site_id: siteId }
      ),
    onSuccess: () => {
      toast.success(t('Whitelist updated'))
      void client.invalidateQueries({ queryKey: ['content-risk'] })
      props.close()
    },
    onError: () => {
      setPending(null)
      void query.refetch()
    },
  })
  const action = form.watch('action')
  const active = entry?.status === 'active'
  const canApply =
    props.canEdit &&
    query.isSuccess &&
    !query.isFetching &&
    (props.siteId === undefined || props.siteId === siteId) &&
    (action !== 'revoke' || active)
  const canConfirm = canApply && pending?.version === (entry?.version ?? 0)
  let label = active ? t('Renew exemption') : t('Add exemption')
  if (action === 'revoke') label = t('Revoke exemption')
  const options: [Change['action'], string][] = [
    ['timed', t('Until a specific date')],
    ['permanent', t('Permanent')],
  ]
  if (active) options.push(['revoke', t('Revoke exemption')])
  const target = [
    `${t('Site')} ${siteId ?? '—'}`,
    `UID ${props.userId}`,
    entry?.username || props.username,
  ].join(' · ')
  return (
    <Dialog
      open
      onOpenChange={(o) => {
        if (!o && !save.isPending) props.close()
      }}
      title={t('User whitelist')}
      description={target}
      bodyClassName='space-y-4'
      footer={
        <>
          <Button
            variant='outline'
            disabled={save.isPending}
            onClick={props.close}
          >
            {t('Close')}
          </Button>
          {props.canEdit && (
            <Button
              type='submit'
              form='risk-whitelist-editor'
              disabled={!canApply || save.isPending}
            >
              {label}
            </Button>
          )}
        </>
      }
    >
      <QueryError error={query.error} retry={query.refetch} />
      {query.isPending && <p>{t('Loading...')}</p>}
      {query.isSuccess && (
        <>
          <div className='bg-muted/50 space-y-1 rounded-lg p-3'>
            <WhitelistStatus item={entry} />
            {entry && (
              <p className='text-muted-foreground text-xs wrap-anywhere'>
                {entry.reason} · {t('Operator')} #{entry.actor_id}
              </p>
            )}
          </div>
          {props.canEdit && (
            <form
              id='risk-whitelist-editor'
              noValidate
              className='space-y-3'
              onSubmit={form.handleSubmit((value) =>
                setPending({ ...value, version: entry?.version ?? 0 })
              )}
            >
              <Choice
                label={t('Validity')}
                options={options}
                value={action}
                onChange={(value) => form.setValue('action', value)}
              />
              {action === 'timed' && (
                <label className='grid gap-1 text-sm'>
                  {t('Expires at')}
                  <Input
                    type='datetime-local'
                    {...form.register('date')}
                    aria-invalid={!!form.formState.errors.date}
                  />
                  {form.formState.errors.date && (
                    <span role='alert' className='text-destructive text-xs'>
                      {t('Choose a future date')}
                    </span>
                  )}
                </label>
              )}
              <label className='grid gap-1 text-sm'>
                {t('Reason')}
                <Textarea
                  {...form.register('reason')}
                  maxLength={500}
                  aria-invalid={!!form.formState.errors.reason}
                />
                {form.formState.errors.reason && (
                  <span role='alert' className='text-destructive text-xs'>
                    {t('A reason is required')}
                  </span>
                )}
              </label>
              <QueryError error={save.error} />
            </form>
          )}
          <AuditHistory userId={props.userId} siteId={siteId} />
        </>
      )}
      <ConfirmDialog
        open={!!pending && props.canEdit}
        disabled={!canConfirm}
        onOpenChange={(o) => {
          if (!o && !save.isPending) setPending(null)
        }}
        isLoading={save.isPending}
        title={label}
        confirmText={t('Confirm')}
        desc={
          <div className='space-y-2'>
            <p>{target}</p>
            <p>
              {pending?.action === 'timed'
                ? formatDate(Date.parse(pending.date) / 1000)
                : options.find(([k]) => k === pending?.action)?.[1]}
            </p>
            <p className='wrap-anywhere'>{pending?.reason}</p>
            <p>
              {t(
                'This change affects all current and future API keys for this user. Existing bans stay in effect.'
              )}
            </p>
          </div>
        }
        handleConfirm={() => {
          if (canConfirm && pending && !save.isPending) save.mutate(pending)
        }}
      />
    </Dialog>
  )
}

export function WhitelistButton(
  props: Target & { startOpen?: boolean; onClose?: () => void }
) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(props.startOpen ?? false)
  const status = useRiskStatus(open)
  const role = useAuthStore((state) => state.auth.user?.role ?? ROLE.GUEST)
  if (!status.data?.permissions.includes('whitelist')) return null
  const canEdit =
    status.data.permissions.includes('edit_whitelist') &&
    (role === ROLE.SUPER_ADMIN ||
      props.targetRole === undefined ||
      role > props.targetRole)
  return (
    <>
      {!props.startOpen && (
        <Button
          size={props.compact ? 'icon-sm' : 'sm'}
          variant={props.compact ? 'ghost' : 'outline'}
          title={t('User whitelist')}
          aria-label={t('User whitelist')}
          onClick={() => setOpen(true)}
        >
          <ShieldCheck />
          {!props.compact && t('User whitelist')}
        </Button>
      )}
      {open && (
        <WhitelistEditor
          key={JSON.stringify([props.siteId, props.userId, canEdit])}
          {...props}
          canEdit={canEdit}
          close={() => {
            setOpen(false)
            props.onClose?.()
          }}
        />
      )}
    </>
  )
}
