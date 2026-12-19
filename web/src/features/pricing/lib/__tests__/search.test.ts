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

import { filterBySearch } from '../filters'

const shared = {
  quota_type: 0,
  model_ratio: 1,
  completion_ratio: 1,
  enable_groups: ['default'],
}
const image = {
  ...shared,
  id: 1,
  model_name: 'paint',
  supported_endpoint_types: ['image-generation'],
}
const text = { ...shared, id: 2, model_name: 'chat' }

test('searching by endpoint ignores surrounding whitespace and matches only supported models', () => {
  expect(filterBySearch([image, text], ' IMAGE-Generation ')).toEqual([image])
})

test('a whitespace-only search leaves the catalog unchanged', () => {
  expect(filterBySearch([image, text], ' \t ')).toEqual([image, text])
})
