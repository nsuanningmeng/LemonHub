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
  CreditCard,
  FileText,
  FlaskConical,
  Gift,
  Key,
  LayoutDashboard,
  LifeBuoy,
  ListTodo,
  MessageSquare,
  MessagesSquare,
  Radio,
  ServerCog,
  Settings,
  ShieldCheck,
  Store,
  Ticket,
  TrendingUp,
  User,
  Users,
  Wallet,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'

import type { SidebarData } from '@/components/layout/types'
import { useRewardSummary } from '@/features/rewards/hooks/use-rewards'
import { canViewContentRisk } from '@/lib/admin-permissions'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

/**
 * Root navigation groups for the application sidebar.
 *
 * These are shown when the URL does not match any nested sidebar view
 * registered in `layout/lib/sidebar-view-registry.ts`.
 */
export function useSidebarData(): SidebarData {
  const { t } = useTranslation()
  const showContentRisk = useAuthStore((state) =>
    canViewContentRisk(state.auth.user)
  )
  const riskEntry = showContentRisk
    ? [
        {
          title: t('Content risk'),
          url: '/content-risk',
          icon: ShieldCheck,
          requiredRole: ROLE.SITE_ADMIN,
        },
      ]
    : []
  const rewards = useRewardSummary()
  const pendingRewards = rewards.data?.pending_count ?? 0

  return {
    navGroups: [
      {
        id: 'general',
        title: t('Workspace'),
        items: [
          {
            title: t('Overview'),
            url: '/dashboard/overview',
            icon: Activity,
          },
          {
            title: t('Usage analytics'),
            url: '/dashboard/models',
            icon: LayoutDashboard,
          },
          {
            title: t('API Keys'),
            url: '/keys',
            icon: Key,
          },
          {
            title: t('Usage Logs'),
            url: '/usage-logs/common',
            icon: FileText,
          },
          {
            title: t('Task Logs'),
            url: '/usage-logs/task',
            activeUrls: ['/usage-logs/drawing'],
            configUrls: ['/usage-logs/drawing', '/usage-logs/task'],
            icon: ListTodo,
          },
          {
            title: t('Support Tickets'),
            url: '/console/tickets',
            icon: LifeBuoy,
          },
        ],
      },
      {
        id: 'chat',
        title: t('Build'),
        items: [
          {
            title: t('Playground'),
            url: '/playground',
            icon: FlaskConical,
          },
          {
            title: t('Chat'),
            icon: MessageSquare,
            type: 'chat-presets',
          },
        ],
      },
      {
        id: 'personal',
        title: t('Account'),
        items: [
          {
            title: t('Wallet'),
            url: '/wallet',
            icon: Wallet,
          },
          {
            title: t('My Rewards'),
            url: '/rewards',
            icon: Gift,
            badge: pendingRewards > 0 ? String(pendingRewards) : undefined,
          },
          {
            title: t('Referral Dashboard'),
            url: '/referral',
            icon: TrendingUp,
          },
          {
            title: t('Profile'),
            url: '/profile',
            icon: User,
          },
        ],
      },
      {
        id: 'site_admin',
        title: t('Agent Console'),
        items: [
          {
            title: t('Agent Console'),
            url: '/site-admin',
            icon: Store,
          },
          ...riskEntry,
        ],
      },
      {
        id: 'admin',
        title: t('Operations'),
        items: [
          {
            title: t('Channels'),
            url: '/channels',
            icon: Radio,
          },
          {
            title: t('Models'),
            url: '/models/metadata',
            icon: Box,
          },
          {
            title: t('Users'),
            url: '/users',
            icon: Users,
          },
          ...riskEntry,
          {
            title: t('Redemption Codes'),
            url: '/redemption-codes',
            icon: Ticket,
          },
          {
            title: t('Reward Center'),
            url: '/reward-campaigns',
            icon: Gift,
            requiredRole: ROLE.ADMIN,
          },
          {
            title: t('Sub-site Management'),
            url: '/sub-site-management',
            icon: Building2,
          },
          {
            title: t('Ticket Management'),
            url: '/console/tickets-admin',
            icon: MessagesSquare,
            requiredRole: ROLE.ADMIN,
          },
          {
            title: t('Subscriptions'),
            url: '/subscriptions',
            icon: CreditCard,
          },
          {
            title: t('System Info'),
            url: '/system-info',
            icon: ServerCog,
            requiredRole: ROLE.SUPER_ADMIN,
          },
          {
            title: t('System Settings'),
            url: '/system-settings/site',
            activeUrls: ['/system-settings'],
            icon: Settings,
            requiredRole: ROLE.SUPER_ADMIN,
          },
        ],
      },
    ],
  }
}
