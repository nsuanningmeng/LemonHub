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
import { useLocation } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'

import { ConfigDrawer } from '@/components/config-drawer'
import { LanguageSwitcher } from '@/components/language-switcher'
import { NotificationPopover } from '@/components/notification-popover'
import { ProfileDropdown } from '@/components/profile-dropdown'
import { Search } from '@/components/search'
import { useSidebar } from '@/components/ui/sidebar'
import { useLayout } from '@/context/layout-provider'
import { useNotifications } from '@/hooks/use-notifications'
import { useSidebarView } from '@/hooks/use-sidebar-view'
import { useTopNavLinks } from '@/hooks/use-top-nav-links'

import { defaultTopNavLinks } from '../config/top-nav.config'
import { checkIsActive } from '../lib/url-utils'
import type { TopNavLink } from '../types'
import { Header } from './header'
import { SystemBrand } from './system-brand'
import { TopNav } from './top-nav'

/**
 * General application Header component
 * Integrates navigation bar, search, configuration and profile functions
 *
 * @example
 * // Basic usage
 * <AppHeader />
 *
 * @example
 * // Custom navigation links
 * <AppHeader navLinks={customLinks} />
 *
 * @example
 * // Hide navigation bar and search box
 * <AppHeader showTopNav={false} showSearch={false} />
 *
 * @example
 * // Fully customize left and right content
 * <AppHeader
 *   leftContent={<CustomLeft />}
 *   rightContent={<CustomRight />}
 * />
 */
type AppHeaderProps = {
  /**
   * Custom navigation links, uses default global navigation or dynamically generated from backend if not provided
   */
  navLinks?: TopNavLink[]
  /**
   * Whether to show top navigation bar
   * @default true
   */
  showTopNav?: boolean
  /**
   * Left content, overrides TopNav if provided
   */
  leftContent?: React.ReactNode
  /**
   * Whether to show search box
   * @default true
   */
  showSearch?: boolean
  /**
   * Custom right content, overrides default right content if provided
   */
  rightContent?: React.ReactNode
  /**
   * Whether to show notification button
   * @default true
   */
  showNotifications?: boolean
  /**
   * Whether to show config drawer
   * @default true
   */
  showConfigDrawer?: boolean
  /**
   * Whether to show profile dropdown
   * @default true
   */
  showProfileDropdown?: boolean
}

export function AppHeader({
  navLinks = defaultTopNavLinks,
  showTopNav = true,
  leftContent,
  showSearch = true,
  rightContent,
  showNotifications = true,
  showConfigDrawer = true,
  showProfileDropdown = true,
}: AppHeaderProps) {
  const { t } = useTranslation()
  const href = useLocation({ select: (location) => location.href })
  const { navGroups } = useSidebarView()
  const activeItem = navGroups
    .flatMap((group) => group.items)
    .find((item) => checkIsActive(href, item))
  // Prioritize dynamically generated links from backend
  const dynamicLinks = useTopNavLinks()
  const links = dynamicLinks.length > 0 ? dynamicLinks : navLinks

  const { isMobile, open } = useSidebar()
  const { collapsible } = useLayout()
  const showBrand = isMobile || (!open && collapsible === 'offcanvas')
  const notifications = useNotifications()

  return (
    <Header>
      {showBrand && (
        <div className='@container/brand flex min-w-0 flex-1 items-center md:max-w-56 @max-[9rem]/brand:[&_span]:hidden'>
          <SystemBrand variant='inline' />
        </div>
      )}
      {!showBrand && !leftContent && (
        <span className='text-muted-foreground hidden max-w-36 min-w-0 truncate text-sm @3xl/content:block'>
          {activeItem?.title ?? t('Console')}
        </span>
      )}
      {leftContent && (
        <div className='flex min-w-0 items-center'>{leftContent}</div>
      )}
      {showSearch && (
        <Search className='bg-muted/60 border-transparent sm:w-40 lg:w-52 xl:w-64' />
      )}
      {rightContent ?? (
        <div className='ms-auto flex shrink-0 items-center gap-0 sm:gap-1 @3xl/content:gap-2'>
          {showTopNav && links.length > 0 && <TopNav links={links} />}
          {showNotifications && (
            <NotificationPopover
              open={notifications.popoverOpen}
              onOpenChange={notifications.setPopoverOpen}
              unreadCount={notifications.unreadCount}
              activeTab={notifications.activeTab}
              onTabChange={notifications.setActiveTab}
              notice={notifications.notice}
              announcements={notifications.announcements}
              loading={notifications.loading}
            />
          )}
          <LanguageSwitcher />
          {showConfigDrawer && <ConfigDrawer />}
          {showProfileDropdown && (
            <div className='flex items-center px-1 @xl/content:ms-1 @xl/content:border-s @xl/content:ps-4 [&>button]:size-8'>
              <ProfileDropdown />
            </div>
          )}
        </div>
      )}
    </Header>
  )
}
