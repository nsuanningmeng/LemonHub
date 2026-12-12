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
import { useForm } from 'react-hook-form'
import { Toaster } from 'sonner'
import { expect, onTestFinished, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { SettingsPageProvider } from '../../components/settings-page-context'
import {
  getOptionValue,
  useSystemOptions,
} from '../../hooks/use-system-options'
import { GroupRatioForm } from '../group-ratio-form'

function renderPricingForm(
  options: {
    GroupRatio?: string
    TopupGroupRatio?: string
    UserUsableGroups?: string
    GroupSpecialUsableGroup?: string
  } = {}
) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const user = userEvent.setup()
  const post = vi.spyOn(api, 'post')
  const save = vi.fn(async () => {})
  const actions = document.createElement('div')
  const get = vi.spyOn(api, 'get')
  const defaults = {
    GroupRatio: '{"default":1,"vip":0.8,"business":1,"auto":1}',
    TopupGroupRatio: '{}',
    UserUsableGroups: '{}',
    GroupGroupRatio: '{}',
    AutoGroups: '["vip"]',
    MaxTokenAutoGroups: 3,
    DefaultUseAutoGroup: false,
    GroupSpecialUsableGroup: '{}',
    ...options,
  }
  client.setQueryData(['system-options'], {
    success: true,
    message: '',
    data: [],
  })
  function PricingForm() {
    const { data } = useSystemOptions()
    const form = useForm({ values: getOptionValue(data?.data, defaults) })
    return <GroupRatioForm form={form} onSave={save} isSaving={false} />
  }
  render(
    <QueryClientProvider client={client}>
      <SettingsPageProvider actionsContainer={actions}>
        <PricingForm />
      </SettingsPageProvider>
    </QueryClientProvider>
  )
  const rename = screen.getByRole('button', { name: 'Rename group vip' })
  const saveButton = within(actions).getByRole('button', {
    name: 'Save group ratios',
  })
  return { client, user, get, post, save, rename, saveButton }
}

test('saved custom groups and unsaved names are editable while built-in groups are protected', async () => {
  const { user, rename, post } = renderPricingForm()
  expect(screen.getByDisplayValue('vip')).not.toHaveAttribute('readonly')
  expect(screen.getByDisplayValue('default')).toHaveAttribute('readonly')
  expect(screen.getByDisplayValue('auto')).toHaveAttribute('readonly')
  expect(
    screen.queryByRole('button', { name: /^Rename group (auto|default)$/ })
  ).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Add group' }))
  const input = screen.getByDisplayValue('group_1')
  fireEvent.change(input, { target: { value: 'vip' } })
  expect(input).not.toHaveAttribute('readonly')
  fireEvent.change(input, { target: { value: 'vip-plus' } })
  expect(input).toHaveValue('vip-plus')
  expect(rename).toBeDisabled()
  expect(screen.getByText(/Save your group changes/)).toBeVisible()
  expect(post).not.toHaveBeenCalled()
})

test('only unambiguous group names from the pricing map can be renamed', () => {
  renderPricingForm({
    GroupRatio:
      '{"vip":1," team ":0.8,"team,a":2,"+:test":3,"DEFAULT":1,"Auto":1}',
    TopupGroupRatio: '{"topup":1.2}',
    UserUsableGroups: '{"plus":"Premium"}',
  })
  const actions = screen.getAllByRole('button', { name: /^Rename group / })
  expect(actions).toHaveLength(1)
  expect(actions[0]).toHaveAccessibleName('Rename group vip')
})

