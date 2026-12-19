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
import { Pencil } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'

import { useModelVendors } from '../../hooks/use-model-vendors'
import type { Vendor } from '../../types'
import { VendorLoadError } from '../vendor-load-error'
import { VendorMutateDialog } from './vendor-mutate-dialog'

export function VendorManagementDialog(props: { onClose: () => void }) {
  const { t } = useTranslation()
  const [query, setQuery] = useState('')
  const [editing, setEditing] = useState<Vendor | 'create' | null>(null)
  const vendors = useModelVendors()

  if (editing) {
    return (
      <VendorMutateDialog
        currentVendor={editing === 'create' ? null : editing}
        onClose={() => setEditing(null)}
      />
    )
  }

  const keyword = query.trim().toLowerCase()
  const matches = vendors.data?.filter((vendor) =>
    vendor.name.toLowerCase().includes(keyword)
  )

  return (
    <Dialog
      open
      onOpenChange={(open) => !open && props.onClose()}
      title={t('Manage Vendors')}
      bodyClassName='space-y-3'
      footer={
        <Button type='button' onClick={() => setEditing('create')}>
          {t('Create Vendor')}
        </Button>
      }
    >
      <Input
        type='search'
        aria-label={t('Search vendors...')}
        placeholder={t('Search vendors...')}
        value={query}
        onChange={(event) => setQuery(event.target.value)}
      />
      {vendors.isPending && <p role='status'>{t('Loading...')}</p>}
      {vendors.isError && (
        <VendorLoadError onRetry={() => void vendors.refetch()} />
      )}
      {vendors.isSuccess && matches?.length === 0 && (
        <p role='status'>
          {keyword ? t('No results found') : t('No data available')}
        </p>
      )}
      {vendors.isSuccess && (
        <ul className='divide-y'>
          {matches?.map((vendor) => (
            <li key={vendor.id}>
              <Button
                type='button'
                variant='ghost'
                className='h-auto min-h-10 w-full justify-between py-2 text-start whitespace-normal'
                aria-label={t('Edit {{name}}', { name: vendor.name })}
                disabled={vendors.isFetching}
                onClick={() => setEditing(vendor)}
              >
                <span className='min-w-0 wrap-anywhere'>{vendor.name}</span>
                <Pencil aria-hidden className='size-4 shrink-0' />
              </Button>
            </li>
          ))}
        </ul>
      )}
    </Dialog>
  )
}
