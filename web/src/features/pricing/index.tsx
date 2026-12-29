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
import { useCallback, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import {
  FilterTokenBar,
  saveOnboardingIntent,
  type ActiveFilterToken,
} from '@/components/carbon'
import { ErrorState } from '@/components/error-state'
import { PublicLayout } from '@/components/layout'
import { PageTransition } from '@/components/page-transition'
import { useAuthStore } from '@/stores/auth-store'

import {
  LoadingSkeleton,
  EmptyState,
  SearchBar,
  PricingTable,
  PricingToolbar,
  ModelCardGrid,
  ModelDetailsDrawer,
} from './components'
import { CatalogBillingFilter } from './components/catalog-billing-filter'
import { EXCLUDED_GROUPS, VIEW_MODES } from './constants'
import { useFilters } from './hooks/use-filters'
import { usePricingData } from './hooks/use-pricing-data'

export function Pricing() {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const isAuthenticated = useAuthStore((state) => Boolean(state.auth.user))
  const modelTrigger = useRef<HTMLElement | null>(null)
  const [detailsOpen, setDetailsOpen] = useState(false)
  const [selectedModelName, setSelectedModelName] = useState<string | null>(
    null
  )

  const {
    models,
    modelOrder,
    vendors,
    groupRatio,
    usableGroup,
    endpointMap,
    autoGroups,
    isLoading,
    error,
    refetch,
    priceRate,
    usdExchangeRate,
  } = usePricingData()

  const {
    searchInput,
    sortBy,
    vendorFilter,
    groupFilter,
    quotaTypeFilter,
    endpointTypeFilter,
    tagFilter,
    tokenUnit,
    viewMode,
    showRechargePrice,
    setSearchInput,
    setSortBy,
    setVendorFilter,
    setGroupFilter,
    setQuotaTypeFilter,
    setEndpointTypeFilter,
    setTagFilter,
    setTokenUnit,
    setViewMode,
    setShowRechargePrice,
    filteredModels,
    hasActiveFilters,
    activeFilterCount,
    availableTags,
    clearFilters,
    clearSearch,
  } = useFilters(models || [], modelOrder)

  const handleModelClick = useCallback((modelName: string) => {
    const active = document.activeElement
    modelTrigger.current =
      active instanceof HTMLElement && active.matches('button, tr[tabindex]')
        ? active
        : null
    setSelectedModelName(modelName)
    setDetailsOpen(true)
  }, [])

  const selectedModel = useMemo(
    () =>
      selectedModelName
        ? (models || []).find(
            (model) => model.model_name === selectedModelName
          ) || null
        : null,
    [models, selectedModelName]
  )

  const availableGroups = useMemo(
    () =>
      Object.keys(usableGroup || {}).filter(
        (g) => !EXCLUDED_GROUPS.includes(g)
      ),
    [usableGroup]
  )

  const handleClearAll = useCallback(() => {
    clearFilters()
    clearSearch()
  }, [clearFilters, clearSearch])

  const renderPricingContent = () => {
    if (error && !models.length) {
      return (
        <ErrorState
          title={t('Unable to load the model catalog.')}
          description={t('Please try again later.')}
          onRetry={() => void refetch()}
        />
      )
    }
    if (filteredModels.length === 0) {
      return (
        <EmptyState
          searchQuery={searchInput}
          hasActiveFilters={hasActiveFilters}
          onClearFilters={handleClearAll}
        />
      )
    }

    if (viewMode === VIEW_MODES.CARD) {
      return (
        <ModelCardGrid
          models={filteredModels}
          onModelClick={handleModelClick}
          priceRate={priceRate}
          usdExchangeRate={usdExchangeRate}
          tokenUnit={tokenUnit}
          showRechargePrice={showRechargePrice}
          selectedGroup={groupFilter}
        />
      )
    }

    return (
      <PricingTable
        models={filteredModels}
        priceRate={priceRate}
        usdExchangeRate={usdExchangeRate}
        tokenUnit={tokenUnit}
        showRechargePrice={showRechargePrice}
        selectedGroup={groupFilter}
        onModelClick={handleModelClick}
      />
    )
  }

  const handleConnectModel = useCallback(
    (modelName: string, preferredGroup?: string) => {
      saveOnboardingIntent({
        client: 'claude-code',
        model: modelName,
        group: preferredGroup,
      })
      setDetailsOpen(false)
      if (isAuthenticated) {
        void navigate({ to: '/keys' })
      } else {
        void navigate({ to: '/sign-in', search: { redirect: '/keys' } })
      }
    },
    [isAuthenticated, navigate]
  )

  const activeCatalogTokens = useMemo<ActiveFilterToken[]>(() => {
    const tokens: ActiveFilterToken[] = []
    if (vendorFilter) {
      tokens.push({
        id: 'vendor',
        category: t('Vendor'),
        value: vendorFilter,
        onRemove: () => setVendorFilter(''),
      })
    }
    if (groupFilter) {
      tokens.push({
        id: 'group',
        category: t('Group'),
        value: groupFilter,
        onRemove: () => setGroupFilter(''),
      })
    }
    if (endpointTypeFilter) {
      tokens.push({
        id: 'endpoint',
        category: t('Endpoint'),
        value: endpointTypeFilter,
        onRemove: () => setEndpointTypeFilter(''),
      })
    }
    if (tagFilter) {
      tokens.push({
        id: 'tag',
        category: t('Tag'),
        value: tagFilter,
        onRemove: () => setTagFilter(''),
      })
    }
    return tokens
  }, [
    endpointTypeFilter,
    groupFilter,
    setEndpointTypeFilter,
    setGroupFilter,
    setTagFilter,
    setVendorFilter,
    t,
    tagFilter,
    vendorFilter,
  ])

  return (
    <PublicLayout showMainContainer={false}>
      <PageTransition className='mx-auto w-full max-w-7xl px-4 pt-24 pb-12 sm:px-6 sm:pt-28 lg:px-8'>
        <main id='main-content' className='min-w-0'>
          <header className='carbon-plate mb-6 grid items-center gap-6 p-4 sm:p-6 md:mb-8 md:grid-cols-2 md:gap-8'>
            <div className='min-w-0'>
              <div className='carbon-kicker mb-2'>{t('Model catalog')}</div>
              <h1 className='text-[clamp(1.75rem,3.6vw,2.5rem)] leading-tight font-bold tracking-tight'>
                {t('Model Square')}
              </h1>
              <p className='text-muted-foreground mt-2 max-w-prose text-sm leading-relaxed text-pretty'>
                {t(
                  'Discover curated AI models, compare pricing and capabilities, and choose the right model for every scenario.'
                )}
              </p>
              {!isLoading && (models?.length ?? 0) > 0 && (
                <div className='text-muted-foreground mt-4 flex flex-wrap items-center divide-x text-xs'>
                  <span className='pe-3'>
                    <strong className='carbon-mono text-foreground text-sm font-semibold tabular-nums'>
                      {(models?.length ?? 0).toLocaleString()}
                    </strong>{' '}
                    {t('Models')}
                  </span>
                  <span className='ps-3'>
                    <strong className='carbon-mono text-foreground text-sm font-semibold tabular-nums'>
                      {(vendors?.length ?? 0).toLocaleString()}
                    </strong>{' '}
                    {t('Providers')}
                  </span>
                </div>
              )}
            </div>
            <section
              aria-label={t('Browse models')}
              className='min-w-0 space-y-3'
            >
              <SearchBar
                value={searchInput}
                onChange={setSearchInput}
                onClear={clearSearch}
                hint={t('Search model name, provider, endpoint, or tag...')}
              />
              <CatalogBillingFilter
                models={models}
                value={quotaTypeFilter}
                onChange={setQuotaTypeFilter}
              />
            </section>
          </header>
          {isLoading ? (
            <LoadingSkeleton viewMode={viewMode} />
          ) : (
            <section aria-label={t('Model catalog')} className='min-w-0'>
              <PricingToolbar
                filteredCount={filteredModels.length}
                totalCount={models?.length}
                sortBy={sortBy}
                onSortChange={setSortBy}
                tokenUnit={tokenUnit}
                onTokenUnitChange={setTokenUnit}
                showRechargePrice={showRechargePrice}
                onRechargePriceChange={setShowRechargePrice}
                viewMode={viewMode}
                onViewModeChange={setViewMode}
                quotaTypeFilter={quotaTypeFilter}
                endpointTypeFilter={endpointTypeFilter}
                vendorFilter={vendorFilter}
                groupFilter={groupFilter}
                tagFilter={tagFilter}
                onQuotaTypeChange={setQuotaTypeFilter}
                onEndpointTypeChange={setEndpointTypeFilter}
                onVendorChange={setVendorFilter}
                onGroupChange={setGroupFilter}
                onTagChange={setTagFilter}
                vendors={vendors || []}
                groups={availableGroups}
                groupRatios={groupRatio}
                usableGroup={usableGroup}
                tags={availableTags}
                models={models || []}
                hasActiveFilters={hasActiveFilters}
                activeFilterCount={activeFilterCount}
                onClearFilters={clearFilters}
              />

              {activeCatalogTokens.length > 0 && (
                <FilterTokenBar
                  tokens={activeCatalogTokens}
                  onClearAll={handleClearAll}
                  className='mb-4'
                />
              )}

              {renderPricingContent()}
            </section>
          )}
        </main>

        {selectedModel && (
          <ModelDetailsDrawer
            triggerRef={modelTrigger}
            open={detailsOpen}
            onOpenChange={setDetailsOpen}
            onOpenChangeComplete={(open) => {
              if (!open) setSelectedModelName(null)
            }}
            onConnectModel={handleConnectModel}
            model={selectedModel}
            groupRatio={groupRatio || {}}
            usableGroup={usableGroup || {}}
            endpointMap={
              (endpointMap as Record<
                string,
                { path?: string; method?: string }
              >) || {}
            }
            autoGroups={autoGroups || []}
            priceRate={priceRate ?? 1}
            usdExchangeRate={usdExchangeRate ?? 1}
            tokenUnit={tokenUnit}
            showRechargePrice={showRechargePrice}
          />
        )}
      </PageTransition>
    </PublicLayout>
  )
}
