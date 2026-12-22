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
import { expect, it, vi } from 'vitest'

import { AmountDiscountDialog } from '../amount-discount-dialog'
import { AmountDiscountVisualEditor } from '../amount-discount-visual-editor'
import { AmountOptionsVisualEditor } from '../amount-options-visual-editor'

it.each([
  '[10,null]',
  '[10,true]',
  '[10, [20]]',
  '[10, " "]',
  '[10,1e400]',
  '[10,3.5]',
  '[10,9007199254740992]',
  '[10,"0x10"]',
  '[10,',
])(
  'prevents overwriting invalid recharge options %s from the visual editor',
  (value) => {
    const onChange = vi.fn()
    render(<AmountOptionsVisualEditor value={value} onChange={onChange} />)

    expect(screen.getByRole('alert')).toHaveTextContent('Invalid JSON')
    expect(
      screen.queryByRole('button', { name: 'Add' })
    ).not.toBeInTheDocument()
    expect(onChange).not.toHaveBeenCalled()
  }
)

it('keeps zero and legacy numeric strings when adding a valid recharge amount', async () => {
  const onChange = vi.fn()
  const user = userEvent.setup()
  render(<AmountOptionsVisualEditor value='[0,"50"]' onChange={onChange} />)

  await user.type(
    screen.getByRole('spinbutton', { name: 'Add new amount' }),
    '20'
  )
  await user.click(screen.getByRole('button', { name: 'Add' }))

  expect(onChange).toHaveBeenCalledExactlyOnceWith(
    JSON.stringify([0, 20, 50], null, 2)
  )
})

it.each([
  '{"10":0.8,"010":0.9}',
  '{"10USD":0.8}',
  '{"10":"0x1"}',
  '{"10":"0.8oops"}',
  '{"10":null}',
  '{"10":[0.8]}',
])(
  'requires JSON correction before editing malformed discount tiers %s',
  (value) => {
    const onChange = vi.fn()
    render(<AmountDiscountVisualEditor value={value} onChange={onChange} />)

    expect(screen.getByRole('alert')).toHaveTextContent('Invalid JSON')
    expect(
      screen.queryByRole('button', { name: 'Add discount tier' })
    ).not.toBeInTheDocument()
    expect(onChange).not.toHaveBeenCalled()
  }
)

it('removes an existing zero-padded tier by its original key and preserves zero rates', async () => {
  const onChange = vi.fn()
  const user = userEvent.setup()
  render(
    <AmountDiscountVisualEditor
      value='{"020":"0.8","100":0}'
      onChange={onChange}
    />
  )

  await user.click(screen.getAllByRole('button', { name: 'Open menu' })[0])
  await user.click(screen.getByRole('menuitem', { name: 'Delete' }))

  expect(onChange).toHaveBeenCalledExactlyOnceWith(
    JSON.stringify({ '100': 0 }, null, 2)
  )
})

it.each(['2.5', '9007199254740992'])(
  'rejects %s as a new recharge amount without changing other options',
  (value) => {
    const onChange = vi.fn()
    render(<AmountOptionsVisualEditor value='[0,20]' onChange={onChange} />)

    const input = screen.getByRole('spinbutton', { name: 'Add new amount' })
    fireEvent.change(input, { target: { value } })
    fireEvent.keyDown(input, { key: 'Enter' })

    expect(screen.getByRole('button', { name: 'Add' })).toBeDisabled()
    expect(input).toHaveValue(Number(value))
    expect(input).toHaveAttribute('aria-invalid', 'true')
    expect(screen.getByRole('alert')).toHaveTextContent(
      'Enter a whole number in the allowed range.'
    )
    expect(onChange).not.toHaveBeenCalled()
  }
)

it('keeps the full scientific notation amount when adding a discount tier', async () => {
  const user = userEvent.setup()
  const onSave = vi.fn()
  render(<AmountDiscountDialog open onOpenChange={vi.fn()} onSave={onSave} />)

  fireEvent.change(
    screen.getByRole('spinbutton', { name: 'Recharge Amount (USD)' }),
    { target: { value: '1e2' } }
  )
  await user.click(screen.getByRole('button', { name: 'Add' }))

  expect(onSave).toHaveBeenCalledExactlyOnceWith({
    amount: 100,
    discountRate: 1,
  })
})

it('does not round a fractional discount threshold down to a different tier', async () => {
  const user = userEvent.setup()
  const onSave = vi.fn()
  render(<AmountDiscountDialog open onOpenChange={vi.fn()} onSave={onSave} />)

  const input = screen.getByRole('spinbutton', {
    name: 'Recharge Amount (USD)',
  })
  fireEvent.change(input, { target: { value: '12.5' } })
  await user.click(screen.getByRole('button', { name: 'Add' }))

  expect(input).toHaveValue(12.5)
  expect(onSave).not.toHaveBeenCalled()
})

it('preserves a fractional discount when editing an existing tier', async () => {
  const user = userEvent.setup()
  const onSave = vi.fn()
  const tier = { amount: 40, discountRate: 0.9325 }
  render(
    <AmountDiscountDialog
      open
      onOpenChange={vi.fn()}
      onSave={onSave}
      editData={tier}
    />
  )

  await user.click(screen.getByRole('button', { name: 'Update' }))

  expect(onSave).toHaveBeenCalledExactlyOnceWith(tier)
})

it('shows fractional discounts and treats non-positive rates as no discount on both layouts', () => {
  render(
    <AmountDiscountVisualEditor
      value='{"10":0,"20":-0.5,"30":0.8,"40":0.9325}'
      onChange={vi.fn()}
    />
  )

  expect(screen.getAllByText('0% off')).toHaveLength(4)
  expect(screen.getAllByText('20% off')).toHaveLength(2)
  expect(screen.getAllByText('0.9325')).toHaveLength(2)
  expect(screen.getAllByText('6.75% off')).toHaveLength(2)
})
