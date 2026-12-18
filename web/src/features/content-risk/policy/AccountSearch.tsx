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
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { formatTimestampToDate as formatDate } from '@/lib/format'

import { usePolicyQuery } from './api'
import { QueryError } from './Fields'
import type { Audit, UserOption } from './types'

export function AccountSearch(props: {
  siteId?: number
  onSelect: (user: UserOption) => void
}) {
  const { t } = useTranslation()
  const [input, setInput] = useState('')
  const [search, setSearch] = useState('')
  const users = usePolicyQuery<UserOption[]>(
    '/accounts/search',
    { site_id: props.siteId, search },
    Boolean(search)
  )
  return (
    <div className='space-y-2'>
      <form
        className='flex gap-2'
        onSubmit={(e) => {
          e.preventDefault()
          setSearch(input.trim())
        }}
      >
        <Input
          placeholder={t('Search by UID or username')}
          aria-label={t('Search by UID or username')}
          value={input}
          onChange={(e) => {
            setInput(e.target.value)
            setSearch('')
          }}
        />
        <Button type='submit' disabled={!input.trim() || users.isFetching}>
          {t('Search')}
        </Button>
      </form>
      <QueryError error={users.error} retry={users.refetch} />
      {search && !users.isPending && !users.isError && !users.data?.length && (
        <p className='text-muted-foreground text-xs'>{t('No users found')}</p>
      )}
      <div className='flex flex-wrap gap-1.5'>
        {users.data?.map((user) => (
          <Button
            key={user.id}
            variant='outline'
            size='sm'
            onClick={() => {
              props.onSelect(user)
              setSearch('')
              setInput('')
            }}
          >
            {user.username} · #{user.id}
          </Button>
        ))}
      </div>
    </div>
  )
}

export function AuditHistory(props: { siteId?: number; userId?: number }) {
  const { t } = useTranslation()
  const audit = usePolicyQuery<Audit[]>('/audit', {
    site_id: props.siteId,
    user_id: props.userId,
  })
  return (
    <div className='max-h-72 space-y-2 overflow-auto text-xs'>
      <p className='font-medium'>{t('Change history')}</p>
      <QueryError error={audit.error} retry={audit.refetch} />
      {audit.isPending && <p>{t('Loading...')}</p>}
      {audit.isSuccess && !audit.data?.length && (
        <p className='text-muted-foreground'>{t('No records')}</p>
      )}
      {audit.data?.map((row) => (
        <details className='border-t pt-2' key={row.id}>
          <summary className='cursor-pointer'>
            {formatDate(row.created_at)} · {row.action} · {t('Operator')} #
            {row.actor_id}
          </summary>
          <p className='my-1 wrap-anywhere'>{row.reason}</p>
          <pre className='bg-muted/50 rounded p-2 wrap-anywhere whitespace-pre-wrap'>
            {row.before} → {row.after}
          </pre>
        </details>
      ))}
    </div>
  )
}
