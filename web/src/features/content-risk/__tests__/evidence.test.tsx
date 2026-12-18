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
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { Evidence } from '../components/evidence'
import { event, response } from './fixtures'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

test('evidence paging keeps Unicode and whitespace intact and never interprets markup', async () => {
  const text = '  <img src=x onerror=alert(1)> 🔎\n'.padEnd(64000, 'a')
  const size = new TextEncoder().encode(text).length
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValueOnce(response({ text, next: size, total: size + 4 }))
    .mockResolvedValueOnce(
      response({ text: 'tail', next: size + 4, total: size + 4 })
    )
  render(<Evidence event={event} allowed />)
  const original = await screen.findByLabelText('Request text')
  expect(original.textContent).toBe(text)
  expect(original.querySelector('img')).toBeNull()
  expect(original).toHaveClass(
    'whitespace-pre-wrap',
    'wrap-anywhere',
    'overflow-y-auto'
  )
  fireEvent.change(screen.getByLabelText('Find in this section'), {
    target: { value: '🔎' },
  })
  expect(original.querySelector('mark')).toHaveTextContent('🔎')
  fireEvent.click(screen.getByRole('button', { name: 'Next section' }))
  await waitFor(() =>
    expect(screen.getByLabelText('Request text').textContent).toBe('tail')
  )
  expect(get.mock.calls.at(-1)?.[1]?.params).toEqual({
    site_id: 3,
    offset: size,
    limit: 65536,
  })
  expect(screen.getByRole('button', { name: 'Next section' })).toBeDisabled()
})

test('copy requests a separate audited full read and writes only the original text', async () => {
  const user = userEvent.setup()
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValueOnce(response({ text: 'frag', next: 4, total: 11 }))
    .mockResolvedValueOnce(response('frag\n  text'))
  const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
  render(<Evidence event={event} allowed />)
  await user.click(
    await screen.findByRole('button', { name: 'Copy full request' })
  )
  await waitFor(() => expect(copy).toHaveBeenCalledWith('frag\n  text'))
  expect(get.mock.calls.at(-1)?.[1]?.params).toEqual({ site_id: 3, copy: 1 })
})

test.each([
  ['expired', 'Evidence has been deleted'],
  ['missing', 'Evidence not saved'],
  ['none', 'No evidence retained'],
])('when evidence is %s it is never fetched', (evidence_status, label) => {
  const get = vi.spyOn(api, 'get')
  render(<Evidence event={{ ...event, evidence_status }} allowed />)
  expect(screen.getByText(label, { exact: false })).toBeVisible()
  expect(get).not.toHaveBeenCalled()
})

test('closing during a read cancels evidence loading', () => {
  const get = vi
    .spyOn(api, 'get')
    .mockImplementation(() => new Promise(() => {}))
  const view = render(<Evidence event={event} allowed />)
  expect(screen.getByRole('status')).toBeVisible()
  view.unmount()
  expect(get.mock.calls[0]?.[1]?.signal?.aborted).toBe(true)
})

test.each(['close', 'revoke'])(
  'pending clipboard data is discarded on %s even when the server completes the read',
  async (action) => {
    const user = userEvent.setup()
    const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
    let resolve!: (data: ReturnType<typeof response>) => void
    const get = vi
      .spyOn(api, 'get')
      .mockResolvedValueOnce(response({ text: 'frag', next: 4, total: 11 }))
      .mockImplementationOnce(
        () =>
          new Promise((done) => {
            resolve = done
          })
      )
    const view = render(<Evidence event={event} allowed />)
    await user.click(
      await screen.findByRole('button', { name: 'Copy full request' })
    )
    const signal = get.mock.calls.at(-1)?.[1]?.signal
    if (action === 'revoke') {
      view.rerender(<Evidence event={event} allowed={false} />)
      expect(screen.queryByLabelText('Request text')).toBeNull()
    } else {
      view.unmount()
    }
    expect(signal?.aborted).toBe(true)
    await act(async () => {
      resolve(response('sensitive'))
    })
    expect(copy).not.toHaveBeenCalled()
  }
)

test('switching records clears the prior payload and restarts from the first evidence section', async () => {
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValueOnce(response({ text: 'first', next: 5, total: 11 }))
    .mockResolvedValueOnce(response({ text: 'second', next: 11, total: 11 }))
    .mockResolvedValueOnce(response({ text: 'new', next: 3, total: 3 }))
  const view = render(<Evidence event={event} allowed />)
  fireEvent.click(await screen.findByRole('button', { name: 'Next section' }))
  await screen.findByText('second')
  view.rerender(<Evidence event={{ ...event, id: event.id + 1 }} allowed />)
  expect(screen.queryByText('second')).toBeNull()
  await screen.findByText('new')
  expect(get.mock.calls.at(-1)?.[1]?.params).toEqual({
    offset: 0,
    site_id: event.site_id,
    limit: 65536,
  })
})
