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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Reorder } from 'motion/react'
import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { AutoGroupOrderItem } from '@/components/auto-group-order-item'
import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Combobox } from '@/components/ui/combobox'
import { FieldSet } from '@/components/ui/field'
import { updateSystemOption } from '@/features/system-settings/api'
import { handleServerError } from '@/lib/handle-server-error'

import { getModelSquareOrder, type SquareSettings } from '../../api'

export function ModelSquareOrderDialog(props: { onClose: () => void }) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const addInput = useId()
  const [draft, setDraft] = useState<SquareSettings | null>(null)
  const [days, setDays] = useState<number>()
  const query = useQuery({
    queryKey: ['model-square-order', days],
    queryFn: ({ signal }) => getModelSquareOrder(days, signal),
    gcTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
  })
  const order = draft ?? query.data?.order
  const models = query.data?.models ?? []
  const mode = order?.sort_mode
  const metric = order?.sort_metric ?? 'tokens'
  const listed = order?.sort_models ?? []
  const chosen = new Set(listed)
  const candidates = models.filter((item) => !chosen.has(item.model_name))
  const ranked = [...(mode === 'mixed' ? candidates : models)].sort((a, b) => {
    if (a[metric] !== b[metric]) return b[metric] - a[metric]
    if (a[metric] === 0) return a.model_name.localeCompare(b.model_name)
    return a.model_name < b.model_name
      ? -1
      : Number(a.model_name > b.model_name)
  })
  const previewTitle = mode === 'mixed' ? t('Other models') : t('Current order')
  const addLabel = mode === 'mixed' ? t('Add pinned model') : t('Add model')
  const save = useMutation({
    mutationFn: (value: SquareSettings) =>
      updateSystemOption({
        key: 'ModelSquareOrder',
        value: JSON.stringify(value),
      }),
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: ['pricing'] })
      void client.invalidateQueries({ queryKey: ['system-options'] })
      toast.success(t('Setting updated successfully'))
      props.onClose()
    },
    onError: handleServerError,
  })
  const update = (changes: Partial<SquareSettings>) => {
    if (order) setDraft({ ...order, ...changes })
  }
  const move = (index: number, direction: 'up' | 'down') => {
    const next = [...listed]
    const target = index + (direction === 'up' ? -1 : 1)
    if (target < 0 || target >= next.length) return
    next.splice(target, 0, ...next.splice(index, 1))
    update({ sort_models: next })
  }
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !save.isPending) props.onClose()
      }}
      title={t('Model square order')}
      description={t(
        'Choose the default order of the model square. Users can still pick another sort.'
      )}
      footer={
        <>
          <Button
            variant='outline'
            disabled={save.isPending}
            onClick={props.onClose}
          >
            {t('Cancel')}
          </Button>
          <Button
            disabled={!draft || !query.isSuccess || save.isPending}
            onClick={() => {
              if (draft) save.mutate(draft)
            }}
          >
            {t('Save')}
          </Button>
        </>
      }
    >
      {query.isPending && <p role='status'>{t('Loading...')}</p>}
      {query.isError && (
        <p role='alert'>
          {t('Failed to load')}{' '}
          <Button variant='outline' onClick={() => void query.refetch()}>
            {t('Retry')}
          </Button>
        </p>
      )}
      {order && (
        <FieldSet disabled={save.isPending} className='min-w-0 gap-4'>
          <fieldset className='flex flex-wrap gap-2'>
            <legend className='mb-2 text-sm font-medium'>
              {t('Sort method')}
            </legend>
            {(
              [
                ['manual', t('Manual order')],
                ['usage', t('Most used')],
                ['mixed', t('Pinned + most used')],
              ] as const
            ).map(([value, label]) => (
              <Button
                key={value}
                size='sm'
                aria-pressed={mode === value}
                variant={mode === value ? 'default' : 'outline'}
                onClick={() => update({ sort_mode: value })}
              >
                {label}
              </Button>
            ))}
          </fieldset>
          {mode !== 'manual' && (
            <>
              <fieldset className='flex gap-2'>
                <legend className='mb-2 text-sm font-medium'>
                  {t('Rank by')}
                </legend>
                {(['requests', 'tokens'] as const).map((value) => (
                  <Button
                    key={value}
                    variant={metric === value ? 'default' : 'outline'}
                    aria-pressed={metric === value}
                    onClick={() => update({ sort_metric: value })}
                  >
                    {value === 'requests' ? t('Requests') : t('Tokens')}
                  </Button>
                ))}
              </fieldset>
              <fieldset className='flex flex-wrap gap-2'>
                <legend className='mb-2 text-sm font-medium'>
                  {t('Period')}
                </legend>
                {(
                  [
                    [1, t('Last 1 day')],
                    [7, t('Last 7 days')],
                    [30, t('Last 30 days')],
                  ] as const
                ).map(([value, label]) => (
                  <Button
                    key={value}
                    size='sm'
                    variant={order.sort_days === value ? 'default' : 'outline'}
                    aria-pressed={order.sort_days === value}
                    onClick={() => {
                      update({ sort_days: value })
                      setDays(value)
                    }}
                  >
                    {label}
                  </Button>
                ))}
              </fieldset>
            </>
          )}
          {mode !== 'usage' && (
            <>
              <h3 className='text-sm font-medium'>
                {mode === 'mixed' ? t('Pinned models') : t('Model order')}
              </h3>
              {listed.length > 0 && (
                <Reorder.Group
                  values={listed}
                  axis='y'
                  onReorder={(next) => update({ sort_models: next })}
                  className='flex flex-col gap-2'
                >
                  {listed.map((name, index) => (
                    <AutoGroupOrderItem
                      key={name}
                      group={name}
                      index={index}
                      count={listed.length}
                      onMove={move}
                      onRemove={(removed) =>
                        update({
                          sort_models: listed.filter(
                            (item) => item !== removed
                          ),
                        })
                      }
                    />
                  ))}
                </Reorder.Group>
              )}
              <label htmlFor={addInput} className='sr-only'>
                {addLabel}
              </label>
              <Combobox
                id={addInput}
                options={candidates.map(({ model_name }) => ({
                  value: model_name,
                  label: model_name,
                }))}
                value=''
                placeholder={addLabel}
                allowCustomValue={false}
                onValueChange={(name) => {
                  if (name && !chosen.has(name)) {
                    update({ sort_models: [...listed, name] })
                  }
                }}
              />
              {mode === 'manual' && (
                <p className='text-muted-foreground text-sm'>
                  {t('Models not in the list follow by name.')}
                </p>
              )}
            </>
          )}
          {mode !== 'manual' && query.isSuccess && (
            <>
              <h3 className='text-sm font-medium'>{previewTitle}</h3>
              {!ranked.some((item) => item[metric] > 0) && (
                <p>{t('No usage data, so models are ordered by name.')}</p>
              )}
              <ol
                aria-label={previewTitle}
                className='list-inside list-decimal text-sm tabular-nums'
                start={
                  mode === 'mixed' ? models.length - candidates.length + 1 : 1
                }
              >
                {ranked.slice(0, 10).map((item) => (
                  <li className='truncate py-1' key={item.model_name}>
                    {item.model_name} · {item[metric].toLocaleString()}
                  </li>
                ))}
              </ol>
            </>
          )}
        </FieldSet>
      )}
    </Dialog>
  )
}
