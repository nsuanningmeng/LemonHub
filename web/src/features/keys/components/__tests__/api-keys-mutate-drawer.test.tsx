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
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { useState } from 'react'
import { afterEach, describe, expect, test, vi } from 'vitest'

import { parseQuotaFromDollars, quotaUnitsToDollars } from '@/lib/format'

import type { ApiKey } from '../../types'

const { createInstance } = await import('i18next')
const { I18nextProvider, initReactI18next } = await import('react-i18next')
const { QueryClient, QueryClientProvider } =
  await import('@tanstack/react-query')
const { api } = await import('@/lib/api')
const { ApiKeysProvider } = await import('../api-keys-provider')
const { ApiKeysMutateDrawer } = await import('../api-keys-mutate-drawer')

const i18n = createInstance()
await i18n.use(initReactI18next).init({
  lng: 'en',
  resources: { en: { translation: {} } },
})

type ApiMethod = (url: string, data?: unknown) => Promise<{ data: unknown }>
type MockableApi = {
  get: ApiMethod
  post: ApiMethod
  put: ApiMethod
}
type RenderedDrawer = {
  queryClient: InstanceType<typeof QueryClient>
}

const apiClient = api as unknown as MockableApi
const originalGet = apiClient.get
const originalPost = apiClient.post
const originalPut = apiClient.put
let renderedDrawer: RenderedDrawer | null = null

function installApiFixtures(
  createdPayloads: Array<Record<string, unknown>>,
  existingKey?: ApiKey,
  updatedPayloads: Array<Record<string, unknown>> = []
) {
  apiClient.get = async (url) => {
    switch (url) {
      case '/api/status':
        return { data: { data: { default_use_auto_group: true } } }
      case '/api/user/models':
        return { data: { success: true, data: [] } }
      case '/api/user/self/groups':
        return {
          data: {
            success: true,
            data: {
              auto: { desc: 'Automatic routing', ratio: 'auto' },
              default: { desc: 'Standard access', ratio: 1 },
              vip: { desc: 'Priority access', ratio: 2 },
            },
          },
        }
      case '/api/token/auto-groups':
        return {
          data: {
            success: true,
            data: {
              groups: ['vip', 'default'],
              max_count: 3,
              max_user_tokens: 2,
            },
          },
        }
      default:
        if (existingKey && url === `/api/token/${existingKey.id}`) {
          return { data: { success: true, data: existingKey } }
        }
        throw new Error(`Unexpected GET ${url}`)
    }
  }
  apiClient.post = async (url, data) => {
    expect(url).toBe('/api/token/')
    expect(data && typeof data === 'object').toBeTruthy()
    if (createdPayloads.length >= 2) throw new Error('Too many requests')
    createdPayloads.push(data as Record<string, unknown>)
    return { data: { success: true, data: {} } }
  }
  apiClient.put = async (url, data) => {
    expect(url).toBe('/api/token/')
    expect(data && typeof data === 'object').toBeTruthy()
    updatedPayloads.push(data as Record<string, unknown>)
    return { data: { success: true, data: {} } }
  }
}

function DrawerSession(props: { currentRow?: ApiKey }) {
  const [open, setOpen] = useState(true)
  return (
    <>
      <button type='button' onClick={() => setOpen(true)}>
        Open API key form
      </button>
      <ApiKeysMutateDrawer
        open={open}
        onOpenChange={setOpen}
        currentRow={props.currentRow}
      />
    </>
  )
}

async function renderCreateDrawer(currentRow?: ApiKey): Promise<void> {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const freshAt = Date.now() + 60_000
  queryClient.setQueryData(
    ['status'],
    { default_use_auto_group: true },
    { updatedAt: freshAt }
  )
  queryClient.setQueryData(
    ['user-models'],
    { success: true, data: [] },
    { updatedAt: freshAt }
  )
  queryClient.setQueryData(
    ['user-groups'],
    {
      success: true,
      data: {
        auto: { desc: 'Automatic routing', ratio: 'auto' },
        default: { desc: 'Standard access', ratio: 1 },
        vip: { desc: 'Priority access', ratio: 2 },
      },
    },
    { updatedAt: freshAt }
  )
  queryClient.setQueryData(
    ['token-auto-groups'],
    {
      success: true,
      data: { groups: ['vip', 'default'], max_count: 3, max_user_tokens: 2 },
    },
    { updatedAt: freshAt }
  )
  renderedDrawer = { queryClient }

  render(
    <QueryClientProvider client={queryClient}>
      <I18nextProvider i18n={i18n}>
        <ApiKeysProvider>
          <DrawerSession currentRow={currentRow} />
        </ApiKeysProvider>
      </I18nextProvider>
    </QueryClientProvider>
  )
  await waitForDrawerReady()
}

