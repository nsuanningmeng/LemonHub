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
import { Link2 } from 'lucide-react'

import { IconGithub, IconGitlab } from '@/assets/brand-icons'
import { ReactIconByName } from '@/components/react-icon-by-name'

const presetIcons = new Map([
  ['gitea', 'SiGitea'],
  ['nextcloud', 'SiNextcloud'],
  ['keycloak', 'SiKeycloak'],
  ['authentik', 'SiAuthentik'],
  ['openid', 'SiOpenid'],
])

export function CustomOAuthIcon(props: { icon?: string | null }) {
  const name = typeof props.icon === 'string' ? props.icon.trim() : ''
  const identifier = name.toLowerCase()
  if (identifier === 'github') {
    return <IconGithub aria-hidden className='size-4' />
  }
  if (identifier === 'gitlab') {
    return <IconGitlab aria-hidden className='size-4' />
  }

  // Resolve only bundled icons. Keep a fallback while a pack loads or for
  // unsupported legacy values without requesting URLs from the login page.
  return (
    <span
      aria-hidden
      className='inline-flex size-4 shrink-0 [&>svg+svg]:hidden'
    >
      <ReactIconByName
        name={presetIcons.get(identifier) ?? name}
        className='size-4'
      />
      <Link2 aria-hidden className='size-4' />
    </span>
  )
}
