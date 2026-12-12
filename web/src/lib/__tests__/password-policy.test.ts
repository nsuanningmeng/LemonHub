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

import { evaluatePasswordStrength } from '@/components/password-strength-utils'
import { registerFormSchema } from '@/features/auth/constants'

test.each([
  ['7 Unicode characters', '🔒'.repeat(7), false],
  ['8 Unicode characters', '🔒'.repeat(8), true],
  ['20 characters', '界'.repeat(20), true],
  ['21 characters', 'a'.repeat(21), false],
  ['72 UTF-8 bytes', '🔒'.repeat(18), true],
  ['76 UTF-8 bytes', '🔒'.repeat(19), false],
  ['a common password', 'Password123!', true],
])(
  'the registration form and strength feedback agree on %s',
  (_name, password, accepted) => {
    const result = registerFormSchema.safeParse({
      username: 'user',
      password,
      confirmPassword: password,
    })
    expect(result.success).toBe(accepted)
    if (result.success) expect(result.data.password).toBe(password)
    expect(evaluatePasswordStrength(password).meetsRequirements).toBe(accepted)
  }
)

test.each(['Password123!', 'QWERTYUI', '12345678', '87654321', 'aaaaaaaa'])(
  'a guessable password %s receives a warning without blocking submission',
  (password) => {
    expect(evaluatePasswordStrength(password)).toMatchObject({
      guessable: true,
      meetsRequirements: true,
      score: 1,
    })
  }
)

test.each(['Dragonfly forest', 'Forest1234!', 'liberty bell tree'])(
  'a password containing %s as part of a phrase is not marked as a common password',
  (password) => {
    expect(evaluatePasswordStrength(password).guessable).toBe(false)
  }
)

test('the setup meter accepts a long passphrase and respects the bcrypt byte limit', () => {
  expect(
    evaluatePasswordStrength('correct horse battery staple', true)
  ).toMatchObject({ meetsRequirements: true, score: 4 })
  expect(evaluatePasswordStrength('x'.repeat(73), true).lengthState).toBe(
    'too-many-bytes'
  )
})

test('setup still excludes leading and trailing spaces from the minimum length', () => {
  expect(evaluatePasswordStrength('  seven  ', true)).toMatchObject({
    meetsRequirements: false,
    characterCount: 5,
  })
  expect(evaluatePasswordStrength('  12345678  ', true).meetsRequirements).toBe(
    true
  )
})
