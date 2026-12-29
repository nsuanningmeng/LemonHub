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
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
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
import { createRef } from 'react'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import {
  ModelRatioVisualEditor,
  type ModelRatioVisualEditorHandle,
} from '../model-ratio-visual-editor'

let client: QueryClient | undefined

afterEach(() => {
  client?.clear()
  localStorage.clear()
  window.getSelection()?.removeAllRanges()
  vi.restoreAllMocks()
})

async function renderEditor(onChange = vi.fn(), modelPrice = '{}') {
  const editor = createRef<ModelRatioVisualEditorHandle>()
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/pricing') {
      return { data: { success: true, data: [], vendors: [] } }
    }
    return { data: { success: true, data: {} } }
  })
  const modelRatio = JSON.stringify({
    'gpt-4.1-mini': 0.2,
    'claude-sonnet': 1.5,
  })
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  client = queryClient
  const view = render(
    <QueryClientProvider client={client}>
      <ModelRatioVisualEditor
        ref={editor}
        savedModelPrice={modelPrice}
        savedModelRatio={modelRatio}
        savedCacheRatio='{}'
        savedCreateCacheRatio='{}'
        savedCompletionRatio='{}'
        savedImageRatio='{}'
        savedAudioRatio='{}'
        savedAudioCompletionRatio='{}'
        savedBillingMode='{}'
        savedBillingExpr='{}'
        modelPrice={modelPrice}
        modelRatio={modelRatio}
        cacheRatio='{}'
        createCacheRatio='{}'
        completionRatio='{}'
        imageRatio='{}'
        audioRatio='{}'
        audioCompletionRatio='{}'
        billingMode='{}'
        billingExpr='{}'
        onChange={onChange}
        onSave={vi.fn()}
        isSaving={false}
      />
    </QueryClientProvider>
  )
  // The real page has pricing metadata loaded long before the user drags over
  // a model name, so settle the pricing query before interacting.
  await waitFor(() => expect(queryClient.isFetching()).toBe(0))
  return { ...view, editor }
}

// A drag-select ends with mousedown/mouseup inside the row and the browser
// then fires `click` on the row. Only that final `click` is dispatched here so
// the text selection created by the drag is still active when the row opens
// the editor.
it('keeps the drag-selected model name highlighted when the row click opens the editor', async () => {
  await renderEditor()
  const row = await screen.findByRole('row', { name: /gpt-4\.1-mini/ })
  const nameCell = within(row).getByText('gpt-4.1-mini')
  window.getSelection()?.selectAllChildren(nameCell)
  expect(String(window.getSelection())).toBe('gpt-4.1-mini')

  fireEvent.click(nameCell)

  expect(
    await screen.findByRole('heading', { name: 'Edit model pricing' })
  ).toBeInTheDocument()
  expect(nameCell).toBeInTheDocument()
  expect(String(window.getSelection())).toBe('gpt-4.1-mini')
})

it.each([
  ['gpt-4.1-mini', false],
  ['claude-sonnet', true],
])(
  'deleting %s leaves the gpt-4.1-mini editor open: %s',
  async (deletedModel, remainsOpen) => {
    const onChange = vi.fn()
    const user = userEvent.setup()
    await renderEditor(onChange)
    const editedRow = screen.getByRole('row', { name: /gpt-4\.1-mini/ })
    await user.click(within(editedRow).getByRole('button', { name: 'Edit' }))
    expect(
      screen.getByRole('heading', { name: 'Edit model pricing' })
    ).toBeInTheDocument()

    const deletedRow = screen.getByRole('row', {
      name: new RegExp(deletedModel),
    })
    await user.click(
      within(deletedRow).getByRole('button', { name: 'Open menu' })
    )
    await user.click(screen.getByRole('menuitem', { name: 'Delete' }))

    if (remainsOpen) {
      expect(
        screen.getByRole('heading', { name: 'Edit model pricing' })
      ).toBeInTheDocument()
      expect(screen.getByDisplayValue('gpt-4.1-mini')).toBeInTheDocument()
    } else {
      expect(
        screen.queryByRole('heading', { name: 'Edit model pricing' })
      ).not.toBeInTheDocument()
    }
    expect(onChange).toHaveBeenCalledWith(
      'ModelRatio',
      JSON.stringify(
        deletedModel === 'gpt-4.1-mini'
          ? { 'claude-sonnet': 1.5 }
          : { 'gpt-4.1-mini': 0.2 },
        null,
        2
      )
    )
  }
)

it('removes a previous fixed price when saving per-token pricing', async () => {
  const onChange = vi.fn()
  const user = userEvent.setup()
  const { editor } = await renderEditor(onChange, '{"fixed-model":0.01}')
  const row = screen.getByRole('row', { name: /fixed-model/ })
  await user.click(within(row).getByRole('button', { name: 'Edit' }))
  await user.click(screen.getByRole('tab', { name: 'Per-token' }))
  fireEvent.change(screen.getByPlaceholderText('3'), { target: { value: '6' } })
  await act(async () => {
    expect(await editor.current?.commitOpenEditor()).toBe(true)
  })

  expect(onChange).toHaveBeenCalledWith('ModelPrice', '{}')
  const saved = onChange.mock.calls.find(([key]) => key === 'ModelRatio')
  expect(JSON.parse(saved?.[1] ?? '{}')).toHaveProperty('fixed-model', 3)
})
