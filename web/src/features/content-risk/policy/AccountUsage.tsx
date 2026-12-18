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
import { formatTimestampToDate as formatDate } from '@/lib/format'

import { useRiskLabels } from '../components/labels'
import type { RiskAccount } from '../types'
import { AccountSearch } from './AccountSearch'
import { usePolicyQuery } from './api'
import { Block, Metadata, QueryError } from './Fields'
import { useAdmissionModes } from './lib/use-admission-modes'
import type { Limits, UserOption } from './types'

type AccountView = {
  account: RiskAccount & { history: unknown[] }
  source: string
  limits: Limits
  usage: {
    business: number
    review: number
    tokens: number
    rate_limited: number
    business_limited: number
    review_limited: number
    accepted: number
  } | null
}

export function AccountUsage(props: {
  siteId?: number
  onOverride?: (userId: number) => void
}) {
  const { t } = useTranslation()
  const labels = useRiskLabels()
  const modes = useAdmissionModes()
  const [user, setUser] = useState<UserOption>()
  const query = usePolicyQuery<AccountView>(
    `/accounts/${user?.id}`,
    { site_id: props.siteId },
    !!user
  )
  const data = query.data
  let rejected = 0
  let total = 0
  if (data?.usage) {
    // Review rejections are included in the accepted business count.
    const rejectedAtEntry =
      data.usage.rate_limited + data.usage.business_limited
    total = data.usage.accepted + rejectedAtEntry
    rejected = rejectedAtEntry + data.usage.review_limited
  }
  const sources: Record<string, string> = {
    user: t('User'),
    group: t('Group'),
    site: t('Site'),
  }
  return (
    <Block
      title={t('Account usage')}
      description={t(
        'Includes every API key under the account. Counters reset at midnight UTC.'
      )}
    >
      <AccountSearch siteId={props.siteId} onSelect={setUser} />
      {user && (
        <>
          <div className='flex flex-wrap items-center gap-2 text-sm'>
            <strong>{user.username}</strong> · UID {user.id}
            <Button
              size='sm'
              variant='outline'
              onClick={() => void query.refetch()}
              disabled={query.isFetching}
            >
              {t('Refresh')}
            </Button>
            {props.onOverride && (
              <Button
                size='sm'
                variant='outline'
                onClick={() => props.onOverride?.(user.id)}
              >
                {t('Override limits')}
              </Button>
            )}
          </div>
          <QueryError error={query.error} retry={query.refetch} />
        </>
      )}
      {data && (
        <>
          <dl className='grid grid-cols-2 gap-3 text-sm md:grid-cols-4'>
            {[
              [
                t('Limit source'),
                `${sources[data.source] ?? data.source} · ${modes[data.limits.mode] ?? data.limits.mode}`,
              ],
              [
                t('Business in flight'),
                `${data.usage?.business ?? '—'} / ${data.limits.business}`,
              ],
              [
                t('Review in flight'),
                `${data.usage?.review ?? '—'} / ${data.limits.review}`,
              ],
              [t('Rate / burst'), `${data.limits.rate} / ${data.limits.burst}`],
              [t('Rate tokens'), data.usage?.tokens ?? '—'],
              [t('Rate 429'), data.usage?.rate_limited ?? '—'],
              [t('Business 429'), data.usage?.business_limited ?? '—'],
              [t('Review 429'), data.usage?.review_limited ?? '—'],
              [
                t('Observed 429 rate'),
                total > 0 ? `${((100 * rejected) / total).toFixed(2)}%` : '—',
              ],
              [
                t('Risk level'),
                labels.level[data.account.level] ?? data.account.level,
              ],
              [t('Confirmed violations'), data.account.count],
              [t('Risk period ends'), formatDate(data.account.level_until)],
            ].map(([key, value]) => (
              <div key={key} className='space-y-1'>
                <dt className='text-muted-foreground text-xs'>{key}</dt>
                <dd className='tabular-nums'>{value}</dd>
              </div>
            ))}
          </dl>
          <details>
            <summary className='cursor-pointer text-sm'>
              {t('Change history')}
            </summary>
            <Metadata value={data.account.history ?? []} />
          </details>
        </>
      )}
    </Block>
  )
}
