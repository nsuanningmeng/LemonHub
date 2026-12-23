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
import { cleanup, render, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'

import { ThemeProvider } from '@/context/theme-provider'

import { Altcha } from '../altcha'
import { Geetest } from '../geetest'
import { Turnstile } from '../turnstile'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  localStorage.clear()
})

test('Turnstile passes flexible sizing and active dark theme to Cloudflare widget', async () => {
  const renderFn = vi.fn(
    (_el: HTMLElement, _opts: Record<string, unknown>) => 'widget-dark-1'
  )
  const removeFn = vi.fn()
  vi.stubGlobal('turnstile', { render: renderFn, remove: removeFn })

  render(
    <ThemeProvider defaultTheme='dark'>
      <Turnstile siteKey='site-key-1' onVerify={() => {}} />
    </ThemeProvider>
  )

  await waitFor(() =>
    expect(renderFn).toHaveBeenCalledWith(
      expect.any(HTMLElement),
      expect.objectContaining({
        sitekey: 'site-key-1',
        theme: 'dark',
        size: 'flexible',
      })
    )
  )
  const hostEl = renderFn.mock.calls[0]?.[0]
  expect(hostEl).toHaveClass('w-full', 'min-w-0')
})

test('GeeTest passes 100% width and popup product option without fixed overflow', async () => {
  const initGeetest4 = vi.fn()
  vi.stubGlobal('initGeetest4', initGeetest4)

  const { container } = render(
    <Geetest captchaId='gt-id-1' product='popup' onVerify={() => {}} />
  )

  await waitFor(() =>
    expect(initGeetest4).toHaveBeenCalledWith(
      expect.objectContaining({
        captchaId: 'gt-id-1',
        product: 'popup',
        width: '100%',
      }),
      expect.any(Function)
    )
  )
  expect(container.firstElementChild).toHaveClass('w-full', 'min-w-0')
})

test('Altcha renders full-width block custom element', () => {
  const { container } = render(<Altcha onVerify={() => {}} />)
  const widget = container.querySelector('altcha-widget')
  expect(widget).toBeInTheDocument()
  expect(widget).toHaveClass('block', 'w-full', 'min-w-0')
})
