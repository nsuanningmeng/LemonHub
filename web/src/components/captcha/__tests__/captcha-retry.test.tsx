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
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { StrictMode } from 'react'
import { afterEach, expect, test, vi } from 'vitest'

import { Geetest } from '../geetest'
import { TencentCaptchaWidget } from '../tencent'
import { Turnstile } from '../turnstile'

function getScript(selector: string) {
  const script = document.querySelector<HTMLScriptElement>(selector)
  if (!script) throw new Error(`Missing SDK script ${selector}`)
  return script
}

afterEach(() => {
  cleanup()
  delete window.initGeetest4
  delete window.turnstile
  delete window.TencentCaptcha
  document
    .querySelectorAll('#geetest-gt4, #cf-turnstile, #tencent-captcha-global')
    .forEach((script) => script.remove())
})

test.each(['geetest', 'turnstile'] as const)(
  '%s recovers from a failed SDK download without refreshing the form',
  async (provider) => {
    const user = userEvent.setup()
    const onVerify = vi.fn()
    const onExpire = vi.fn()
    const isGeetest = provider === 'geetest'
    const selector = isGeetest ? '#geetest-gt4' : '#cf-turnstile'
    render(
      <StrictMode>
        {isGeetest ? (
          <Geetest captchaId='site' onVerify={onVerify} onExpire={onExpire} />
        ) : (
          <Turnstile siteKey='site' onVerify={onVerify} onExpire={onExpire} />
        )}
      </StrictMode>
    )

    const first = getScript(selector)
    fireEvent.error(first)
    // The check-in dialog remounts on expiry. A failed download must wait
    // for the user to retry, not trigger another request automatically.
    expect(onExpire).not.toHaveBeenCalled()
    await user.click(await screen.findByRole('button', { name: 'Retry' }))
    expect(first).not.toBeInTheDocument()
    expect(onVerify).not.toHaveBeenCalled()
    expect(document.querySelectorAll(selector)).toHaveLength(1)

    if (isGeetest) {
      window.initGeetest4 = (_, init) =>
        init({
          onSuccess: (callback) => callback(),
          getValidate: () => ({ lot_number: 'fresh' }),
          onError: () => {},
          appendTo: () => {},
        })
    } else {
      window.turnstile = {
        render: (_, options) => {
          const verify = options.callback as (token: string) => void
          verify('fresh')
        },
      }
    }
    fireEvent.load(getScript(selector))
    expect(onVerify).toHaveBeenCalledExactlyOnceWith(
      isGeetest ? '{"lot_number":"fresh"}' : 'fresh'
    )
  }
)

test('Tencent reopens the challenge after the first download fails', async () => {
  const user = userEvent.setup()
  const onVerify = vi.fn()
  render(<TencentCaptchaWidget appId='site' onVerify={onVerify} />)
  const start = screen.getByRole('button')
  await user.click(start)
  const first = getScript('#tencent-captcha-global')
  fireEvent.error(first)
  await user.click(await screen.findByRole('button', { name: 'Retry' }))
  expect(first).not.toBeInTheDocument()
  expect(onVerify).not.toHaveBeenCalled()
  const result = { ret: 0, ticket: 'fresh', randstr: 'random' }
  window.TencentCaptcha = class {
    show: () => void
    constructor(
      _container: HTMLElement,
      _id: string,
      verify: (value: typeof result) => void
    ) {
      this.show = () => verify(result)
    }
  }
  fireEvent.load(getScript('#tencent-captcha-global'))
  await screen.findByRole('button', { name: 'Verification passed' })
  expect(onVerify).toHaveBeenCalledExactlyOnceWith(
    '{"ticket":"fresh","randstr":"random"}'
  )
})

test('the Tencent trigger grows and wraps long translated labels on narrow screens', () => {
  render(<TencentCaptchaWidget appId='site' onVerify={vi.fn()} />)
  expect(screen.getByRole('button')).toHaveClass('h-auto', 'whitespace-normal')
})

test('a script that fails with the widget closed is retried when it reopens', () => {
  const onExpire = vi.fn()
  const first = render(
    <Turnstile siteKey='site' onVerify={vi.fn()} onExpire={onExpire} />
  )
  const pending = getScript('#cf-turnstile')
  first.unmount()
  fireEvent.error(pending)
  expect(onExpire).not.toHaveBeenCalled()

  render(<Turnstile siteKey='site' onVerify={vi.fn()} />)
  expect(getScript('#cf-turnstile')).not.toBe(pending)
})
