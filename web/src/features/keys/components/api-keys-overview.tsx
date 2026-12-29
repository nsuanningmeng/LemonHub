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
import { Text } from '@astryxdesign/core/Text'
import { VStack } from '@astryxdesign/core/VStack'
import { useTranslation } from 'react-i18next'

import { Skeleton } from '@/components/ui/skeleton'

import { API_KEY_STATUS } from '../constants'
import { getApiKeyEffectiveStatus, type ApiKey } from '../types'

type ApiKeysOverviewProps = {
  keys: ApiKey[]
  total: number
  isLoading: boolean
  filtered: boolean
}

export function ApiKeysOverview(props: ApiKeysOverviewProps) {
  const { t } = useTranslation()
  const activeOnPage = props.keys.filter(
    (key) => getApiKeyEffectiveStatus(key) === API_KEY_STATUS.ENABLED
  ).length
  const inactiveOnPage = props.keys.length - activeOnPage
  const failoverOnPage = props.keys.filter(
    (key) => (key.auto_groups?.length ?? 0) > 0
  ).length

  return (
    <VStack
      as='section'
      gap={3}
      aria-label={t('Access overview')}
      aria-busy={props.isLoading}
      className='carbon-plate min-w-0 shrink-0 p-4'
    >
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <span className='carbon-kicker'>{t('Access overview')}</span>
        <Text color='secondary' className='hidden max-w-3xl text-xs sm:block'>
          {t(
            'Create separate keys for your apps. Keep model access and spending limits under your control.'
          )}
        </Text>
      </div>
      <dl className='grid min-w-0 grid-cols-2 gap-4 border-t pt-3 sm:grid-cols-4 sm:gap-0 sm:divide-x'>
        <div className='min-w-0 sm:pe-4'>
          <dt className='text-muted-foreground text-xs leading-relaxed'>
            {props.filtered ? t('Matching keys') : t('Total keys')}
          </dt>
          <dd className='text-primary carbon-mono mt-1 text-2xl leading-none font-semibold tracking-tight wrap-anywhere tabular-nums'>
            {props.isLoading ? (
              <Skeleton className='h-6 w-12' />
            ) : (
              props.total.toLocaleString()
            )}
          </dd>
        </div>
        <div className='min-w-0 sm:px-4'>
          <dt className='text-muted-foreground text-xs leading-relaxed'>
            {t('Active on this page')}
          </dt>
          <dd className='text-foreground carbon-mono mt-1 text-xl leading-none font-semibold tracking-tight wrap-anywhere tabular-nums'>
            {props.isLoading ? (
              <Skeleton className='h-6 w-10' />
            ) : (
              activeOnPage.toLocaleString()
            )}
          </dd>
        </div>
        <div className='min-w-0 sm:px-4'>
          <dt className='text-muted-foreground text-xs leading-relaxed'>
            {t('Inactive on this page')}
          </dt>
          <dd className='text-foreground carbon-mono mt-1 text-xl leading-none font-semibold tracking-tight wrap-anywhere tabular-nums'>
            {props.isLoading ? (
              <Skeleton className='h-6 w-10' />
            ) : (
              inactiveOnPage.toLocaleString()
            )}
          </dd>
        </div>
        <div className='min-w-0 sm:ps-4'>
          <dt className='text-muted-foreground text-xs leading-relaxed'>
            {t('Auto-switch group keys')}
          </dt>
          <dd className='text-foreground carbon-mono mt-1 text-xl leading-none font-semibold tracking-tight wrap-anywhere tabular-nums'>
            {props.isLoading ? (
              <Skeleton className='h-6 w-10' />
            ) : (
              failoverOnPage.toLocaleString()
            )}
          </dd>
        </div>
      </dl>
    </VStack>
  )
}
