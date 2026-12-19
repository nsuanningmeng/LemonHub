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
import { useQueryClient } from '@tanstack/react-query'
import { Loader2 } from 'lucide-react'
import { useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { Textarea } from '@/components/ui/textarea'

import { createVendor, updateVendor } from '../../api'
import { vendorsQueryKeys, modelsQueryKeys } from '../../lib'
import {
  vendorFormSchema,
  type Vendor,
  type VendorFormValues,
} from '../../types'

type VendorMutateDialogProps = {
  onClose: () => void
  currentVendor?: Vendor | null
}

const VENDOR_MUTATE_FORM_ID = 'vendor-mutate-form'

export function VendorMutateDialog({
  onClose,
  currentVendor,
}: VendorMutateDialogProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const isEdit = Boolean(currentVendor?.id)
  const [isSaving, setIsSaving] = useState(false)

  const form = useForm({
    resolver: zodResolver(vendorFormSchema),
    defaultValues: {
      name: currentVendor?.name ?? '',
      description: currentVendor?.description ?? '',
      icon: currentVendor?.icon ?? '',
      status: currentVendor?.status ?? 1,
    },
  })

  const actionLabel = isEdit ? t('Update') : t('Create')

  const onSubmit = async (values: VendorFormValues) => {
    setIsSaving(true)
    try {
      const response =
        isEdit && currentVendor
          ? await updateVendor({ ...values, id: currentVendor.id })
          : await createVendor(values)

      if (response.success) {
        toast.success(t('Saved successfully'))
        queryClient.invalidateQueries({ queryKey: vendorsQueryKeys.lists() })
        queryClient.invalidateQueries({ queryKey: modelsQueryKeys.lists() })
        queryClient.invalidateQueries({ queryKey: ['pricing'] })
        onClose()
      } else {
        toast.error(response.message || t('Operation failed'))
      }
    } catch (error: unknown) {
      toast.error((error as Error)?.message || t('Operation failed'))
    } finally {
      setIsSaving(false)
    }
  }

  return (
    <Dialog
      open
      onOpenChange={(open) => !open && !isSaving && onClose()}
      title={isEdit ? t('Edit Vendor') : t('Create Vendor')}
      description={
        isEdit
          ? t('Update vendor information for {{name}}', {
              name: currentVendor?.name,
            })
          : t('Add a new vendor to the system')
      }
      contentHeight='auto'
      bodyClassName='space-y-4'
      footer={
        <>
          <Button
            type='button'
            variant='outline'
            onClick={onClose}
            disabled={isSaving}
          >
            {t('Cancel')}
          </Button>
          <Button
            type='submit'
            form={VENDOR_MUTATE_FORM_ID}
            disabled={isSaving}
          >
            {isSaving ? (
              <Loader2 className='mr-2 h-4 w-4 animate-spin' />
            ) : null}
            {isSaving ? t('Saving...') : actionLabel}
          </Button>
        </>
      }
    >
      <Form {...form}>
        <form
          id={VENDOR_MUTATE_FORM_ID}
          onSubmit={form.handleSubmit(onSubmit)}
          className='space-y-4'
        >
          <FormField
            control={form.control}
            name='name'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Vendor Name *')}</FormLabel>
                <FormControl>
                  <Input
                    placeholder={t('OpenAI, Anthropic, etc.')}
                    {...field}
                  />
                </FormControl>
                <FormDescription>
                  {t('The unique name for this vendor')}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )}
          />

          <FormField
            control={form.control}
            name='description'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Description')}</FormLabel>
                <FormControl>
                  <Textarea
                    placeholder={t('Describe this vendor...')}
                    rows={3}
                    {...field}
                  />
                </FormControl>
                <FormMessage />
              </FormItem>
            )}
          />

          <FormField
            control={form.control}
            name='icon'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Icon')}</FormLabel>
                <FormControl>
                  <Input
                    placeholder={t('OpenAI, Anthropic, Google, etc.')}
                    {...field}
                  />
                </FormControl>
                <FormDescription>
                  {t('@lobehub/icons key name')}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )}
          />
        </form>
      </Form>
    </Dialog>
  )
}