test('confirmation posts one explicit rename and refreshes affected data', async () => {
  const previousAuth = useAuthStore.getState()
  onTestFinished(() => useAuthStore.setState(previousAuth, true))
  previousAuth.auth.setUser({
    id: 1,
    username: 'admin',
    role: 100,
    group: 'vip',
  })
  const { user, client, rename, get, post, save } = renderPricingForm({
    GroupSpecialUsableGroup: '{"vip":{"+:business":"Pro"}}',
  })
  const keys = [
    'channels',
    'models',
    'groups',
    'users',
    'keys',
    'token-auto-groups',
  ]
  for (const key of keys) client.setQueryData([key], {})
  get.mockResolvedValueOnce({
    data: {
      success: true,
      message: '',
      data: [
        {
          key: 'GroupRatio',
          value: '{"default":1,"Premium":0.8,"business":1,"auto":1}',
        },
        { key: 'AutoGroups', value: '["Premium"]' },
        {
          key: 'GroupSpecialUsableGroup',
          value: '{"Premium":{"+:business":"Pro"}}',
        },
      ],
    },
  })
  let completeRequest!: () => void
  post.mockReturnValueOnce(
    new Promise((resolve) => {
      completeRequest = () => resolve({ data: { success: true, message: '' } })
    })
  )
  await user.click(rename)
  const dialog = within(await screen.findByRole('dialog'))
  expect(dialog.getByText('vip')).toBeVisible()
  expect(dialog.getByText(/Historical records keep the old name/)).toBeVisible()
  const input = dialog.getByRole('textbox', { name: 'New group name' })
  const submit = dialog.getByRole('button', { name: 'Rename' })
  await user.type(input, '  Premium  {Enter}')
  await waitFor(() => expect(submit).toBeDisabled())
  await user.keyboard('{Enter}{Escape}')
  expect(screen.getByRole('dialog')).toBeVisible()
  expect(post).toHaveBeenCalledExactlyOnceWith('/api/option/rename_group', {
    old_name: 'vip',
    new_name: 'Premium',
  })
  expect(save).not.toHaveBeenCalled()
  completeRequest()
  await waitFor(() =>
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  )
  expect(get).toHaveBeenCalledWith('/api/option/', {
    signal: expect.any(AbortSignal),
  })
  expect(
    await screen.findByRole('button', { name: 'Rename group Premium' })
  ).toBeEnabled()
  expect(screen.queryByDisplayValue('vip')).not.toBeInTheDocument()
  expect(screen.queryByText('vip')).not.toBeInTheDocument()
  expect(screen.queryByText('Not in pricing table')).not.toBeInTheDocument()
  expect(useAuthStore.getState().auth.user?.group).toBe('Premium')
  for (const key of keys) {
    expect(client.getQueryState([key])?.isInvalidated).toBe(true)
  }
})

test('invalid names are rejected and cancellation leaves group assignments untouched', async () => {
  const { user, rename, post } = renderPricingForm()
  await user.click(rename)
  const dialog = within(await screen.findByRole('dialog'))
  const input = dialog.getByRole('textbox', { name: 'New group name' })
  const submit = dialog.getByRole('button', { name: 'Rename' })
  expect(submit).toBeDisabled()
  for (const value of [
    'vip',
    'business',
    'default',
    'auto',
    'Auto',
    'DEFAULT',
    'ALL',
    'Null',
    '__proto__',
    'a,b',
    'a\u0001b',
    '+:team',
    '-:team',
    '🔑'.repeat(51),
  ]) {
    fireEvent.change(input, { target: { value } })
    expect(submit).toBeDisabled()
    expect(input).toHaveAttribute('aria-invalid', 'true')
  }
  fireEvent.change(input, { target: { value: '🔑'.repeat(50) } })
  expect(submit).toBeEnabled()
  await user.click(dialog.getByRole('button', { name: 'Cancel' }))
  expect(post).not.toHaveBeenCalled()
  expect(screen.getByDisplayValue('vip')).toBeVisible()
})

test('server rejection keeps the original group and allows correction in the dialog', async () => {
  const { user, rename, post } = renderPricingForm()
  post.mockResolvedValueOnce({
    data: { success: false, message: 'Name conflict' },
  })
  await user.click(rename)
  const dialog = within(await screen.findByRole('dialog'))
  const input = dialog.getByRole('textbox', { name: 'New group name' })
  await user.type(input, 'premium')
  await user.click(dialog.getByRole('button', { name: 'Rename' }))
  expect(await dialog.findByRole('alert')).toHaveTextContent('Name conflict')
  expect(input).toBeEnabled()
  expect(input).toHaveValue('premium')
  expect(screen.getByDisplayValue('vip')).toBeInTheDocument()
})

test('a committed rename with a cache warning closes the dialog and shows the warning', async () => {
  const { user, rename, post, get } = renderPricingForm()
  render(<Toaster />)
  post.mockResolvedValueOnce({
    data: { success: true, message: 'Renamed but cache refresh failed' },
  })
  get.mockResolvedValueOnce({
    data: {
      success: true,
      data: [{ key: 'GroupRatio', value: '{"premium":0.8}' }],
    },
  })
  await user.click(rename)
  const dialog = within(await screen.findByRole('dialog'))
  await user.type(
    dialog.getByRole('textbox', { name: 'New group name' }),
    'premium{Enter}'
  )
  await waitFor(() =>
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  )
  await waitFor(() =>
    expect(screen.getByText('Renamed but cache refresh failed')).toBeVisible()
  )
  expect(await screen.findByDisplayValue('premium')).not.toHaveAttribute(
    'readonly'
  )
})

