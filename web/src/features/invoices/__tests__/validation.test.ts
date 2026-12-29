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
import { afterEach, expect, test } from 'vitest'

import { toIntlLocale } from '@/i18n/languages'

import {
  amountInput,
  cny,
  parseAmount,
  recipientSchema,
  reviewSchema,
} from '../lib/invoice'
import { createRecipientStore } from '../lib/recipient-store'
import type { Recipient } from '../types'

const recipient: Recipient = {
  title_type: 'organization',
  title: 'Lab',
  tax_id: '',
  email: '',
}

afterEach(() => {
  localStorage.clear()
})

test.each(['en', 'zhCN', 'not_a_locale'])(
  'CNY display preserves cent precision for %s',
  (lang) => {
    expect(cny(200029, toIntlLocale(lang))).toBe('¥2,000.29')
  }
)

test('custom and full amounts preserve cents up to the safe integer limit', () => {
  expect(parseAmount('500.01')).toBe(50001)
  expect(parseAmount('500.1')).toBe(50010)
  expect(parseAmount(amountInput(Number.MAX_SAFE_INTEGER))).toBe(
    Number.MAX_SAFE_INTEGER
  )
})

test.each(['', '-1', '1.234', '5e3', '90,000', '90071992547409.92'])(
  'invalid amount %s cannot become a request',
  (input) => {
    expect(parseAmount(input)).toBeNaN()
  }
)

test('organization can omit email and tax ID, but a company must supply its own tax ID', () => {
  expect(recipientSchema.safeParse(recipient).success).toBe(true)
  expect(
    recipientSchema.safeParse({ ...recipient, title_type: 'company' }).success
  ).toBe(false)
  expect(
    recipientSchema.safeParse({
      ...recipient,
      title_type: 'company',
      tax_id: '913101010123456789',
    }).success
  ).toBe(true)
})

test('empty and overlong titles and malformed details are rejected', () => {
  for (const invalid of [
    { title: ' ' },
    { title: '界'.repeat(201) },
    { tax_id: 'invalid' },
    { email: 'user@' },
  ]) {
    expect(
      recipientSchema.safeParse({ ...recipient, ...invalid }).success
    ).toBe(false)
  }
})

test('saving or deleting a title affects only its owner in this browser', () => {
  const store = createRecipientStore(11)
  store.getState().save(recipient)
  store.getState().save({ ...recipient, email: 'a@example.com' })
  expect(createRecipientStore(12).getState().recipients).toEqual([])
  const reloaded = createRecipientStore(11)
  expect(reloaded.getState().recipients).toEqual([
    { ...recipient, email: 'a@example.com' },
  ])
  reloaded.getState().remove(recipient)
  expect(createRecipientStore(11).getState().recipients).toEqual([])
})

test('issue allows optional number and PDF, while a later upload requires one PDF up to 5 MiB', () => {
  const blank = { invoice_number: '', reason: '' }
  expect(reviewSchema('issue').safeParse(blank).success).toBe(true)
  const attach = reviewSchema('pdf')
  expect(attach.safeParse(blank).success).toBe(false)
  const pdf = new File([new Uint8Array(5 * 1024 * 1024)], 'invoice.pdf')
  expect(attach.safeParse({ ...blank, pdf }).success).toBe(true)
  expect(
    attach.safeParse({ ...blank, pdf: new File([pdf, 'x'], 'invoice.pdf') })
      .success
  ).toBe(false)
  expect(
    attach.safeParse({ ...blank, pdf: new File([pdf], 'notes.txt') }).success
  ).toBe(false)
})
