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

import { formatNumber } from '@/lib/format'

import type { Balance, Invoice, Recipient, Review } from '../types'

// Stripe CNY payments are independent of the wallet's configured display currency.
export function cny(cents: number, locale: string | undefined): string {
  const whole = Math.floor(cents / 100)
  return `¥${formatNumber(whole, locale)}.${String(cents % 100).padStart(2, '0')}`
}

export function amountInput(cents: number): string {
  const whole = Math.floor(cents / 100)
  const remainder = cents % 100
  return remainder
    ? `${whole}.${String(remainder).padStart(2, '0')}`
    : String(whole)
}

export function parseAmount(input: string): number {
  if (!/^\d+(?:\.\d{1,2})?$/.test(input)) return Number.NaN
  const [whole, fraction = ''] = input.split('.')
  const cents = Number(whole + fraction.padEnd(2, '0'))
  return Number.isSafeInteger(cents) ? cents : Number.NaN
}

export const recipientSchema = z
  .object({
    title_type: z.enum(['individual', 'company', 'organization']),
    title: z
      .string()
      .trim()
      .refine(
        (v) => v.length > 0 && [...v].length <= 200 && !/\p{Cc}/u.test(v),
        'Enter the full invoice title in up to 200 characters.'
      ),
    tax_id: z
      .string()
      .trim()
      .regex(
        /^(?:[a-zA-Z0-9]{15,20})?$/,
        'Use 15 to 20 letters or digits for the tax ID.'
      ),
    email: z
      .string()
      .trim()
      .refine(
        (v) => !v || (v.length <= 254 && z.email().safeParse(v).success),
        'Enter a valid email address.'
      ),
  })
  .refine((v) => v.title_type !== 'company' || !!v.tax_id, {
    path: ['tax_id'],
    message: 'A company tax ID is required.',
  })

export function requestSchema(balance: Balance) {
  return recipientSchema.safeExtend({
    amount: z
      .string()
      .trim()
      .refine((v) => {
        const amount = parseAmount(v)
        return (
          amount >= balance.minimum_cents && amount <= balance.available_cents
        )
      }, 'Enter an amount within the available range with up to two decimal places.'),
  })
}

export function requestValues(
  previous?: Invoice
): Recipient & { amount: string } {
  return {
    amount: previous ? amountInput(previous.amount_cents) : '',
    title_type: previous?.title_type ?? 'individual',
    title: previous?.title ?? '',
    tax_id: previous?.tax_id ?? '',
    email: previous?.email ?? '',
  }
}

export function reviewSchema(action: Review) {
  return z
    .object({
      invoice_number: z
        .string()
        .trim()
        .regex(
          /^(?:\d{8}|\d{20})?$/,
          'Enter 8 or 20 digits or leave the invoice number blank.'
        ),
      reason: z
        .string()
        .trim()
        .refine(
          (v) => action !== 'reject' || (v.length > 0 && [...v].length <= 500),
          'Enter a reason in up to 500 characters.'
        ),
      pdf: z
        .file()
        .refine(
          (file) =>
            /\.pdf$/i.test(file.name) &&
            file.size > 0 &&
            file.size <= 5 * 1024 * 1024,
          'Select a non-empty PDF up to 5 MiB.'
        )
        .optional(),
    })
    .refine((values) => action !== 'pdf' || !!values.pdf, {
      path: ['pdf'],
      message: 'Select a PDF.',
    })
}