async function waitForDrawerReady() {
  const saveButton = await screen.findByText('Save changes', {
    selector: 'button',
  })
  await waitFor(() => expect(saveButton).toBeEnabled(), { timeout: 5000 })
}

function findButton(text: string, required: true): HTMLButtonElement
function findButton(text: string, required: false): HTMLButtonElement | null
function findButton(text: string, required = true): HTMLButtonElement | null {
  const button = screen
    .queryAllByRole<HTMLButtonElement>('button')
    .find((candidate) => candidate.textContent?.includes(text))
  if (required && !button) {
    throw new Error(`Expected button containing "${text}"`)
  }
  return button ?? null
}

function getControlByLabel(labelText: 'Name' | 'Quantity'): HTMLInputElement
function getControlByLabel(labelText: 'Auto group order'): HTMLElement
function getControlByLabel(labelText: string): HTMLElement {
  const label = [...document.querySelectorAll<HTMLLabelElement>('label')].find(
    (candidate) => candidate.textContent?.trim() === labelText
  )
  if (!label) {
    throw new Error(`Expected label "${labelText}"`)
  }

  const control =
    label.control ??
    label
      .closest('[data-slot="form-item"]')
      ?.querySelector<HTMLElement>(
        '[data-slot="form-control"], input, textarea, button[role="combobox"], [role="group"]'
      )
  if (!control) {
    throw new Error(`Expected control for label "${labelText}"`)
  }
  return control
}

function getFormItemByLabel(labelText: string): HTMLElement {
  const label = [...document.querySelectorAll<HTMLLabelElement>('label')].find(
    (candidate) => candidate.textContent?.trim() === labelText
  )
  const formItem = label?.closest<HTMLElement>('[data-slot="form-item"]')
  if (!formItem) {
    throw new Error(`Expected form item for label "${labelText}"`)
  }
  return formItem
}

function changeInput(input: HTMLInputElement, value: string): void {
  fireEvent.input(input, { target: { value } })
}

function selectComboboxOption(
  trigger: HTMLButtonElement,
  optionDescription: string
): void {
  fireEvent.click(trigger)
  const option = [
    ...document.querySelectorAll<HTMLElement>('[data-slot="command-item"]'),
  ].find((candidate) => candidate.textContent?.includes(optionDescription))
  if (!option) {
    throw new Error(`Expected option containing "${optionDescription}"`)
  }
  fireEvent.click(option)
}

afterEach(() => {
  apiClient.get = originalGet
  apiClient.post = originalPost
  apiClient.put = originalPut
  localStorage.clear()
  if (renderedDrawer) {
    renderedDrawer.queryClient.clear()
    renderedDrawer = null
  }
})

test.each(['', '0', '1.5', '3', '1234567890123456789012345'])(
  'rejects invalid batch quantity %j before creating any API key',
  async (quantity) => {
    const createdPayloads: Array<Record<string, unknown>> = []
    installApiFixtures(createdPayloads)
    await renderCreateDrawer()
    selectComboboxOption(
      screen.getByRole('combobox', { name: 'Groups' }),
      'Automatic routing'
    )
    changeInput(getControlByLabel('Name'), 'batch')
    const input = getControlByLabel('Quantity')
    changeInput(input, quantity)
    if (!input.form) throw new Error('Missing API key form')
    fireEvent.submit(input.form)
    await waitFor(() => expect(input).toHaveAttribute('aria-invalid', 'true'))
    expect(createdPayloads).toEqual([])
  }
)

