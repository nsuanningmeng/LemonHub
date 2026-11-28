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
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { McpSurveySetup } from '../mcp-survey-setup'

function renderSetup() {
  render(<McpSurveySetup tools={['ticket_detail']} onCreate={vi.fn()} />)
}

function selectCampaign(id: string) {
  fireEvent.change(screen.getByLabelText('Survey campaign ID'), {
    target: { value: id },
  })
  fireEvent.click(screen.getByRole('button', { name: 'Use campaign' }))
}

test('creating a fixed reward campaign requires a future deadline and selects it for evidence import', async () => {
  const localEnd = '2099-02-15T17:30'
  const endsAt = new Date(localEnd).valueOf() / 1000
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: { id: 17, ends_at: endsAt } },
  })
  renderSetup()
  fireEvent.click(screen.getByText('Create campaign', { selector: 'summary' }))
  fireEvent.change(screen.getByLabelText('Campaign key'), {
    target: { value: 'winter-26' },
  })
  fireEvent.change(screen.getByLabelText('Title'), {
    target: { value: 'Winter survey' },
  })
  const amount = screen.getByLabelText(
    'Fixed reward per user (internal wallet units)'
  )
  const deadline = screen.getByLabelText('Campaign end time')
  const button = screen.getByRole('button', { name: 'Create campaign' })
  fireEvent.change(amount, { target: { value: '25' } })
  expect(button).toBeDisabled()
  fireEvent.change(deadline, { target: { value: localEnd } })
  await waitFor(() => expect(button).toBeEnabled())
  fireEvent.change(amount, { target: { value: '9007199254740992' } })
  await waitFor(() => expect(button).toBeDisabled())
  fireEvent.change(amount, { target: { value: '25' } })
  await waitFor(() => expect(button).toBeEnabled())
  fireEvent.change(deadline, { target: { value: '2000-01-01T00:00' } })
  await waitFor(() => expect(button).toBeDisabled())
  fireEvent.change(deadline, { target: { value: localEnd } })
  await waitFor(() => expect(button).toBeEnabled())
  fireEvent.click(button)
  expect(await screen.findByText(/Survey campaign ID.*17/)).toBeVisible()
  expect(screen.getByLabelText('Verified records (JSON)')).toBeVisible()
  expect(post).toHaveBeenCalledWith('/api/mcp/survey-campaigns', {
    campaign_key: 'winter-26',
    title: 'Winter survey',
    quota_units: 25,
    ends_at: endsAt,
  })
  fireEvent.click(screen.getByRole('button', { name: 'Change campaign' }))
  fireEvent.click(screen.getByText('Create campaign', { selector: 'summary' }))
  expect(screen.getByLabelText('Campaign end time')).toHaveValue('')
  expect(screen.getByLabelText('Campaign key')).toHaveValue('')
})

test.each([
  { reason: 'expired', ends_at: 946684800, closed_at: 0 },
  { reason: 'closed early', ends_at: 4102444800, closed_at: 946684800 },
])(
  'does not offer credentials when campaign creation returns a $reason record',
  async (result) => {
    vi.spyOn(api, 'post').mockResolvedValue({
      data: {
        success: true,
        data: { id: 21, ends_at: result.ends_at, closed_at: result.closed_at },
      },
    })
    renderSetup()
    fireEvent.click(
      screen.getByText('Create campaign', { selector: 'summary' })
    )
    fireEvent.change(screen.getByLabelText('Campaign key'), {
      target: { value: 'prior-activity' },
    })
    fireEvent.change(screen.getByLabelText('Title'), {
      target: { value: 'Prior activity' },
    })
    fireEvent.change(
      screen.getByLabelText('Fixed reward per user (internal wallet units)'),
      { target: { value: '25' } }
    )
    fireEvent.change(screen.getByLabelText('Campaign end time'), {
      target: { value: '2099-02-15T17:30' },
    })
    const create = screen.getByRole('button', { name: 'Create campaign' })
    await waitFor(() => expect(create).toBeEnabled())
    fireEvent.click(create)
    expect(await screen.findByRole('status')).toHaveTextContent(
      'Campaign 21 ended'
    )
    expect(
      screen.queryByRole('button', { name: 'Create MCP credential' })
    ).not.toBeInTheDocument()
    expect(
      screen.queryByLabelText('Verified records (JSON)')
    ).not.toBeInTheDocument()
  }
)

test('import rejects unverified payment status and preserves explicit manual credits', async () => {
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true } })
  renderSetup()
  selectCampaign('17')
  const input = screen.getByLabelText('Verified records (JSON)')
  const submit = screen.getByRole('button', { name: 'Import verified records' })
  const incomplete = { user_id: 9, submission_id: 'S1' }
  fireEvent.change(input, { target: { value: JSON.stringify([incomplete]) } })
  fireEvent.click(submit)
  expect(await screen.findByRole('alert')).toBeVisible()
  expect(post).not.toHaveBeenCalled()
  const entries = [
    { ...incomplete, previously_credited: true },
    { user_id: 11, submission_id: 'S2', previously_credited: false },
  ]
  fireEvent.change(input, { target: { value: JSON.stringify(entries) } })
  fireEvent.click(submit)
  expect(await screen.findByRole('status')).toHaveTextContent('2')
  expect(input).toHaveValue('')
  expect(post).toHaveBeenCalledWith(
    '/api/mcp/survey-campaigns/17/evidence',
    JSON.stringify({ entries }),
    { headers: { 'Content-Type': 'application/json' } }
  )
})

test('preserves raw account numbers for backend integer validation without rounding them into an eligible user', async () => {
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: false } })
  renderSetup()
  selectCampaign('17')
  const text =
    '[{"user_id":9.00000000000000001,"submission_id":"S3","previously_credited":false}]'
  const input = screen.getByLabelText('Verified records (JSON)')
  fireEvent.change(input, { target: { value: text } })
  fireEvent.click(
    screen.getByRole('button', { name: 'Import verified records' })
  )
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/mcp/survey-campaigns/17/evidence',
      `{"entries":${text}}`,
      { headers: { 'Content-Type': 'application/json' } }
    )
  )
  expect(input).toHaveValue(text)
})

test('ending an existing campaign sends its ID only after confirmation and leaves the operator at the picker', async () => {
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true } })
  renderSetup()
  selectCampaign('19')
  fireEvent.click(screen.getByRole('button', { name: 'End campaign' }))
  expect(post).not.toHaveBeenCalled()
  const confirmation = await screen.findByRole('alertdialog')
  fireEvent.click(
    within(confirmation).getByRole('button', { name: 'End campaign' })
  )
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith('/api/mcp/survey-campaigns/19/end', {})
  )
  expect(await screen.findByLabelText('Survey campaign ID')).toBeVisible()
  expect(
    screen.queryByLabelText('Verified records (JSON)')
  ).not.toBeInTheDocument()
})
