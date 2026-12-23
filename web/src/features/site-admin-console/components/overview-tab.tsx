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
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  AlertTriangle,
  ArrowRight,
  CheckCircle2,
  Globe,
  Store,
  Wallet,
} from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ErrorState } from '@/components/error-state'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Spinner } from '@/components/ui/spinner'
import { WalletLogsTable } from '@/components/wallet-logs-table'
import { cn } from '@/lib/utils'
import { formatMilliYuan } from '@/lib/wallet-log'

import { getDashboard, getWalletLogs, updateWarnThreshold } from '../api'
import { SUCCESS_MESSAGES } from '../constants'

const DASHBOARD_QUERY_KEY = ['site-admin-dashboard'] as const

export function OverviewTab() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()

  const { data, isLoading, isError, refetch } = useQuery({
    queryKey: DASHBOARD_QUERY_KEY,
    queryFn: async () => {
      const res = await getDashboard()
      if (!res.success) {
        throw new Error(res.message || 'Failed to load')
      }
      return res.data ?? null
    },
  })

  const [draftThreshold, setDraftThreshold] = useState<string | null>(null)
  const [savingThreshold, setSavingThreshold] = useState(false)
  const [saveError, setSaveError] = useState('')
  const thresholdYuan =
    draftThreshold ??
    (data ? (data.wallet_warn_threshold / 1000).toFixed(3) : '')

  const handleSaveThreshold = async () => {
    const yuan = Number(thresholdYuan)
    if (!thresholdYuan.trim() || !Number.isFinite(yuan) || yuan < 0) {
      setSaveError(t('Enter a threshold of zero or more'))
      return
    }
    setSaveError('')
    setSavingThreshold(true)
    try {
      const result = await updateWarnThreshold(Math.round(yuan * 1000))
      if (result.success) {
        toast.success(t(SUCCESS_MESSAGES.WARN_THRESHOLD_UPDATED))
        await queryClient.invalidateQueries({ queryKey: DASHBOARD_QUERY_KEY })
        setDraftThreshold(null)
      } else {
        setSaveError(result.message || t('Failed to save'))
      }
    } catch {
      setSaveError(t('Failed to save'))
    } finally {
      setSavingThreshold(false)
    }
  }

  if (isLoading) {
    return (
      <div className='flex items-center justify-center py-16'>
        <Spinner />
      </div>
    )
  }

  if (isError && !data) {
    return <ErrorState onRetry={() => void refetch()} />
  }

  if (!data) {
    return (
      <div className='text-muted-foreground py-16 text-center text-sm'>
        {t('No data')}
      </div>
    )
  }

  const wholesalePct = Number((data.discount_rate / 100).toFixed(2))
  const spreadPct = Math.max(0, Number((100 - wholesalePct).toFixed(2)))
  const isWalletDepleted = data.wallet_balance <= 0
  const isBelowThreshold =
    !isWalletDepleted &&
    data.wallet_warn_threshold > 0 &&
    data.wallet_balance <= data.wallet_warn_threshold

  let readinessBadge = (
    <span className='inline-flex items-center gap-1.5 rounded-full border border-emerald-400/30 bg-emerald-400/10 px-2.5 py-0.5 text-xs font-medium text-emerald-200'>
      <CheckCircle2 className='size-3.5' aria-hidden='true' />
      {t('Online top-up active')}
    </span>
  )
  if (isWalletDepleted || data.status !== 1) {
    readinessBadge = (
      <span className='inline-flex items-center gap-1.5 rounded-full border border-rose-400/35 bg-rose-400/15 px-2.5 py-0.5 text-xs font-medium text-rose-200'>
        <AlertTriangle className='size-3.5' aria-hidden='true' />
        {t('Online top-up paused')}
      </span>
    )
  } else if (isBelowThreshold) {
    readinessBadge = (
      <span className='inline-flex items-center gap-1.5 rounded-full border border-amber-400/35 bg-amber-400/15 px-2.5 py-0.5 text-xs font-medium text-amber-200'>
        <AlertTriangle className='size-3.5' aria-hidden='true' />
        {t('Low site balance')}
      </span>
    )
  }

  return (
    <div className='flex flex-col gap-4'>
      <section
        aria-label={t('Top-up & Balance Rules')}
        className='carbon-deck-surface overflow-hidden rounded-xl border p-4 sm:p-5'
      >
        <div className='flex flex-wrap items-start justify-between gap-2 border-b border-white/10 pb-3.5'>
          <div className='space-y-0.5'>
            <div className='text-sm font-semibold text-(--carbon-deck-foreground)'>
              {t('Top-up & Balance Rules')}
            </div>
            <div className='text-xs text-(--carbon-deck-muted)'>
              {t(
                'User payments go straight to your EasyPay, while platform cost is deducted from your site balance'
              )}
            </div>
          </div>
          {readinessBadge}
        </div>

        <div className='mt-3.5 grid grid-cols-1 gap-2.5 md:grid-cols-[minmax(0,1fr)_auto_minmax(0,1fr)_auto_minmax(0,1fr)] md:items-center'>
          <div className='rounded-lg border border-white/10 bg-white/[0.04] p-3'>
            <div className='text-xs font-medium text-(--carbon-deck-muted)'>
              {t('1. User payment')}
            </div>
            <div className='carbon-mono mt-1 text-base font-semibold text-(--carbon-deck-foreground)'>
              100% → {t('Your EasyPay')}
            </div>
            <p className='mt-0.5 text-xs text-(--carbon-deck-muted)'>
              {t('Paid directly into your configured payment account')}
            </p>
          </div>

          <ArrowRight
            className='mx-auto hidden size-4 text-(--carbon-deck-muted) md:block'
            aria-hidden='true'
          />

          <div className='rounded-lg border border-white/10 bg-white/[0.04] p-3'>
            <div className='text-xs font-medium text-(--carbon-deck-muted)'>
              {t('2. Site balance deduction')}
            </div>
            <div className='carbon-mono mt-1 text-base font-semibold text-(--carbon-signal)'>
              {data.discount_rate === 10000 ? '100%' : `${wholesalePct}%`}{' '}
              {t('of top-up amount')}
            </div>
            <p className='mt-0.5 text-xs text-(--carbon-deck-muted)'>
              {t('Deducted automatically according to your site discount')}
            </p>
          </div>

          <ArrowRight
            className='mx-auto hidden size-4 text-(--carbon-deck-muted) md:block'
            aria-hidden='true'
          />

          <div className='rounded-lg border border-white/10 bg-white/[0.04] p-3'>
            <div className='text-xs font-medium text-(--carbon-deck-muted)'>
              {t('3. Top-up price difference')}
            </div>
            <div className='carbon-mono mt-1 text-base font-semibold text-emerald-300'>
              +{spreadPct}%
            </div>
            <p className='mt-0.5 text-xs text-(--carbon-deck-muted)'>
              {t('Plus any model price adjustment set in Model Pricing')}
            </p>
          </div>
        </div>

        {(isWalletDepleted || isBelowThreshold) && (
          <div
            className={cn(
              'mt-3 rounded-lg border px-3 py-2 text-xs',
              isWalletDepleted
                ? 'border-rose-400/30 bg-rose-400/10 text-rose-100'
                : 'border-amber-400/30 bg-amber-400/10 text-amber-100'
            )}
          >
            {isWalletDepleted
              ? t(
                  'Site balance is 0. Online top-up is paused automatically; existing redemption codes still work.'
                )
              : t(
                  'Site balance has reached your warning threshold. Please top up soon so online payments stay active.'
                )}
          </div>
        )}
      </section>

      <div className='grid gap-4 md:grid-cols-2'>
        <section className='carbon-plate flex flex-col justify-between gap-4 p-4 sm:p-5'>
          <div className='space-y-1'>
            <div className='text-muted-foreground flex items-center gap-1.5 text-xs font-medium'>
              <Wallet className='text-primary size-3.5' aria-hidden='true' />
              <span>{t('Current Balance')}</span>
            </div>
            <div className='carbon-mono pt-1 text-3xl font-semibold tracking-tight tabular-nums'>
              ¥{formatMilliYuan(data.wallet_balance)}
            </div>
          </div>

          <div className='carbon-inset flex flex-col gap-2 p-3'>
            <label
              htmlFor='site-wallet-threshold'
              className='text-muted-foreground text-xs font-medium'
            >
              {t('Wallet Warn Threshold')} ({t('CNY')})
            </label>
            <div className='flex flex-wrap items-center gap-2'>
              <Input
                id='site-wallet-threshold'
                type='number'
                step='0.001'
                min='0'
                value={thresholdYuan}
                aria-describedby={saveError ? 'threshold-error' : undefined}
                disabled={savingThreshold}
                onChange={(e) => {
                  setDraftThreshold(e.target.value)
                  setSaveError('')
                }}
                className='carbon-mono bg-background max-w-44 min-w-0'
              />
              <Button
                size='sm'
                onClick={handleSaveThreshold}
                disabled={savingThreshold}
              >
                {savingThreshold ? t('Saving...') : t('Save')}
              </Button>
            </div>
            {saveError && (
              <p
                id='threshold-error'
                role='alert'
                className='text-destructive text-sm'
              >
                {saveError}
              </p>
            )}
          </div>
        </section>

        <section className='carbon-plate flex flex-col justify-between gap-4 p-4 sm:p-5'>
          <div className='space-y-1 border-b pb-3'>
            <div className='carbon-kicker'>{t('Site Information')}</div>
            <div className='flex items-center gap-2 pt-0.5'>
              <Store
                className='text-primary size-4 shrink-0'
                aria-hidden='true'
              />
              <h3 className='text-base font-semibold wrap-anywhere'>
                {data.name}
              </h3>
            </div>
          </div>

          <div className='flex flex-col gap-2.5 text-sm'>
            <div className='flex items-center justify-between gap-3'>
              <span className='text-muted-foreground text-xs'>
                {t('Status')}
              </span>
              <StatusBadge
                label={data.status === 1 ? t('Normal') : t('Disabled')}
                variant={data.status === 1 ? 'success' : 'neutral'}
                copyable={false}
              />
            </div>
            <div className='flex items-center justify-between gap-3'>
              <span className='text-muted-foreground text-xs'>
                {t('Discount Rate')}
              </span>
              <span className='carbon-mono font-medium'>
                {data.discount_rate === 10000
                  ? t('No Discount')
                  : `${(data.discount_rate / 100).toFixed(0)}%`}
              </span>
            </div>
            <div className='flex flex-wrap items-start justify-between gap-3'>
              <span className='text-muted-foreground text-xs'>
                {t('Domains')}
              </span>
              {data.domains.length === 0 ? (
                <span className='text-muted-foreground'>-</span>
              ) : (
                <div className='flex max-w-full flex-wrap justify-end gap-1'>
                  {data.domains.map((domain) => (
                    <span
                      key={domain}
                      className='carbon-inset carbon-mono inline-flex max-w-64 items-center gap-1 truncate px-2 py-0.5 text-xs'
                      title={domain}
                    >
                      <Globe className='size-3 shrink-0' aria-hidden='true' />
                      <span className='truncate'>{domain}</span>
                    </span>
                  ))}
                </div>
              )}
            </div>
          </div>
        </section>
      </div>

      <section className='carbon-plate overflow-hidden'>
        <div className='bg-muted/30 border-b px-4 py-3 sm:px-5'>
          <h3 className='text-base font-semibold tracking-tight'>
            {t('Wallet Logs')}
          </h3>
        </div>
        <div className='p-4 sm:p-5'>
          <WalletLogsTable
            queryKey='site-admin-wallet-logs'
            fetchLogs={async (params) => {
              const res = await getWalletLogs(params)
              if (!res.success) {
                throw new Error(res.message || t('Request failed'))
              }
              return {
                items: res.data?.items ?? [],
                total: res.data?.total ?? 0,
              }
            }}
          />
        </div>
      </section>
    </div>
  )
}