describe('API keys mutate drawer Auto group integration', () => {
  test('inherits the root Auto order and sends an empty override for every batch-created key', async () => {
    const createdPayloads: Array<Record<string, unknown>> = []
    installApiFixtures(createdPayloads)
    await renderCreateDrawer()

    selectComboboxOption(
      screen.getByRole('combobox', { name: 'Groups' }),
      'Automatic routing'
    )

    expect(getFormItemByLabel('Groups')).toHaveTextContent('auto')
    expect(
      document.body.textContent?.includes(
        'Using the complete global Auto order (2 groups)'
      )
    ).toBe(true)
    expect(
      [
        ...document.querySelectorAll('[data-slot="global-auto-order-name"]'),
      ].map((item) => item.textContent)
    ).toEqual(['vip', 'default'])
    expect(findButton('Restore global Auto', true).disabled).toBe(true)

    changeInput(getControlByLabel('Name'), 'batch')
    changeInput(getControlByLabel('Quantity'), '2')
    fireEvent.click(findButton('Save changes', true))
    await waitFor(() => expect(createdPayloads).toHaveLength(2))

    expect(createdPayloads.length).toBe(2)
    expect(createdPayloads[0]?.name).toBe('batch')
    for (const payload of createdPayloads) {
      expect(payload.group).toBe('auto')
      expect(payload.auto_groups).toEqual([])
      expect(payload.cross_group_retry).toBe(true)
    }
  })

  test('preserves an unsaved custom order and mode after Auto to ordinary to Auto changes', async () => {
    const createdPayloads: Array<Record<string, unknown>> = []
    installApiFixtures(createdPayloads)
    await renderCreateDrawer()

    selectComboboxOption(
      screen.getByRole('combobox', { name: 'Groups' }),
      'Automatic routing'
    )

    const autoOrderControl = getControlByLabel('Auto group order')
    const addGroupTrigger = autoOrderControl.querySelector<HTMLButtonElement>(
      'button[role="combobox"]'
    )
    if (!addGroupTrigger) {
      throw new Error('Expected Auto group order combobox')
    }
    selectComboboxOption(addGroupTrigger, 'Priority access')

    expect(
      document.querySelector('button[aria-label="Remove vip"]')
    ).toBeTruthy()
    expect(document.body.textContent?.includes('1 / 3 groups selected')).toBe(
      true
    )
    expect(findButton('Restore global Auto', true).disabled).toBe(false)

    const groupFormItem = getFormItemByLabel('Groups')
    const removeSelectedGroup = () => {
      const removeButton = groupFormItem.querySelector<HTMLButtonElement>(
        'button[aria-label="Remove"]'
      )
      if (!removeButton) {
        throw new Error('Expected selected group remove button')
      }
      fireEvent.click(removeButton)
    }
    const getAddGroupTrigger = () => {
      const trigger = groupFormItem.querySelector<HTMLButtonElement>(
        'button[role="combobox"]'
      )
      if (!trigger) {
        throw new Error('Expected group add combobox')
      }
      return trigger
    }

    selectComboboxOption(getAddGroupTrigger(), 'Standard access')
    expect(document.querySelector('button[aria-label="Remove vip"]')).toBe(null)
    removeSelectedGroup()
    selectComboboxOption(getAddGroupTrigger(), 'Automatic routing')
    removeSelectedGroup()

    expect(
      document.querySelector('button[aria-label="Remove vip"]')
    ).toBeTruthy()
    expect(document.body.textContent?.includes('1 / 3 groups selected')).toBe(
      true
    )
    expect(findButton('Restore global Auto', true).disabled).toBe(false)

    changeInput(getControlByLabel('Name'), 'custom')
    fireEvent.click(findButton('Save changes', true))
    await waitFor(() => expect(createdPayloads).toHaveLength(1))
    expect(createdPayloads[0]?.auto_groups).toEqual(['vip'])
  })
})

