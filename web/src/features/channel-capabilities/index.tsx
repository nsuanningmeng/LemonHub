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
import {
  ArrowLeft,
  Plus,
  RefreshCw,
  Settings2,
  ShieldCheck,
} from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { SectionPageLayout } from '@/components/layout/components/section-page-layout'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Progress } from '@/components/ui/progress'
import { Skeleton } from '@/components/ui/skeleton'

import {
  capabilityKey,
  deleteProfile,
  loadCapabilities,
  useCapabilityAction,
} from './api'
import { ProbeDialog } from './components/ProbeDialog'
import { ProfileDetails } from './components/ProfileDetails'
import { ProfileEditor } from './components/ProfileEditor'
import { ProfileList, type ProfileAction } from './components/ProfileList'
import { SettingsDialog } from './components/SettingsDialog'
import { ToolProbeHistory } from './components/ToolProbeHistory'
import { geminiDefaultsNotice, probeScopeLabel } from './labels'
import { capabilityRefreshInterval } from './policy'
import type { Capabilities } from './types'

type Panel = { type: 'settings' | 'add' } | { type: ProfileAction; id: number }

function Overview({ data }: { data: Capabilities }) {
  const { t } = useTranslation()
  const { settings, used_today } = data
  const probes =
    settings.enabled &&
    settings.probes_enabled &&
    settings.daily_tokens > 0 &&
    settings.channel_daily_tokens > 0
  return (
    <dl className='bg-muted/25 grid gap-4 rounded-xl border p-4 text-sm sm:grid-cols-2 lg:grid-cols-3'>
      <div className='space-y-1.5'>
        <dt className='text-muted-foreground'>
          {t('Monitoring and protection')}
        </dt>
        <dd>
          <StatusBadge
            label={settings.enabled ? t('Enabled') : t('Paused')}
            variant={settings.enabled ? 'success' : 'neutral'}
            copyable={false}
          />
          {settings.gemini_defaults !== undefined && (
            <p className='text-muted-foreground mt-1 text-xs'>
              {t('Gemini profile creation')} ·{' '}
              {settings.gemini_defaults ? t('Enabled') : t('Disabled')}
            </p>
          )}
        </dd>
      </div>
      <div className='space-y-1.5'>
        <dt className='text-muted-foreground'>
          {t('Active probes')}
          {settings.gemini_only !== undefined && (
            <> · {probeScopeLabel(t, settings.gemini_only)}</>
          )}
        </dt>
        <dd>
          {probes
            ? t('{{limit}} tokens per channel per day', {
                limit: settings.channel_daily_tokens.toLocaleString(),
              })
            : t('Disabled')}
        </dd>
      </div>
      <div className='space-y-1.5 sm:col-span-2 lg:col-span-1'>
        <dt className='text-muted-foreground'>
          {t('Used or reserved today (UTC)')}
        </dt>
        <dd className='space-y-2 tabular-nums'>
          <span>
            {used_today.toLocaleString()} /{' '}
            {settings.daily_tokens.toLocaleString()} {t('tokens')}
          </span>
          {settings.daily_tokens > 0 && (
            <Progress
              aria-label={t('Daily token budget')}
              value={Math.min(100, (used_today / settings.daily_tokens) * 100)}
            />
          )}
        </dd>
      </div>
    </dl>
  )
}

