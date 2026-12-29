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
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { changeInvoice } from '../api'
import type { Invoice } from '../types'

const invoice: Invoice = {
  id: 8,
  user_id: 11,
  title_type: 'individual',
  title: 'Alex',
  tax_id: '',
  email: '',
  amount_cents: 60000,
  created_at: 1800000000,
  status: 'issued',
  reason: '',
  reviewed_at: 1800000001,
  reviewer_id: 7,
  invoice_number: '',
  has_pdf: true,
  confirmed_at: 0,
}

afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

test('a PDF is confirmed separately after the browser dispatches the download', async () => {
  vi.stubGlobal(
    'URL',
    Object.assign(class extends URL {}, {
      createObjectURL: vi.fn(() => 'blob:invoice'),
      revokeObjectURL: vi.fn(),
    })
  )
  const events: string[] = []
  vi.spyOn(api, 'get').mockResolvedValue({
    data: new Blob(['%PDF-1.7\n%%EOF'], { type: 'application/pdf' }),
  })
  vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (
    this: HTMLAnchorElement
  ) {
    events.push(this.download)
  })
  vi.spyOn(api, 'post').mockImplementation(async (url) => {
    events.push(url)
    return { data: { success: true } }
  })
  await changeInvoice({ kind: 'download', invoice })
  expect(events).toEqual(['invoice-8.pdf', '/api/invoices/8/confirm'])
})

test('a non-PDF response never confirms a download', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: new Blob(['error'], { type: 'text/html' }),
  })
  const post = vi.spyOn(api, 'post')
  await expect(changeInvoice({ kind: 'download', invoice })).rejects.toThrow()
  expect(post).not.toHaveBeenCalled()
})
