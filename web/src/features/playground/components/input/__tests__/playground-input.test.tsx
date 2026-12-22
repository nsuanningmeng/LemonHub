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
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, test, vi } from 'vitest'

import { DEFAULT_CONFIG, DEFAULT_PARAMETER_ENABLED } from '../../../constants'
import { PlaygroundInput } from '../playground-input'

afterEach(() => {
  vi.unstubAllGlobals()
})

test('a pasted file finishing conversion preserves the next playground draft', async () => {
  const file = new File(['note'], 'note.txt', { type: 'text/plain' })
  let finishRead!: () => void
  const blob = new Promise<Blob>((resolve) => {
    finishRead = () => resolve(file)
  })
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ blob: () => blob }))
  vi.stubGlobal(
    'URL',
    class extends URL {
      static createObjectURL() {
        return 'blob:note.txt'
      }
      static revokeObjectURL() {}
    }
  )

  const user = userEvent.setup()
  const onSubmit = vi.fn()
  const { model, group } = DEFAULT_CONFIG
  render(
    <PlaygroundInput
      config={DEFAULT_CONFIG}
      groups={[{ label: group, value: group, ratio: 1 }]}
      groupValue={group}
      models={[{ label: model, value: model }]}
      modelValue={model}
      onConfigChange={vi.fn()}
      onGroupChange={vi.fn()}
      onModelChange={vi.fn()}
      onParameterEnabledChange={vi.fn()}
      onSubmit={onSubmit}
      parameterEnabled={DEFAULT_PARAMETER_ENABLED}
    />
  )
  const input = screen.getByPlaceholderText('Ask anything')
  await user.type(input, '  first  ')
  fireEvent.paste(input, {
    clipboardData: { items: [{ kind: 'file', getAsFile: () => file }] },
  })
  await user.keyboard('{Enter}')
  expect(onSubmit).not.toHaveBeenCalled()
  await user.clear(input)
  await user.type(input, '  next  ')
  finishRead()
  await waitFor(() =>
    expect(onSubmit).toHaveBeenCalledExactlyOnceWith('  first  ')
  )
  expect(input).toHaveValue('  next  ')

  await user.keyboard('{Enter}')
  await waitFor(() => expect(onSubmit).toHaveBeenLastCalledWith('  next  '))
  expect(input).toHaveValue('')
})
