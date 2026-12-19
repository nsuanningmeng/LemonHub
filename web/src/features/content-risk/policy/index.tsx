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
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { riskPost, useRiskStatus } from '../api'
import { Admission } from './Admission'
import { usePolicyConfig } from './api'
import { ErrorTemplates } from './ErrorTemplates'
import { QueryError } from './Fields'
import { useAdmissionModes } from './lib/use-admission-modes'
import { canLimitOmni, normalizePolicy, validatePolicy } from './lib/validation'
import { Nodes } from './Nodes'
import { Policies } from './Policies'
import { SiteSettings, Capacity, Enforcement } from './Settings'
import type { Config, ConfigResponse } from './types'
import { VersionHistory } from './VersionHistory'
import { WhitelistList } from './WhitelistList'

export { WhitelistButton } from './Whitelist'

type Change = {
  action: 'draft' | 'publish' | 'preview' | 'rollback'
  version?: number
}

function PolicyEditor(props: { data: ConfigResponse; section: string }) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const modes = useAdmissionModes()
  const data = props.data
  const [editing, setEditing] = useState<{ cfg: Config; dirty: boolean }>()
  const cfg = editing?.cfg ?? normalizePolicy(data.config)
  const limitedPolicies = cfg.policies.filter(
    (p) => p.omni_current_turn && canLimitOmni(p)
  )
  const emptyKey = cfg.nodes.some((n) => n.keys.some((key) => !key.trim()))
  const [replace, setReplace] = useState<'load' | 'reset' | 'save'>()
  const [confirm, setConfirm] = useState<Change>()
  const [error, setError] = useState('')
  const [preview, setPreview] = useState(data)
  const update = useMutation({
    gcTime: 0,
    mutationFn: (action: Change) =>
      riskPost<ConfigResponse>(
        '/config',
        { ...action, config: cfg },
        { site_id: data.site_id }
      ),
    onSuccess: async (result, action) => {
      if (action.action === 'preview') {
        setPreview(result)
        setConfirm({ action: 'publish' })
        return
      }
      setConfirm(undefined)
      setEditing(
        action.action === 'draft'
          ? {
              cfg: normalizePolicy(result.draft ?? result.config),
              dirty: false,
            }
          : undefined
      )
      toast.success(
        action.action === 'draft' ? t('Draft saved') : t('Policy published')
      )
      await client.invalidateQueries({ queryKey: ['content-risk'] })
    },
    onError: () => setConfirm(undefined),
  })
  const edit = (patch: Partial<Config>) => {
    setEditing({ cfg: { ...cfg, ...patch }, dirty: true })
    setError('')
    update.reset()
  }
  const replaceSettings = (
    action: 'load' | 'reset' | 'save',
    approved = false
  ) => {
    const needsConfirmation = action === 'save' ? data.draft : editing?.dirty
    if (needsConfirmation && !approved) {
      setReplace(action)
      return
    }
    setReplace(undefined)
    setError('')
    update.reset()
    if (action === 'save') {
      update.mutate({ action: 'draft' })
      return
    }
    setEditing(
      action === 'load' && data.draft
        ? { cfg: normalizePolicy(data.draft), dirty: false }
        : undefined
    )
  }
  const settings = { cfg, edit, siteId: data.site_id }
  const section = props.section
  return (
    <div className='min-w-0 space-y-4'>
      <div className='flex flex-wrap items-center gap-2'>
        <span className='text-muted-foreground mr-auto text-xs'>
          {t('Site')} {data.site_id} · v{data.config.version}
          {editing ? ` · ${t('Editing')}` : ''}
        </span>
        {data.draft && (
          <Button
            size='sm'
            variant='outline'
            disabled={update.isPending}
            onClick={() => replaceSettings('load')}
          >
            {t('Load draft')}
          </Button>
        )}
        {editing && (
          <Button
            size='sm'
            variant='ghost'
            disabled={update.isPending}
            onClick={() => replaceSettings('reset')}
          >
            {t('Reset')}
          </Button>
        )}
        <Button
          size='sm'
          variant='outline'
          disabled={update.isPending || !editing?.dirty || emptyKey}
          onClick={() => replaceSettings('save')}
        >
          {t('Save draft')}
        </Button>
        <Button
          size='sm'
          disabled={update.isPending || emptyKey}
          onClick={() => {
            const issue = validatePolicy(cfg)
            setError(issue ?? '')
            if (!issue) {
              // Preserve the version and inputs approved in this preview.
              setEditing(editing ?? { cfg, dirty: false })
              update.mutate({ action: 'preview' })
            }
          }}
        >
          {t('Preview and publish')}
        </Button>
      </div>
      {emptyKey && (
        <p role='alert' className='text-destructive text-sm'>
          {t('Enter or remove each empty API key before saving.')}
        </p>
      )}
      {error && (
        <p role='alert' className='text-destructive text-sm'>
          {error}
        </p>
      )}
      <QueryError error={update.error} />
      <fieldset disabled={update.isPending} className='min-w-0'>
        {section === 'site' && <SiteSettings {...settings} data={data} />}
        {section === 'nodes' && <Nodes {...settings} />}
        {section === 'policies' && <Policies {...settings} />}
        {section === 'limits' && <Admission {...settings} />}
        {section === 'errors' && <ErrorTemplates {...settings} />}
        {section === 'actions' && <Enforcement {...settings} />}
        {section === 'capacity' && <Capacity {...settings} />}
        {section === 'versions' && (
          <VersionHistory
            data={data}
            onRollback={(version) => {
              setPreview(data)
              setConfirm({ action: 'rollback', version })
            }}
          />
        )}
      </fieldset>
      <ConfirmDialog
        open={!!replace}
        title={replace === 'save' ? t('Save draft') : t('Discard changes')}
        desc={
          replace === 'save'
            ? t('Replace the saved draft with the current settings?')
            : t('Discard your unsaved policy changes?')
        }
        onOpenChange={(open) => {
          if (!open) setReplace(undefined)
        }}
        handleConfirm={() => replace && replaceSettings(replace, true)}
        confirmText={t('Confirm')}
      />
      <ConfirmDialog
        open={!!confirm}
        onOpenChange={(open) => {
          if (!open && !update.isPending) setConfirm(undefined)
        }}
        title={confirm?.version ? t('Roll back') : t('Publish policy')}
        isLoading={update.isPending}
        handleConfirm={() => confirm && update.mutate(confirm)}
        confirmText={t('Confirm')}
        desc={
          <div className='space-y-2'>
            <p>
              {t('Site')} {preview.site_id} · {t('Potential scope')} ·{' '}
              {preview.channels} {t('Channels')} · {preview.users} {t('Users')}
            </p>
            {confirm?.version ? (
              <p>
                {t(
                  'Restore version {{version}} and replace the current settings and draft?',
                  { version: confirm.version }
                )}
              </p>
            ) : (
              <>
                <p>
                  {t('Site review')} ·{' '}
                  {cfg.enabled ? t('Enabled') : t('Disabled')} ·{' '}
                  {cfg.mode === 'observe'
                    ? t('Observe only')
                    : t('Synchronous review')}{' '}
                  · {cfg.wait_ms} ms
                </p>
                {limitedPolicies.length > 0 && (
                  <>
                    <p className='wrap-anywhere'>
                      {t('Limit Omni to the current user turn')} ·{' '}
                      {limitedPolicies.map((p) => p.name).join(', ')}
                    </p>
                    <p className='text-amber-800 dark:text-amber-300'>
                      {t(
                        'Above 262,144 characters, Omni keeps 131,072 characters at each end and may miss risks in the middle. A match on clipped input can block the request but cannot trigger an automatic penalty on its own.'
                      )}
                    </p>
                  </>
                )}
                <p>
                  {t('Account limits')} ·{' '}
                  {modes[cfg.limits.mode] ?? cfg.limits.mode} ·{' '}
                  {cfg.limits.business} / {cfg.limits.review} ·{' '}
                  {cfg.limits.rate} RPS · {cfg.limits.burst}{' '}
                  {t('Burst capacity')}
                </p>
                <p>
                  {t('Automatically disable accounts at the threshold')} ·{' '}
                  {cfg.auto_disable ? t('Enabled') : t('Disabled')}
                </p>
                <p className='wrap-anywhere'>
                  {t('Review nodes')} ·{' '}
                  {cfg.nodes
                    .filter((n) => n.enabled)
                    .map((n) => n.name)
                    .join(', ') || '—'}
                </p>
                <p>
                  {t(
                    'Publishing replaces the active settings and clears the saved draft.'
                  )}
                </p>
              </>
            )}
          </div>
        }
      />
    </div>
  )
}

