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
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { expect, test } from 'vitest'

import { api } from '@/lib/api'

import type { Probe } from '../types'
import { data, openPage, path, setupCapabilityPage } from './management-fixture'

setupCapabilityPage()

const probe: Probe = {
  id: 10,
  profile_id: 4,
  channel_id: 5,
  reason: 'manual',
  result: 'protocol_unsupported',
  target: 8192,
  reserved_tokens: 12000,
  tokens: 128,
  started_at: 1730000000,
  finished_at: 1730000001,
  instruction: false,
  head: false,
  middle: false,
  tail: false,
}

test('a routed success identifies the client, probe ingress and upstream separately from older diagnostic probes', async () => {
  data.profiles[0].protocol_selection = {
    status: 'ready',
    upstream_protocol: 'gemini',
    probe_ingress: 'responses',
    source: 'relay',
    succeeded_at: 1740000000,
  }
  data.history = [
    {
      ...probe,
      result: 'overflow',
      reason: 'anomaly',
      probe_ingress: 'chat',
      upstream_protocol: 'claude',
      protocol_source: 'health_check',
      diagnostic_only: true,
    },
  ]
  const user = await openPage()
  fireEvent.change(screen.getByRole('searchbox'), {
    target: { value: 'gemini' },
  })
  expect(screen.getByText('Upstream protocol · Gemini')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Details' }))
  const dialog = within(await screen.findByRole('dialog'))
  expect(dialog.getByText('Client protocol')).toBeVisible()
  expect(dialog.getByText('Chat Completions')).toBeVisible()
  expect(dialog.getByText('Observed ingress protocol')).toBeVisible()
  expect(dialog.getByText('Responses')).toBeVisible()
  expect(dialog.getByText('Gemini')).toBeVisible()
  expect(dialog.getByText('Routed request')).toBeVisible()
  expect(dialog.getByText('Successful response')).toBeVisible()
  expect(dialog.getByText(/^2025-02-/)).toBeVisible()
  expect(dialog.getByText(/Automatic probes wait/)).toHaveTextContent(
    /this model and route/
  )
  expect(
    dialog.getByText(/Probe ingress · Chat Completions/)
  ).toHaveTextContent(
    /Upstream protocol · Claude Messages.*Protocol source · Channel health check/
  )
  expect(dialog.getByText(/Diagnostic only/)).toHaveTextContent(
    /does not change request protection thresholds/
  )
  expect(api.post).not.toHaveBeenCalled()
})

test.each([
  { strategy: 'monitor', misses: undefined, warn: true },
  { strategy: 'auto', misses: 0, warn: true },
  { strategy: 'monitor', misses: 1, warn: false },
  { strategy: 'auto', misses: 1, warn: false },
  { strategy: 'reject', misses: 0, warn: false },
] as const)(
  'manual probe with another ingress and $strategy (misses=$misses) shows a diagnostic warning when eligible (expected $warn)',
  async ({ strategy, misses, warn }) => {
    data.profiles[0].strategy = strategy
    data.profiles[0].probe_misses = misses
    data.profiles[0].protocol_selection = {
      status: 'ready',
      upstream_protocol: 'claude',
      probe_ingress: 'responses',
      source: 'probe',
    }
    const user = await openPage()
    await user.click(screen.getByRole('button', { name: 'Run probe' }))
    const dialog = within(await screen.findByRole('alertdialog'))
    expect(dialog.getByText('Probe')).toBeVisible()
    expect(dialog.getByText('Claude Messages')).toBeVisible()
    expect(
      dialog.getByText(/scheduler checks protocol compatibility/)
    ).toHaveTextContent(/never trigger paid retries/)
    const warning = dialog.queryByText(/for diagnostics only/)
    if (warn) expect(warning).toBeVisible()
    else expect(warning).not.toBeInTheDocument()
    expect(api.post).not.toHaveBeenCalled()
  }
)

test('unknown compatibility allows one explicit manual probe on the configured route', async () => {
  data.profiles[0].protocol_selection = { status: 'unknown' }
  const user = await openPage()
  expect(screen.getByText(/Awaiting a compatible response/)).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Run probe' }))
  const dialog = within(await screen.findByRole('alertdialog'))
  expect(dialog.getByText(/configured route/)).toHaveTextContent(
    /without trying other protocols/
  )
  expect(dialog.queryByText('Successful response')).not.toBeInTheDocument()
  expect(api.post).not.toHaveBeenCalled()
  await user.click(dialog.getByRole('button', { name: 'Run probe' }))
  await waitFor(() =>
    expect(api.post).toHaveBeenCalledWith(
      `${path}/4/probe`,
      { config_version: 3 },
      expect.anything()
    )
  )
  expect(api.post).toHaveBeenCalledTimes(1)
})

test('explicit incompatibility stops manual probes and shows the rejection time and recovery condition', async () => {
  data.profiles[0].protocol_selection = {
    status: 'unsupported',
    upstream_protocol: 'responses',
    unsupported_at: 1740000000,
  }
  const user = await openPage()
  const run = screen.getByRole('button', { name: 'Run probe' })
  expect(run).toBeDisabled()
  await user.click(run)
  expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Details' }))
  const dialog = within(await screen.findByRole('dialog'))
  expect(
    dialog.getByText(/Unsupported protocol · Responses · 2025-02-/)
  ).toBeVisible()
  expect(dialog.getByText(/before probing can resume/)).toBeVisible()
  expect(dialog.queryByText('Successful response')).not.toBeInTheDocument()
  expect(api.post).not.toHaveBeenCalled()
})

test('history distinguishes provider and transport failures without treating them as recall failures', async () => {
  data.history = [
    'protocol_unsupported',
    'rate_limited',
    'timeout',
    'upstream_error',
    'auth_error',
    'model_unavailable',
  ].map((result, id) => ({ ...probe, result, id, protocol_source: 'manual' }))
  const user = await openPage()
  await user.click(screen.getByRole('button', { name: 'Details' }))
  const dialog = within(await screen.findByRole('dialog'))
  for (const label of [
    'Unsupported protocol',
    'Rate Limited',
    'Probe timed out',
    'Upstream error',
    'Authentication failed',
    'Model unavailable',
  ]) {
    expect(dialog.getByText(`${label} · Manual`)).toBeVisible()
  }
  expect(dialog.getAllByText('Protocol source · Manual')).toHaveLength(6)
  expect(dialog.queryByText(/Instruction · Failed/)).not.toBeInTheDocument()
  expect(dialog.queryByText(/Diagnostic only/)).not.toBeInTheDocument()
})
