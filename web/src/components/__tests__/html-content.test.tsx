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
import { render } from '@testing-library/react'
import { expect, test, vi } from 'vitest'

import { HtmlContent } from '../html-content'

// DOMPurify returns null for a failed DOM or fragment parse.
vi.mock('dompurify', () => ({ default: { sanitize: () => null } }))

test.each(['document', 'embedded'] as const)(
  'a failed %s parse renders no untrusted content',
  (variant) => {
    const { container } = render(
      <HtmlContent content='<b>unparsed</b>' variant={variant} />
    )
    expect(container.querySelector('b')).toBeNull()
    expect(container).not.toHaveTextContent('unparsed')
    if (variant === 'document') {
      expect(container.querySelector('iframe')).toHaveAttribute('srcdoc', '')
    }
  }
)