test('JSON cannot replace existing names in one save even after switching views', async () => {
  const { user, post, saveButton } = renderPricingForm()
  await user.click(screen.getByRole('button', { name: 'Switch to JSON' }))
  expect(screen.getByText(/To rename a group/)).toBeVisible()
  const groups = screen.getByRole('textbox', { name: 'Group ratios' })
  fireEvent.input(groups, {
    target: {
      value: '{"default":1,"vip":0.8,"premium":0.8,"business":1,"auto":1}',
    },
  })
  expect(saveButton).toBeEnabled()
  fireEvent.input(groups, {
    target: { value: '{"default":1,"premium":0.8,"business":1,"auto":1}' },
  })
  await waitFor(() => expect(saveButton).toBeDisabled())
  await user.click(screen.getByRole('button', { name: 'Switch to Visual' }))
  expect(saveButton).toBeDisabled()
  expect(screen.getByDisplayValue('premium')).toBeVisible()
  expect(post).not.toHaveBeenCalled()
})

test('a destination matching a padded name in a secondary map is unavailable', async () => {
  const { user, post, rename } = renderPricingForm({
    TopupGroupRatio: '{" team ":1}',
  })
  await user.click(rename)
  const dialog = within(await screen.findByRole('dialog'))
  await user.type(
    dialog.getByRole('textbox', { name: 'New group name' }),
    ' team '
  )
  expect(dialog.getByRole('alert')).toHaveTextContent(
    'This group name is already in use'
  )
  expect(dialog.getByRole('button', { name: 'Rename' })).toBeDisabled()
  expect(post).not.toHaveBeenCalled()
})

test('draft rows that would disappear from JSON block rename and save until corrected', async () => {
  const { user, rename, saveButton } = renderPricingForm({
    GroupRatio: JSON.stringify({ vip: 1 }, null, 2),
    UserUsableGroups: JSON.stringify({ vip: '' }, null, 2),
  })
  await user.click(screen.getByRole('button', { name: 'Add group' }))
  const draft = screen.getByDisplayValue('group_1')
  for (const value of ['', 'vip']) {
    fireEvent.change(draft, { target: { value } })
    expect(draft).toHaveAttribute('aria-invalid', 'true')
    expect(rename).toBeDisabled()
    expect(saveButton).toBeDisabled()
    expect(
      screen.getByRole('button', { name: 'Switch to JSON' })
    ).toBeDisabled()
  }
  fireEvent.change(draft, { target: { value: 'vip2' } })
  expect(saveButton).toBeEnabled()
  expect(rename).toBeDisabled()
})

test('ordinary group saves keep the underlying editor locked until the save completes', async () => {
  const { user, save, rename, saveButton } = renderPricingForm()
  let finish!: () => void
  save.mockReturnValueOnce(
    new Promise<void>((resolve) => {
      finish = resolve
    })
  )
  fireEvent.click(saveButton)
  await waitFor(() => expect(saveButton).toBeDisabled())
  const add = screen.getByRole('button', { name: 'Add group' })
  expect(add).toBeDisabled()
  expect(rename).toBeDisabled()
  await user.click(add)
  expect(screen.queryByDisplayValue('group_1')).not.toBeInTheDocument()
  finish()
  await waitFor(() => expect(add).toBeEnabled())
})

test('typing in a saved name and clicking Save confirms one synchronized rename without saving raw settings', async () => {
  const { user, post, get, saveButton, save } = renderPricingForm({
    GroupRatio: '{"vip":1,"codex":0.3}',
    UserUsableGroups: '{"codex":"Codex access"}',
  })
  const input = screen.getByDisplayValue('codex')
  await user.clear(input)
  await user.type(input, '新组')
  expect(input).toHaveValue('新组')
  expect(input).toHaveFocus()
  expect(screen.getByDisplayValue('0.3')).toBeDisabled()
  expect(screen.getByDisplayValue('Codex access')).toBeDisabled()
  expect(screen.getByRole('button', { name: 'Add group' })).toBeDisabled()
  expect(screen.getByRole('button', { name: 'Switch to JSON' })).toBeDisabled()
  expect(
    screen.getByRole('button', { name: 'Rename group vip' })
  ).toBeDisabled()
  await user.click(saveButton)
  const dialog = within(await screen.findByRole('dialog'))
  expect(dialog.getByText('codex')).toBeVisible()
  expect(dialog.getByRole('textbox', { name: 'New group name' })).toHaveValue(
    '新组'
  )
  expect(post).not.toHaveBeenCalled()
  expect(save).not.toHaveBeenCalled()
  post.mockResolvedValueOnce({ data: { success: true, message: '' } })
  get.mockResolvedValueOnce({
    data: {
      success: true,
      data: [
        { key: 'GroupRatio', value: '{"vip":1,"新组":0.3}' },
        { key: 'UserUsableGroups', value: '{"新组":"Codex access"}' },
        { key: 'AutoGroups', value: '["新组"]' },
      ],
    },
  })
  await user.click(dialog.getByRole('button', { name: 'Rename' }))
  await waitFor(() =>
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  )
  expect(post).toHaveBeenCalledExactlyOnceWith('/api/option/rename_group', {
    old_name: 'codex',
    new_name: '新组',
  })
  expect(save).not.toHaveBeenCalled()
  expect(screen.queryByDisplayValue('codex')).not.toBeInTheDocument()
  expect(screen.getByDisplayValue('新组')).not.toHaveAttribute('readonly')
  expect(screen.getByText('新组')).toBeVisible()
  expect(screen.getByDisplayValue('0.3')).toBeEnabled()
  expect(screen.getByDisplayValue('Codex access')).toBeEnabled()
})

