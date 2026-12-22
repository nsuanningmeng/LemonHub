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

import { buildAstrLinkImportUrl } from '../astrlink'

const provider = {
  origin: 'https://sub.example.com:3001',
  name: 'Acme & Co',
  key: 'sk-key-123',
  models: ['chat-example', 'chat-example', 'bad,model', 'text-test'],
}

test('the provider link encodes the current site, key, and distinct supported model names', () => {
  const url = new URL(buildAstrLinkImportUrl(provider) ?? '')
  expect(url.protocol).toBe('astrlink:')
  expect(url.host).toBe('v1')
  expect(url.pathname).toBe('/providers/import')
  expect(Object.fromEntries(url.searchParams)).toEqual({
    kind: 'newapi',
    base_url: provider.origin,
    name: provider.name,
    api_key: provider.key,
    models: 'chat-example,text-test',
  })
})

test.each([
  'http://example.com',
  'javascript:alert(1)',
  'https://name@example.com',
  'https://example.com?path=secret',
  'https://example.com/custom',
  'null',
])('an untrusted provider origin %s cannot create an import link', (origin) => {
  expect(buildAstrLinkImportUrl({ ...provider, origin })).toBeNull()
})

test('invalid keys fail closed while a long optional model list is omitted', () => {
  expect(buildAstrLinkImportUrl({ ...provider, key: 'sk-' })).toBeNull()
  expect(buildAstrLinkImportUrl({ ...provider, key: 'sk-abc\nxyz' })).toBeNull()
  expect(
    buildAstrLinkImportUrl({ ...provider, key: `sk-${'x'.repeat(16384)}` })
  ).toBeNull()
  const url = new URL(
    buildAstrLinkImportUrl({
      ...provider,
      name: '🍋'.repeat(160),
      models: Array.from({ length: 150 }, (_, i) => i + 'm'.repeat(247)),
    }) ?? ''
  )
  expect(url.searchParams.has('models')).toBe(false)
  expect([...(url.searchParams.get('name') ?? '')]).toHaveLength(128)
})
