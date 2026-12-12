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
import { fireEvent, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, test, vi } from 'vitest'

import { SearchBar } from '../search-bar'

test('clearing a search returns focus to the field so a new search can begin', async () => {
  const user = userEvent.setup()
  const onClear = vi.fn()
  render(
    <SearchBar value='demo' onChange={() => undefined} onClear={onClear} />
  )
  await user.click(screen.getByRole('button', { name: 'Clear search' }))
  expect(onClear).toHaveBeenCalledOnce()
  const input = screen.getByRole('textbox', { name: 'Search models' })
  expect(input).toHaveFocus()
  await user.keyboard('{Escape}')
  expect(input).not.toHaveFocus()
  await user.keyboard('{Control>}k{/Control}')
  expect(input).toHaveFocus()
})

test.each([
  { isComposing: true, keyCode: 27 },
  { isComposing: false, keyCode: 229 },
])('IME Escape leaves focus in model search (%o)', (event) => {
  render(<SearchBar value='模型' onChange={vi.fn()} onClear={vi.fn()} />)
  const input = screen.getByRole('textbox', { name: 'Search models' })
  input.focus()
  fireEvent.keyDown(input, { key: 'Escape', ...event })
  expect(input).toHaveFocus()
  expect(input).toHaveValue('模型')
})
