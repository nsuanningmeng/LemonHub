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
import { afterEach, expect, it, vi } from 'vitest'

import { cloneTemplate, RULE_TEMPLATES } from '../constants'

afterEach(() => vi.unstubAllGlobals())

it.each([true, false])(
  'appending a Codex rule keeps nested overrides independent (structuredClone available: %s)',
  (available) => {
    if (!available) vi.stubGlobal('structuredClone', undefined)

    const source = RULE_TEMPLATES.codexCli
    const copy = cloneTemplate(source)
    expect(copy).toEqual(source)
    expect(copy.key_sources[0]).not.toBe(source.key_sources[0])
    expect(copy.param_override_template?.operations).not.toBe(
      source.param_override_template?.operations
    )
  }
)