test('invalid inline names cannot be saved and Escape restores the saved row', async () => {
  const { user, saveButton, save, post } = renderPricingForm()
  const input = screen.getByDisplayValue('vip')
  await user.clear(input)
  expect(input).toHaveValue('')
  for (const value of ['', ' auto ', 'business', 'a,b', '长'.repeat(51)]) {
    fireEvent.change(input, { target: { value } })
    expect(input).toHaveAttribute('aria-invalid', 'true')
    expect(saveButton).toBeDisabled()
    await user.keyboard('{Enter}')
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  }
  await user.keyboard('{Escape}')
  expect(input).toHaveValue('vip')
  expect(saveButton).toBeEnabled()
  expect(save).not.toHaveBeenCalled()
  expect(post).not.toHaveBeenCalled()
})

test('an IME Enter leaves inline input active and cancelling a confirmed draft restores the original', async () => {
  const { user, saveButton, save, post } = renderPricingForm()
  const input = screen.getByDisplayValue('vip')
  await user.type(input, '新组')
  fireEvent.keyDown(input, { key: 'Enter', isComposing: true })
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  await user.keyboard('{Enter}')
  const dialog = within(await screen.findByRole('dialog'))
  expect(dialog.getByDisplayValue('vip新组')).toBeInTheDocument()
  expect(saveButton).toBeDisabled()
  await user.click(dialog.getByRole('button', { name: 'Cancel' }))
  expect(screen.getByDisplayValue('vip')).toBeEnabled()
  expect(saveButton).toBeEnabled()
  expect(save).not.toHaveBeenCalled()
  expect(post).not.toHaveBeenCalled()
})

test('ordinary price edits block inline changes without losing unsaved values', async () => {
  const { user, saveButton, save, post } = renderPricingForm()
  const price = screen.getByDisplayValue('0.8')
  fireEvent.change(price, { target: { value: '0.5' } })
  const input = screen.getByDisplayValue('vip')
  await user.type(input, 'wrong')
  expect(input).toHaveValue('vip')
  await user.click(saveButton)
  await waitFor(() => expect(save).toHaveBeenCalledOnce())
  expect(post).not.toHaveBeenCalled()
  expect(price).toHaveValue(0.5)
})

test('choosing an IME candidate in the confirmation field prevents native Enter submission', async () => {
  const { user, rename, post } = renderPricingForm()
  await user.click(rename)
  const dialog = within(await screen.findByRole('dialog'))
  const input = dialog.getByRole('textbox', { name: 'New group name' })
  await user.type(input, '新组')
  for (const ime of [
    { isComposing: true, keyCode: 13 },
    { isComposing: false, keyCode: 229 },
  ]) {
    expect(fireEvent.keyDown(input, { key: 'Enter', ...ime })).toBe(false)
  }
  expect(post).not.toHaveBeenCalled()
  expect(dialog.getByRole('button', { name: 'Rename' })).toBeEnabled()
})

test('failed settings refresh after a committed rename discards stale prices and retries only the read', async () => {
  const { user, get, post, client } = renderPricingForm()
  post.mockResolvedValueOnce({ data: { success: true, message: '' } })
  get.mockRejectedValueOnce(new Error('refresh unavailable'))
  get.mockResolvedValueOnce({
    data: {
      success: true,
      data: [{ key: 'GroupRatio', value: '{"premium":0.8}' }],
    },
  })
  const input = screen.getByDisplayValue('vip')
  await user.clear(input)
  await user.type(input, 'premium{Enter}')
  const dialog = within(await screen.findByRole('dialog'))
  await user.click(dialog.getByRole('button', { name: 'Rename' }))
  await waitFor(() =>
    expect(client.getQueryState(['system-options'])?.status).toBe('error')
  )
  expect(client.getQueryData(['system-options'])).toBeUndefined()
  await client.refetchQueries({ queryKey: ['system-options'] })
  await waitFor(() => expect(screen.getByDisplayValue('premium')).toBeEnabled())
  expect(get).toHaveBeenCalledTimes(2)
  expect(post).toHaveBeenCalledTimes(1)
})
