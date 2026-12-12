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
import { useContext } from 'react'

import { cn } from '@/lib/utils'

import { MainRegionContext } from './main-region-context'

type MainProps = React.HTMLAttributes<HTMLElement> & {
  fluid?: boolean
}

export function Main({ className, fluid = true, ...props }: MainProps) {
  const withinMain = useContext(MainRegionContext)
  const Container = withinMain ? 'div' : 'main'
  return (
    <MainRegionContext.Provider value>
      <Container
        id={withinMain ? undefined : 'content'}
        tabIndex={withinMain ? undefined : -1}
        className={cn(
          'flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden outline-none',
          !fluid &&
            '@7xl/content:mx-auto @7xl/content:w-full @7xl/content:max-w-7xl',
          className
        )}
        {...props}
      />
    </MainRegionContext.Provider>
  )
}
