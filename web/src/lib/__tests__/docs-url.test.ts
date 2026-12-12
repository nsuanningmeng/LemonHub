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
import { expect, test } from 'vitest'

import { DEFAULT_DOCS_URL } from '@/lib/constants'

import { resolveDocsUrl } from '../content-format'

test.each(['/guide?lang=zh#models', 'https://docs.example.com/start'])(
  'preserves the configured documentation link %s',
  (link) => {
    expect(resolveDocsUrl(link)).toBe(link)
  }
)

test.each([
  undefined,
  '',
  '/\n/[',
  '//example.com',
  '/\\example.com',
  'javascript:void(0)',
])('falls back to the public documentation for %s', (link) => {
  expect(resolveDocsUrl(link)).toBe(DEFAULT_DOCS_URL)
})
