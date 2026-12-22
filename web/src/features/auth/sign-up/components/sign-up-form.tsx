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
import { useEffect, useMemo, useState, type ReactNode } from 'react'
import { useForm, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import type { z } from 'zod'

import { CaptchaWidget } from '@/components/captcha'
import { Dialog } from '@/components/dialog'
import { PasswordInput } from '@/components/password-input'
import {
  PasswordConfirmationStatus,
  PasswordStrength,
} from '@/components/password-strength'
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
import { Label } from '@/components/ui/label'
import {
  createOAuthFlow,
  register,
  wechatLoginByCode,
} from '@/features/auth/api'
import { LegalConsent } from '@/features/auth/components/legal-consent'
import { OAuthProviders } from '@/features/auth/components/oauth-providers'
import { registerFormSchema } from '@/features/auth/constants'
import { useAuthRedirect } from '@/features/auth/hooks/use-auth-redirect'
import { useCaptcha } from '@/features/auth/hooks/use-captcha'
import { useEmailVerification } from '@/features/auth/hooks/use-email-verification'
import { getRegistrationOptions } from '@/features/auth/lib/registration-options'
import {
  getAffiliateCode,
  saveAffiliateCode,
} from '@/features/auth/lib/storage'
import { useStatus } from '@/hooks/use-status'
import { isAuthBundle } from '@/lib/api'
import { getServerErrorMessageKey } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'

export function SignUpForm({
  className,
  ...props
}: React.HTMLAttributes<HTMLFormElement>) {
  const { t } = useTranslation()
  const [isLoading, setIsLoading] = useState(false)
  const [verificationCode, setVerificationCode] = useState('')
  const [agreedToLegal, setAgreedToLegal] = useState(false)
  const [wechatCode, setWeChatCode] = useState('')
  const [isWeChatDialogOpen, setIsWeChatDialogOpen] = useState(false)
  const [isWeChatSubmitting, setIsWeChatSubmitting] = useState(false)
  const [turnstileWidgetKey, setTurnstileWidgetKey] = useState(0)
  const legalConsentErrorMessage = t('Please agree to the legal terms first')

  const { status } = useStatus()
  const {
    isCaptchaEnabled,
    captchaProvider,
    captchaToken,
    setCaptchaToken,
    validateCaptcha,
  } = useCaptcha()
  const { redirectToLogin, handleLoginSuccess } = useAuthRedirect()
  // Captcha tokens are single-use: the backend verifies one per guarded
  // request, so any consumed token must force a fresh challenge.
  const resetCaptcha = () => {
    setCaptchaToken('')
    setTurnstileWidgetKey((current) => current + 1)
  }

  const {
    isSending: isSendingCode,
    secondsLeft,
    isActive,
    sendCode,
  } = useEmailVerification({
    turnstileToken: captchaToken,
    validateTurnstile: validateCaptcha,
    onTokenConsumed: resetCaptcha,
  })

  const form = useForm<z.infer<typeof registerFormSchema>>({
    resolver: zodResolver(registerFormSchema),
    defaultValues: {
      username: '',
      email: '',
      password: '',
      confirmPassword: '',
    },
  })

  const passwordValue = useWatch({ control: form.control, name: 'password' })
  const emailValue = form.watch('email')
  const emailVerificationRequired =
    status?.email_verification ?? status?.data?.email_verification ?? false
  const hasUserAgreement = Boolean(status?.user_agreement_enabled)
  const hasPrivacyPolicy = Boolean(status?.privacy_policy_enabled)
  const requiresLegalConsent = hasUserAgreement || hasPrivacyPolicy
  const {
    enabled: registrationEnabled,
    passwordEnabled,
    oauthEnabled: oauthRegisterEnabled,
  } = getRegistrationOptions(status)
  const hasWeChatLogin = Boolean(status?.wechat_login)
  const captchaReady = !isCaptchaEnabled || Boolean(captchaToken)

  const wechatQrCodeUrl = useMemo(() => {
    return (
      status?.wechat_qrcode ||
      status?.wechat_qr_code ||
      status?.wechat_qrcode_image_url ||
      status?.wechat_qr_code_image_url ||
      status?.wechat_account_qrcode_image_url ||
      status?.WeChatAccountQRCodeImageURL ||
      status?.data?.wechat_qrcode ||
      status?.data?.WeChatAccountQRCodeImageURL ||
      ''
    )
  }, [status])

  useEffect(() => {
    if (requiresLegalConsent) {
      setAgreedToLegal(false)
    } else {
      setAgreedToLegal(true)
    }
  }, [requiresLegalConsent])

  useEffect(() => {
    const aff = new URLSearchParams(window.location.search).get('aff')?.trim()
    if (aff) {
      saveAffiliateCode(aff)
    }
  }, [])

  async function onSubmit(data: z.infer<typeof registerFormSchema>) {
    if (!passwordEnabled || isLoading || isSendingCode) return
    if (requiresLegalConsent && !agreedToLegal) {
      toast.error(legalConsentErrorMessage)
      return
    }

    // Validate email verification if required
    if (emailVerificationRequired) {
      if (!data.email) {
        toast.error(t('Please enter your email'))
        return
      }
      if (!verificationCode) {
        toast.error(t('Please enter the verification code'))
        return
      }
    }

    if (!validateCaptcha()) return

    setIsLoading(true)
    try {
      const res = await register({
        username: data.username,
        password: data.password,
        email: data.email || undefined,
        verification_code: verificationCode || undefined,
        aff_code: getAffiliateCode(),
        turnstile: captchaToken,
      })

      if (res?.success) {
        toast.success(t('Account created! Please sign in'))
        redirectToLogin()
      } else {
        resetCaptcha()
        toast.error(res?.message || t('Failed to create account'))
      }
    } catch {
      // Errors are handled by global interceptor
      resetCaptcha()
    } finally {
      setIsLoading(false)
    }
  }

  async function handleSendVerificationCode() {
    // Token refresh on an actually-issued request is handled by the hook's
    // onTokenConsumed callback, covering failure paths too.
    await sendCode(emailValue || '')
  }

  const handleOpenWeChatDialog = () => {
    if (requiresLegalConsent && !agreedToLegal) {
      toast.error(legalConsentErrorMessage)
      return
    }

    setIsWeChatDialogOpen(true)
  }

  const handleWeChatDialogChange = (open: boolean) => {
    setIsWeChatDialogOpen(open)
    if (!open) {
      setWeChatCode('')
      setIsWeChatSubmitting(false)
    }
  }

  async function handleWeChatLogin() {
    if (!wechatCode.trim()) {
      toast.error(t('Please enter the verification code'))
      return
    }

    setIsWeChatSubmitting(true)
    try {
      const flowToken = await createOAuthFlow('wechat', 'login')
      const res = await wechatLoginByCode(wechatCode, flowToken)
      if (res?.success && isAuthBundle(res.data)) {
        await handleLoginSuccess(res.data)
        toast.success(t('Signed in via WeChat'))
        handleWeChatDialogChange(false)
      } else {
        if (getServerErrorMessageKey(res)) return
        toast.error(res?.message || t('Login failed'))
      }
    } catch (error: unknown) {
      if (getServerErrorMessageKey(error)) return
      toast.error(t('Login failed'))
    } finally {
      setIsWeChatSubmitting(false)
    }
  }

  let verificationCodeAction: ReactNode = t('Send code')
  if (isActive) {
    verificationCodeAction = t('Resend ({{seconds}}s)', {
      seconds: secondsLeft,
    })
  } else if (isSendingCode) {
    verificationCodeAction = <Loader2 className='h-4 w-4 animate-spin' />
  }

  if (!registrationEnabled) {
    return (
      <p
        role='status'
        className='bg-muted rounded-xl p-4 text-sm leading-relaxed'
      >
        {t('Registration is currently unavailable.')}
      </p>
    )
  }

  return (
    <Form {...form}>
      <form
        onSubmit={form.handleSubmit(onSubmit)}
        className={cn('grid grid-cols-1 gap-5', className)}
        {...props}
      >
        {passwordEnabled && (
          <>
            {/* Username Field */}
            <FormField
              control={form.control}
              name='username'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Username')}</FormLabel>
                  <FormControl>
                    <Input
                      className='h-11'
                      autoComplete='username'
                      placeholder={t('Enter your username')}
                      {...field}
                    />
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />

            {/* Password Field */}
            <FormField
              control={form.control}
              name='password'
              rules={{ deps: 'confirmPassword' }}
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Password')}</FormLabel>
                  <FormControl describedBy='sign-up-password-strength'>
                    <PasswordInput
                      autoComplete='new-password'
                      className='[&_button]:size-9 [&_input]:h-11 [&_input]:pe-11'
                      placeholder={t('Enter password (8-20 characters)')}
                      {...field}
                    />
                  </FormControl>
                  <PasswordStrength
                    id='sign-up-password-strength'
                    value={passwordValue}
                  />
                  <FormMessage />
                </FormItem>
              )}
            />

            {/* Confirm Password Field */}
            <FormField
              control={form.control}
              name='confirmPassword'
              render={({ field, fieldState }) => (
                <FormItem>
                  <FormLabel>{t('Confirm password')}</FormLabel>
                  <FormControl describedBy='sign-up-confirmation'>
                    <PasswordInput
                      autoComplete='new-password'
                      className='[&_button]:size-9 [&_input]:h-11 [&_input]:pe-11'
                      placeholder={t('Confirm password')}
                      {...field}
                    />
                  </FormControl>
                  <PasswordConfirmationStatus
                    id='sign-up-confirmation'
                    password={passwordValue}
                    confirmation={field.value}
                    hasFieldError={!!fieldState.error}
                  />
                  <FormMessage />
                </FormItem>
              )}
            />

            {/* Email Verification Section */}
            {emailVerificationRequired && (
              <>
                {/* Email Field */}
                <FormField
                  control={form.control}
                  name='email'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>
                        {t('Email (required for verification)')}
                      </FormLabel>
                      <FormControl>
                        <Input
                          placeholder={t('name@example.com')}
                          type='email'
                          autoComplete='email'
                          className='h-11'
                          {...field}
                        />
                      </FormControl>
                      <FormMessage />
                    </FormItem>
                  )}
                />

                {/* Verification Code Field */}
                <div className='flex flex-wrap items-end gap-2'>
                  <div className='grid min-w-0 flex-[1_1_10rem] gap-2'>
                    <Label htmlFor='registration-code'>
                      {t('Verification code')}
                    </Label>
                    <Input
                      id='registration-code'
                      autoComplete='one-time-code'
                      className='h-11'
                      value={verificationCode}
                      onChange={(e) => setVerificationCode(e.target.value)}
                    />
                  </div>
                  <Button
                    variant='outline'
                    type='button'
                    className='h-auto min-h-11 max-w-full grow py-2 [overflow-wrap:anywhere] whitespace-normal'
                    disabled={
                      isLoading ||
                      isSendingCode ||
                      isActive ||
                      !emailValue ||
                      !captchaReady
                    }
                    onClick={handleSendVerificationCode}
                  >
                    {verificationCodeAction}
                  </Button>
                </div>
              </>
            )}

            {/* Human verification */}
            {isCaptchaEnabled && (
              <div
                className={cn(
                  'min-w-0',
                  captchaProvider !== 'geetest' && 'overflow-x-auto'
                )}
              >
                <CaptchaWidget
                  key={turnstileWidgetKey}
                  geetestProduct='popup'
                  onVerify={setCaptchaToken}
                  onExpire={() => setCaptchaToken('')}
                />
              </div>
            )}
          </>
        )}

        <LegalConsent
          status={status}
          checked={agreedToLegal}
          onCheckedChange={setAgreedToLegal}
          className='mt-1'
        />

        {passwordEnabled && (
          <Button
            type='submit'
            className='mt-2 h-auto min-h-11 w-full gap-2 py-2 text-base font-semibold [overflow-wrap:anywhere] whitespace-normal'
            disabled={
              isLoading ||
              isSendingCode ||
              (requiresLegalConsent && !agreedToLegal) ||
              !captchaReady
            }
          >
            {t('Create account')}
            {isLoading ? (
              <Loader2 className='animate-spin' />
            ) : (
              <ArrowRight
                aria-hidden='true'
                className='motion-safe:transition-transform motion-safe:group-hover/button:translate-x-0.5'
              />
            )}
          </Button>
        )}

        {oauthRegisterEnabled && (
          <OAuthProviders
            status={status}
            disabled={isLoading || (requiresLegalConsent && !agreedToLegal)}
            onWeChatLogin={hasWeChatLogin ? handleOpenWeChatDialog : undefined}
            isWeChatLoading={isWeChatSubmitting}
            showSeparator={passwordEnabled}
          />
        )}
      </form>

      {hasWeChatLogin && (
        <Dialog
          open={isWeChatDialogOpen}
          onOpenChange={handleWeChatDialogChange}
          title={t('WeChat sign in')}
          description={t(
            'Scan the QR code to follow the official account and reply with “验证码” to receive your verification code.'
          )}
          contentClassName='max-w-sm'
          headerClassName='text-left'
          contentHeight='auto'
          bodyClassName='space-y-4'
          footer={
            <>
              <Button
                type='button'
                variant='outline'
                onClick={() => handleWeChatDialogChange(false)}
                disabled={isWeChatSubmitting}
              >
                {t('Cancel')}
              </Button>
              <Button
                type='button'
                onClick={handleWeChatLogin}
                disabled={
                  isWeChatSubmitting ||
                  !wechatCode.trim() ||
                  (requiresLegalConsent && !agreedToLegal)
                }
                className='gap-2'
              >
                {isWeChatSubmitting ? (
                  <Loader2 className='h-4 w-4 animate-spin' />
                ) : null}
                {t('Confirm')}
              </Button>
            </>
          }
        >
          {wechatQrCodeUrl ? (
            <div className='flex justify-center'>
              <img
                src={wechatQrCodeUrl}
                alt={t('WeChat login QR code')}
                className='h-40 w-40 rounded-md border object-contain'
              />
            </div>
          ) : (
            <p className='text-muted-foreground text-sm'>
              {t('QR code is not configured. Please contact support.')}
            </p>
          )}
          <div className='grid gap-2'>
            <Label htmlFor='wechat-code'>{t('Verification code')}</Label>
            <Input
              id='wechat-code'
              placeholder={t('Enter the verification code')}
              value={wechatCode}
              onChange={(event) => setWeChatCode(event.target.value)}
              autoComplete='one-time-code'
            />
          </div>
        </Dialog>
      )}
    </Form>
  )
}
