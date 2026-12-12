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
import { ArrowUpRight, LayoutGrid } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button, buttonVariants } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { cn } from '@/lib/utils'

import type { TopNavLink } from '../types'

type TopNavProps = React.HTMLAttributes<HTMLElement> & {
  links: TopNavLink[]
}

// The full site directory stays available at every size. Wide workspaces
// also surface direct access to the API catalog and documentation.
export function TopNav({ className, links, ...props }: TopNavProps) {
  const { t } = useTranslation()
  const shortcuts = links
    .filter(
      (link) =>
        !link.disabled &&
        (link.href === '/pricing' || link.href === '/docs' || link.external)
    )
    .slice(0, 2)

  const shortcutClass = cn(
    buttonVariants({ variant: 'ghost' }),
    'text-muted-foreground hidden max-w-40 @5xl/content:inline-flex'
  )

  return (
    <nav className={cn('flex items-center gap-2', className)} {...props}>
      {shortcuts.map((link) =>
        link.external ? (
          <a
            key={link.href}
            className={shortcutClass}
            href={link.href}
            target='_blank'
            rel='noopener noreferrer'
          >
            <span className='truncate'>{t(link.title)}</span>
            <ArrowUpRight aria-hidden='true' />
          </a>
        ) : (
          <Link key={link.href} className={shortcutClass} to={link.href}>
            <span className='truncate'>{t(link.title)}</span>
          </Link>
        )
      )}
      <DropdownMenu modal={false}>
        <DropdownMenuTrigger
          render={<Button size='icon-lg' variant='ghost' />}
          aria-label={t('Open menu')}
          title={t('Open menu')}
        >
          <LayoutGrid className='size-4.5' aria-hidden='true' />
        </DropdownMenuTrigger>
        <DropdownMenuContent align='end' className='w-56'>
          {links.map((link) => (
            <DropdownMenuItem
              key={link.href}
              className='min-h-9 px-2'
              disabled={link.disabled}
              render={
                link.external ? (
                  <a
                    href={link.disabled ? undefined : link.href}
                    aria-disabled={link.disabled}
                    target='_blank'
                    rel='noopener noreferrer'
                  />
                ) : (
                  <Link to={link.href} disabled={link.disabled} />
                )
              }
            >
              <span className='min-w-0 wrap-anywhere'>{t(link.title)}</span>
              {link.external && (
                <ArrowUpRight
                  aria-hidden='true'
                  className='ms-auto opacity-65'
                />
              )}
            </DropdownMenuItem>
          ))}
        </DropdownMenuContent>
      </DropdownMenu>
    </nav>
  )
}
