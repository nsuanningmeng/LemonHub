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
import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { ArrowLeft, RefreshCw, Settings2 } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { SectionPageLayout } from '@/components/layout/components/section-page-layout'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Progress } from '@/components/ui/progress'
import { Skeleton } from '@/components/ui/skeleton'
import { useAuthStore } from '@/stores/auth-store'

import { loadToolOverview, toolOverviewKey } from './api'
import { SettingsDialog } from './components/SettingsDialog'
import { ToolProbeHistory } from './components/ToolProbeHistory'
import type { ToolOverview } from './types'

function Overview(props: { data: ToolOverview }) {
  const { t } = useTranslation()
  const settings = props.data.settings
  const probes =
    settings.enabled &&
    settings.probes_enabled &&
    settings.daily_tokens > 0 &&
    settings.channel_daily_tokens > 0
  return (
    <section className='grid gap-4 border-b pb-5 text-sm sm:grid-cols-2 lg:grid-cols-3'>
      <dl className='space-y-1.5'>
        <dt className='text-muted-foreground'>{t('Paid tool probes')}</dt>
        <dd>
          <StatusBadge
            label={probes ? t('Enabled') : t('Disabled')}
            variant={probes ? 'success' : 'neutral'}
            copyable={false}
          />
          {' · '}
          {settings.gemini_only
            ? t('Gemini channels only')
            : t('All channel types')}
        </dd>
      </dl>
      <dl className='space-y-1.5'>
        <dt className='text-muted-foreground'>
          {t('Daily tokens per channel')}
        </dt>
        <dd className='tabular-nums'>
          {settings.channel_daily_tokens.toLocaleString()}
        </dd>
      </dl>
      <dl className='space-y-1.5 sm:col-span-2 lg:col-span-1'>
        <dt className='text-muted-foreground'>
          {t('Used or reserved today (UTC)')}
        </dt>
        <dd className='space-y-2 tabular-nums'>
          {props.data.used_tokens.toLocaleString()} /{' '}
          {settings.daily_tokens.toLocaleString()} {t('tokens')}
          {settings.daily_tokens > 0 && (
            <Progress
              aria-label={t('Daily token budget')}
              value={Math.min(
                100,
                (props.data.used_tokens / settings.daily_tokens) * 100
              )}
            />
          )}
        </dd>
      </dl>
    </section>
  )
}

export function ToolCompatibility() {
  const { t } = useTranslation()
  const userId = useAuthStore((s) => s.auth.user?.id)
  const [editing, setEditing] = useState(false)
  const query = useQuery({
    queryKey: [...toolOverviewKey, userId],
    queryFn: ({ signal }) => loadToolOverview(signal),
    refetchInterval: editing ? false : 120000,
    gcTime: 0,
    retry: false,
  })
  // A failed refresh can indicate revoked access.
  const data = query.isSuccess ? query.data : undefined
  return (
    <SectionPageLayout>
      <SectionPageLayout.Breadcrumb>
        <Link
          className='text-muted-foreground hover:text-foreground inline-flex items-center gap-1 text-xs'
          to='/channels'
        >
          <ArrowLeft className='size-3' aria-hidden />
          {t('Channels')}
        </Link>
      </SectionPageLayout.Breadcrumb>
      <SectionPageLayout.Title>
        {t('Tool compatibility')}
      </SectionPageLayout.Title>
      <SectionPageLayout.Actions>
        <Button
          size='icon'
          variant='outline'
          aria-label={t('Refresh')}
          disabled={query.isFetching}
          onClick={() => void query.refetch()}
        >
          <RefreshCw
            className={query.isFetching ? 'animate-spin' : ''}
            aria-hidden
          />
        </Button>
        <Button disabled={!data} onClick={() => setEditing(true)}>
          <Settings2 aria-hidden />
          {t('Settings')}
        </Button>
      </SectionPageLayout.Actions>
      <SectionPageLayout.Content>
        {query.isPending && (
          <Skeleton
            className='h-28 rounded-xl'
            role='status'
            aria-label={t('Loading...')}
          />
        )}
        {query.isError && (
          <p role='alert' className='flex flex-wrap items-center gap-3 text-sm'>
            {t('Could not load tool compatibility data.')}
            <Button variant='outline' onClick={() => void query.refetch()}>
              {t('Retry')}
            </Button>
          </p>
        )}
        {data && (
          <section className='space-y-5'>
            <Overview data={data} />
            <p className='text-muted-foreground text-sm'>
              {t(
                'Edit a channel to enable adaptive tool calling and manage its saved strategies.'
              )}
            </p>
            <ToolProbeHistory data={data} />
            {editing && (
              <SettingsDialog
                settings={data.settings}
                close={() => setEditing(false)}
              />
            )}
          </section>
        )}
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}
