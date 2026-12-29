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
import { Link, useLocation } from '@tanstack/react-router'
import {
  ArrowLeft,
  ChevronDown,
  Command,
  ExternalLink,
  Loader2,
  Menu,
  MessageSquare,
  PanelTopClose,
  PanelTopOpen,
  Wallet,
  X,
} from 'lucide-react'
import { motion, useReducedMotion } from 'motion/react'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import {
  CopyFeedbackButton,
  resolveTrustedGatewayOrigin,
} from '@/components/carbon'
import { ConfigDrawer } from '@/components/config-drawer'
import { LanguageSwitcher } from '@/components/language-switcher'
import { NotificationPopover } from '@/components/notification-popover'
import { ProfileDropdown } from '@/components/profile-dropdown'
import { Search } from '@/components/search'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import {
  Sheet,
  SheetClose,
  SheetContent,
  SheetTitle,
} from '@/components/ui/sheet'
import { useSidebar } from '@/components/ui/sidebar'
import { useSearch } from '@/context/search-provider'
import { fetchActiveChatKey } from '@/features/chat/hooks/use-active-chat-key'
import { useChatPresets } from '@/features/chat/hooks/use-chat-presets'
import {
  chatLinkRequiresApiKey,
  resolveChatUrl,
  type ChatPreset,
} from '@/features/chat/lib/chat-links'
import { useNotifications } from '@/hooks/use-notifications'
import { useIsSidebarModuleVisible } from '@/hooks/use-sidebar-config'
import { useStatus } from '@/hooks/use-status'
import { useSystemConfig } from '@/hooks/use-system-config'
import { resolveSystemName } from '@/lib/constants'
import { formatQuota } from '@/lib/format'
import { ROLE } from '@/lib/roles'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import {
  useCarbonNavigation,
  type CarbonDomain,
  type CarbonNavEntry,
} from '../lib/carbon-navigation'

