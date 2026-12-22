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
import { ArrowLeft } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { useStatus } from '@/hooks/use-status'

import { AuthLayout } from '../auth-layout'
import { getRegistrationOptions } from '../lib/registration-options'
import { ForgotPasswordForm } from './components/forgot-password-form'

export function ForgotPassword() {
  const { t } = useTranslation()
  const { status } = useStatus()
  const passwordLoginEnabled =
    status?.password_login_enabled ??
    status?.data?.password_login_enabled ??
    true
  const canRegister =
    passwordLoginEnabled && getRegistrationOptions(status).enabled

  return (
    <AuthLayout
      title={t('Forgot password')}
      description={
        <>
          <p>
            {passwordLoginEnabled
              ? t(
                  'Use the site where you registered and enter the email bound to your account to request a password reset link.'
                )
              : t('Password login has been disabled by administrator')}
          </p>
          {canRegister && (
            <p>
              {t("Don't have an account?")}{' '}
              <Link to='/sign-up'>{t('Sign up')}</Link>
            </p>
          )}
        </>
      }
    >
      {passwordLoginEnabled && <ForgotPasswordForm />}
      <Link
        to='/sign-in'
        className='text-primary inline-flex min-h-10 items-center gap-2 self-center text-sm font-medium underline-offset-4 hover:underline'
      >
        <ArrowLeft aria-hidden='true' className='size-4' />
        {t('Back to sign in')}
      </Link>
    </AuthLayout>
  )
}