describe('API key required group selection', () => {
  test('opens with no selected group and blocks batch creation until a group is selected', async () => {
    const createdPayloads: Array<Record<string, unknown>> = []
    installApiFixtures(createdPayloads)
    await renderCreateDrawer()

    const groupField = getFormItemByLabel('Groups')
    expect(within(groupField).queryAllByRole('listitem')).toHaveLength(0)
    changeInput(screen.getByLabelText('Name'), 'manual-group')
    changeInput(screen.getByLabelText('Quantity'), '2')
    fireEvent.click(findButton('Save changes', true))

    await waitFor(() =>
      expect(within(groupField).getByText('Select a group')).toBeVisible()
    )
    const groupTrigger = screen.getByRole<HTMLButtonElement>('combobox', {
      name: 'Groups',
    })
    expect(groupTrigger).toHaveAttribute('aria-invalid', 'true')
    await waitFor(() => expect(groupTrigger).toHaveFocus())
    expect(createdPayloads).toHaveLength(0)

    selectComboboxOption(groupTrigger, 'Standard access')
    fireEvent.click(findButton('Save changes', true))
    await waitFor(() => expect(createdPayloads).toHaveLength(2))
    expect(createdPayloads.map((payload) => payload.group)).toEqual([
      'default',
      'default',
    ])
  })

  test('reopening the create drawer clears a previous manual group selection', async () => {
    installApiFixtures([])
    await renderCreateDrawer()
    selectComboboxOption(
      screen.getByRole('combobox', { name: 'Groups' }),
      'Standard access'
    )
    expect(
      within(getFormItemByLabel('Groups')).getByRole('listitem')
    ).toHaveTextContent('default')

    fireEvent.click(findButton('Close', true))
    await waitFor(() =>
      expect(screen.queryByRole('combobox', { name: 'Groups' })).toBeNull()
    )
    fireEvent.click(screen.getByRole('button', { name: 'Open API key form' }))
    await waitForDrawerReady()

    expect(
      within(getFormItemByLabel('Groups')).queryAllByRole('listitem')
    ).toHaveLength(0)
  })

  test('removing the last chosen group blocks submission without choosing a replacement', async () => {
    const createdPayloads: Array<Record<string, unknown>> = []
    installApiFixtures(createdPayloads)
    await renderCreateDrawer()
    changeInput(screen.getByLabelText('Name'), 'removed-group')
    selectComboboxOption(
      screen.getByRole('combobox', { name: 'Groups' }),
      'Priority access'
    )
    const groupField = getFormItemByLabel('Groups')
    fireEvent.click(within(groupField).getByRole('button', { name: 'Remove' }))
    fireEvent.click(findButton('Save changes', true))

    await waitFor(() =>
      expect(within(groupField).getByText('Select a group')).toBeVisible()
    )
    expect(within(groupField).queryAllByRole('listitem')).toHaveLength(0)
    expect(createdPayloads).toHaveLength(0)
  })

  test.each(['', 'retired-group'])(
    'editing a key with group %j requires choosing a valid group',
    async (group) => {
      const existingKey: ApiKey = {
        id: 42,
        name: 'existing-key',
        key: 'masked-key',
        status: 1,
        remain_quota: 73,
        used_quota: 0,
        unlimited_quota: true,
        expired_time: -1,
        created_time: 1,
        accessed_time: 0,
        group,
        auto_groups: null,
        cross_group_retry: false,
        model_limits_enabled: false,
        model_limits: '',
        allow_ips: '',
      }
      const updatedPayloads: Array<Record<string, unknown>> = []
      installApiFixtures([], existingKey, updatedPayloads)
      await renderCreateDrawer(existingKey)

      const groupField = getFormItemByLabel('Groups')
      await waitFor(() =>
        expect(within(groupField).queryAllByRole('listitem')).toHaveLength(0)
      )
      fireEvent.click(findButton('Save changes', true))
      await waitFor(() =>
        expect(within(groupField).getByText('Select a group')).toBeVisible()
      )
      expect(updatedPayloads).toHaveLength(0)

      selectComboboxOption(
        screen.getByRole('combobox', { name: 'Groups' }),
        'Priority access'
      )
      fireEvent.click(findButton('Save changes', true))
      await waitFor(() => expect(updatedPayloads).toHaveLength(1))
      expect(updatedPayloads[0]).toMatchObject({
        id: 42,
        name: 'existing-key',
        group: 'vip',
        remain_quota: 73,
        expected_remain_quota: 73,
      })
    }
  )

  test.each([
    {
      unlimited: false,
      saved: 73,
      amount: undefined,
      description: 'enabling unlimited quota',
    },
    {
      unlimited: true,
      saved: 73,
      amount: undefined,
      description: 'returning to finite quota',
    },
    {
      unlimited: true,
      saved: 73,
      amount: 3,
      description: 'entering a new finite amount',
    },
    {
      unlimited: true,
      saved: -73,
      amount: undefined,
      description: 'switching a negative unlimited balance to finite quota',
    },
  ])(
    'submits the expected balance when $description',
    async ({ unlimited, saved, amount }) => {
      const existingKey: ApiKey = {
        id: 37,
        name: 'operations-key',
        key: 'masked',
        status: 1,
        remain_quota: saved,
        used_quota: 4,
        unlimited_quota: unlimited,
        expired_time: -1,
        created_time: 1,
        accessed_time: 0,
        group: 'default',
        auto_groups: null,
        cross_group_retry: false,
        model_limits_enabled: false,
        model_limits: '',
        allow_ips: '',
      }
      const updates: Array<Record<string, unknown>> = []
      installApiFixtures([], existingKey, updates)
      await renderCreateDrawer(existingKey)
      fireEvent.click(screen.getByRole('switch', { name: 'Unlimited Quota' }))
      if (unlimited) {
        const balance = screen.getByRole<HTMLInputElement>('spinbutton')
        expect(balance).toHaveValue(quotaUnitsToDollars(Math.max(0, saved)))
        if (amount !== undefined) changeInput(balance, String(amount))
      }
      fireEvent.click(findButton('Save changes', true))
      await waitFor(() => expect(updates).toHaveLength(1))
      expect(updates[0]).toMatchObject({
        id: existingKey.id,
        expected_remain_quota: existingKey.remain_quota,
        remain_quota:
          amount === undefined
            ? Math.max(0, saved)
            : parseQuotaFromDollars(amount),
        unlimited_quota: !unlimited,
      })
    }
  )
})

