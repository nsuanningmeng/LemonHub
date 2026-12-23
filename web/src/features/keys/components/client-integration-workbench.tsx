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
import {
  ArrowRightLeft,
  ChevronDown,
  ExternalLink,
  FileText,
  KeyRound,
  PlugZap,
  Sparkles,
  X,
} from 'lucide-react'
import { motion, useReducedMotion } from 'motion/react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import {
  buildClientPreviewSnippet,
  clearOnboardingIntent,
  CopyFeedbackButton,
  readOnboardingIntent,
  resolveTrustedGatewayOrigin,
  type OnboardingClientId,
  type OnboardingIntent,
} from '@/components/carbon'
import { Button, buttonVariants } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { useStatus } from '@/hooks/use-status'
import { cn } from '@/lib/utils'

import { API_KEY_STATUS } from '../constants'
import { getApiKeyEffectiveStatus, type ApiKey } from '../types'
import { useApiKeys } from './api-keys-provider'

const CLIENT_OPTIONS: ReadonlyArray<{
  id: OnboardingClientId
  label: string
}> = [
  { id: 'claude-code', label: 'Claude Code' },
  { id: 'codex', label: 'Codex CLI' },
  { id: 'cursor', label: 'Cursor' },
  { id: 'cherry-studio', label: 'Cherry Studio' },
  { id: 'curl', label: 'cURL' },
  { id: 'python', label: 'Python' },
  { id: 'typescript', label: 'TypeScript' },
]

const WORKBENCH_OPEN_STORAGE_KEY = 'carbon:keys-workbench-open'

function getInitialWorkbenchOpen(hasIntent: boolean): boolean {
  if (hasIntent) return true
  if (typeof window === 'undefined') return false
  const saved = window.localStorage.getItem(WORKBENCH_OPEN_STORAGE_KEY)
  if (saved === '1') return true
  if (saved === '0') return false
  return window.innerWidth >= 1024
}

export interface ClientIntegrationWorkbenchProps {
  keys: ApiKey[]
  isLoading: boolean
}

