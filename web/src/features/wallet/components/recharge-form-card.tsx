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
import { Gift, ExternalLink, Loader2, WalletCards } from 'lucide-react'
import { useState, useEffect } from 'react'
import { Trans, useTranslation } from 'react-i18next'

import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Skeleton } from '@/components/ui/skeleton'
import { TitledCard } from '@/components/ui/titled-card'
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { formatNumber } from '@/lib/format'
import { cn } from '@/lib/utils'

import {
  formatCurrency,
  getDiscountLabel,
  getPaymentIcon,
  getMinTopupAmount,
  calculatePresetPricing,
} from '../lib'
import type {
  PaymentMethod,
  PresetAmount,
  TopupInfo,
  CreemProduct,
  WaffoPayMethod,
} from '../types'
import { CreemProductsSection } from './creem-products-section'

interface RechargeFormCardProps {
  topupInfo: TopupInfo | null
  presetAmounts: PresetAmount[]
  selectedPreset: number | null
  onSelectPreset: (preset: PresetAmount) => void
  topupAmount: number
  onTopupAmountChange: (amount: number) => void
  paymentAmount: number
  paymentError?: string | null
  calculating: boolean
  onPaymentMethodSelect: (method: PaymentMethod) => void
  paymentLoading: string | null
  redemptionCode: string
  onRedemptionCodeChange: (code: string) => void
  onRedeem: () => void
  redeeming: boolean
  topupLink?: string
  error?: boolean
  onRetry?: () => void
  loading?: boolean
  priceRatio?: number
  usdExchangeRate?: number
  creemProducts?: CreemProduct[]
  enableCreemTopup?: boolean
  onCreemProductSelect?: (product: CreemProduct) => void
  enableWaffoTopup?: boolean
  waffoPayMethods?: WaffoPayMethod[]
  waffoMinTopup?: number
  onWaffoMethodSelect?: (method: WaffoPayMethod, index: number) => void
  enableWaffoPancakeTopup?: boolean
}

function parseCustomAmount(value: string): number {
  const amount = Number(value)
  return /^\d+$/.test(value) && Number.isSafeInteger(amount) && amount > 0
    ? amount
    : 0
}

