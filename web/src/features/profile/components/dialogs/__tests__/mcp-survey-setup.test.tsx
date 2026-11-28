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
import { expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { McpSurveySetup } from '../mcp-survey-setup'

test('creating a fixed reward campaign supplies its ID for evidence import', async () => {
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true, data: { id: 17 } } })
  render(<McpSurveySetup />)
  fireEvent.click(screen.getByText('Survey reward setup'))
  fireEvent.change(screen.getByLabelText('Campaign key'), {
    target: { value: 'winter-26' },
  })
  fireEvent.change(screen.getByLabelText('Title'), {
    target: { value: 'Winter survey' },
  })
  const amount = screen.getByLabelText(
    'Fixed reward per user (internal wallet units)'
  )
  fireEvent.change(amount, { target: { value: '9007199254740992' } })
  const button = screen.getByRole('button', { name: 'Create campaign' })
  expect(button).toBeDisabled()
  fireEvent.change(amount, { target: { value: '25' } })
  await waitFor(() => expect(button).toBeEnabled())
  fireEvent.click(button)
  expect(await screen.findByRole('status')).toHaveTextContent('17')
  expect(screen.getByLabelText('Survey campaign ID')).toHaveValue('17')
  expect(post).toHaveBeenCalledWith('/api/mcp/survey-campaigns', {
    campaign_key: 'winter-26',
    title: 'Winter survey',
    quota_units: 25,
  })
})

test('import rejects unverified payment status and preserves explicit manual credits', async () => {
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true } })
  render(<McpSurveySetup />)
  fireEvent.click(screen.getByText('Survey reward setup'))
  fireEvent.change(screen.getByLabelText('Survey campaign ID'), {
    target: { value: '17' },
  })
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
  render(<McpSurveySetup />)
  fireEvent.click(screen.getByText('Survey reward setup'))
  fireEvent.change(screen.getByLabelText('Survey campaign ID'), {
    target: { value: '17' },
  })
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
