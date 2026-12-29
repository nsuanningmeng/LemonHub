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
import { Link, Outlet, useLocation, useNavigate } from '@tanstack/react-router'
import { Search, X } from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { SYSTEM_SETTINGS_VIEW } from '@/components/layout/config/system-settings.config'
import type { NavCollapsible, NavLink } from '@/components/layout/types'
import { Input } from '@/components/ui/input'
import { cn } from '@/lib/utils'

interface FlatSectionItem {
  groupTitle: string
  title: string
  url: string
}

export function SystemSettings() {
  const { t } = useTranslation()
  const location = useLocation()
  const navigate = useNavigate()
  const [filterText, setFilterText] = useState('')

  const groups = useMemo(() => {
    const navGroups = SYSTEM_SETTINGS_VIEW.getNavGroups(t)
    const rootItems = navGroups[0]?.items ?? []
    return rootItems
      .filter((item): item is NavCollapsible => 'items' in item)
      .map((group) => ({
        title: group.title,
        icon: group.icon,
        sections: (group.items ?? []).filter(
          (sub): sub is NavLink & { url: string } =>
            'url' in sub && typeof sub.url === 'string'
        ),
      }))
  }, [t])

  const normalizedQuery = filterText.trim().toLowerCase()

  const filteredGroups = useMemo(() => {
    if (!normalizedQuery) return groups
    return groups
      .map((group) => {
        const groupMatches = group.title.toLowerCase().includes(normalizedQuery)
        const matchingSections = groupMatches
          ? group.sections
          : group.sections.filter(
              (sec) =>
                sec.title.toLowerCase().includes(normalizedQuery) ||
                sec.url.toLowerCase().includes(normalizedQuery)
            )
        return {
          ...group,
          sections: matchingSections,
        }
      })
      .filter((group) => group.sections.length > 0)
  }, [groups, normalizedQuery])

  const flatSections = useMemo<FlatSectionItem[]>(
    () =>
      groups.flatMap((group) =>
        group.sections.map((sec) => ({
          groupTitle: group.title,
          title: sec.title,
          url: sec.url,
        }))
      ),
    [groups]
  )

  const currentPath = location.pathname.replace(/\/+$/, '')
  const activeFlatUrl =
    flatSections.find((item) => currentPath === item.url)?.url ??
    flatSections[0]?.url ??
    '/system-settings/site/general'

  return (
    <div className='flex h-full min-h-0 min-w-0 flex-1 flex-col lg:grid lg:grid-cols-[16.25rem_minmax(0,1fr)]'>
      {/* Mobile / Tablet compact section switcher */}
      <div className='bg-card/70 flex shrink-0 items-center gap-2 border-b px-3 py-2 lg:hidden'>
        <label
          htmlFor='carbon-mobile-settings-jump'
          className='carbon-kicker shrink-0'
        >
          {t('Section')}
        </label>
        <select
          id='carbon-mobile-settings-jump'
          value={activeFlatUrl}
          onChange={(event) => {
            void navigate({ to: event.target.value })
          }}
          className='border-input bg-background focus-visible:ring-ring h-8 min-w-0 flex-1 rounded-md border px-2 text-xs font-medium outline-none focus-visible:ring-2'
        >
          {groups.map((group) => (
            <optgroup key={group.title} label={group.title}>
              {group.sections.map((sec) => (
                <option key={sec.url} value={sec.url}>
                  {sec.title}
                </option>
              ))}
            </optgroup>
          ))}
        </select>
      </div>

      {/* Desktop Searchable 41-Section Engine Matrix Rail */}
      <aside
        aria-label={t('System settings index')}
        className='bg-card/45 hidden min-h-0 flex-col border-e lg:flex'
      >
        <div className='shrink-0 space-y-2 border-b p-3'>
          <div className='flex items-center justify-between'>
            <span className='carbon-kicker'>{t('Settings Directory')}</span>
            <span className='carbon-mono text-muted-foreground text-[11px]'>
              {flatSections.length}
            </span>
          </div>
          <div className='relative'>
            <Search
              aria-hidden='true'
              className='text-muted-foreground pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2'
            />
            <Input
              value={filterText}
              onChange={(event) => setFilterText(event.target.value)}
              placeholder={t('Filter settings...')}
              aria-label={t('Filter settings')}
              className='h-8 pr-7 pl-8 text-xs'
            />
            {filterText && (
              <button
                type='button'
                onClick={() => setFilterText('')}
                aria-label={t('Clear search')}
                className='text-muted-foreground hover:text-foreground absolute top-1/2 right-1.5 -translate-y-1/2 rounded p-0.5'
              >
                <X className='size-3.5' aria-hidden='true' />
              </button>
            )}
          </div>
        </div>

        <nav
          aria-label={t('Settings categories')}
          className='min-h-0 flex-1 space-y-4 overflow-y-auto overscroll-contain p-3'
        >
          {filteredGroups.length === 0 ? (
            <p className='text-muted-foreground px-2 py-4 text-center text-xs'>
              {t('No matching settings sections')}
            </p>
          ) : (
            filteredGroups.map((group) => {
              const GroupIcon = group.icon
              return (
                <div key={group.title} className='space-y-1'>
                  <div className='text-muted-foreground flex items-center gap-2 px-2 py-1 text-[11px] font-medium tracking-wider uppercase'>
                    {GroupIcon && (
                      <GroupIcon
                        className='size-3.5 shrink-0'
                        aria-hidden='true'
                      />
                    )}
                    <span className='truncate'>{group.title}</span>
                  </div>
                  <ul className='border-border/70 ms-3.5 space-y-1 border-s ps-2'>
                    {group.sections.map((sec) => {
                      const isActive = currentPath === sec.url
                      return (
                        <li key={sec.url}>
                          <Link
                            to={sec.url}
                            aria-current={isActive ? 'page' : undefined}
                            className={cn(
                              'focus-visible:ring-ring flex min-h-7 items-center rounded-md px-2 py-1 text-xs outline-none focus-visible:ring-2 motion-safe:transition-colors',
                              isActive
                                ? 'bg-primary text-primary-foreground font-semibold'
                                : 'text-foreground/85 hover:bg-muted hover:text-foreground'
                            )}
                          >
                            <span className='truncate'>{sec.title}</span>
                          </Link>
                        </li>
                      )
                    })}
                  </ul>
                </div>
              )
            })
          )}
        </nav>
      </aside>

      <div className='flex min-h-0 min-w-0 flex-1 flex-col'>
        <Outlet />
      </div>
    </div>
  )
}
