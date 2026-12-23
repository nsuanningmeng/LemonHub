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
import type { MouseEvent } from 'react'
import { useTranslation } from 'react-i18next'

import { cn } from '@/lib/utils'

import type { TopNavLink } from '../types'

interface NavLinkItemProps {
  link: TopNavLink
  className?: string
  onNavigate?: (event: MouseEvent<HTMLAnchorElement>, link: TopNavLink) => void
}

/**
 * Renders a single navigation link (internal or external)
 * Handles routing and proper link attributes
 */
export function NavLinkItem({ link, className, onNavigate }: NavLinkItemProps) {
  const { t } = useTranslation()
  const handleClick = (event: MouseEvent<HTMLAnchorElement>) => {
    if (link.disabled) event.preventDefault()
    else onNavigate?.(event, link)
  }
  const linkClassName = cn(
    'text-muted-foreground hover:text-foreground hover:bg-muted/70 relative rounded-md transition-[color,background-color,scale] duration-180 ease-[cubic-bezier(0.22,1,0.36,1)] motion-safe:active:scale-[0.97] motion-reduce:transition-none aria-[current=page]:text-foreground aria-[current=page]:font-semibold after:bg-primary after:pointer-events-none after:absolute after:inset-x-2.5 after:bottom-0.5 after:h-0.5 after:scale-x-0 after:rounded-full after:opacity-0 after:transition-[scale,opacity] after:duration-200 after:ease-[cubic-bezier(0.22,1,0.36,1)] aria-[current=page]:after:scale-x-100 aria-[current=page]:after:opacity-100',
    link.disabled && 'pointer-events-none opacity-50',
    className
  )

  if (link.external) {
    return (
      <a
        href={link.disabled ? undefined : link.href}
        onClick={handleClick}
        target='_blank'
        rel='noopener noreferrer'
        className={linkClassName}
        aria-disabled={link.disabled}
      >
        {t(link.title)}
      </a>
    )
  }

  return (
    <Link
      to={link.href}
      className={linkClassName}
      activeOptions={{ exact: true }}
      disabled={link.disabled}
      onClick={handleClick}
    >
      {t(link.title)}
    </Link>
  )
}

interface NavLinkListProps {
  links: TopNavLink[]
  className?: string
  itemClassName?: string
  onNavigate?: NavLinkItemProps['onNavigate']
}

/**
 * Renders a list of navigation links
 * Used in both desktop and mobile navigation
 */
export function NavLinkList({
  links,
  className,
  itemClassName,
  onNavigate,
}: NavLinkListProps) {
  return (
    <>
      {links.map((link) => (
        <NavLinkItem
          key={link.href + link.title}
          onNavigate={onNavigate}
          link={link}
          className={cn(className, itemClassName)}
        />
      ))}
    </>
  )
}
