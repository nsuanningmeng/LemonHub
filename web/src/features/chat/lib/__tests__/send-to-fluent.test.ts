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
import { expect, it, vi } from 'vitest'

import { sendToFluent } from '../send-to-fluent'

it.each(['sk-chosen-key', 'chosen-key'])(
  'sends %s to the FluentRead extension with one API key prefix',
  (key) => {
    const container = document.createElement('div')
    container.id = 'fluent-new-api-container'
    const receive = vi.fn()
    container.addEventListener('fluent:prefill', (event) => {
      if (event instanceof CustomEvent) receive(event.detail)
    })
    document.body.append(container)
    try {
      expect(sendToFluent(key, 'https://gateway.example')).toBe(true)
      expect(receive).toHaveBeenCalledWith({
        id: 'new-api',
        baseUrl: 'https://gateway.example',
        apiKey: 'sk-chosen-key',
      })
    } finally {
      container.remove()
    }
  }
)

it('returns false when the FluentRead extension is absent', () => {
  expect(sendToFluent('sk-chosen-key')).toBe(false)
})
