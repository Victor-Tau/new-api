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
export const ACCOUNT_PASSWORD_MAX_LENGTH = 128
export const PASSWORD_REQUIREMENTS =
  'Use 8–128 characters with a letter and a digit, plus mixed case or a special character.'
export const PASSWORD_COMBINATION =
  'Use a letter and a digit, plus mixed case or a special character.'

// Match unicode.IsLetter, IsDigit, IsLower, IsUpper, IsPunct and IsSymbol.
export function passwordComposition(password: string) {
  const lower = /\p{Ll}/u.test(password)
  const upper = /\p{Lu}/u.test(password)
  const letter = /\p{L}/u.test(password)
  const digit = /\p{Nd}/u.test(password)
  const symbol = /[\p{P}\p{S}]/u.test(password)
  return {
    lower,
    upper,
    digit,
    symbol,
    valid: letter && digit && ((lower && upper) || symbol),
  }
}

// Match the backend's Unicode character count without modifying the password.
export function countPasswordCharacters(password: string): number {
  return [...password].length
}

export const accountPasswordSchema = z
  .string()
  .refine((password) => {
    const length = countPasswordCharacters(password)
    return (
      length >= ACCOUNT_PASSWORD_MIN_LENGTH &&
      length <= ACCOUNT_PASSWORD_MAX_LENGTH
    )
  }, 'Password must contain between 8 and 128 characters.')
  .refine(
    (password) => passwordComposition(password).valid,
    PASSWORD_COMBINATION
  )
