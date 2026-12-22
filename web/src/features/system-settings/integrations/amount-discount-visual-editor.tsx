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
import { Pencil, Plus, Trash2 } from 'lucide-react'
import { useState, useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { StaticDataTable } from '@/components/data-table/static/static-data-table'
import { StaticRowActions } from '@/components/data-table/static/static-row-actions'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { formatPercent } from '@/lib/format'

import { tryJsonParse } from '../utils/json-parser'
import {
  AmountDiscountDialog,
  type AmountDiscountData,
} from './amount-discount-dialog'
import { discountPercent, isAmountDiscount } from './utils'

type AmountDiscountVisualEditorProps = {
  value: string
  onChange: (value: string) => void
}

export function AmountDiscountVisualEditor({
  value,
  onChange,
}: AmountDiscountVisualEditorProps) {
  const { t } = useTranslation()
  const [dialogOpen, setDialogOpen] = useState(false)
  const [editData, setEditData] = useState<AmountDiscountData | null>(null)

  const tiers = useMemo(() => {
    const parsed = tryJsonParse(value?.trim() || '{}')
    if (!parsed.success || !isAmountDiscount(parsed.data)) return null
    const rows = Object.entries(parsed.data)
      .map(([amount, rate]) => ({
        amount: Number(amount),
        discountRate: Number(rate),
        percentOff: discountPercent(Number(rate)),
      }))
      .sort((a, b) => a.amount - b.amount)
    return { rows, original: parsed.data }
  }, [value])

  if (!tiers) {
    return (
      <p role='alert' className='text-destructive text-sm'>
        {t('Invalid JSON format or values out of allowed range')}
      </p>
    )
  }

  const discounts = tiers.rows
  // The original JSON may use a zero-padded integer key.
  const tierKey = (amount: number) =>
    Object.keys(tiers.original).find((key) => Number(key) === amount) ??
    String(amount)

  const handleSave = (data: AmountDiscountData) => {
    const discountObject = { ...tiers.original }

    if (editData && editData.amount !== data.amount) {
      delete discountObject[tierKey(editData.amount)]
    }

    discountObject[tierKey(data.amount)] = data.discountRate

    onChange(JSON.stringify(discountObject, null, 2))
  }

  const handleDelete = (amount: number) => {
    const discountObject = { ...tiers.original }

    delete discountObject[tierKey(amount)]

    onChange(JSON.stringify(discountObject, null, 2))
  }

  const handleEdit = (discount: AmountDiscountData) => {
    setEditData(discount)
    setDialogOpen(true)
  }

  const handleAdd = () => {
    setEditData(null)
    setDialogOpen(true)
  }

  return (
    <div className='space-y-4'>
      <div className='flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between'>
        <p className='text-muted-foreground text-sm'>
          {t('Configure discount rates based on recharge amounts')}
        </p>
        <Button
          type='button'
          onClick={(e) => {
            e.preventDefault()
            e.stopPropagation()
            handleAdd()
          }}
          size='sm'
          className='w-full sm:w-auto'
        >
          <Plus className='h-4 w-4 sm:mr-2' />
          <span className='sm:inline'>{t('Add discount tier')}</span>
        </Button>
      </div>

      {discounts.length === 0 ? (
        <div className='text-muted-foreground rounded-lg border border-dashed p-6 text-center text-sm'>
          {t(
            'No discount tiers configured. Click "Add discount tier" to get started.'
          )}
        </div>
      ) : (
        <div className='rounded-md border'>
          {/* Desktop table view */}
          <StaticDataTable
            className='hidden rounded-none border-0 sm:block'
            data={discounts}
            getRowKey={(discount) => discount.amount}
            columns={[
              {
                id: 'amount',
                header: t('Recharge Amount'),
                cell: (discount) => (
                  <span className='font-mono text-sm'>${discount.amount}</span>
                ),
              },
              {
                id: 'discount-rate',
                header: t('Discount Rate'),
                cell: (discount) => (
                  <code className='bg-muted rounded px-1.5 py-0.5 text-sm'>
                    {discount.discountRate}
                  </code>
                ),
              },
              {
                id: 'discount',
                header: t('Discount'),
                cell: (discount) => (
                  <StatusBadge
                    variant={discount.percentOff > 0 ? 'info' : 'neutral'}
                    className='font-mono'
                    copyable={false}
                  >
                    {formatPercent(discount.percentOff)} {t('off')}
                  </StatusBadge>
                ),
              },
              {
                id: 'actions',
                header: t('Actions'),
                className: 'text-right',
                cellClassName: 'text-right',
                cell: (discount) => (
                  <StaticRowActions
                    editLabel={t('Edit')}
                    deleteLabel={t('Delete')}
                    menuLabel={t('Open menu')}
                    onEdit={() => handleEdit(discount)}
                    onDelete={() => handleDelete(discount.amount)}
                  />
                ),
              },
            ]}
          />

          {/* Mobile card view */}
          <div className='divide-y sm:hidden'>
            {discounts.map((discount) => (
              <div key={discount.amount} className='p-4'>
                <div className='mb-3 flex items-start justify-between'>
                  <div className='flex-1'>
                    <div className='mb-2 font-mono text-base font-medium'>
                      ${discount.amount}
                    </div>
                    <StatusBadge
                      variant={discount.percentOff > 0 ? 'info' : 'neutral'}
                      className='font-mono'
                      copyable={false}
                    >
                      {formatPercent(discount.percentOff)} {t('off')}
                    </StatusBadge>
                  </div>
                  <div className='flex gap-1'>
                    <Button
                      type='button'
                      variant='ghost'
                      size='sm'
                      onClick={(e) => {
                        e.preventDefault()
                        e.stopPropagation()
                        handleEdit(discount)
                      }}
                    >
                      <Pencil className='h-4 w-4' />
                    </Button>
                    <Button
                      type='button'
                      variant='ghost'
                      size='sm'
                      onClick={(e) => {
                        e.preventDefault()
                        e.stopPropagation()
                        handleDelete(discount.amount)
                      }}
                    >
                      <Trash2 className='h-4 w-4' />
                    </Button>
                  </div>
                </div>
                <div className='text-sm'>
                  <span className='text-muted-foreground'>
                    {t('Discount Rate:')}{' '}
                  </span>
                  <code className='bg-muted rounded px-1.5 py-0.5 text-xs'>
                    {discount.discountRate}
                  </code>
                </div>
              </div>
            ))}
          </div>
        </div>
      )}

      <AmountDiscountDialog
        open={dialogOpen}
        onOpenChange={setDialogOpen}
        onSave={handleSave}
        editData={editData}
      />
    </div>
  )
}