export function RechargeFormCard({
  topupInfo,
  presetAmounts,
  selectedPreset,
  onSelectPreset,
  topupAmount,
  onTopupAmountChange,
  paymentAmount,
  paymentError,
  calculating,
  onPaymentMethodSelect,
  paymentLoading,
  redemptionCode,
  onRedemptionCodeChange,
  onRedeem,
  redeeming,
  topupLink,
  loading,
  error,
  onRetry,
  priceRatio = 1,
  usdExchangeRate = 1,
  creemProducts,
  enableCreemTopup,
  onCreemProductSelect,
  enableWaffoTopup,
  waffoPayMethods,
  waffoMinTopup,
  onWaffoMethodSelect,
  enableWaffoPancakeTopup,
}: RechargeFormCardProps) {
  const { t } = useTranslation()
  const [localAmount, setLocalAmount] = useState(
    topupAmount > 0 ? String(topupAmount) : ''
  )
  const invalidDraft =
    localAmount !== '' && parseCustomAmount(localAmount) === 0

  useEffect(() => {
    // Preserve an incomplete draft while zero marks the quote unavailable.
    if (topupAmount > 0) setLocalAmount(String(topupAmount))
  }, [topupAmount])

  const handleAmountChange = (value: string) => {
    setLocalAmount(value)
    onTopupAmountChange(parseCustomAmount(value))
  }

  const hasConfigurableTopup =
    topupInfo?.enable_online_topup ||
    topupInfo?.enable_stripe_topup ||
    enableWaffoTopup ||
    enableWaffoPancakeTopup
  const hasAnyTopup = hasConfigurableTopup || enableCreemTopup
  const hasStandardPaymentMethods =
    Array.isArray(topupInfo?.pay_methods) && topupInfo.pay_methods.length > 0
  const hasWaffoPaymentMethods =
    Array.isArray(waffoPayMethods) && waffoPayMethods.length > 0
  const minTopup = getMinTopupAmount(topupInfo)
  const redemptionEnabled = topupInfo?.enable_redemption !== false

  if (loading) {
    return (
      <Card data-card-hover='false' className='gap-0 overflow-hidden py-0'>
        <CardHeader className='border-b p-3 !pb-3 sm:p-5 sm:!pb-5'>
          <Skeleton className='h-6 w-32' />
          <Skeleton className='mt-2 h-4 w-48' />
        </CardHeader>
        <CardContent className='space-y-4 p-3 sm:space-y-6 sm:p-5'>
          <div className='space-y-4 sm:space-y-6'>
            {/* Preset Amounts Skeleton */}
            <div className='space-y-3'>
              <Skeleton className='h-3 w-16' />
              <div className='grid grid-cols-2 gap-3 sm:grid-cols-4'>
                {Array.from({ length: 8 }, (_, index) => `preset-${index}`).map(
                  (key) => (
                    <Skeleton key={key} className='h-[72px] rounded-lg' />
                  )
                )}
              </div>
            </div>

            {/* Custom Amount Input Skeleton */}
            <div className='space-y-3'>
              <Skeleton className='h-3 w-28' />
              <Skeleton className='h-[42px] w-full' />
            </div>

            {/* Payment Methods Skeleton */}
            <div className='space-y-3'>
              <Skeleton className='h-3 w-32' />
              <div className='flex flex-wrap gap-3'>
                {['primary', 'secondary', 'tertiary'].map((key) => (
                  <Skeleton key={key} className='h-10 w-24 rounded-lg' />
                ))}
              </div>
            </div>
          </div>

          {/* Redemption Code Section Skeleton */}
          <div className='space-y-3 border-t pt-8'>
            <Skeleton className='h-3 w-24' />
            <div className='flex gap-2'>
              <Skeleton className='h-10 flex-1' />
              <Skeleton className='h-10 w-20' />
            </div>
          </div>
        </CardContent>
      </Card>
    )
  }

  if (error) {
    return (
      <TitledCard
        title={t('Add Funds')}
        icon={<WalletCards aria-hidden='true' />}
        disableHoverEffect
      >
        <div
          role='alert'
          className='flex flex-wrap items-center justify-between gap-3 text-sm'
        >
          <span>{t('Failed to load')}</span>
          {onRetry && (
            <Button variant='outline' size='sm' onClick={onRetry}>
              {t('Retry')}
            </Button>
          )}
        </div>
      </TitledCard>
    )
  }

  return (
    <TitledCard
      title={t('Add Funds')}
      description={t('Choose an amount and payment method')}
      icon={<WalletCards className='h-4 w-4' />}
      iconClassName='text-primary bg-transparent'
      headerClassName='border-b-0 !pb-1 sm:!pb-1'
      disableHoverEffect
      contentClassName='@container/funds space-y-4 sm:space-y-6'
    >
      {/* Online Topup Section */}
      {hasAnyTopup ? (
        <div className='space-y-4 sm:space-y-6'>
          {hasConfigurableTopup && (
            <div className='grid min-w-0 gap-5 @4xl/funds:grid-cols-[minmax(0,1.5fr)_minmax(0,1fr)]'>
              <div className='min-w-0 space-y-5'>
                {presetAmounts.length > 0 && (
                  <div className='space-y-2.5 sm:space-y-3'>
                    <Label className='text-sm font-medium'>{t('Amount')}</Label>
                    <div className='grid grid-cols-[repeat(auto-fit,minmax(min(100%,8rem),1fr))] gap-2'>
                      {presetAmounts.map((preset) => {
                        const discount =
                          preset.discount ||
                          topupInfo?.discount?.[preset.value] ||
                          1.0
                        const {
                          displayValue,
                          actualPrice,
                          savedAmount,
                          hasDiscount,
                        } = calculatePresetPricing(
                          preset.value,
                          priceRatio,
                          discount,
                          usdExchangeRate
                        )
                        return (
                          <Button
                            key={preset.value}
                            variant='outline'
                            aria-pressed={selectedPreset === preset.value}
                            className={cn(
                              'h-auto min-h-20 min-w-0 flex-col items-start justify-start gap-1 rounded-lg px-3 py-3 text-left whitespace-normal motion-safe:transition-colors',
                              selectedPreset === preset.value
                                ? 'border-primary bg-accent text-accent-foreground ring-primary hover:bg-accent ring-1 dark:border-primary dark:bg-accent dark:hover:bg-accent'
                                : 'border-border bg-card hover:border-primary/60 dark:bg-card'
                            )}
                            onClick={() => onSelectPreset(preset)}
                          >
                            <div className='flex w-full flex-wrap items-center justify-between gap-x-2'>
                              <div className='text-lg font-semibold wrap-anywhere tabular-nums'>
                                {formatNumber(displayValue)}
                              </div>
                              {hasDiscount && (
                                <div className='text-success text-xs font-medium'>
                                  {getDiscountLabel(discount, t)}
                                </div>
                              )}
                            </div>
                            <div className='text-muted-foreground w-full text-xs leading-5 wrap-anywhere tabular-nums'>
                              {hasDiscount && savedAmount > 0 ? (
                                <Trans
                                  t={t}
                                  i18nKey='Pay {{amount}} <saving>• Save {{saved}}</saving>'
                                  values={{
                                    amount: formatCurrency(actualPrice),
                                    saved: formatCurrency(savedAmount),
                                  }}
                                  components={{
                                    saving: <span className='text-success' />,
                                  }}
                                />
                              ) : (
                                t('Pay {{amount}}', {
                                  amount: formatCurrency(actualPrice),
                                })
                              )}
                            </div>
                          </Button>
                        )
                      })}
                    </div>
                  </div>
                )}

                <div className='space-y-2.5 sm:space-y-3'>
                  <Label htmlFor='topup-amount' className='text-sm font-medium'>
                    {t('Custom Amount')}
                  </Label>
                  <div className='grid grid-cols-1 gap-2 @min-[24rem]/funds:grid-cols-2'>
                    <Input
                      id='topup-amount'
                      type='number'
                      value={localAmount}
                      aria-invalid={invalidDraft}
                      aria-describedby={
                        invalidDraft ? 'topup-amount-error' : undefined
                      }
                      onChange={(e) => handleAmountChange(e.target.value)}
                      min={minTopup}
                      placeholder={t('Minimum {{amount}}', {
                        amount: minTopup,
                      })}
                      className='h-10 min-w-0 text-base tabular-nums'
                    />
                    <div
                      role='status'
                      aria-busy={calculating}
                      className='bg-muted/60 flex min-h-10 min-w-0 flex-wrap items-center justify-between gap-x-2 gap-y-0.5 rounded-md px-3 py-2'
                    >
                      <span className='text-muted-foreground text-xs'>
                        {t('Amount to pay:')}
                      </span>
                      {calculating ? (
                        <Skeleton className='h-5 w-16' />
                      ) : (
                        <span className='text-sm font-semibold wrap-anywhere tabular-nums'>
                          {Number.isFinite(paymentAmount) &&
                          paymentAmount > 0 &&
                          !paymentError
                            ? formatCurrency(paymentAmount)
                            : '—'}
                        </span>
                      )}
                    </div>
                  </div>
                  {invalidDraft && (
                    <p
                      id='topup-amount-error'
                      className='text-destructive text-sm'
                    >
                      {t('Enter a positive integer')}
                    </p>
                  )}
                  {paymentError && !calculating && (
                    <Alert variant='destructive'>
                      <AlertDescription>{paymentError}</AlertDescription>
                    </Alert>
                  )}
                </div>
              </div>
              <div className='min-w-0 space-y-4 @4xl/funds:border-l @4xl/funds:pl-5'>
                <div className='space-y-2.5 sm:space-y-3'>
                  <Label className='text-sm font-medium'>
                    {t('Payment Method')}
                  </Label>
                  {hasStandardPaymentMethods ? (
                    <div className='grid grid-cols-[repeat(auto-fit,minmax(min(100%,9rem),1fr))] gap-2'>
                      {topupInfo?.pay_methods?.map((method) => {
                        const minTopup = Math.max(
                          1,
                          method.min_topup || 0,
                          getMinTopupAmount(topupInfo)
                        )
                        const disabled = minTopup > topupAmount
                        const disabledReason = disabled
                          ? t('Minimum topup amount: {{amount}}', {
                              amount: minTopup,
                            })
                          : undefined
                        const disabledLabel = disabled
                          ? `${t('Minimum:')} ${minTopup}`
                          : undefined

                        const button = (
                          <Button
                            key={method.type}
                            variant='outline'
                            onClick={() => onPaymentMethodSelect(method)}
                            disabled={disabled || !!paymentLoading}
                            title={disabledReason}
                            aria-label={
                              disabledReason
                                ? `${method.name}. ${disabledReason}`
                                : method.name
                            }
                            className='bg-card hover:border-primary h-auto min-h-14 min-w-0 justify-start gap-2 rounded-lg px-3 py-2 text-left whitespace-normal'
                          >
                            {paymentLoading === method.type ? (
                              <Loader2 className='h-4 w-4 motion-safe:animate-spin' />
                            ) : (
                              getPaymentIcon(
                                method.type,
                                'h-4 w-4',
                                method.icon,
                                method.name
                              )
                            )}
                            <span className='flex min-w-0 flex-col items-start gap-0.5'>
                              <span className='max-w-full wrap-anywhere'>
                                {method.name}
                              </span>
                              {disabledLabel && (
                                <span className='text-muted-foreground max-w-full text-xs leading-4 font-normal wrap-anywhere'>
                                  {disabledLabel}
                                </span>
                              )}
                            </span>
                          </Button>
                        )

                        return disabled ? (
                          <TooltipProvider key={method.type}>
                            <Tooltip>
                              <TooltipTrigger render={button} />
                              <TooltipContent>{disabledReason}</TooltipContent>
                            </Tooltip>
                          </TooltipProvider>
                        ) : (
                          button
                        )
                      })}
                    </div>
                  ) : null}
                  {!hasStandardPaymentMethods && !hasWaffoPaymentMethods && (
                    <Alert>
                      <AlertDescription>
                        {t(
                          'No payment methods available. Please contact administrator.'
                        )}
                      </AlertDescription>
                    </Alert>
                  )}
                </div>

                {enableWaffoTopup &&
                  hasWaffoPaymentMethods &&
                  onWaffoMethodSelect && (
                    <div className='space-y-2.5 sm:space-y-3'>
                      <Label className='text-sm font-medium'>
                        {t('Waffo Payment')}
                      </Label>
                      <div className='grid grid-cols-[repeat(auto-fit,minmax(min(100%,9rem),1fr))] gap-2'>
                        {waffoPayMethods?.map((method, index) => {
                          const loadingKey = `waffo-${index}`
                          const methodKey = `${method.payMethodType ?? 'unknown'}-${method.payMethodName ?? method.name}`
                          const waffoMin = Math.max(1, waffoMinTopup || 0)
                          const belowMin = waffoMin > topupAmount
                          const disabledReason = belowMin
                            ? t('Minimum topup amount: {{amount}}', {
                                amount: waffoMin,
                              })
                            : undefined
                          const disabledLabel = belowMin
                            ? `${t('Minimum:')} ${waffoMin}`
                            : undefined

                          let methodIcon = getPaymentIcon('waffo')
                          if (paymentLoading === loadingKey) {
                            methodIcon = (
                              <Loader2 className='h-4 w-4 motion-safe:animate-spin' />
                            )
                          } else if (method.icon) {
                            methodIcon = (
                              <img
                                src={method.icon}
                                alt={method.name}
                                className='h-4 w-4 object-contain'
                              />
                            )
                          }

                          const button = (
                            <Button
                              key={methodKey}
                              variant='outline'
                              onClick={() => onWaffoMethodSelect(method, index)}
                              disabled={belowMin || !!paymentLoading}
                              title={disabledReason}
                              aria-label={
                                disabledReason
                                  ? `${method.name}. ${disabledReason}`
                                  : method.name
                              }
                              className='bg-card hover:border-primary h-auto min-h-14 min-w-0 justify-start gap-2 rounded-lg px-3 py-2 text-left whitespace-normal'
                            >
                              {methodIcon}
                              <span className='flex min-w-0 flex-col items-start gap-0.5'>
                                <span className='max-w-full wrap-anywhere'>
                                  {method.name}
                                </span>
                                {disabledLabel && (
                                  <span className='text-muted-foreground max-w-full text-xs leading-4 font-normal wrap-anywhere'>
                                    {disabledLabel}
                                  </span>
                                )}
                              </span>
                            </Button>
                          )

                          return belowMin ? (
                            <TooltipProvider key={methodKey}>
                              <Tooltip>
                                <TooltipTrigger render={button} />
                                <TooltipContent>
                                  {disabledReason}
                                </TooltipContent>
                              </Tooltip>
                            </TooltipProvider>
                          ) : (
                            button
                          )
                        })}
                      </div>
                    </div>
                  )}
              </div>
            </div>
          )}
        </div>
      ) : (
        <Alert>
          <AlertDescription>
            {t(
              'Online topup is not enabled. Please use redemption code or contact administrator.'
            )}
          </AlertDescription>
        </Alert>
      )}

      {/* Creem Products Section */}
      {enableCreemTopup &&
        Array.isArray(creemProducts) &&
        creemProducts.length > 0 &&
        onCreemProductSelect && (
          <div className='space-y-2.5 border-t pt-4 sm:space-y-3 sm:pt-6'>
            <Label className='text-sm font-medium'>{t('Creem Payment')}</Label>
            <CreemProductsSection
              products={creemProducts}
              onProductSelect={onCreemProductSelect}
            />
          </div>
        )}

      {/* Redemption Code Section */}
      {redemptionEnabled ? (
        <div className='space-y-2.5 border-t pt-4 sm:space-y-3 sm:pt-6'>
          <div className='flex items-center gap-2'>
            <Gift className='text-primary size-4' aria-hidden />
            <Label htmlFor='redemption-code' className='text-sm font-medium'>
              {t('Have a Code?')}
            </Label>
          </div>
          <div className='grid grid-cols-1 gap-2 @min-[24rem]/funds:grid-cols-[minmax(0,1fr)_auto]'>
            <Input
              id='redemption-code'
              value={redemptionCode}
              onChange={(e) => onRedemptionCodeChange(e.target.value)}
              placeholder={t('Enter your redemption code')}
              className='h-10 min-w-0'
            />
            <Button
              onClick={onRedeem}
              disabled={redeeming}
              variant='outline'
              className='h-10 px-4'
            >
              {redeeming && (
                <Loader2 className='mr-2 h-4 w-4 motion-safe:animate-spin' />
              )}
              {t('Redeem')}
            </Button>
          </div>
          {topupLink && (
            <p className='text-muted-foreground text-xs'>
              {t('Need a redemption code?')}{' '}
              <a
                href={topupLink}
                target='_blank'
                rel='noopener noreferrer'
                className='inline-flex items-center gap-1 underline-offset-4 hover:underline'
              >
                {t('Get one here')}
                <ExternalLink className='h-3 w-3' />
              </a>
            </p>
          )}
        </div>
      ) : (
        <Alert className='border-t'>
          <AlertDescription>
            {t(
              'Redemption codes are disabled until the administrator confirms compliance terms.'
            )}
          </AlertDescription>
        </Alert>
      )}
    </TitledCard>
  )
}