describe('API key expiry across editing sessions', () => {
  test.each(['close', 'save'] as const)(
    'keeps an uncached key non-expiring after %s of a key with an expiry',
    async (finish) => {
      installApiFixtures([])
      const first: ApiKey = {
        id: 1,
        name: 'expiring',
        key: '',
        status: 1,
        remain_quota: 0,
        used_quota: 0,
        unlimited_quota: true,
        expired_time: 2000000000,
        created_time: 1,
        accessed_time: 0,
        group: 'default',
        auto_groups: [],
        cross_group_retry: false,
        model_limits_enabled: false,
        model_limits: '',
        allow_ips: '',
      }
      const second = { ...first, id: 2, name: 'non-expiring', expired_time: -1 }
      let resolveDetail!: (value: { data: unknown }) => void
      const detail = new Promise<{ data: unknown }>((resolve) => {
        resolveDetail = resolve
      })
      const getFixture = apiClient.get
      const get = vi.spyOn(apiClient, 'get').mockImplementation((url) => {
        if (url === '/api/token/1') {
          return Promise.resolve({ data: { success: true, data: first } })
        }
        if (url === '/api/token/2') return detail
        return getFixture(url)
      })
      const put = vi
        .spyOn(api, 'put')
        .mockResolvedValue({ data: { success: true } })
      const queryClient = new QueryClient({
        defaultOptions: { queries: { retry: false } },
      })
      renderedDrawer = { queryClient }
      const close = vi.fn()
      const tree = (currentRow: ApiKey, open: boolean) => (
        <QueryClientProvider client={queryClient}>
          <I18nextProvider i18n={i18n}>
            <ApiKeysProvider>
              <ApiKeysMutateDrawer
                open={open}
                currentRow={currentRow}
                onOpenChange={close}
              />
            </ApiKeysProvider>
          </I18nextProvider>
        </QueryClientProvider>
      )
      const view = render(tree(first, true))
      await waitForDrawerReady()
      await waitFor(() => expect(screen.getByLabelText('Time')).toBeEnabled())

      if (finish === 'save') {
        fireEvent.click(findButton('Save changes', true))
        await waitFor(() => expect(put).toHaveBeenCalled())
        expect(put.mock.calls[0][1]).toMatchObject({
          id: 1,
          expired_time: 2000000000,
        })
      } else {
        fireEvent.click(screen.getAllByRole('button', { name: 'Close' })[0])
      }
      await waitFor(() => expect(close.mock.calls[0]?.[0]).toBe(false))
      view.rerender(tree(first, false))
      await waitFor(() =>
        expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
      )
      view.rerender(tree(second, true))
      await waitFor(() => expect(get).toHaveBeenCalledWith('/api/token/2'))
      expect(findButton('Save changes', true)).toBeDisabled()
      await act(async () =>
        resolveDetail({ data: { success: true, data: second } })
      )
      await waitForDrawerReady()
      expect(
        screen.getByRole('button', { name: 'Never expires' })
      ).toBeVisible()
      expect(screen.getByLabelText('Time')).toBeDisabled()
      fireEvent.click(findButton('Save changes', true))
      await waitFor(() =>
        expect(put).toHaveBeenLastCalledWith(
          '/api/token/',
          expect.objectContaining({ id: 2, expired_time: -1 })
        )
      )
    }
  )

  test.each(['Never', 'Clear'])(
    'submits a non-expiring key when its date is cleared with %s',
    async (action) => {
      const payloads: Array<Record<string, unknown>> = []
      installApiFixtures(payloads)
      await renderCreateDrawer()
      selectComboboxOption(
        screen.getByRole('combobox', { name: 'Groups' }),
        'Standard access'
      )
      changeInput(getControlByLabel('Name'), 'no-expiry')
      fireEvent.click(screen.getByRole('button', { name: '1 Month' }))
      expect(screen.getByLabelText('Time')).toBeEnabled()
      fireEvent.click(screen.getByRole('button', { name: action }))
      expect(
        screen.getByRole('button', { name: 'Never expires' })
      ).toBeVisible()
      expect(screen.getByLabelText('Time')).toBeDisabled()
      fireEvent.click(findButton('Save changes', true))
      await waitFor(() => expect(payloads).toHaveLength(1))
      expect(payloads[0]?.expired_time).toBe(-1)
    }
  )
})
