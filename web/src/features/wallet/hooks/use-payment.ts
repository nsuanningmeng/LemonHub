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
import i18next from 'i18next'
import { useState, useCallback, useEffect, useRef } from 'react'
import { toast } from 'sonner'

import {
  calculateAmount,
  calculateStripeAmount,
  calculateWaffoAmount,
  calculateWaffoPancakeAmount,
  requestPayment,
  requestStripePayment,
  isApiSuccess,
} from '../api'
import {
  isStripePayment,
  isWaffoPayment,
  isWaffoPancakePayment,
  submitPaymentForm,
  getPaymentErrorMessage,
  getSafePaymentRedirectUrl,
} from '../lib'
import type { AmountRequest, AmountResponse } from '../types'

// ============================================================================
// Payment Hook
// ============================================================================

type AmountCalculator = (request: AmountRequest) => Promise<AmountResponse>

export interface PaymentAmountCalculators {
  regular: AmountCalculator
  stripe: AmountCalculator
  waffo: AmountCalculator
  waffoPancake: AmountCalculator
}

const defaultPaymentAmountCalculators: PaymentAmountCalculators = {
  regular: calculateAmount,
  stripe: calculateStripeAmount,
  waffo: calculateWaffoAmount,
  waffoPancake: calculateWaffoPancakeAmount,
}

export async function requestPaymentAmount(
  topupAmount: number,
  paymentType: string,
  calculators: PaymentAmountCalculators = defaultPaymentAmountCalculators
): Promise<number> {
  let calculator = calculators.regular
  if (isStripePayment(paymentType)) {
    calculator = calculators.stripe
  } else if (isWaffoPayment(paymentType)) {
    calculator = calculators.waffo
  } else if (isWaffoPancakePayment(paymentType)) {
    calculator = calculators.waffoPancake
  }

  const response = await calculator({ amount: topupAmount })
  if (!isApiSuccess(response)) {
    throw new Error(getPaymentErrorMessage(response))
  }

  const amount = Number(response.data)
  if (
    typeof response.data !== 'string' ||
    !Number.isFinite(amount) ||
    amount <= 0
  ) {
    throw new Error(i18next.t('Payment request failed'))
  }
  return amount
}

export function usePayment() {
  const [amount, setAmount] = useState<number>(0)
  const [error, setError] = useState<string | null>(null)
  const [calculating, setCalculating] = useState(false)
  const [processing, setProcessing] = useState(false)
  const quoteRequestId = useRef(0)
  const pendingQuote = useRef<number | undefined>(undefined)

  const clearQuoteTimer = useCallback(() => {
    window.clearTimeout(pendingQuote.current)
  }, [])

  useEffect(() => clearQuoteTimer, [clearQuoteTimer])

  const resetQuote = useCallback(() => {
    clearQuoteTimer()
    setAmount(0)
    setError(null)
    return ++quoteRequestId.current
  }, [clearQuoteTimer])

  // Calculate payment amount
  const calculatePaymentAmount = useCallback(
    async (topupAmount: number, paymentType: string) => {
      const requestId = resetQuote()
      // Invalid edits must also supersede a payment method's pending quote.
      if (topupAmount <= 0) {
        setCalculating(false)
        return null
      }
      setCalculating(true)
      try {
        const calculatedAmount = await requestPaymentAmount(
          topupAmount,
          paymentType
        )
        if (requestId !== quoteRequestId.current) return null
        setAmount(calculatedAmount)
        return calculatedAmount
      } catch (error) {
        if (requestId !== quoteRequestId.current) return null
        setAmount(0)
        setError(
          error instanceof Error
            ? error.message
            : i18next.t('Payment request failed')
        )
        return null
      } finally {
        if (requestId === quoteRequestId.current) setCalculating(false)
      }
    },
    [resetQuote]
  )

  // Clear the previous price as soon as the draft changes. Explicit preset
  // selection and checkout still request a fresh price immediately.
  const schedulePaymentAmount = useCallback(
    (topupAmount: number, paymentType: string) => {
      resetQuote()
      setCalculating(topupAmount > 0)
      if (topupAmount <= 0) return
      pendingQuote.current = window.setTimeout(() => {
        void calculatePaymentAmount(topupAmount, paymentType)
      }, 300)
    },
    [calculatePaymentAmount, resetQuote]
  )

  // Process payment
  const processPayment = useCallback(
    async (topupAmount: number, paymentType: string) => {
      try {
        setProcessing(true)

        const isStripe = isStripePayment(paymentType)
        const amount = Math.floor(topupAmount)

        const response = isStripe
          ? await requestStripePayment({
              amount,
              payment_method: 'stripe',
            })
          : await requestPayment({
              amount,
              payment_method: paymentType,
            })

        if (!isApiSuccess(response)) {
          toast.error(getPaymentErrorMessage(response))
          return false
        }

        // Handle Stripe payment
        if (isStripe) {
          const paymentUrl = getSafePaymentRedirectUrl(response.data?.pay_link)
          if (!paymentUrl) {
            toast.error(i18next.t('Payment request failed'))
            return false
          }
          window.location.assign(paymentUrl)
          toast.success(i18next.t('Redirecting to payment page...'))
          return true
        }

        // Handle non-Stripe payment
        if (!isStripe && response.data) {
          const url = (response as unknown as { url?: string }).url
          if (url) {
            submitPaymentForm(url, response.data)
            toast.success(i18next.t('Redirecting to payment page...'))
            return true
          }
        }

        toast.error(i18next.t('Payment request failed'))
        return false
      } catch {
        toast.error(i18next.t('Payment request failed'))
        return false
      } finally {
        setProcessing(false)
      }
    },
    []
  )

  return {
    amount,
    error,
    calculating,
    processing,
    calculatePaymentAmount,
    schedulePaymentAmount,
    processPayment,
    setAmount,
  }
}
