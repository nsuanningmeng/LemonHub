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
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'

import { fetchTokenKey } from '../../api'
import { getApiKeyModels } from '../../lib/api-key-models'
import { buildAstrLinkImportUrl } from '../../lib/astrlink'

export function AstrLinkDialog(props: {
  tokenId: number
  name: string
  onClose: () => void
}) {
  const { t } = useTranslation()
  const [provider, setProvider] = useState<{
    key: string
    models: string[]
  } | null>()
  const origin = window.location.origin

  useEffect(() => {
    const controller = new AbortController()
    // Reauthorize the selected token, even when the table has an older copy.
    async function loadProvider() {
      try {
        const result = await fetchTokenKey(props.tokenId)
        if (controller.signal.aborted) return
        if (!result.success || !result.data?.key) {
          setProvider(null)
          return
        }
        const key = `sk-${result.data.key}`
        const models = await getApiKeyModels(key, controller.signal)
        if (!controller.signal.aborted) setProvider({ key, models })
      } catch {
        if (!controller.signal.aborted) setProvider(null)
      }
    }
    void loadProvider()
    return () => controller.abort()
  }, [props.tokenId])

  function openApp() {
    if (!provider) return
    const link = buildAstrLinkImportUrl({
      ...provider,
      name: props.name,
      origin,
    })
    if (!link) {
      toast.error(
        t('Invalid AstrLink import link. Please contact your administrator.')
      )
      return
    }
    try {
      window.open(link, '_blank', 'noopener,noreferrer')
      props.onClose()
    } catch {
      toast.error(
        t('Invalid AstrLink import link. Please contact your administrator.')
      )
    }
  }

  return (
    <ConfirmDialog
      open
      onOpenChange={(open) => {
        if (!open) props.onClose()
      }}
      title={t('AstrLink')}
      desc={t(
        'Send the full API key “{{name}}” and its models for {{origin}} to the app registered for AstrLink on this device? Only continue if you trust this app.',
        { name: props.name, origin }
      )}
      disabled={!provider}
      confirmText={t('Open AstrLink')}
      handleConfirm={openApp}
    >
      {provider === undefined && <p role='status'>{t('Loading...')}</p>}
      {provider === null && (
        <p role='alert'>
          {t(
            'Unable to load models for this API key. Check its permissions and availability.'
          )}
        </p>
      )}
    </ConfirmDialog>
  )
}
