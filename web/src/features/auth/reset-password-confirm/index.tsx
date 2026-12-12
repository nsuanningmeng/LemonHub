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
import { useNavigate } from '@tanstack/react-router'
import { CheckIcon, CopyIcon } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { useCountdown } from '@/hooks/use-countdown'
import { api } from '@/lib/api'
import { copyToClipboard } from '@/lib/copy-to-clipboard'

import { AuthLayout } from '../auth-layout'

export type ResetPasswordSearchParams = {
  email?: string
  token?: string
}

type ResetPasswordConfirmProps = ResetPasswordSearchParams

export function ResetPasswordConfirm({
  email,
  token,
}: ResetPasswordConfirmProps) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const [newPassword, setNewPassword] = useState('')
  const [loading, setLoading] = useState(false)
  const [copied, setCopied] = useState<boolean>()
  const {
    secondsLeft,
    isActive,
    start: startCountdown,
  } = useCountdown({ initialSeconds: 30 })

  const isValidResetLink = Boolean(email && token)

  async function handleSubmit() {
    if (!isValidResetLink || !email || !token) {
      toast.error(t('Invalid reset link, please request a new password reset'))
      return
    }

    startCountdown()
    setLoading(true)
    try {
      const res = await api.post('/api/user/reset', { email, token }, {
        skipBusinessError: true,
      } as Record<string, unknown>)

      if (res?.data?.success) {
        const password = res.data.data
        setNewPassword(password)
        setCopied(await copyToClipboard(password))
      }
    } catch {
      // Errors handled by global interceptor
    } finally {
      setLoading(false)
    }
  }

  async function handleCopy() {
    if (!newPassword) return

    setCopied(await copyToClipboard(newPassword))
  }

  let action = t('auth.resetPasswordConfirm.confirm')
  if (newPassword) {
    action = t('auth.resetPasswordConfirm.backToLogin')
  } else if (isActive) {
    action = t('auth.resetPasswordConfirm.retry', { seconds: secondsLeft })
  }

  return (
    <AuthLayout
      title={t('Reset password')}
      description={
        newPassword
          ? t('auth.resetPasswordConfirm.success')
          : t('auth.resetPasswordConfirm.description')
      }
    >
      <div className='space-y-5'>
        {!isValidResetLink && (
          <Alert variant='destructive'>
            <AlertDescription>
              {t('Invalid reset link, please request a new password reset.')}
            </AlertDescription>
          </Alert>
        )}

        <div className='space-y-2'>
          <Label htmlFor='email'>{t('Email')}</Label>
          <Input
            id='email'
            className='h-11'
            type='email'
            value={email || ''}
            disabled
            placeholder={t('Waiting for email...')}
          />
        </div>

        {newPassword && (
          <div className='space-y-2'>
            <Label htmlFor='password'>{t('New password')}</Label>
            <div className='flex gap-2'>
              <Input
                id='password'
                value={newPassword}
                readOnly
                autoComplete='off'
                className='h-11 font-mono'
              />
              <Button
                type='button'
                size='icon'
                className='size-11'
                aria-label={copied ? t('Copied') : t('Copy password')}
                variant='outline'
                onClick={handleCopy}
              >
                {copied ? (
                  <CheckIcon className='h-4 w-4' />
                ) : (
                  <CopyIcon className='h-4 w-4' />
                )}
              </Button>
            </div>
            {copied !== undefined && (
              <p role='status' className='text-muted-foreground text-sm'>
                {copied
                  ? t('Password has been copied to clipboard')
                  : t('Copy failed')}
              </p>
            )}
          </div>
        )}

        <Button
          className='h-auto min-h-11 w-full gap-2 py-2 text-base font-semibold [overflow-wrap:anywhere] whitespace-normal'
          onClick={
            newPassword
              ? () => navigate({ to: '/sign-in', replace: true })
              : handleSubmit
          }
          disabled={
            newPassword ? false : loading || isActive || !isValidResetLink
          }
        >
          {action}
        </Button>

        {!newPassword && (
          <Button
            variant='link'
            className='h-auto min-h-11 w-full whitespace-normal'
            onClick={() => navigate({ to: '/sign-in', replace: true })}
          >
            {t('Back to login')}
          </Button>
        )}
      </div>
    </AuthLayout>
  )
}
