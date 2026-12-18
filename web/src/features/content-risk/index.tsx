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
import { useQueryClient } from '@tanstack/react-query'
import {
  Activity,
  ClipboardList,
  RefreshCw,
  Settings2,
  Signal,
} from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { SectionPageLayout } from '@/components/layout/components/section-page-layout'
import { Button } from '@/components/ui/button'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { canViewContentRisk } from '@/lib/admin-permissions'
import { useAuthStore } from '@/stores/auth-store'

import { useRiskStatus } from './api'
import { Overview } from './components/overview'
import { Records } from './components/records'
import { Runtime } from './components/runtime'
import { PolicyPanel } from './policy'
import type { RiskStatus } from './types'

function ConsoleTabs(props: { status: RiskStatus }) {
  const { t } = useTranslation()
  const [editing, setEditing] = useState(false)
  const permissions = props.status.permissions
  const canManage =
    permissions.includes('policy') || permissions.includes('whitelist')
  return (
    <Tabs
      defaultValue='records'
      onValueChange={(tab) => {
        if (tab === 'policies') setEditing(true)
      }}
      className='gap-4'
    >
      <div className='overflow-x-auto border-b pb-1'>
        <TabsList
          variant='line'
          aria-label={t('Content risk')}
          className='gap-4'
        >
          <TabsTrigger value='records'>
            <ClipboardList aria-hidden />
            {t('Review records')}
          </TabsTrigger>
          <TabsTrigger value='upstream'>
            <Signal aria-hidden />
            {t('Upstream notifications')}
          </TabsTrigger>
          {canManage && (
            <TabsTrigger value='policies'>
              <Settings2 aria-hidden />
              {t('Policy settings')}
            </TabsTrigger>
          )}
          <TabsTrigger value='runtime'>
            <Activity aria-hidden />
            {t('Runtime and hashes')}
          </TabsTrigger>
        </TabsList>
      </div>
      <TabsContent value='records' keepMounted>
        <Records permissions={permissions} />
      </TabsContent>
      <TabsContent value='upstream'>
        <p className='text-muted-foreground mb-3'>
          {t(
            'Upstream safety signals require verification. They do not count as violations automatically.'
          )}
        </p>
        <Records permissions={permissions} upstream />
      </TabsContent>
      {canManage && (
        <TabsContent value='policies' keepMounted>
          {editing && <PolicyPanel />}
        </TabsContent>
      )}
      <TabsContent value='runtime'>
        <Runtime status={props.status} />
      </TabsContent>
    </Tabs>
  )
}

export function ContentRisk() {
  const { t } = useTranslation()
  const allowed = useAuthStore((state) => canViewContentRisk(state.auth.user))
  const query = useRiskStatus(true)
  const client = useQueryClient()
  const status = query.data
  const canView = status?.permissions?.includes('list')

  return (
    <SectionPageLayout>
      <SectionPageLayout.Title>{t('Content risk')}</SectionPageLayout.Title>
      <SectionPageLayout.Actions>
        <Button
          variant='outline'
          disabled={!allowed || query.isFetching}
          onClick={() =>
            void client.invalidateQueries({ queryKey: ['content-risk'] })
          }
        >
          <RefreshCw
            aria-hidden
            className={query.isFetching ? 'animate-spin' : ''}
          />
          {t('Refresh')}
        </Button>
      </SectionPageLayout.Actions>
      <SectionPageLayout.Content>
        <div className='flex min-w-0 flex-col gap-4 pb-6 text-sm'>
          <p className='text-muted-foreground'>
            {t('Configure moderation policies and review flagged requests.')}
          </p>
          {allowed && query.isPending && <p role='status'>{t('Loading...')}</p>}
          {query.isError && (
            <p role='alert' className='text-destructive'>
              {t(
                'Unable to load moderation status. Check access and try refreshing.'
              )}
            </p>
          )}
          {(!allowed || (status && !canView)) && (
            <p role='alert'>{t('Access denied')}</p>
          )}
          {status && canView && !query.isError && (
            <>
              <Overview status={status} />
              <ConsoleTabs
                key={JSON.stringify([status.site_id, status.permissions])}
                status={status}
              />
            </>
          )}
        </div>
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}
