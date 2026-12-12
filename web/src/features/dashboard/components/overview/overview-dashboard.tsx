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
  ArrowRight,
  BookOpen,
  Check,
  ChevronDown,
  ChevronUp,
  CreditCard,
  FileText,
  KeyRound,
  RadioTower,
  ShieldCheck,
  TerminalSquare,
  Timer,
  type LucideIcon,
} from 'lucide-react'
import { useLayoutEffect, useId, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { SectionPageLayout } from '@/components/layout'
import {
  CardStaggerContainer,
  CardStaggerItem,
  FadeIn,
} from '@/components/page-transition'
import { Button, buttonVariants } from '@/components/ui/button'
import { getApiKeys } from '@/features/keys/api'
import { getApiKeyEffectiveStatus, type ApiKey } from '@/features/keys/types'
import { useIsSidebarModuleVisible } from '@/hooks/use-sidebar-config'
import { useStatus } from '@/hooks/use-status'
import { hasPermission } from '@/lib/admin-permissions'
import { getUserModels } from '@/lib/api'
import { getModuleAccessFromStatus } from '@/lib/nav-modules'
import { ROLE } from '@/lib/roles'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import {
  useApiInfo,
  useDashboardContentVisibility,
} from '../../hooks/use-status-data'
import { AnnouncementsPanel } from './announcements-panel'
import { ApiInfoPanel } from './api-info-panel'
import { FAQPanel } from './faq-panel'
import { PerformanceHealthPanel } from './performance-health-panel'
import {
  RequestPreview,
  type HeroSignal,
  type RequestExample,
} from './request-preview'
import { SummaryCards } from './summary-cards'
import { UptimePanel } from './uptime-panel'

const SETUP_GUIDE_VISIBILITY_STORAGE_KEY =
  'dashboard_overview_setup_guide_expanded'

type DashboardActionPath =
  | '/keys'
  | '/wallet'
  | '/playground'
  | '/channels'
  | '/usage-logs'
  | '/pricing'

interface StartStep {
  title: string
  description: string
  to: DashboardActionPath
  icon: LucideIcon
  completed: boolean
}

interface QuickAction {
  title: string
  description: string
  to: DashboardActionPath
  icon: LucideIcon
  adminOnly?: boolean
}

function getSavedSetupGuideExpanded(): boolean | null {
  if (typeof window === 'undefined') return null
  const saved = window.localStorage.getItem(SETUP_GUIDE_VISIBILITY_STORAGE_KEY)
  if (saved === 'expanded') return true
  if (saved === 'collapsed') return false
  return null
}

function saveSetupGuideExpanded(expanded: boolean): void {
  if (typeof window === 'undefined') return
  window.localStorage.setItem(
    SETUP_GUIDE_VISIBILITY_STORAGE_KEY,
    expanded ? 'expanded' : 'collapsed'
  )
}

function normalizeEndpoint(sourceUrl?: string): string {
  const origin = window.location.origin
  const fallback = `${origin}/v1/chat/completions`
  if (!sourceUrl) return fallback

  try {
    const url = new URL(sourceUrl)
    // Use a canonical HTTP URL only. Configuration must never become a curl
    // option, embed credentials or send a key to an insecure remote host.
    if (
      (url.protocol !== 'https:' &&
        (url.protocol !== 'http:' || url.origin !== origin)) ||
      url.username ||
      url.password ||
      url.search ||
      url.hash
    ) {
      return fallback
    }
    const path = url.pathname.replace(/\/+$/, '')
    if (path.endsWith('/v1/chat/completions')) return url.origin + path
    const prefix = path.endsWith('/v1') ? path : `${path}/v1`
    return `${url.origin}${prefix}/chat/completions`
  } catch {
    return fallback
  }
}

function getPreferredKey(keys: ApiKey[]): ApiKey | null {
  return keys.find((item) => getApiKeyEffectiveStatus(item) === 1) ?? null
}

function formatDisplayKey(key?: string): string {
  if (!key || key.length <= 14) return 'sk-...'
  return `${key.slice(0, 7)}...${key.slice(-4)}`
}

function StartStepItem(props: { step: StartStep }) {
  const { t } = useTranslation()
  const Icon = props.step.completed ? Check : props.step.icon
  return (
    <li>
      <Link
        to={props.step.to}
        className='group hover:bg-muted focus-visible:ring-ring flex items-center gap-3 rounded-md px-2 py-2.5 outline-none focus-visible:ring-2'
      >
        <Icon
          className={cn(
            'size-4 shrink-0',
            props.step.completed ? 'text-success' : 'text-muted-foreground'
          )}
          aria-hidden='true'
        />
        <span className='min-w-0 flex-1'>
          <span className='block text-sm font-medium'>
            {props.step.title}
            {props.step.completed && (
              <span className='sr-only'> ({t('Completed')})</span>
            )}
          </span>
          <span className='text-muted-foreground block text-xs leading-relaxed'>
            {props.step.description}
          </span>
        </span>
        <ArrowRight
          className='text-muted-foreground size-3.5 shrink-0'
          aria-hidden='true'
        />
      </Link>
    </li>
  )
}

function QuickActionItem(props: { action: QuickAction }) {
  const Icon = props.action.icon

  return (
    <Link
      aria-label={props.action.title}
      to={props.action.to}
      className={buttonVariants({
        variant: 'ghost',
        className:
          'h-auto min-w-0 items-start justify-start gap-2.5 px-2 py-2.5 text-left whitespace-normal',
      })}
    >
      <span className='text-muted-foreground mt-0.5 shrink-0'>
        <Icon className='size-4' aria-hidden='true' />
      </span>
      <span className='flex min-w-0 flex-1 flex-col gap-0.5'>
        <span className='text-sm font-medium wrap-anywhere'>
          {props.action.title}
        </span>
        <span className='text-muted-foreground text-xs leading-relaxed wrap-anywhere'>
          {props.action.description}
        </span>
      </span>
    </Link>
  )
}

function CompactQuickAction(props: { action: QuickAction }) {
  const Icon = props.action.icon

  return (
    <Link
      to={props.action.to}
      title={props.action.description}
      className='group bg-card hover:bg-accent hover:border-primary/30 focus-visible:ring-ring flex min-w-0 items-center gap-2 rounded-lg border px-3 py-3.5 text-sm font-medium wrap-anywhere outline-none focus-visible:ring-2 motion-safe:transition-colors'
    >
      <Icon className='text-primary size-4 shrink-0' aria-hidden />
      <span>{props.action.title}</span>
      <ArrowRight
        className='text-muted-foreground ms-auto size-4 shrink-0 motion-safe:transition-transform motion-safe:group-hover:translate-x-0.5'
        aria-hidden
      />
    </Link>
  )
}

export function OverviewDashboard() {
  const { t } = useTranslation()
  const setupGuideId = useId()
  const setupGuideToggleRef = useRef<HTMLButtonElement>(null)
  const user = useAuthStore((state) => state.auth.user)
  const { items: apiInfoItems } = useApiInfo()
  const { status, isPlaceholderData } = useStatus()
  const configReady = Boolean(status && !isPlaceholderData)
  const showKeys = useIsSidebarModuleVisible('/keys') && configReady
  const showPricing = getModuleAccessFromStatus(status, 'pricing').enabled
  const showWallet = useIsSidebarModuleVisible('/wallet')
  const showPlayground = useIsSidebarModuleVisible('/playground')
  const showChannels =
    useIsSidebarModuleVisible('/channels') &&
    (!user?.permissions?.admin_permissions ||
      hasPermission(user, 'channel', 'read'))
  const showUsageLogs = useIsSidebarModuleVisible('/usage-logs')
  const visiblePaths = useMemo<Record<DashboardActionPath, boolean>>(
    () => ({
      '/keys': showKeys,
      '/wallet': showWallet,
      '/playground': showPlayground,
      '/channels': showChannels,
      '/usage-logs': showUsageLogs,
      '/pricing': showPricing,
    }),
    [
      showKeys,
      showWallet,
      showPlayground,
      showChannels,
      showUsageLogs,
      showPricing,
    ]
  )
  const {
    apiInfo: showApiInfoPanel,
    announcements: showAnnouncementsPanel,
    faq: showFAQPanel,
    uptimeKuma: showUptimePanel,
  } = useDashboardContentVisibility()
  const [manualSetupGuideExpanded, setManualSetupGuideExpanded] = useState<
    boolean | null
  >(() => getSavedSetupGuideExpanded())

  const requestCount = Number(user?.request_count ?? 0)
  const remainQuota = Number(user?.quota ?? 0)
  const usedQuota = Number(user?.used_quota ?? 0)
  const isAdmin = Boolean(user?.role && user.role >= ROLE.ADMIN)

  const apiKeysQuery = useQuery({
    queryKey: ['dashboard', 'overview', 'api-keys', user?.id],
    enabled: Boolean(user && showKeys),
    queryFn: async () => {
      const result = await getApiKeys({ p: 1, size: 10, status: 1 })
      return result.success ? (result.data?.items ?? []) : []
    },
    staleTime: 60 * 1000,
  })

  const modelsQuery = useQuery({
    queryKey: ['dashboard', 'overview', 'user-models', user?.id],
    enabled: Boolean(user && showKeys),
    queryFn: async () => {
      const result = await getUserModels()
      return result.success ? (result.data ?? []) : []
    },
    staleTime: 5 * 60 * 1000,
  })

  const preferredKey = useMemo(
    () => getPreferredKey(apiKeysQuery.data ?? []),
    [apiKeysQuery.data]
  )

  const allStartSteps = useMemo<StartStep[]>(
    () => [
      {
        title: t('Create API Key'),
        description: t('Create a key for your app or service'),
        to: '/keys',
        icon: KeyRound,
        completed: Boolean(preferredKey),
      },
      {
        title: t('Add credits'),
        description: t('Keep enough balance before production traffic'),
        to: '/wallet',
        icon: CreditCard,
        completed: remainQuota > 0 || usedQuota > 0,
      },
      {
        title: t('Send a request'),
        description: t('Verify routing with Playground or your client'),
        to: '/playground',
        icon: TerminalSquare,
        completed: requestCount > 0,
      },
    ],
    [preferredKey, remainQuota, requestCount, t, usedQuota]
  )

  const startSteps = useMemo(
    () => allStartSteps.filter((step) => visiblePaths[step.to]),
    [allStartSteps, visiblePaths]
  )

  const quickActions = useMemo<QuickAction[]>(
    () => [
      {
        title: t('API Keys'),
        description: t('Create a key for your app or service'),
        to: '/keys',
        icon: KeyRound,
      },
      {
        title: t('Channels'),
        description: t('Configure upstream providers and routing.'),
        to: '/channels',
        icon: RadioTower,
        adminOnly: true,
      },
      {
        title: t('Usage Logs'),
        description: t('Inspect requests, errors, and billing details'),
        to: '/usage-logs',
        icon: FileText,
      },
      {
        title: t('Pricing'),
        description: t('Review model rates before scaling traffic'),
        to: '/pricing',
        icon: BookOpen,
      },
    ],
    [t]
  )

  const visibleQuickActions = useMemo(
    () =>
      quickActions.filter(
        (action) => visiblePaths[action.to] && (!action.adminOnly || isAdmin)
      ),
    [isAdmin, quickActions, visiblePaths]
  )

  const heroSignals = useMemo<HeroSignal[]>(
    () => [
      {
        label: t('Route active'),
        value: apiInfoItems.length > 0 ? t('Online') : t('Current domain'),
        icon: RadioTower,
      },
      {
        label: t('Auth configured'),
        value: preferredKey ? t('Secured') : t('Needs API key'),
        icon: ShieldCheck,
      },
      {
        label: t('Model selected'),
        value: modelsQuery.isPending
          ? t('Loading')
          : modelsQuery.data?.[0] || t('No models available'),
        icon: Timer,
      },
    ],
    [
      apiInfoItems.length,
      modelsQuery.data,
      modelsQuery.isPending,
      preferredKey,
      t,
    ]
  )

  const requestExample = useMemo<RequestExample>(() => {
    const endpoint = normalizeEndpoint(apiInfoItems[0]?.url)
    const model = modelsQuery.data?.[0] ?? ''
    const keyName = preferredKey?.name ?? t('No API key yet')
    const ready = Boolean(preferredKey?.id && model)

    return {
      endpoint,
      model: model || 'your-model',
      keyName,
      keyId: preferredKey?.id,
      displayKey: preferredKey
        ? formatDisplayKey(`sk-${preferredKey.key}`)
        : 'sk-...',
      ready,
    }
  }, [apiInfoItems, modelsQuery.data, preferredKey, t])

  const completedStepCount = startSteps.filter((step) => step.completed).length
  const setupComplete = completedStepCount === startSteps.length
  const setupStatusReady =
    configReady && (!showKeys || apiKeysQuery.isFetched) && Boolean(user)
  const hasSetupSteps = startSteps.length > 0
  const setupGuideExpanded =
    hasSetupSteps &&
    (manualSetupGuideExpanded ?? (setupStatusReady && !setupComplete))
  const showContentPanels =
    isAdmin ||
    showApiInfoPanel ||
    showAnnouncementsPanel ||
    showFAQPanel ||
    showUptimePanel

  const pendingFocus = useRef(false)
  const incompleteToggleRef = useRef<HTMLButtonElement>(null)
  useLayoutEffect(() => {
    if (!pendingFocus.current) return
    pendingFocus.current = false
    const target = setupComplete ? setupGuideToggleRef : incompleteToggleRef
    target.current?.focus()
  }, [setupComplete, setupGuideExpanded])

  const handleSetupGuideToggle = () => {
    pendingFocus.current = true
    const nextExpanded = !setupGuideExpanded
    setManualSetupGuideExpanded(nextExpanded)
    saveSetupGuideExpanded(nextExpanded)
  }

  return (
    <SectionPageLayout>
      <SectionPageLayout.Title>{t('Overview')}</SectionPageLayout.Title>
      {user?.display_name && (
        <SectionPageLayout.Description>
          <span className='wrap-anywhere'>
            {t('Welcome back, {{name}}.', { name: user.display_name })}
          </span>
        </SectionPageLayout.Description>
      )}
      <SectionPageLayout.Actions>
        {hasSetupSteps && setupStatusReady && setupComplete && (
          <Button
            ref={setupGuideToggleRef}
            variant='ghost'
            size='sm'
            className='text-muted-foreground hover:text-foreground h-auto min-h-7 max-w-[60vw] whitespace-normal'
            aria-expanded={setupGuideExpanded}
            aria-controls={setupGuideId}
            onClick={handleSetupGuideToggle}
          >
            {t('Setup guide')}
          </Button>
        )}
        {showPlayground && (
          <Link
            to='/playground'
            className={buttonVariants({ size: 'sm', variant: 'outline' })}
          >
            {t('Open playground')}
          </Link>
        )}
      </SectionPageLayout.Actions>
      <SectionPageLayout.Content>
        <div className='@container/overview flex min-w-0 flex-col gap-4'>
          <SummaryCards />
          <div id={setupGuideId} hidden={!setupGuideExpanded}>
            {setupGuideExpanded && (
              <FadeIn className='bg-card rounded-xl border'>
                <div className='flex flex-wrap items-start justify-between gap-3 border-b p-4 sm:px-5'>
                  <h3 className='text-base font-semibold tracking-tight'>
                    {t('Build on your API gateway in minutes')}
                  </h3>
                  <div className='flex flex-wrap gap-2'>
                    <Button
                      variant='ghost'
                      size='sm'
                      ref={incompleteToggleRef}
                      aria-expanded={setupGuideExpanded}
                      aria-controls={setupGuideId}
                      onClick={handleSetupGuideToggle}
                    >
                      <ChevronUp data-icon='inline-start' />
                      {t('Hide setup guide')}
                    </Button>
                    {showKeys && (
                      <Button size='sm' render={<Link to='/keys' />}>
                        <KeyRound data-icon='inline-start' />
                        {t('Create API Key')}
                      </Button>
                    )}
                  </div>
                </div>
                <div
                  className={cn(
                    'grid min-w-0 grid-cols-1 items-start gap-4 p-3 sm:p-5',
                    showKeys &&
                      '@min-[44rem]/overview:grid-cols-[minmax(0,1fr)_minmax(0,1.15fr)] @min-[44rem]/overview:gap-6'
                  )}
                >
                  <div className='min-w-0'>
                    <h4 className='px-2 text-sm font-semibold'>
                      {t('Setup guide')}
                    </h4>
                    <ol className='mt-2 divide-y'>
                      {startSteps.map((step) => (
                        <StartStepItem key={step.to} step={step} />
                      ))}
                    </ol>
                  </div>
                  {showKeys && (
                    <RequestPreview
                      key={JSON.stringify([
                        user?.id,
                        requestExample.keyId,
                        requestExample.endpoint,
                        requestExample.model,
                      ])}
                      example={requestExample}
                      signals={heroSignals}
                    />
                  )}
                </div>
                <div
                  role='region'
                  aria-label={t('Workspace shortcuts')}
                  className='border-t px-3 py-3 sm:px-5'
                >
                  <h4 className='px-2 text-sm font-semibold'>
                    {t('Recommended actions')}
                  </h4>
                  <div className='mt-1 grid grid-cols-[repeat(auto-fit,minmax(min(100%,12rem),1fr))]'>
                    {visibleQuickActions.map((action) => (
                      <QuickActionItem key={action.to} action={action} />
                    ))}
                  </div>
                </div>
              </FadeIn>
            )}
          </div>
          {!setupGuideExpanded && !setupComplete && (
            <div className='bg-card rounded-xl border px-4 py-3 sm:px-5'>
              <div className='relative flex flex-wrap items-center justify-between gap-3'>
                <div className='flex min-w-0 items-center gap-3'>
                  <span className='bg-muted flex size-9 shrink-0 items-center justify-center rounded-md'>
                    <TerminalSquare
                      className='text-muted-foreground size-4'
                      aria-hidden='true'
                    />
                  </span>
                  <div className='min-w-0'>
                    <div className='flex items-center gap-2'>
                      <h3 className='text-sm font-semibold wrap-anywhere'>
                        {t('Setup guide')}
                      </h3>
                      <span className='text-muted-foreground text-xs tabular-nums'>
                        {t('Setup progress: {{completed}}/{{total}}', {
                          completed: completedStepCount,
                          total: startSteps.length,
                        })}
                      </span>
                    </div>
                    <p className='text-muted-foreground text-xs wrap-anywhere'>
                      {t('Setup guide is collapsed. Expand it anytime.')}
                    </p>
                  </div>
                </div>

                <div
                  role='region'
                  aria-label={t('Workspace shortcuts')}
                  className='flex flex-wrap items-center gap-2'
                >
                  {visibleQuickActions.map((action) => (
                    <CompactQuickAction key={action.title} action={action} />
                  ))}
                  <Button
                    variant='outline'
                    size='sm'
                    ref={incompleteToggleRef}
                    className='min-h-9 min-w-28'
                    aria-expanded={setupGuideExpanded}
                    aria-controls={setupGuideId}
                    onClick={handleSetupGuideToggle}
                  >
                    <ChevronDown data-icon='inline-start' />
                    {t('Show setup guide')}
                  </Button>
                </div>
              </div>
            </div>
          )}

          {!setupGuideExpanded &&
            setupComplete &&
            visibleQuickActions.length > 0 && (
              <section
                aria-label={t('Workspace shortcuts')}
                className='grid grid-cols-[repeat(auto-fit,minmax(min(100%,10rem),1fr))] gap-2'
              >
                {visibleQuickActions.map((action) => (
                  <CompactQuickAction key={action.to} action={action} />
                ))}
              </section>
            )}

          {showContentPanels && (
            <CardStaggerContainer className='grid grid-cols-1 gap-4 @min-[46rem]/overview:grid-cols-2 @min-[46rem]/overview:[&>:last-child:nth-child(odd)]:col-span-2'>
              {isAdmin && (
                <CardStaggerItem className='min-w-0'>
                  <PerformanceHealthPanel />
                </CardStaggerItem>
              )}
              {showUptimePanel && (
                <CardStaggerItem className='min-w-0'>
                  <UptimePanel />
                </CardStaggerItem>
              )}
              {showApiInfoPanel && (
                <CardStaggerItem className='min-w-0'>
                  <ApiInfoPanel />
                </CardStaggerItem>
              )}
              {showAnnouncementsPanel && (
                <CardStaggerItem className='min-w-0'>
                  <AnnouncementsPanel />
                </CardStaggerItem>
              )}
              {showFAQPanel && (
                <CardStaggerItem className='min-w-0'>
                  <FAQPanel />
                </CardStaggerItem>
              )}
            </CardStaggerContainer>
          )}
        </div>
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}
