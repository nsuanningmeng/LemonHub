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
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { formatTimestampToDate as formatDate } from '@/lib/format'

import { AuditHistory } from './AccountSearch'
import { Block } from './Fields'
import type { ConfigResponse } from './types'

export function VersionHistory(props: {
  data: ConfigResponse
  onRollback: (version: number) => void
}) {
  const { t } = useTranslation()
  return (
    <div className='space-y-4'>
      <Block title={t('Published versions')}>
        {!props.data.versions?.length && (
          <p className='text-muted-foreground text-sm'>{t('No records')}</p>
        )}
        {props.data.versions?.map((row) => (
          <div
            key={row.version}
            className='flex flex-wrap items-center gap-2 border-t py-2 text-xs'
          >
            <strong>v{row.version}</strong> · {formatDate(row.created_at)} ·{' '}
            {t('Operator')} #{row.actor_id}
            <Button
              size='sm'
              className='ml-auto'
              variant='outline'
              disabled={row.version === props.data.config.version}
              onClick={() => props.onRollback(row.version)}
            >
              {t('Roll back')}
            </Button>
          </div>
        ))}
      </Block>
      <Block title={t('Audit log')}>
        <AuditHistory siteId={props.data.site_id} />
      </Block>
    </div>
  )
}
