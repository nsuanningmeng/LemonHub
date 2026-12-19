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
import { zodResolver } from '@hookform/resolvers/zod'
import { ArrowRight, Loader2 } from 'lucide-react'
import { useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import type { z } from 'zod'

import { CaptchaWidget } from '@/components/captcha'
import { Button } from '@/components/ui/button'
import {
  Form,
  FormControl,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { sendPasswordResetEmail } from '@/features/auth/api'
import {
  forgotPasswordFormSchema,
  PASSWORD_RESET_COUNTDOWN,
} from '@/features/auth/constants'
import { useCaptcha } from '@/features/auth/hooks/use-captcha'
import { useCountdown } from '@/hooks/use-countdown'
import { cn } from '@/lib/utils'

export function ForgotPasswordForm({
  className,
  ...props
}: React.HTMLAttributes<HTMLFormElement>) {
  const { t } = useTranslation()
  const [isLoading, setIsLoading] = useState(false)
  const [captchaWidgetKey, setCaptchaWidgetKey] = useState(0)

  const {
    isCaptchaEnabled,
    captchaProvider,
    captchaToken,
    setCaptchaToken,
    validateCaptcha,
  } = useCaptcha()
  const {
    secondsLeft,
    isActive,
    start: startCountdown,
  } = useCountdown({ initialSeconds: PASSWORD_RESET_COUNTDOWN })

  const form = useForm<z.infer<typeof forgotPasswordFormSchema>>({
    resolver: zodResolver(forgotPasswordFormSchema),
    defaultValues: { email: '' },
  })
  const captchaReady = !isCaptchaEnabled || Boolean(captchaToken)

  async function onSubmit(data: z.infer<typeof forgotPasswordFormSchema>) {
    if (!validateCaptcha()) return

    setIsLoading(true)
    try {
      const res = await sendPasswordResetEmail(data.email, captchaToken)
      // Captcha tokens are single-use: the backend consumes one per request
      // whether or not it succeeds, so always force a fresh challenge.
      setCaptchaToken('')
      setCaptchaWidgetKey((current) => current + 1)
      if (res?.success) {
        form.reset()
        startCountdown()
        toast.success(
          t(
            'If this email is registered on this site, check your inbox for a password reset link. If no email arrives, contact the administrator.'
          )
        )
      } else {
        toast.error(res?.message || t('Failed to send reset email'))
      }
    } catch {
      // Errors are handled by global interceptor; the request may still have
      // consumed the captcha token, so refresh it here as well.
      setCaptchaToken('')
      setCaptchaWidgetKey((current) => current + 1)
    } finally {
      setIsLoading(false)
    }
  }

  return (
    <Form {...form}>
      <form
        onSubmit={form.handleSubmit(onSubmit)}
        className={cn('grid grid-cols-1 gap-5', className)}
        {...props}
      >
        <FormField
          control={form.control}
          name='email'
          render={({ field }) => (
            <FormItem>
              <FormLabel>{t('Email')}</FormLabel>
              <FormControl>
                <Input
                  className='h-11'
                  type='email'
                  autoComplete='email'
                  placeholder={t('name@example.com')}
                  {...field}
                />
              </FormControl>
              <FormMessage />
            </FormItem>
          )}
        />

        {isCaptchaEnabled && (
          <div
            className={cn(
              'min-w-0',
              captchaProvider !== 'geetest' && 'overflow-x-auto'
            )}
          >
            <CaptchaWidget
              key={captchaWidgetKey}
              geetestProduct='popup'
              onVerify={setCaptchaToken}
              onExpire={() => setCaptchaToken('')}
            />
          </div>
        )}

        <Button
          type='submit'
          className='h-auto min-h-11 w-full gap-2 py-2 text-base font-semibold [overflow-wrap:anywhere] whitespace-normal'
          disabled={isLoading || isActive || !captchaReady}
        >
          {isActive
            ? t('Resend ({{seconds}}s)', { seconds: secondsLeft })
            : t('Send reset email')}
          {isLoading ? <Loader2 className='animate-spin' /> : <ArrowRight />}
        </Button>
      </form>
    </Form>
  )
}
