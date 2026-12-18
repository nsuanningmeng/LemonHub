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

import { AccountSearch } from './AccountSearch'
import { usePolicyQuery } from './api'
import { Block, Choice, QueryError } from './Fields'
import type { UserOption, WhitelistPage } from './types'
import { WhitelistButton, WhitelistStatus } from './Whitelist'

const pageSize = 20
const empty = { uid: '', username: '', status: '' }

export function WhitelistList(props: { siteId?: number; canEdit: boolean }) {
  const { t } = useTranslation()
  const [draft, setDraft] = useState(empty)
  const [filters, setFilters] = useState(empty)
  const [page, setPage] = useState(1)
  const [selected, setSelected] = useState<UserOption>()
  const result = usePolicyQuery<WhitelistPage>('/whitelist', {
    site_id: props.siteId,
    user_id: filters.uid || undefined,
    username: filters.username,
    status: filters.status,
    p: page,
    page_size: pageSize,
  })
  const data = result.data
  return (
    <div className='space-y-4'>
      {props.canEdit && (
        <Block
          title={t('Add exemption')}
          description={t(
            'Only AI review is skipped. Billing, account limits and existing bans still apply.'
          )}
        >
          <AccountSearch siteId={props.siteId} onSelect={setSelected} />
          {selected && (
            <WhitelistButton
              userId={selected.id}
              username={selected.username}
              siteId={selected.site_id}
              startOpen
              onClose={() => setSelected(undefined)}
            />
          )}
        </Block>
      )}
      <Block title={t('User whitelist')}>
        <form
          className='flex flex-wrap items-end gap-2'
          onSubmit={(e) => {
            e.preventDefault()
            setFilters(draft)
            setPage(1)
          }}
        >
          <Input
            className='w-28'
            placeholder='UID'
            aria-label='UID'
            type='number'
            min={1}
            value={draft.uid}
            onChange={(e) => setDraft({ ...draft, uid: e.target.value })}
          />
          <Input
            className='w-40'
            placeholder={t('Username')}
            aria-label={t('Username')}
            value={draft.username}
            onChange={(e) => setDraft({ ...draft, username: e.target.value })}
          />
          <Choice
            label={t('Status')}
            value={draft.status}
            onChange={(status) => setDraft({ ...draft, status })}
            options={[
              ['', t('All')],
              ['active', t('Active')],
              ['expired', t('Expired')],
              ['revoked', t('Revoked')],
            ]}
          />
          <Button type='submit'>{t('Search')}</Button>
          <Button
            type='button'
            variant='outline'
            onClick={() => {
              setFilters(empty)
              setDraft(empty)
              setPage(1)
            }}
          >
            {t('Reset')}
          </Button>
        </form>
        <QueryError error={result.error} retry={result.refetch} />
        {result.isPending && <p className='text-sm'>{t('Loading...')}</p>}
        {data && (
          <div className='overflow-auto'>
            <table className='w-full min-w-[720px] text-start text-sm'>
              <thead className='text-muted-foreground text-xs'>
                <tr>
                  {[
                    t('User'),
                    t('Site'),
                    t('Validity'),
                    t('Reason'),
                    t('Operator'),
                    t('Updated'),
                    t('Actions'),
                  ].map((h) => (
                    <th key={h} className='p-2 text-start font-medium'>
                      {h}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {data.items?.map((item) => (
                  <tr key={item.user_id} className='border-t [&>td]:p-2'>
                    <td>
                      {item.username} · #{item.user_id}
                    </td>
                    <td>{item.site_id}</td>
                    <td>
                      <WhitelistStatus item={item} />
                    </td>
                    <td className='max-w-xs wrap-anywhere'>{item.reason}</td>
                    <td>#{item.actor_id}</td>
                    <td>{formatDate(item.updated_at)}</td>
                    <td>
                      <WhitelistButton
                        userId={item.user_id}
                        username={item.username}
                        siteId={item.site_id}
                      />
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
            {!data.items?.length && (
              <p className='text-muted-foreground py-6 text-center text-sm'>
                {t('No records')}
              </p>
            )}
          </div>
        )}
        {data && (
          <div className='flex items-center justify-end gap-2 text-xs'>
            {data.total} · {page} /{' '}
            {Math.max(1, Math.ceil(data.total / pageSize))}
            <Button
              size='sm'
              variant='outline'
              disabled={page <= 1}
              onClick={() => setPage(page - 1)}
            >
              {t('Previous')}
            </Button>
            <Button
              size='sm'
              variant='outline'
              disabled={page * pageSize >= data.total}
              onClick={() => setPage(page + 1)}
            >
              {t('Next')}
            </Button>
          </div>
        )}
      </Block>
    </div>
  )
}
