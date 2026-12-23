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
import {
  Activity,
  Box,
  Building2,
  Compass,
  CreditCard,
  FileText,
  FlaskConical,
  Gift,
  Key,
  LayoutDashboard,
  LifeBuoy,
  ListTodo,
  MessagesSquare,
  Radio,
  ServerCog,
  Settings,
  ShieldCheck,
  Sliders,
  Store,
  Ticket,
  TrendingUp,
  User,
  Users,
  Wallet,
  Wrench,
  type LucideIcon,
} from 'lucide-react'
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import type { NavGroup } from '@/components/layout/types'
import { useRewardSummary } from '@/features/rewards/hooks/use-rewards'
import { useSidebarConfig } from '@/hooks/use-sidebar-config'
import { useStatus } from '@/hooks/use-status'
import {
  ADMIN_PERMISSION_ACTIONS,
  ADMIN_PERMISSION_RESOURCES,
  canViewContentRisk,
  hasPermission,
} from '@/lib/admin-permissions'
import { getModuleAccessFromStatus } from '@/lib/nav-modules'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

export type CarbonDomainId =
  | 'pulse'
  | 'integrate'
  | 'ledger'
  | 'account'
  | 'franchise'
  | 'control'

export interface CarbonNavEntry {
  id: string
  title: string
  url: string
  icon: LucideIcon
  badge?: string
  cluster?: string
  matchPrefixes: string[]
}

export interface CarbonDomain {
  id: CarbonDomainId
  title: string
  shortCode: string
  defaultUrl: string
  entries: CarbonNavEntry[]
  includesChatPresets?: boolean
}

function matchesEntry(pathname: string, entry: CarbonNavEntry): boolean {
  const clean = pathname.replace(/\/+$/, '') || '/'
  if (clean === entry.url.replace(/\/+$/, '')) {
    return true
  }
  return entry.matchPrefixes.some((prefix) => {
    const normalized = prefix.replace(/\/+$/, '')
    return clean === normalized || clean.startsWith(`${normalized}/`)
  })
}

