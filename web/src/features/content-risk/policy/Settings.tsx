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
import { Link } from '@tanstack/react-router'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Button } from '@/components/ui/button'
import { canEditChannelReview } from '@/features/channels/lib/content-risk'
import { useAuthStore } from '@/stores/auth-store'

import { useRiskStatus } from '../api'
import { useChannelReview } from './api'
import {
  Block,
  Choice,
  NumberField,
  QueryError,
  TextField,
  Toggle,
} from './Fields'
import type { Config, ConfigResponse } from './types'

type SettingsProps = { cfg: Config; edit: (patch: Partial<Config>) => void }

export function SiteSettings(props: SettingsProps & { data: ConfigResponse }) {
  const { t } = useTranslation()
  const status = useRiskStatus()
  const cfg = props.cfg
  const edit = props.edit
  const [confirm, setConfirm] = useState(false)
  const migrate = useChannelReview(props.data.site_id, () => setConfirm(false))
  const legacy = props.data.legacy_channels
  const user = useAuthStore((s) => s.auth.user)
  const canEditChannels = canEditChannelReview(user)
  return (
    <div className='space-y-4'>
      <Block
        title={t('Site review')}
        description={t(
          'Account limits and existing keyword rules stay in effect.'
        )}
      >
        <Toggle
          label={t('Enable content review for this site')}
          value={cfg.enabled}
          onChange={(enabled) => edit({ enabled })}
        />
        <Choice
          label={t('Review mode')}
          value={cfg.mode}
          onChange={(mode) => edit({ mode })}
          options={[
            ['block', t('Synchronous review')],
            ['observe', t('Observe only')],
          ]}
        />
        {cfg.mode === 'observe' && (
          <p className='text-xs text-amber-600 dark:text-amber-400'>
            {t(
              'Observation cannot block a request before forwarding or issue penalties.'
            )}
          </p>
        )}
        <div className='grid gap-3 sm:grid-cols-2'>
          <NumberField
            label={t('Review deadline (ms)')}
            max={300000}
            value={cfg.wait_ms}
            onChange={(wait_ms) => edit({ wait_ms })}
          />
          <NumberField
            label={t('Background deadline (ms)')}
            max={300000}
            value={cfg.background_ms}
            onChange={(background_ms) => edit({ background_ms })}
          />
        </div>
        <p className='text-muted-foreground text-xs'>
          {t(
            'If review fails, eligible requests pass through immediately. Pending reviews can wait until the deadline.'
          )}
        </p>
        {status.data?.legacy && (
          <p className='text-xs text-amber-600 dark:text-amber-400'>
            {t(
              'The existing keyword filter can still reject requests independently.'
            )}
          </p>
        )}
      </Block>
      <Block
        title={t('Channels')}
        description={t(
          'Channel switches apply across sites. Older channels keep their current behavior until explicitly enabled.'
        )}
      >
        <p className='text-sm'>
          {t('Total channels')} · {props.data.channels} /{' '}
          {t('Unconfigured channels')} · {legacy}
        </p>
        <div className='flex flex-wrap gap-2'>
          <Button variant='outline' render={<Link to='/channels' />}>
            {t('Manage channels')}
          </Button>
          <Button
            variant='outline'
            disabled={!canEditChannels || !legacy || migrate.isPending}
            onClick={() => setConfirm(true)}
          >
            {t('Enable review for older channels')}
          </Button>
        </div>
        <QueryError error={migrate.error} />
        <ConfirmDialog
          open={confirm}
          onOpenChange={setConfirm}
          title={t('Enable review for older channels')}
          desc={t(
            'This immediately enables the published review settings on {{count}} channels across all sites.',
            { count: legacy }
          )}
          handleConfirm={() =>
            migrate.mutate({ legacy: true, content_risk_enabled: true })
          }
          isLoading={migrate.isPending}
        />
      </Block>
    </div>
  )
}

type NumberKey = {
  [K in keyof Config]-?: Config[K] extends number ? K : never
}[keyof Config]
function NumberGrid(
  props: SettingsProps & { fields: [NumberKey, string, number?, number?][] }
) {
  return (
    <div className='grid gap-3 sm:grid-cols-2 xl:grid-cols-3'>
      {props.fields.map(([key, label, min, max]) => (
        <NumberField
          key={key}
          label={label}
          value={props.cfg[key]}
          onChange={(value) => props.edit({ [key]: value })}
          min={min}
          max={max}
        />
      ))}
    </div>
  )
}