export function PolicyPanel() {
  const { t } = useTranslation()
  const permissions = useRiskStatus().data?.permissions ?? []
  const canManage = permissions.includes('policy')
  const canView = permissions.includes('whitelist')
  const role = useAuthStore((s) => s.auth.user?.role ?? 0)
  const [input, setInput] = useState('')
  const [siteId, setSiteId] = useState<number>()
  const [selection, setSection] = useState('')
  const section = selection || (canManage ? 'site' : 'whitelist')
  const query = usePolicyConfig(siteId, canManage)
  const sections: [string, string][] = []
  if (canManage) {
    sections.push(
      ['site', t('Site review')],
      ['nodes', t('Review nodes')],
      ['policies', t('Review policies')],
      ['limits', t('Account limits')]
    )
  }
  if (canView) sections.push(['whitelist', t('User whitelist')])
  if (canManage) {
    sections.push(
      ['errors', t('Error responses')],
      ['actions', t('Enforcement and retention')],
      ['capacity', t('Capacity and recovery')],
      ['versions', t('Versions and audit')]
    )
  }
  if (!canManage && !canView) return <p role='alert'>{t('Access denied')}</p>
  return (
    <div className='grid min-w-0 gap-4 lg:grid-cols-[12rem_minmax(0,1fr)]'>
      <div className='space-y-3'>
        {role >= ROLE.ADMIN && (
          <form
            className='flex items-end gap-1'
            onSubmit={(e) => {
              e.preventDefault()
              setSiteId(input === '' ? undefined : Number(input))
            }}
          >
            <label className='grid min-w-0 gap-1 text-xs'>
              {t('Site ID')}
              <Input
                type='number'
                min={0}
                placeholder='0'
                value={input}
                onChange={(e) => setInput(e.target.value)}
              />
            </label>
            <Button type='submit' variant='outline'>
              {t('Apply')}
            </Button>
          </form>
        )}
        <nav
          aria-label={t('Policy settings')}
          className='flex gap-1 overflow-x-auto lg:flex-col'
        >
          {sections.map(([key, label]) => (
            <Button
              key={key}
              variant={section === key ? 'secondary' : 'ghost'}
              className='justify-start'
              aria-pressed={section === key}
              onClick={() => setSection(key)}
            >
              {label}
            </Button>
          ))}
        </nav>
      </div>
      <div className='min-w-0 space-y-4' key={siteId ?? 'current'}>
        {canManage && (
          <div hidden={section === 'whitelist'}>
            {query.isPending && <p>{t('Loading...')}</p>}
            <QueryError error={query.error} retry={query.refetch} />
            {query.data && <PolicyEditor data={query.data} section={section} />}
          </div>
        )}
        {canView && section === 'whitelist' && (
          <WhitelistList
            siteId={siteId}
            canEdit={permissions.includes('edit_whitelist')}
          />
        )}
      </div>
    </div>
  )
}