export function useCarbonNavigation(pathname: string): {
  domains: CarbonDomain[]
  activeDomain: CarbonDomain
  activeEntry: CarbonNavEntry | null
  isSystemSettingsPath: boolean
} {
  const { t } = useTranslation()
  const user = useAuthStore((state) => state.auth.user)
  const role = user?.role ?? ROLE.GUEST
  const { status } = useStatus()
  const rewards = useRewardSummary()
  const pendingRewards = rewards.data?.pending_count ?? 0

  const probeGroups = useMemo<NavGroup[]>(
    () => [
      {
        id: 'probe',
        title: 'Probe',
        items: [
          { title: 'Overview', url: '/dashboard/overview' },
          { title: 'Keys', url: '/keys' },
          { title: 'Playground', url: '/playground' },
          { title: 'Chat', type: 'chat-presets' },
          { title: 'Logs', url: '/usage-logs/common' },
          {
            title: 'Tasks',
            url: '/usage-logs/task',
            configUrls: ['/usage-logs/drawing', '/usage-logs/task'],
          },
          { title: 'Wallet', url: '/wallet' },
          { title: 'Rewards', url: '/rewards' },
          { title: 'Profile', url: '/profile' },
          { title: 'Channels', url: '/channels' },
          { title: 'ContentRisk', url: '/content-risk' },
          { title: 'Models', url: '/models/metadata' },
          { title: 'Users', url: '/users' },
          { title: 'Redemptions', url: '/redemption-codes' },
          { title: 'RewardCampaigns', url: '/reward-campaigns' },
          { title: 'Subscriptions', url: '/subscriptions' },
          { title: 'Settings', url: '/system-settings/site' },
        ],
      },
    ],
    []
  )

  const filteredProbe = useSidebarConfig(probeGroups)
  const allowedUrls = useMemo(() => {
    const urls = new Set<string>()
    let chatAllowed = false
    for (const item of filteredProbe[0]?.items ?? []) {
      if ('url' in item && typeof item.url === 'string') {
        urls.add(item.url)
      } else if ('type' in item && item.type === 'chat-presets') {
        chatAllowed = true
      }
    }
    return { urls, chatAllowed }
  }, [filteredProbe])

  const domains = useMemo<CarbonDomain[]>(() => {
    const isAdmin = role >= ROLE.ADMIN
    const isSuperAdmin = role === ROLE.SUPER_ADMIN
    const isSiteAdmin = role === ROLE.SITE_ADMIN
    const showRisk = canViewContentRisk(user)
    const canToolCompat =
      isAdmin &&
      hasPermission(
        user,
        ADMIN_PERMISSION_RESOURCES.CHANNEL,
        ADMIN_PERMISSION_ACTIONS.SENSITIVE_WRITE
      )
    const pricingAccess = getModuleAccessFromStatus(status, 'pricing')

    // 1. Dispatch / Pulse Domain
    const pulseEntries: CarbonNavEntry[] = []
    if (allowedUrls.urls.has('/dashboard/overview')) {
      pulseEntries.push(
        {
          id: 'overview',
          title: t('Overview'),
          url: '/dashboard/overview',
          icon: Activity,
          matchPrefixes: ['/dashboard/overview'],
        },
        {
          id: 'models-analytics',
          title: t('Usage analytics'),
          url: '/dashboard/models',
          icon: LayoutDashboard,
          matchPrefixes: ['/dashboard/models'],
        },
        {
          id: 'flow-analytics',
          title: t('Traffic Flow'),
          url: '/dashboard/flow',
          icon: Sliders,
          matchPrefixes: ['/dashboard/flow'],
        }
      )
      if (isAdmin) {
        pulseEntries.push(
          {
            id: 'user-analytics',
            title: t('User Analytics'),
            url: '/dashboard/users',
            icon: Users,
            matchPrefixes: ['/dashboard/users'],
          },
          {
            id: 'site-traffic',
            title: t('Website Traffic'),
            url: '/dashboard/traffic',
            icon: TrendingUp,
            matchPrefixes: ['/dashboard/traffic'],
          }
        )
      }
    }

    // 2. Integrate & Build Domain
    const integrateEntries: CarbonNavEntry[] = []
    if (allowedUrls.urls.has('/keys')) {
      integrateEntries.push({
        id: 'keys',
        title: t('API Keys'),
        url: '/keys',
        icon: Key,
        matchPrefixes: ['/keys'],
      })
    }
    if (allowedUrls.urls.has('/playground')) {
      integrateEntries.push({
        id: 'playground',
        title: t('Playground'),
        url: '/playground',
        icon: FlaskConical,
        matchPrefixes: ['/playground'],
      })
    }
    if (pricingAccess.enabled) {
      integrateEntries.push({
        id: 'model-square',
        title: t('Model Square'),
        url: '/pricing',
        icon: Compass,
        matchPrefixes: ['/pricing'],
      })
    }

    // 3. Trace & Ledger Domain
    const ledgerEntries: CarbonNavEntry[] = []
    if (allowedUrls.urls.has('/usage-logs/common')) {
      ledgerEntries.push({
        id: 'usage-logs',
        title: t('Usage Logs'),
        url: '/usage-logs/common',
        icon: FileText,
        matchPrefixes: ['/usage-logs/common'],
      })
    }
    if (allowedUrls.urls.has('/usage-logs/task')) {
      ledgerEntries.push({
        id: 'task-logs',
        title: t('Task Logs'),
        url: '/usage-logs/task',
        icon: ListTodo,
        matchPrefixes: ['/usage-logs/task', '/usage-logs/drawing'],
      })
    }
    if (allowedUrls.urls.has('/wallet')) {
      ledgerEntries.push({
        id: 'wallet',
        title: t('Wallet'),
        url: '/wallet',
        icon: Wallet,
        matchPrefixes: ['/wallet'],
      })
    }
    if (allowedUrls.urls.has('/rewards')) {
      ledgerEntries.push({
        id: 'rewards',
        title: t('My Rewards'),
        url: '/rewards',
        icon: Gift,
        badge: pendingRewards > 0 ? String(pendingRewards) : undefined,
        matchPrefixes: ['/rewards'],
      })
    }
    ledgerEntries.push({
      id: 'referral',
      title: t('Referral Dashboard'),
      url: '/referral',
      icon: TrendingUp,
      matchPrefixes: ['/referral'],
    })

    const result: CarbonDomain[] = []
    if (pulseEntries.length > 0) {
      result.push({
        id: 'pulse',
        title: t('Workspace'),
        shortCode: '01',
        defaultUrl: pulseEntries[0].url,
        entries: pulseEntries,
      })
    }
    if (integrateEntries.length > 0 || allowedUrls.chatAllowed) {
      result.push({
        id: 'integrate',
        title: t('Build'),
        shortCode: '02',
        defaultUrl: integrateEntries[0]?.url ?? '/dashboard/overview',
        entries: integrateEntries,
        includesChatPresets: allowedUrls.chatAllowed,
      })
    }
    if (ledgerEntries.length > 0) {
      result.push({
        id: 'ledger',
        title: t('Wallet & Logs'),
        shortCode: '03',
        defaultUrl: ledgerEntries[0].url,
        entries: ledgerEntries,
      })
    }

    // 4. Role-Adaptive Domain(s)
    if (isSiteAdmin) {
      const franchiseEntries: CarbonNavEntry[] = [
        {
          id: 'site-admin',
          title: t('Agent Console'),
          url: '/site-admin',
          icon: Store,
          matchPrefixes: ['/site-admin'],
        },
      ]
      if (showRisk) {
        franchiseEntries.push({
          id: 'content-risk',
          title: t('Content risk'),
          url: '/content-risk',
          icon: ShieldCheck,
          matchPrefixes: ['/content-risk'],
        })
      }
      franchiseEntries.push({
        id: 'tickets',
        title: t('Support Tickets'),
        url: '/console/tickets',
        icon: LifeBuoy,
        matchPrefixes: ['/console/tickets'],
      })
      if (allowedUrls.urls.has('/profile')) {
        franchiseEntries.push({
          id: 'profile',
          title: t('Profile'),
          url: '/profile',
          icon: User,
          matchPrefixes: ['/profile'],
        })
      }
      result.push({
        id: 'franchise',
        title: t('Agent Console'),
        shortCode: '04',
        defaultUrl: '/site-admin',
        entries: franchiseEntries,
      })
    } else if (isAdmin) {
      const controlEntries: CarbonNavEntry[] = []
      if (allowedUrls.urls.has('/channels')) {
        controlEntries.push({
          id: 'channels',
          title: t('Channels'),
          url: '/channels',
          icon: Radio,
          cluster: t('Routing Supply'),
          matchPrefixes: ['/channels'],
        })
      }
      if (canToolCompat) {
        controlEntries.push({
          id: 'tool-compatibility',
          title: t('Tool Call Compatibility'),
          url: '/channels/tool-compatibility',
          icon: Wrench,
          cluster: t('Routing Supply'),
          matchPrefixes: ['/channels/tool-compatibility'],
        })
      }
      if (allowedUrls.urls.has('/models/metadata')) {
        controlEntries.push({
          id: 'models',
          title: t('Models'),
          url: '/models/metadata',
          icon: Box,
          cluster: t('Routing Supply'),
          matchPrefixes: ['/models'],
        })
      }
      if (allowedUrls.urls.has('/users')) {
        controlEntries.push({
          id: 'users',
          title: t('Users'),
          url: '/users',
          icon: Users,
          cluster: t('Tenants & Safety'),
          matchPrefixes: ['/users'],
        })
      }
      controlEntries.push({
        id: 'sub-sites',
        title: t('Sub-site Management'),
        url: '/sub-site-management',
        icon: Building2,
        cluster: t('Tenants & Safety'),
        matchPrefixes: ['/sub-site-management'],
      })
      controlEntries.push({
        id: 'tickets-admin',
        title: t('Ticket Management'),
        url: '/console/tickets-admin',
        icon: MessagesSquare,
        cluster: t('Tenants & Safety'),
        matchPrefixes: ['/console/tickets-admin'],
      })
      if (showRisk && allowedUrls.urls.has('/content-risk')) {
        controlEntries.push({
          id: 'content-risk',
          title: t('Content risk'),
          url: '/content-risk',
          icon: ShieldCheck,
          cluster: t('Tenants & Safety'),
          matchPrefixes: ['/content-risk'],
        })
      }
      if (allowedUrls.urls.has('/subscriptions')) {
        controlEntries.push({
          id: 'subscriptions',
          title: t('Subscriptions'),
          url: '/subscriptions',
          icon: CreditCard,
          cluster: t('Commercial'),
          matchPrefixes: ['/subscriptions'],
        })
      }
      if (allowedUrls.urls.has('/redemption-codes')) {
        controlEntries.push({
          id: 'redemption-codes',
          title: t('Redemption Codes'),
          url: '/redemption-codes',
          icon: Ticket,
          cluster: t('Commercial'),
          matchPrefixes: ['/redemption-codes'],
        })
      }
      if (allowedUrls.urls.has('/reward-campaigns')) {
        controlEntries.push({
          id: 'reward-campaigns',
          title: t('Reward Center'),
          url: '/reward-campaigns',
          icon: Gift,
          cluster: t('Commercial'),
          matchPrefixes: ['/reward-campaigns'],
        })
      }
      if (isSuperAdmin) {
        controlEntries.push({
          id: 'system-info',
          title: t('System Info'),
          url: '/system-info',
          icon: ServerCog,
          cluster: t('Engine'),
          matchPrefixes: ['/system-info'],
        })
        if (allowedUrls.urls.has('/system-settings/site')) {
          controlEntries.push({
            id: 'system-settings',
            title: t('System Settings'),
            url: '/system-settings/site',
            icon: Settings,
            cluster: t('Engine'),
            matchPrefixes: ['/system-settings'],
          })
        }
      }

      if (controlEntries.length > 0) {
        result.push({
          id: 'control',
          title: t('Operations'),
          shortCode: '04',
          defaultUrl: controlEntries[0].url,
          entries: controlEntries,
        })
      }

      // Personal support/account domain for admins as compact 5th pill so /console/tickets & /profile stay 1-click reachable
      const adminAccountEntries: CarbonNavEntry[] = [
        {
          id: 'tickets',
          title: t('Support Tickets'),
          url: '/console/tickets',
          icon: LifeBuoy,
          matchPrefixes: ['/console/tickets'],
        },
      ]
      if (allowedUrls.urls.has('/profile')) {
        adminAccountEntries.push({
          id: 'profile',
          title: t('Profile'),
          url: '/profile',
          icon: User,
          matchPrefixes: ['/profile'],
        })
      }
      result.push({
        id: 'account',
        title: t('Account'),
        shortCode: '05',
        defaultUrl: '/console/tickets',
        entries: adminAccountEntries,
      })
    } else {
      const userAccountEntries: CarbonNavEntry[] = [
        {
          id: 'tickets',
          title: t('Support Tickets'),
          url: '/console/tickets',
          icon: LifeBuoy,
          matchPrefixes: ['/console/tickets'],
        },
      ]
      if (allowedUrls.urls.has('/profile')) {
        userAccountEntries.push({
          id: 'profile',
          title: t('Profile'),
          url: '/profile',
          icon: User,
          matchPrefixes: ['/profile'],
        })
      }
      result.push({
        id: 'account',
        title: t('Account'),
        shortCode: '04',
        defaultUrl: '/console/tickets',
        entries: userAccountEntries,
      })
    }

    return result
  }, [allowedUrls, pendingRewards, role, status, t, user])

  const cleanPath = pathname.replace(/\/+$/, '') || '/'
  const isSystemSettingsPath =
    cleanPath === '/system-settings' ||
    cleanPath.startsWith('/system-settings/')

  let matchedDomain: CarbonDomain | undefined
  let matchedEntry: CarbonNavEntry | null = null

  // Prefer longest prefix match across all entries (e.g. /channels/tool-compatibility over /channels)
  let bestPrefixLength = -1
  for (const domain of domains) {
    if (domain.includesChatPresets && cleanPath.startsWith('/chat/')) {
      matchedDomain = domain
    }
    for (const entry of domain.entries) {
      if (matchesEntry(cleanPath, entry)) {
        const len = Math.max(
          entry.url.length,
          ...entry.matchPrefixes.map((p) => p.length)
        )
        if (len > bestPrefixLength) {
          bestPrefixLength = len
          matchedDomain = domain
          matchedEntry = entry
        }
      }
    }
  }

  const fallbackDomain: CarbonDomain = domains[0] ?? {
    id: 'pulse',
    title: t('Workspace'),
    shortCode: '01',
    defaultUrl: '/dashboard/overview',
    entries: [],
  }

  return {
    domains,
    activeDomain: matchedDomain ?? fallbackDomain,
    activeEntry: matchedEntry,
    isSystemSettingsPath,
  }
}
