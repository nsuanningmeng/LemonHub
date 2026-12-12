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
import { z } from 'zod'

export const ACCOUNT_PASSWORD_MIN_LENGTH = 8
export const ACCOUNT_PASSWORD_MAX_LENGTH = 20
export type PasswordLengthState =
  | 'empty'
  | 'too-short'
  | 'too-long'
  | 'too-many-bytes'
  | 'valid'

// Setup historically disregards outer whitespace only for the minimum length.
export function getPasswordCharacterCount(password: string, setup = false) {
  return [...(setup ? password.trim() : password)].length
}

// User validation counts Unicode characters. Initial setup has no 20-character
// limit, but bcrypt rejects more than 72 UTF-8 bytes on every write.
export function getPasswordLengthState(
  password: string,
  setup = false
): PasswordLengthState {
  if (!password) return 'empty'
  const count = getPasswordCharacterCount(password, setup)
  if (count < ACCOUNT_PASSWORD_MIN_LENGTH) return 'too-short'
  if (!setup && count > ACCOUNT_PASSWORD_MAX_LENGTH) return 'too-long'
  if (new TextEncoder().encode(password).length > 72) return 'too-many-bytes'
  return 'valid'
}

export function passwordErrorMessage(
  state: PasswordLengthState,
  setup = false
): string {
  if (state === 'too-many-bytes') {
    return 'Password must not exceed 72 UTF-8 bytes'
  }
  return setup
    ? 'Password must be at least 8 characters'
    : 'Password must be between 8 and 20 characters'
}

export const accountPasswordSchema = z
  .string()
  .superRefine((password, context) => {
    const state = getPasswordLengthState(password)
    if (state !== 'valid') {
      context.addIssue({
        code: 'custom',
        message:
          state === 'empty'
            ? 'Please enter your password'
            : passwordErrorMessage(state),
      })
    }
  })
