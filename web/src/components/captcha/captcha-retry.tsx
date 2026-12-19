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
import { VStack } from '@astryxdesign/core/VStack'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'

export function CaptchaRetry({ onRetry }: { onRetry: () => void }) {
  const { t } = useTranslation()
  return (
    <VStack gap={2} className='w-full min-w-0'>
      <p role='alert' className='text-destructive text-sm wrap-anywhere'>
        {t('Failed to start verification')}
      </p>
      <Button
        type='button'
        variant='outline'
        className='h-auto min-h-9 w-full py-2 whitespace-normal'
        onClick={onRetry}
      >
        {t('Retry')}
      </Button>
    </VStack>
  )
}
