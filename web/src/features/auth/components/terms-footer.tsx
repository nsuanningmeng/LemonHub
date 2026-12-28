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
import { Trans, useTranslation } from 'react-i18next'

import { cn } from '@/lib/utils'

import type { SystemStatus } from '../types'

interface TermsFooterProps {
  variant?: 'sign-in' | 'sign-up'
  className?: string
  status?: SystemStatus | null
}

export function TermsFooter({
  variant = 'sign-in',
  className,
  status,
}: TermsFooterProps) {
  const { t } = useTranslation()
  if (!status?.user_agreement_enabled && !status?.privacy_policy_enabled) {
    return null
  }

  const linkClass = 'hover:text-primary underline underline-offset-4'
  const agreement = (
    <a href='/user-agreement' className={linkClass}>
      {t('User Agreement')}
    </a>
  )
  const privacy = (
    <a href='/privacy-policy' className={linkClass}>
      {t('Privacy Policy')}
    </a>
  )
  let terms = status.user_agreement_enabled ? agreement : privacy
  if (status.user_agreement_enabled && status.privacy_policy_enabled) {
    terms = (
      <Trans
        t={t}
        i18nKey='<agreement/> and <privacy/>'
        components={{ agreement, privacy }}
      />
    )
  }

  return (
    <p
      className={cn(
        'text-muted-foreground text-center text-xs leading-relaxed',
        className
      )}
    >
      <Trans
        t={t}
        i18nKey={
          variant === 'sign-in'
            ? 'By clicking sign in, you agree to our <terms/>'
            : 'By creating an account, you agree to our <terms/>'
        }
        components={{ terms }}
      />
    </p>
  )
}
