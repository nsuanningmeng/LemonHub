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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { SettingsPageProvider } from '../../components/settings-page-context'
import { PaymentSettingsSection } from '../payment-settings-section'

let client: QueryClient
let actions: HTMLDivElement
afterEach(() => {
  client.clear()
  actions.remove()
  vi.restoreAllMocks()
})

function renderPayments(
  AmountOptions = '[0,"10"]',
  AmountDiscount = '{"10":"0.9325","20":0}'
) {
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  actions = document.createElement('div')
  document.body.append(actions)
  render(
    <QueryClientProvider client={client}>
      <SettingsPageProvider actionsContainer={actions}>
        <PaymentSettingsSection
          defaultValues={{
            PayAddress: '',
            EpayId: '',
            EpayKey: '',
            Price: 1,
            MinTopUp: 1,
            CustomCallbackAddress: '',
            PayMethods: '[]',
            AmountOptions,
            AmountDiscount,
            StripeApiSecret: '',
            StripeWebhookSecret: '',
            StripePriceId: '',
            StripeUnitPrice: 1,
            StripeMinTopUp: 1,
            StripePromotionCodesEnabled: false,
            CreemApiKey: '',
            CreemWebhookSecret: '',
            CreemTestMode: false,
            CreemProducts: '[]',
          }}
          waffoDefaultValues={{
            WaffoEnabled: false,
            WaffoApiKey: '',
            WaffoPrivateKey: '',
            WaffoPublicCert: '',
            WaffoSandboxPublicCert: '',
            WaffoSandboxApiKey: '',
            WaffoSandboxPrivateKey: '',
            WaffoSandbox: false,
            WaffoMerchantId: '',
            WaffoCurrency: 'USD',
            WaffoUnitPrice: 1,
            WaffoMinTopUp: 1,
            WaffoNotifyUrl: '',
            WaffoReturnUrl: '',
            WaffoPayMethods: '[]',
          }}
          waffoPancakeDefaultValues={{
            WaffoPancakeMerchantID: '',
            WaffoPancakePrivateKey: '',
            WaffoPancakeReturnURL: '',
          }}
          complianceDefaults={{
            confirmed: true,
            termsVersion: 'v1',
            confirmedAt: 0,
            confirmedBy: 0,
          }}
        />
      </SettingsPageProvider>
    </QueryClientProvider>
  )
  return { put, user: userEvent.setup() }
}

it.each([
  {
    field: 'Top-up amount options',
    index: 1,
    data: '',
    key: 'payment_setting.amount_options',
    expected: [],
  },
  {
    field: 'Amount discount',
    index: 2,
    data: '',
    key: 'payment_setting.amount_discount',
    expected: {},
  },
  {
    field: 'Top-up amount options',
    index: 1,
    data: '[0,"10","250"]',
    key: 'payment_setting.amount_options',
    expected: [0, 10, 250],
  },
  {
    field: 'Amount discount',
    index: 2,
    data: '{"10":"0.9325","20":0,"250":"0.879123"}',
    key: 'payment_setting.amount_discount',
    expected: { '10': 0.9325, '20': 0, '250': 0.879123 },
  },
])(
  'saves numeric values only for the changed $field setting',
  async ({ field, index, data, key, expected }) => {
    const { user, put } = renderPayments()
    await user.click(
      screen.getAllByRole('button', { name: 'JSON Editor' })[index]
    )
    const editor = screen.getByRole('textbox', { name: field })
    fireEvent.input(editor, { target: { value: data } })
    await user.click(screen.getByRole('button', { name: 'Save all settings' }))
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
    expect(put.mock.calls[0][0]).toBe('/api/option/')
    const request = put.mock.calls[0][1] as { key: string; value: string }
    expect(request.key).toBe(key)
    expect(JSON.parse(request.value)).toEqual(expected)
  }
)

it.each([
  ['[10,null]', '{"10":null}'],
  ['null', 'null'],
])(
  'keeps unchanged legacy settings %s and %s out of an unrelated price update',
  async (options, discount) => {
    const { user, put } = renderPayments(options, discount)
    fireEvent.change(
      screen.getByRole('spinbutton', { name: 'Price (local currency / USD)' }),
      { target: { value: '2' } }
    )
    await user.click(screen.getByRole('button', { name: 'Save all settings' }))
    await waitFor(() =>
      expect(put).toHaveBeenCalledExactlyOnceWith(
        '/api/option/',
        { key: 'Price', value: 2 },
        expect.anything()
      )
    )
  }
)

it('keeps the price and added discount tier as drafts until Save all settings', async () => {
  const { put, user } = renderPayments('[]', '{}')
  fireEvent.change(
    screen.getByRole('spinbutton', { name: 'Price (local currency / USD)' }),
    { target: { value: '2' } }
  )
  await user.click(screen.getByRole('button', { name: 'Add discount tier' }))
  const dialog = within(await screen.findByRole('dialog'))
  fireEvent.change(
    dialog.getByRole('spinbutton', { name: 'Recharge Amount (USD)' }),
    { target: { value: '50' } }
  )
  fireEvent.change(dialog.getByRole('spinbutton', { name: 'Discount Rate' }), {
    target: { value: '0.9' },
  })
  await user.click(dialog.getByRole('button', { name: 'Add' }))

  const save = await screen.findByRole('button', { name: 'Save all settings' })
  expect(put).not.toHaveBeenCalled()
  await user.click(save)
  await waitFor(() => expect(put).toHaveBeenCalledTimes(2))
  expect(put).toHaveBeenCalledWith(
    '/api/option/',
    { key: 'Price', value: 2 },
    expect.anything()
  )
  expect(put).toHaveBeenCalledWith(
    '/api/option/',
    { key: 'payment_setting.amount_discount', value: '{"50":0.9}' },
    expect.anything()
  )
})

it('retains malformed edits for correction and blocks payment writes until fixed', async () => {
  const { user, put } = renderPayments()
  await user.click(screen.getAllByRole('button', { name: 'JSON Editor' })[1])
  const input = screen.getByRole('textbox', { name: 'Top-up amount options' })
  fireEvent.input(input, { target: { value: '[10,null]' } })
  await user.click(screen.getByRole('button', { name: 'Save all settings' }))

  expect(await screen.findByText('JSON structure is invalid')).toBeVisible()
  expect(input).toHaveValue('[10,null]')
  expect(put).not.toHaveBeenCalled()
})