export function ClientIntegrationWorkbench(
  props: ClientIntegrationWorkbenchProps
) {
  const { t } = useTranslation()
  const shouldReduce = useReducedMotion()
  const { status } = useStatus()
  const { setOpen, setCurrentRow, setResolvedKey, resolveRealKey } =
    useApiKeys()

  const [intent, setIntent] = useState<OnboardingIntent | null>(() =>
    readOnboardingIntent()
  )
  const [expanded, setExpanded] = useState<boolean>(() =>
    getInitialWorkbenchOpen(Boolean(intent))
  )
  const [selectedClient, setSelectedClient] = useState<OnboardingClientId>(
    () => intent?.client ?? 'claude-code'
  )
  const [modelInput, setModelInput] = useState<string>(
    () => intent?.model ?? 'claude-sonnet-4-6'
  )
  const [selectedKeyId, setSelectedKeyId] = useState<number | null>(null)

  const enabledKeys = useMemo(
    () =>
      props.keys.filter(
        (item) => getApiKeyEffectiveStatus(item) === API_KEY_STATUS.ENABLED
      ),
    [props.keys]
  )

  const activeKey = useMemo(() => {
    if (selectedKeyId != null) {
      const found = enabledKeys.find((item) => item.id === selectedKeyId)
      if (found) return found
    }
    if (intent?.group) {
      const matchingGroupKey = enabledKeys.find(
        (item) =>
          item.group === intent.group ||
          item.auto_groups?.includes(intent.group ?? '')
      )
      if (matchingGroupKey) return matchingGroupKey
    }
    return enabledKeys[0] ?? null
  }, [enabledKeys, intent?.group, selectedKeyId])

  const gatewayOrigin = useMemo(
    () =>
      resolveTrustedGatewayOrigin(
        typeof status?.server_address === 'string'
          ? status.server_address
          : undefined
      ),
    [status?.server_address]
  )

  const maskedPlaceholder = activeKey
    ? `sk-${activeKey.key}`
    : 'sk-CREATE_KEY_FIRST'

  const preview = useMemo(
    () =>
      buildClientPreviewSnippet({
        client: selectedClient,
        origin: gatewayOrigin,
        model: modelInput.trim() || 'claude-sonnet-4-6',
        apiKeyPlaceholder: maskedPlaceholder,
      }),
    [gatewayOrigin, maskedPlaceholder, modelInput, selectedClient]
  )

  const handleToggleExpanded = () => {
    const next = !expanded
    setExpanded(next)
    if (typeof window !== 'undefined') {
      window.localStorage.setItem(WORKBENCH_OPEN_STORAGE_KEY, next ? '1' : '0')
    }
  }

  const handleDismissIntent = () => {
    clearOnboardingIntent()
    setIntent(null)
  }

  const handleOpenConnectDialog = async (
    dialogType: 'connect' | 'cc-switch'
  ) => {
    if (!activeKey) return
    const realKey = await resolveRealKey(activeKey.id)
    if (!realKey) return
    setResolvedKey(realKey)
    setCurrentRow(activeKey)
    setOpen(dialogType)
  }

  return (
    <section
      aria-label={t('Quick Client Setup')}
      className='carbon-plate min-w-0 overflow-hidden'
    >
      <div className='bg-muted/35 flex flex-wrap items-center justify-between gap-2 border-b px-3.5 py-2.5 sm:px-4'>
        <div className='flex min-w-0 flex-wrap items-center gap-2'>
          <span className='bg-primary/10 text-primary flex size-6 shrink-0 items-center justify-center rounded-md'>
            <PlugZap className='size-3.5' aria-hidden='true' />
          </span>
          <span className='text-sm font-semibold wrap-anywhere'>
            {t('Quick Client Setup')}
          </span>
          <span className='carbon-mono text-muted-foreground hidden rounded border px-1.5 py-0.5 text-[11px] sm:inline-block'>
            {gatewayOrigin}/v1
          </span>
          {intent && (
            <span className='border-primary/30 bg-primary/10 text-primary inline-flex max-w-full items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-xs font-medium'>
              <Sparkles className='size-3 shrink-0' aria-hidden='true' />
              <span className='truncate'>
                {t('Continuing setup')}: {intent.model || intent.client}
              </span>
              <button
                type='button'
                onClick={handleDismissIntent}
                aria-label={t('Dismiss saved setup')}
                className='hover:bg-primary/15 rounded-full p-0.5 transition-colors motion-safe:active:scale-90'
              >
                <X className='size-3' aria-hidden='true' />
              </button>
            </span>
          )}
        </div>
        <Button
          type='button'
          variant='ghost'
          size='sm'
          aria-expanded={expanded}
          onClick={handleToggleExpanded}
          className='h-7 gap-1 px-2.5 text-xs'
        >
          <ChevronDown
            className={cn(
              'size-3.5 motion-safe:transition-transform motion-safe:duration-200',
              expanded && 'rotate-180'
            )}
            aria-hidden='true'
          />
          {expanded ? t('Collapse') : t('Expand')}
        </Button>
      </div>

      {expanded && (
        <motion.div
          initial={shouldReduce ? false : { opacity: 0, y: -4 }}
          animate={{ opacity: 1, y: 0 }}
          transition={{ duration: 0.2, ease: [0.22, 1, 0.36, 1] }}
          className='grid min-w-0 grid-cols-1 gap-3.5 p-3.5 sm:p-4 lg:grid-cols-[minmax(0,0.95fr)_minmax(0,1.25fr)]'
        >
          <div className='flex min-w-0 flex-col justify-between gap-3'>
            <div className='space-y-3'>
              <div>
                <div className='carbon-kicker mb-1.5'>{t('Select client')}</div>
                <div
                  role='group'
                  aria-label={t('Select client')}
                  className='flex flex-wrap gap-1.5'
                >
                  {CLIENT_OPTIONS.map((option) => {
                    const active = selectedClient === option.id
                    return (
                      <button
                        key={option.id}
                        type='button'
                        aria-pressed={active}
                        onClick={() => setSelectedClient(option.id)}
                        className={cn(
                          'focus-visible:ring-ring relative min-h-7 rounded-md border px-2.5 py-1 text-xs font-medium transition-[color,border-color,background-color,scale] duration-180 ease-[cubic-bezier(0.22,1,0.36,1)] outline-none focus-visible:ring-2 motion-safe:active:scale-[0.96] motion-reduce:transition-none',
                          active
                            ? 'text-primary-foreground border-primary font-semibold'
                            : 'bg-background text-muted-foreground hover:border-primary/35 hover:text-foreground hover:bg-muted/60'
                        )}
                      >
                        {active &&
                          (shouldReduce ? (
                            <span
                              aria-hidden='true'
                              className='bg-primary pointer-events-none absolute inset-0 rounded-[calc(var(--radius-md)-1px)]'
                            />
                          ) : (
                            <motion.span
                              aria-hidden='true'
                              layoutId='workbench-client-pill'
                              transition={{
                                type: 'spring',
                                stiffness: 460,
                                damping: 33,
                              }}
                              className='bg-primary pointer-events-none absolute inset-0 rounded-[calc(var(--radius-md)-1px)] shadow-2xs'
                            />
                          ))}
                        <span className='relative z-10'>{option.label}</span>
                      </button>
                    )
                  })}
                </div>
              </div>

              <div className='grid grid-cols-1 gap-2.5 sm:grid-cols-2'>
                <div className='min-w-0 space-y-1'>
                  <label
                    htmlFor='carbon-workbench-key'
                    className='carbon-kicker block'
                  >
                    {t('Select API key')}
                  </label>
                  {enabledKeys.length > 0 ? (
                    <select
                      id='carbon-workbench-key'
                      value={activeKey?.id ?? ''}
                      onChange={(event) =>
                        setSelectedKeyId(Number(event.target.value))
                      }
                      className='border-input bg-background focus-visible:ring-ring h-8 w-full min-w-0 rounded-md border px-2.5 text-xs font-medium transition-colors outline-none focus-visible:ring-2'
                    >
                      {enabledKeys.map((item) => (
                        <option key={item.id} value={item.id}>
                          {item.name} (sk-{item.key})
                        </option>
                      ))}
                    </select>
                  ) : (
                    <Button
                      type='button'
                      size='sm'
                      variant='outline'
                      className='h-8 w-full justify-start gap-1.5 text-xs'
                      disabled={props.isLoading}
                      onClick={() => setOpen('create')}
                    >
                      <KeyRound className='size-3.5' aria-hidden='true' />
                      {t('New API key')}
                    </Button>
                  )}
                </div>

                <div className='min-w-0 space-y-1'>
                  <label
                    htmlFor='carbon-workbench-model'
                    className='carbon-kicker block'
                  >
                    {t('Target model')}
                  </label>
                  <Input
                    id='carbon-workbench-model'
                    value={modelInput}
                    onChange={(event) => setModelInput(event.target.value)}
                    placeholder='claude-sonnet-4-6'
                    className='carbon-mono h-8 text-xs'
                  />
                </div>
              </div>
            </div>

            <div className='flex flex-wrap items-center gap-2 border-t pt-2.5'>
              {activeKey && (
                <>
                  <Button
                    type='button'
                    variant='outline'
                    size='sm'
                    className='h-8 gap-1.5 text-xs'
                    onClick={() => void handleOpenConnectDialog('connect')}
                  >
                    <ExternalLink className='size-3.5' aria-hidden='true' />
                    {t('Connect Hub')}
                  </Button>
                  <Button
                    type='button'
                    variant='outline'
                    size='sm'
                    className='h-8 gap-1.5 text-xs'
                    onClick={() => void handleOpenConnectDialog('cc-switch')}
                  >
                    <ArrowRightLeft className='size-3.5' aria-hidden='true' />
                    {t('CC Switch')}
                  </Button>
                  <Link
                    to='/usage-logs/$section'
                    params={{ section: 'common' }}
                    search={{ token: activeKey.name }}
                    className={buttonVariants({
                      variant: 'ghost',
                      size: 'sm',
                      className: 'h-8 gap-1.5 text-xs',
                    })}
                  >
                    <FileText className='size-3.5' aria-hidden='true' />
                    {t('View logs')}
                  </Link>
                </>
              )}
            </div>
          </div>

          <div className='carbon-deck-surface flex min-w-0 flex-col justify-between overflow-hidden rounded-xl border'>
            <div className='flex flex-wrap items-center justify-between gap-2 border-b border-white/10 px-3.5 py-2.5'>
              <motion.div
                key={selectedClient}
                initial={shouldReduce ? false : { opacity: 0.4, x: -3 }}
                animate={{ opacity: 1, x: 0 }}
                transition={{ duration: 0.18, ease: [0.22, 1, 0.36, 1] }}
                className='min-w-0'
              >
                <div className='text-xs font-semibold text-(--carbon-deck-foreground)'>
                  {preview.title}
                </div>
                <div className='text-[11px] text-(--carbon-deck-muted)'>
                  {t(preview.hintKey)}
                </div>
              </motion.div>
              {activeKey ? (
                <CopyFeedbackButton
                  label={t('Click to copy')}
                  copiedLabel={t('Copied')}
                  size='xs'
                  variant='deck'
                  resolveValue={async () => {
                    const realKey = await resolveRealKey(activeKey.id)
                    if (!realKey) return null
                    return buildClientPreviewSnippet({
                      client: selectedClient,
                      origin: gatewayOrigin,
                      model: modelInput.trim() || 'claude-sonnet-4-6',
                      apiKeyPlaceholder: realKey,
                    }).code
                  }}
                />
              ) : (
                <CopyFeedbackButton
                  value={preview.code}
                  label={t('Click to copy')}
                  copiedLabel={t('Copied')}
                  size='xs'
                  variant='deck'
                />
              )}
            </div>
            <div className='p-3'>
              <motion.pre
                key={selectedClient}
                initial={shouldReduce ? false : { opacity: 0.35, y: 5 }}
                animate={{ opacity: 1, y: 0 }}
                transition={{ duration: 0.2, ease: [0.22, 1, 0.36, 1] }}
                tabIndex={0}
                className='focus-visible:ring-ring max-w-full overflow-x-auto rounded-lg border border-white/10 bg-black/35 p-3 font-mono text-xs leading-5 text-(--carbon-deck-foreground) outline-none focus-visible:ring-2'
              >
                <code>{preview.code}</code>
              </motion.pre>
            </div>
          </div>
        </motion.div>
      )}
    </section>
  )
}
