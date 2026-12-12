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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { HtmlContent } from '@/components/html-content'
import { PublicLayout } from '@/components/layout'
import { Footer } from '@/components/layout/components/footer'
import { RichContent } from '@/components/rich-content'
import { useIframePreferences } from '@/hooks/use-iframe-preferences'
import { useMediaQuery } from '@/hooks/use-media-query'
import { isLikelyHtml } from '@/lib/content-format'
import { useAuthStore } from '@/stores/auth-store'

import '@/styles/home.css'

import { Features, Hero, HowItWorks, ProviderStrip } from './components'
import { useHomePageContent } from './hooks'

export function Home() {
  const { t } = useTranslation()
  const isAuthenticated = useAuthStore((state) => !!state.auth.user)
  const [paused, setPaused] = useState(false)
  const reducedMotion = useMediaQuery('(prefers-reduced-motion: reduce)')
  const connection = (
    navigator as Navigator & { connection?: { saveData?: boolean } }
  ).connection
  const staticProviders = reducedMotion || !!connection?.saveData
  const { content, isLoaded, isUrl } = useHomePageContent()

  const { iframeRef, syncPreferences } = useIframePreferences(
    isUrl ? content : null
  )

  if (!isLoaded) {
    return (
      <PublicLayout showMainContainer={false}>
        <main
          id='main-content'
          className='flex min-h-screen items-center justify-center'
        >
          <p role='status' className='text-muted-foreground'>
            {t('Loading...')}
          </p>
        </main>
      </PublicLayout>
    )
  }

  if (content) {
    if (isUrl) {
      return (
        <PublicLayout showMainContainer={false}>
          {/*
            allow-top-navigation-by-user-activation: the custom home page URL is
            admin-configured (trusted); this lets its target="_top" nav/menu links
            navigate the top-level window on user click. The default sandbox blocks
            this on desktop, while some mobile browsers allow it via allow-popups,
            causing inconsistent behavior. This token only permits user-activated
            top-level navigation and does NOT grant same-origin access.
          */}
          <main id='main-content' className='pt-16'>
            <iframe
              ref={iframeRef}
              src={content}
              className='block h-[calc(100svh-4rem)] w-full border-none'
              title={t('Custom Home Page')}
              sandbox='allow-forms allow-popups allow-popups-to-escape-sandbox allow-scripts allow-top-navigation-by-user-activation'
              onLoad={syncPreferences}
            />
          </main>
        </PublicLayout>
      )
    }

    const contentIsHtml = isLikelyHtml(content)

    if (
      contentIsHtml &&
      /<!doctype\s+html|<html[\s>]|<head[\s>]|<body[\s>]/i.test(content)
    ) {
      return (
        <PublicLayout showMainContainer={false}>
          <main id='main-content' className='pt-16'>
            <HtmlContent
              variant='document'
              content={content}
              title={t('Custom Home Page')}
              className='h-[calc(100svh-4rem)]'
            />
          </main>
        </PublicLayout>
      )
    }

    if (contentIsHtml) {
      return (
        <PublicLayout showMainContainer={false}>
          <main id='main-content' className='pt-16'>
            <RichContent
              mode='html'
              htmlVariant='isolated'
              content={content}
              className='custom-home-content'
            />
          </main>
        </PublicLayout>
      )
    }

    return (
      <PublicLayout>
        <div className='mx-auto max-w-6xl px-4 py-8'>
          <RichContent
            mode='markdown'
            content={content}
            className='custom-home-content'
          />
        </div>
      </PublicLayout>
    )
  }

  return (
    <PublicLayout showMainContainer={false}>
      <main
        id='main-content'
        className='pt-16'
        data-paused={paused}
        data-static={staticProviders}
      >
        <Hero isAuthenticated={isAuthenticated} />
        <ProviderStrip
          paused={paused}
          stationary={staticProviders}
          onToggle={() => setPaused((value) => !value)}
        />
        <HowItWorks />
        <Features />
      </main>
      <Footer />
    </PublicLayout>
  )
}