function SubRailChatMenu(props: { onNavigate?: () => void }) {
  const { t } = useTranslation()
  const pathname = useLocation({ select: (loc) => loc.pathname })
  const { chatPresets, serverAddress } = useChatPresets()
  const [loadingId, setLoadingId] = useState<string | null>(null)
  const loadingRef = useRef<string | null>(null)

  const visiblePresets = useMemo(
    () => chatPresets.filter((preset) => preset.type !== 'fluent'),
    [chatPresets]
  )

  const handleOpenExternal = useCallback(
    async (preset: ChatPreset) => {
      if (preset.type === 'web') return
      const needsKey = chatLinkRequiresApiKey(preset.url)
      if (needsKey && loadingRef.current) {
        toast.info(t('Preparing your chat link, please try again in a moment.'))
        return
      }
      let activeKey: string | undefined
      if (needsKey) {
        loadingRef.current = preset.id
        setLoadingId(preset.id)
        try {
          activeKey = await fetchActiveChatKey()
        } catch (err) {
          toast.error(
            err instanceof Error
              ? err.message
              : t(
                  'Unable to prepare chat link. Please ensure you have an enabled API key.'
                )
          )
          return
        } finally {
          loadingRef.current = null
          setLoadingId(null)
        }
      }
      const url = resolveChatUrl({
        template: preset.url,
        apiKey: needsKey ? activeKey : undefined,
        serverAddress,
      })
      if (!url) {
        toast.error(t('Invalid chat link. Please contact the administrator.'))
        return
      }
      window.open(url, '_blank', 'noopener')
      props.onNavigate?.()
    },
    [props, serverAddress, t]
  )

  if (visiblePresets.length === 0) {
    return null
  }

  const isChatRoute = pathname.startsWith('/chat/')

  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        render={
          <button
            type='button'
            className={cn(
              'focus-visible:ring-ring inline-flex min-h-8 shrink-0 items-center gap-1.5 rounded-md px-2.5 py-1 text-xs font-medium whitespace-nowrap outline-none focus-visible:ring-2 motion-safe:transition-colors',
              isChatRoute
                ? 'bg-primary text-primary-foreground font-semibold'
                : 'text-muted-foreground hover:bg-muted hover:text-foreground'
            )}
          />
        }
      >
        <MessageSquare aria-hidden='true' className='size-3.5 shrink-0' />
        <span>{t('Chat')}</span>
        <ChevronDown aria-hidden='true' className='size-3 opacity-70' />
      </DropdownMenuTrigger>
      <DropdownMenuContent align='start'>
        {visiblePresets.map((preset) =>
          preset.type === 'web' ? (
            <DropdownMenuItem
              key={preset.id}
              render={
                <Link
                  to='/chat/$chatId'
                  params={{ chatId: preset.id }}
                  onClick={props.onNavigate}
                />
              }
            >
              {preset.name}
            </DropdownMenuItem>
          ) : (
            <DropdownMenuItem
              key={preset.id}
              disabled={loadingId === preset.id}
              onClick={() => {
                void handleOpenExternal(preset)
              }}
            >
              <span>{preset.name}</span>
              {loadingId === preset.id ? (
                <Loader2 className='ms-auto size-3.5 animate-spin opacity-70' />
              ) : (
                <ExternalLink className='ms-auto size-3.5 opacity-70' />
              )}
            </DropdownMenuItem>
          )
        )}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

function SubRailEntryLink(props: {
  entry: CarbonNavEntry
  isActive: boolean
  shouldReduce?: boolean | null
  layoutGroup?: string
  onClick?: () => void
}) {
  const Icon = props.entry.icon
  return (
    <Link
      to={props.entry.url}
      aria-current={props.isActive ? 'page' : undefined}
      onClick={props.onClick}
      className={cn(
        'focus-visible:ring-ring relative inline-flex min-h-8 shrink-0 items-center gap-1.5 rounded-md px-2.5 py-1 text-xs font-medium whitespace-nowrap transition-[color,background-color,scale] duration-180 ease-[cubic-bezier(0.22,1,0.36,1)] outline-none focus-visible:ring-2 motion-safe:active:scale-[0.96] motion-reduce:transition-none',
        props.isActive
          ? 'text-primary-foreground font-semibold'
          : 'text-muted-foreground hover:bg-muted/80 hover:text-foreground'
      )}
    >
      {props.isActive &&
        (props.shouldReduce ? (
          <span
            aria-hidden='true'
            className='bg-primary pointer-events-none absolute inset-0 rounded-md shadow-2xs'
          />
        ) : (
          <motion.span
            aria-hidden='true'
            layoutId={props.layoutGroup ?? 'carbon-subrail-pill'}
            transition={{ type: 'spring', stiffness: 460, damping: 34 }}
            className='bg-primary pointer-events-none absolute inset-0 rounded-md shadow-2xs'
          />
        ))}
      <Icon aria-hidden='true' className='relative z-10 size-3.5 shrink-0' />
      <span className='relative z-10'>{props.entry.title}</span>
      {props.entry.badge && (
        <span
          className={cn(
            'carbon-mono relative z-10 inline-flex min-w-4 items-center justify-center rounded-sm px-1 text-[10px] leading-4 font-semibold',
            props.isActive
              ? 'bg-[var(--carbon-signal)] text-[var(--carbon-signal-ink)]'
              : 'bg-primary/15 text-primary'
          )}
        >
          {props.entry.badge}
        </span>
      )}
    </Link>
  )
}

export function CarbonCommandDeck() {
  const { t } = useTranslation()
  const shouldReduce = useReducedMotion()
  const pathname = useLocation({ select: (loc) => loc.pathname })
  const {
    isMobile,
    open: subRailOpen,
    openMobile: mobileMenuOpen,
    setOpenMobile: setMobileMenuOpen,
    toggleSidebar,
  } = useSidebar()
  const search = useSearch()
  const notifications = useNotifications()
  const { status } = useStatus()
  const { logo } = useSystemConfig()
  const user = useAuthStore((state) => state.auth.user)
  const showWallet = useIsSidebarModuleVisible('/wallet')

  const { domains, activeDomain, activeEntry, isSystemSettingsPath } =
    useCarbonNavigation(pathname)

  const siteName = resolveSystemName(
    typeof status?.system_name === 'string' ? status.system_name : undefined
  )
  const isSubSite = Number(status?.site_id ?? 0) > 0
  const serverAddress =
    typeof status?.server_address === 'string'
      ? status.server_address
      : undefined
  const gatewayEndpoint = `${resolveTrustedGatewayOrigin(serverAddress)}/v1`

  const groupedControlClusters = useMemo(() => {
    if (activeDomain.id !== 'control') return null
    const map = new Map<string, CarbonNavEntry[]>()
    for (const entry of activeDomain.entries) {
      const key = entry.cluster || t('Operations')
      const list = map.get(key)
      if (list) {
        list.push(entry)
      } else {
        map.set(key, [entry])
      }
    }
    return [...map.entries()]
  }, [activeDomain, t])

  const domainNavRef = useRef<HTMLElement | null>(null)
  const subRailNavRef = useRef<HTMLElement | null>(null)

  useEffect(() => {
    const containers = [domainNavRef.current, subRailNavRef.current]
    for (const nav of containers) {
      const active = nav?.querySelector<HTMLElement>('[aria-current="page"]')
      if (active && typeof active.scrollIntoView === 'function') {
        active.scrollIntoView({ inline: 'nearest', block: 'nearest' })
      }
    }
  }, [pathname, activeDomain.id, activeEntry?.id, isMobile])

  const roleBadgeText = useMemo(() => {
    if (isSubSite && user?.role === ROLE.SITE_ADMIN) {
      return t('Reseller')
    }
    return null
  }, [isSubSite, t, user?.role])

  return (
    <>
      <header data-slot='carbon-command-deck' className='shrink-0 select-none'>
        {/* Tier 1 — Dark Carbon Masthead */}
        <div className='carbon-deck-surface flex min-h-13 w-full min-w-0 items-center gap-1.5 border-b px-2.5 sm:gap-2.5 sm:px-4 lg:gap-3 lg:px-6'>
          {/* Mobile Console Drawer Trigger (<768px) */}
          {isMobile && (
            <Button
              type='button'
              variant='ghost'
              size='icon'
              aria-label={t('Toggle navigation menu')}
              aria-expanded={mobileMenuOpen}
              onClick={toggleSidebar}
              className='size-8 shrink-0 text-[var(--carbon-deck-foreground)] hover:bg-white/10 hover:text-white'
            >
              <Menu aria-hidden='true' className='size-4' />
            </Button>
          )}

          {/* Brand Identity + Sub-site Reseller Capsule */}
          <div className='flex min-w-0 shrink-0 items-center gap-2'>
            <Link
              to='/'
              aria-label={t('Go to home')}
              className='focus-visible:ring-ring inline-flex min-w-0 items-center gap-2 rounded-md px-1 py-1 text-sm font-bold tracking-tight text-[var(--carbon-deck-foreground)] transition-[background-color,scale] duration-180 outline-none hover:bg-white/8 focus-visible:ring-2 motion-safe:active:scale-[0.98]'
            >
              <span className='flex size-7 shrink-0 items-center justify-center overflow-hidden rounded-md bg-white/10 p-0.5 ring-1 ring-white/15'>
                <img
                  src={logo}
                  alt={t('Logo')}
                  className='size-full object-contain'
                />
              </span>
              <span
                className='max-w-32 min-w-0 truncate sm:max-w-44'
                title={siteName}
              >
                {siteName}
              </span>
            </Link>

            {roleBadgeText && (
              <span className='hidden shrink-0 items-center rounded border border-white/15 bg-white/8 px-1.5 py-0.5 text-[10px] font-semibold text-[var(--carbon-signal)] lg:inline-flex'>
                {roleBadgeText}
              </span>
            )}
          </div>

          {/* Primary Domain Switcher (Desktop >=768px) */}
          {!isMobile && (
            <nav
              ref={domainNavRef}
              aria-label={t('Domain navigation')}
              className='no-scrollbar ms-1 flex min-w-0 items-center gap-0.5 overflow-x-auto py-1 lg:ms-3 lg:gap-1'
            >
              {domains.map((domain: CarbonDomain) => {
                const isDomainActive = domain.id === activeDomain.id
                return (
                  <Link
                    key={domain.id}
                    to={domain.defaultUrl}
                    aria-current={isDomainActive ? 'page' : undefined}
                    className={cn(
                      'focus-visible:ring-ring group relative inline-flex h-8 shrink-0 items-center gap-1.5 rounded-md px-2 text-xs font-medium whitespace-nowrap transition-[color,background-color,scale] duration-180 ease-[cubic-bezier(0.22,1,0.36,1)] outline-none focus-visible:ring-2 motion-safe:active:scale-[0.96] motion-reduce:transition-none lg:px-3',
                      isDomainActive
                        ? 'font-semibold text-white'
                        : 'text-[var(--carbon-deck-muted)] hover:bg-white/8 hover:text-white'
                    )}
                  >
                    {isDomainActive &&
                      (shouldReduce ? (
                        <span
                          aria-hidden='true'
                          className='pointer-events-none absolute inset-0 rounded-md bg-white/12 ring-1 ring-white/18'
                        />
                      ) : (
                        <motion.span
                          aria-hidden='true'
                          layoutId='carbon-domain-pill'
                          transition={{
                            type: 'spring',
                            stiffness: 460,
                            damping: 34,
                          }}
                          className='pointer-events-none absolute inset-0 rounded-md bg-white/12 ring-1 ring-white/18'
                        />
                      ))}
                    <span className='relative z-10'>{domain.title}</span>
                    {isDomainActive &&
                      (shouldReduce ? (
                        <span
                          aria-hidden='true'
                          className='pointer-events-none absolute inset-x-2.5 -bottom-[9px] h-[2px] rounded-full bg-[var(--carbon-signal)]'
                        />
                      ) : (
                        <motion.span
                          aria-hidden='true'
                          layoutId='carbon-domain-bar'
                          transition={{
                            type: 'spring',
                            stiffness: 460,
                            damping: 34,
                          }}
                          className='pointer-events-none absolute inset-x-2.5 -bottom-[9px] h-[2px] rounded-full bg-[var(--carbon-signal)]'
                        />
                      ))}
                  </Link>
                )
              })}
            </nav>
          )}

          {/* Right Utility Cluster */}
          <div className='ms-auto flex shrink-0 items-center gap-1 sm:gap-1.5'>
            {/* Live Trusted Endpoint Copy Capsule (Wide screens) */}
            <div className='hidden items-center gap-1 rounded-md border border-white/12 bg-black/25 py-0.5 ps-2.5 pe-1 2xl:flex'>
              <span
                aria-hidden='true'
                className='size-1.5 shrink-0 rounded-full bg-[#42be65]'
              />
              <span className='carbon-mono max-w-52 truncate text-[11px] text-[var(--carbon-deck-muted)]'>
                {gatewayEndpoint}
              </span>
              <CopyFeedbackButton
                value={gatewayEndpoint}
                variant='deck'
                size='xs'
                label={t('Click to copy')}
                ariaLabel={t('Copy API Base URL')}
                className='h-6 border-0 bg-white/10 px-1.5 text-[10px]'
              />
            </div>

            {/* Live Balance Readout Pill */}
            {showWallet && typeof user?.quota === 'number' && (
              <Link
                to='/wallet'
                title={t('Wallet')}
                className='focus-visible:ring-ring hidden h-8 shrink-0 items-center gap-1.5 rounded-md border border-white/14 bg-white/8 px-2.5 text-xs text-white transition-[background-color,border-color,scale] duration-180 outline-none hover:border-white/25 hover:bg-white/14 focus-visible:ring-2 motion-safe:active:scale-[0.97] lg:inline-flex'
              >
                <Wallet
                  aria-hidden='true'
                  className='size-3.5 text-[var(--carbon-signal)]'
                />
                <span className='carbon-mono font-semibold'>
                  {formatQuota(user.quota)}
                </span>
              </Link>
            )}

            {/* Quick Command Search (⌘K) */}
            <Search
              expandAt='lg'
              className='border-white/14 bg-white/8 text-[var(--carbon-deck-foreground)] hover:bg-white/14 hover:text-white lg:w-44 xl:w-52 [&_kbd]:border-white/15 [&_kbd]:bg-black/30 [&_kbd]:text-[var(--carbon-deck-muted)]'
            />

            {/* Desktop Sub-Rail Collapse Toggle */}
            {!isMobile && (
              <Button
                type='button'
                variant='ghost'
                size='icon'
                aria-label={t('Toggle navigation menu')}
                aria-expanded={subRailOpen}
                onClick={toggleSidebar}
                className='size-8 text-[var(--carbon-deck-muted)] hover:bg-white/10 hover:text-white'
              >
                {subRailOpen ? (
                  <PanelTopClose aria-hidden='true' className='size-4' />
                ) : (
                  <PanelTopOpen aria-hidden='true' className='size-4' />
                )}
              </Button>
            )}

            {/* Utility Controls (localized inverse foreground for dark masthead) */}
            <div className='flex items-center gap-0.5 text-[var(--carbon-deck-foreground)] [&_button]:text-[var(--carbon-deck-foreground)] [&_button:hover]:bg-white/12 [&_button:hover]:text-white'>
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
              <LanguageSwitcher />
              <ConfigDrawer />
            </div>

            <div className='ms-0.5 flex items-center border-s border-white/12 ps-1.5 sm:ps-2 [&>button]:size-8'>
              <ProfileDropdown />
            </div>
          </div>
        </div>

        {/* Tier 2 — Contextual Workspace Sub-Rail */}
        {!isMobile ? (
          <div
            data-slot='sidebar'
            data-state={subRailOpen ? 'expanded' : 'collapsed'}
            inert={!subRailOpen ? true : undefined}
            className={cn(
              'carbon-subrail-surface grid w-full min-w-0 transition-[grid-template-rows,opacity,border-color] duration-220 ease-[cubic-bezier(0.22,1,0.36,1)] motion-reduce:transition-none',
              subRailOpen
                ? 'grid-rows-[1fr] border-b opacity-100'
                : 'grid-rows-[0fr] border-b-0 opacity-0'
            )}
          >
            <div className='min-h-0 min-w-0 overflow-hidden px-4 lg:px-6'>
              <nav
                ref={subRailNavRef}
                aria-label={t('Workspace navigation')}
                className='no-scrollbar flex min-h-10 min-w-0 items-center gap-1 overflow-x-auto py-1 lg:gap-1.5'
              >
                {isSystemSettingsPath && (
                  <>
                    <Link
                      to='/dashboard/$section'
                      params={{ section: 'overview' }}
                      className='text-muted-foreground hover:text-foreground focus-visible:ring-ring bg-background/70 inline-flex min-h-7 shrink-0 items-center gap-1 rounded-md border px-2.5 py-1 text-xs font-medium transition-[color,border-color,scale] duration-150 outline-none focus-visible:ring-2 motion-safe:active:scale-[0.97]'
                    >
                      <ArrowLeft aria-hidden='true' className='size-3.5' />
                      <span>{t('Back to Dashboard')}</span>
                    </Link>
                    <span
                      aria-hidden='true'
                      className='bg-border mx-1 h-4 w-px shrink-0'
                    />
                  </>
                )}

                {groupedControlClusters
                  ? groupedControlClusters.map(
                      ([clusterName, entries], idx) => (
                        <div
                          key={clusterName}
                          className='flex shrink-0 items-center gap-1'
                        >
                          {idx > 0 && (
                            <span
                              aria-hidden='true'
                              className='bg-border mx-1 h-4 w-px shrink-0'
                            />
                          )}
                          <span className='carbon-kicker hidden pe-1 2xl:inline'>
                            {clusterName}
                          </span>
                          {entries.map((entry) => (
                            <SubRailEntryLink
                              key={entry.id}
                              entry={entry}
                              isActive={activeEntry?.id === entry.id}
                              shouldReduce={shouldReduce}
                              layoutGroup='carbon-subrail-desktop'
                            />
                          ))}
                        </div>
                      )
                    )
                  : activeDomain.entries.map((entry) => (
                      <SubRailEntryLink
                        key={entry.id}
                        entry={entry}
                        isActive={activeEntry?.id === entry.id}
                        shouldReduce={shouldReduce}
                        layoutGroup='carbon-subrail-desktop'
                      />
                    ))}

                {activeDomain.includesChatPresets && <SubRailChatMenu />}
              </nav>
            </div>
          </div>
        ) : (
          /* Mobile quick horizontal pill strip for current domain */
          <div
            ref={(node) => {
              subRailNavRef.current = node
            }}
            className='carbon-subrail-surface no-scrollbar flex w-full min-w-0 items-center gap-1 overflow-x-auto border-b px-2.5 py-1 [@media(max-height:30rem)]:hidden'
          >
            {activeDomain.entries.map((entry) => (
              <SubRailEntryLink
                key={entry.id}
                entry={entry}
                isActive={activeEntry?.id === entry.id}
                shouldReduce={shouldReduce}
                layoutGroup='carbon-subrail-mobile'
              />
            ))}
            {activeDomain.includesChatPresets && <SubRailChatMenu />}
          </div>
        )}
      </header>

      {/* Mobile Full Console Navigation Sheet (<768px) */}
      {isMobile && (
        <Sheet open={mobileMenuOpen} onOpenChange={setMobileMenuOpen}>
          <SheetContent
            side='left'
            showCloseButton={false}
            aria-label={t('Console')}
            className='flex w-[min(88vw,21rem)] max-w-full flex-col gap-0 overflow-hidden p-0'
          >
            <div className='carbon-deck-surface flex min-h-14 shrink-0 items-center justify-between gap-3 border-b px-4'>
              <div className='flex min-w-0 items-center gap-2'>
                <span className='flex size-7 shrink-0 items-center justify-center overflow-hidden rounded-md bg-white/10 p-0.5'>
                  <img
                    src={logo}
                    alt={t('Logo')}
                    className='size-full object-contain'
                  />
                </span>
                <SheetTitle className='truncate text-base font-bold text-white'>
                  {t('Console')}
                </SheetTitle>
              </div>
              <SheetClose
                render={
                  <Button
                    type='button'
                    variant='ghost'
                    size='icon'
                    aria-label={t('Close menu')}
                    className='size-8 text-white/80 hover:bg-white/10 hover:text-white'
                  />
                }
              >
                <X aria-hidden='true' className='size-4' />
              </SheetClose>
            </div>

            <div className='min-h-0 flex-1 overflow-y-auto p-3'>
              <nav
                aria-label={t('Workspace navigation')}
                className='flex flex-col gap-4'
              >
                {domains.map((domain) => (
                  <div key={domain.id} className='flex flex-col gap-1'>
                    <p className='carbon-kicker px-2 py-1'>{domain.title}</p>
                    <div className='border-border/70 ms-2 flex flex-col gap-1 border-s ps-2'>
                      {domain.entries.map((entry) => {
                        const Icon = entry.icon
                        const isEntryActive = activeEntry?.id === entry.id
                        return (
                          <Link
                            key={entry.id}
                            to={entry.url}
                            aria-current={isEntryActive ? 'page' : undefined}
                            onClick={() => setMobileMenuOpen(false)}
                            className={cn(
                              'focus-visible:ring-ring flex min-h-10 items-center gap-2 rounded-md px-3 py-2 text-sm font-medium outline-none focus-visible:ring-2',
                              isEntryActive
                                ? 'bg-primary text-primary-foreground font-semibold'
                                : 'text-foreground hover:bg-muted'
                            )}
                          >
                            <Icon
                              aria-hidden='true'
                              className='size-4 shrink-0'
                            />
                            <span className='min-w-0 flex-1 truncate'>
                              {entry.title}
                            </span>
                            {entry.badge && (
                              <span className='carbon-mono rounded-sm bg-[var(--carbon-signal)] px-1.5 py-0.5 text-[11px] font-semibold text-[var(--carbon-signal-ink)]'>
                                {entry.badge}
                              </span>
                            )}
                          </Link>
                        )
                      })}
                      {domain.includesChatPresets && (
                        <div className='pt-1'>
                          <SubRailChatMenu
                            onNavigate={() => setMobileMenuOpen(false)}
                          />
                        </div>
                      )}
                    </div>
                  </div>
                ))}
              </nav>
            </div>

            <div className='bg-muted/40 flex shrink-0 items-center justify-between gap-2 border-t px-3 py-2.5'>
              <Button
                type='button'
                variant='outline'
                size='sm'
                onClick={() => {
                  setMobileMenuOpen(false)
                  search.setOpen(true)
                }}
                className='w-full justify-start gap-2 text-xs'
              >
                <Command aria-hidden='true' className='size-3.5' />
                <span>{t('Command palette')}</span>
              </Button>
            </div>
          </SheetContent>
        </Sheet>
      )}
    </>
  )
}