export function ChannelCapabilities() {
  const { t } = useTranslation()
  const [panel, setPanel] = useState<Panel>()
  const query = useQuery({
    queryKey: capabilityKey,
    queryFn: ({ signal }) => loadCapabilities(signal),
    refetchInterval: (query) => {
      if (query.state.status !== 'success') return false
      if (panel && panel.type !== 'details' && panel.type !== 'probe') {
        return false
      }
      const snapshot = query.state.data
      return capabilityRefreshInterval(
        snapshot?.profiles,
        Date.now() / 1000,
        snapshot?.settings.enabled && snapshot.settings.gemini_defaults
      )
    },
    refetchIntervalInBackground: false,
    gcTime: 0,
    retry: false,
  })
  // A refetch can fail after access is revoked. React Query retains the old data.
  const data = query.isSuccess ? query.data : undefined
  const current =
    panel && 'id' in panel
      ? data?.profiles.find((p) => p.id === panel.id)
      : undefined
  const close = () => setPanel(undefined)
  const remove = useCapabilityAction(
    deleteProfile,
    t('Capability profile deleted'),
    close
  )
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
        {t('Channel capabilities')}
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
        <Button
          variant='outline'
          disabled={!data}
          onClick={() => setPanel({ type: 'settings' })}
        >
          <Settings2 aria-hidden />
          {t('Settings')}
        </Button>
        <Button disabled={!data} onClick={() => setPanel({ type: 'add' })}>
          <Plus aria-hidden />
          {t('Add capability profile')}
        </Button>
      </SectionPageLayout.Actions>
      <SectionPageLayout.Content>
        <div className='space-y-5'>
          {query.isPending && (
            <Skeleton
              className='h-28 rounded-xl'
              role='status'
              aria-label={t('Loading...')}
            />
          )}
          {query.isError && (
            <div className='flex items-center gap-3 text-sm' role='alert'>
              {t('Could not load capabilities.')}
              <Button variant='outline' onClick={() => void query.refetch()}>
                {t('Retry')}
              </Button>
            </div>
          )}
          {data && (
            <>
              <Overview data={data} />
              <ToolProbeHistory history={data.history} />
              {data.profiles.length === 0 ? (
                <div className='flex flex-col items-center gap-3 rounded-xl border border-dashed px-5 py-12 text-center'>
                  <ShieldCheck
                    className='text-muted-foreground size-8'
                    aria-hidden
                  />
                  <h3 className='font-medium'>
                    {t('No capability profiles yet')}
                  </h3>
                  <p className='text-muted-foreground max-w-md text-sm'>
                    {t(
                      'Add a channel and model to monitor long requests. Manually created profiles start with passive monitoring only.'
                    )}
                  </p>
                  {data.settings.gemini_defaults && (
                    <p className='max-w-xl text-sm'>
                      {geminiDefaultsNotice(t)}
                    </p>
                  )}
                </div>
              ) : (
                <ProfileList
                  profiles={data.profiles}
                  geminiOnly={data.settings.gemini_only}
                  open={(type, p) => setPanel({ type, id: p.id })}
                />
              )}
              {panel?.type === 'settings' && (
                <SettingsDialog settings={data.settings} close={close} />
              )}
              {panel?.type === 'add' && (
                <ProfileEditor
                  geminiOnly={data.settings.gemini_only}
                  close={close}
                />
              )}
              {panel?.type === 'edit' && current && (
                <ProfileEditor
                  profile={current}
                  geminiOnly={data.settings.gemini_only}
                  close={close}
                />
              )}
              {panel?.type === 'details' && current && (
                <ProfileDetails profile={current} data={data} close={close} />
              )}
              {panel?.type === 'probe' && current && (
                <ProbeDialog profile={current} data={data} close={close} />
              )}
              {panel?.type === 'delete' && current && (
                <ConfirmDialog
                  open
                  onOpenChange={(open) => {
                    if (!open && !remove.isPending) close()
                  }}
                  title={t('Delete capability profile?')}
                  desc={
                    <>
                      <p>
                        {t(
                          'Stop monitoring and protecting {{model}} on channel #{{id}}. Today’s probe usage is retained.',
                          { model: current.model, id: current.channel_id }
                        )}
                      </p>
                      {current.gemini_default && (
                        <p className='mt-2'>
                          {t(
                            'This Gemini profile will not be recreated automatically after deletion.'
                          )}
                        </p>
                      )}
                    </>
                  }
                  destructive
                  confirmText={t('Delete')}
                  isLoading={remove.isPending}
                  handleConfirm={() => remove.mutate(current.id)}
                />
              )}
            </>
          )}
        </div>
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}
