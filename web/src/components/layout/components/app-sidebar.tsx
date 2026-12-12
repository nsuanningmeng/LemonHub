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
import { Command } from 'lucide-react'
import { motion, useReducedMotion } from 'motion/react'
import { useTranslation } from 'react-i18next'

import {
  Sidebar,
  SidebarContent,
  SidebarHeader,
  SidebarFooter,
  SidebarMenu,
  SidebarMenuItem,
  SidebarMenuButton,
  SidebarRail,
} from '@/components/ui/sidebar'
import { useDirection } from '@/context/direction-provider'
import { useLayout } from '@/context/layout-provider'
import { useSearch } from '@/context/search-provider'
import { useSidebarView } from '@/hooks/use-sidebar-view'
import { MOTION_TRANSITION, MOTION_VARIANTS } from '@/lib/motion'

import { NavGroup } from './nav-group'
import { SidebarViewHeader } from './sidebar-view-header'
import { SystemBrand } from './system-brand'

/**
 * Application sidebar.
 *
 * Adopts the Vercel / Cloudflare "drill-in" pattern: the URL drives
 * which sidebar *view* is rendered. Clicking a top-level entry like
 * `System Settings` swaps the sidebar to a contextual workspace —
 * with a `← Back to Dashboard` affordance — instead of stacking the
 * sub-navigation inside the root tree.
 *
 * Architecture:
 *   - View resolution + filtering: {@link useSidebarView}
 *   - View registry: `layout/lib/sidebar-view-registry.ts`
 *   - Per-view header: {@link SidebarViewHeader}
 *
 * Adding a new nested view only requires registering a {@link SidebarView}
 * in the registry; this component requires no changes.
 */
export function AppSidebar() {
  const { t } = useTranslation()
  const search = useSearch()
  const { dir } = useDirection()
  const { collapsible, variant } = useLayout()
  const { key, view, navGroups } = useSidebarView()
  const shouldReduce = useReducedMotion()

  return (
    <Sidebar
      collapsible={collapsible}
      variant={variant}
      side={dir === 'rtl' ? 'right' : 'left'}
      dir={dir}
    >
      <SidebarHeader className='h-16 shrink-0 flex-row items-center px-4 group-data-[collapsible=icon]:justify-center group-data-[collapsible=icon]:px-0 max-md:pe-14 [&>a]:max-w-full group-data-[collapsible=icon]:[&>a>span]:hidden'>
        <SystemBrand variant='inline' />
      </SidebarHeader>
      {view && <SidebarViewHeader view={view} />}
      <SidebarContent key={key} className='pb-4'>
        <motion.nav
          aria-label={t('Workspace navigation')}
          initial={shouldReduce ? false : MOTION_VARIANTS.sidebarSlide.initial}
          animate={MOTION_VARIANTS.sidebarSlide.animate}
          transition={MOTION_TRANSITION.fast}
          className='flex flex-col gap-2'
        >
          {navGroups.map((group) => (
            <NavGroup
              key={group.id || group.title}
              {...group}
              supportsIconMode={collapsible === 'icon'}
            />
          ))}
        </motion.nav>
      </SidebarContent>
      <SidebarFooter className='p-2'>
        <SidebarMenu>
          <SidebarMenuItem>
            <SidebarMenuButton
              tooltip={t('Command palette')}
              onClick={() => search.setOpen(true)}
            >
              <Command aria-hidden='true' />
              <span>{t('Command palette')}</span>
            </SidebarMenuButton>
          </SidebarMenuItem>
        </SidebarMenu>
      </SidebarFooter>
      <SidebarRail />
    </Sidebar>
  )
}
