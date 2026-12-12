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
import { SidebarTrigger } from '@/components/ui/sidebar'
import { cn } from '@/lib/utils'

type HeaderProps = React.HTMLAttributes<HTMLElement>

export function Header({ className, children, ...props }: HeaderProps) {
  return (
    <header
      className={cn(
        'bg-card relative z-40 h-14 w-full min-w-0 shrink-0 border-b @xl/content:h-16 [@media(max-height:30rem)]:max-h-[3rem]',
        className
      )}
      {...props}
    >
      <div className='flex h-full min-w-0 items-center gap-1 px-2 max-[360px]:gap-0 max-[360px]:px-1 @xl/content:gap-3 @xl/content:px-5 @3xl/content:px-7'>
        <SidebarTrigger
          variant='ghost'
          className='size-9 shrink-0 aria-expanded:bg-transparent'
        />
        {children}
      </div>
    </header>
  )
}