export function Enforcement(props: SettingsProps) {
  const { t } = useTranslation()
  const cfg = props.cfg
  return (
    <div className='space-y-4'>
      <Block
        title={t('Risk levels')}
        description={t(
          'Only confirmed violations with complete evidence count toward escalation.'
        )}
      >
        <NumberGrid
          {...props}
          fields={[
            ['window_hours', t('Rolling window (hours)')],
            ['watch_minutes', t('Watch period (minutes)')],
            ['high_minutes', t('High risk period (minutes)')],
            ['high_at', t('High risk threshold'), 2],
            ['disable_at', t('Disable threshold'), 3],
          ]}
        />
        <Toggle
          label={t('Automatically disable accounts at the threshold')}
          value={cfg.auto_disable}
          onChange={(auto_disable) => props.edit({ auto_disable })}
        />
      </Block>
      <Block title={t('Notifications')}>
        <NumberField
          label={t('Warning threshold (0 to disable)')}
          min={0}
          max={cfg.disable_at - 1}
          value={cfg.warn_at ?? 0}
          onChange={(warn_at) => props.edit({ warn_at })}
        />
        <Toggle
          label={t('Notify the disabled account')}
          value={cfg.notify_user}
          onChange={(notify_user) => props.edit({ notify_user })}
        />
        <TextField
          label={t('Administrator email')}
          value={cfg.admin_email}
          onChange={(admin_email) => props.edit({ admin_email })}
        />
        <TextField
          label={t('Appeal URL')}
          value={cfg.appeal_url}
          onChange={(appeal_url) => props.edit({ appeal_url })}
        />
        <TextField
          multiline
          label={t('Warning message')}
          value={cfg.warning_message ?? ''}
          onChange={(warning_message) => props.edit({ warning_message })}
        />
        <TextField
          multiline
          label={t('Suspension message')}
          value={cfg.disabled_message ?? ''}
          onChange={(disabled_message) => props.edit({ disabled_message })}
        />
        <TextField
          multiline
          label={t('Reinstatement message (blank to disable)')}
          value={cfg.unban_message ?? ''}
          onChange={(unban_message) => props.edit({ unban_message })}
        />
        <p className='text-muted-foreground text-xs'>
          {t(
            'Leave warning and suspension messages blank for defaults. Each template accepts up to 1024 bytes.'
          )}
        </p>
        <p className='text-muted-foreground font-mono text-xs'>
          {'{site_id}  {event_id}  {category}  {count}  {time}  {appeal_url}'}
        </p>
      </Block>
      <Block title={t('Evidence retention')}>
        <NumberGrid
          {...props}
          fields={[
            ['retention_days', t('Retention (days)')],
            ['cleanup_minutes', t('Cleanup interval (minutes)')],
            ['max_storage_bytes', t('Storage limit (bytes)')],
            ['min_free_bytes', t('Required free bytes'), 0],
            ['high_water', t('Start cleanup at (%)'), 1, 100],
            ['low_water', t('Stop cleanup at (%)'), 1, 99],
          ]}
        />
      </Block>
    </div>
  )
}

export function Capacity(props: SettingsProps) {
  const { t } = useTranslation()
  return (
    <div className='space-y-4'>
      <Block title={t('Review capacity')}>
        <NumberGrid
          {...props}
          fields={[
            ['workers', t('Workers'), 1, 1024],
            ['queue', t('Queued jobs'), 1, 65536],
            ['queue_bytes', t('Queue capacity (bytes)')],
            ['max_bytes', t('Maximum bytes per review')],
          ]}
        />
      </Block>
      <Block title={t('Circuit breaker and recovery')}>
        <NumberGrid
          {...props}
          fields={[
            ['failures', t('Failure threshold')],
            ['min_samples', t('Minimum samples')],
            ['cooldown_sec', t('Cooldown (seconds)')],
            ['probe_concurrency', t('Probe concurrency'), 1, 128],
            ['recovery', t('Successful probes to recover')],
          ]}
        />
      </Block>
    </div>
  )
}
