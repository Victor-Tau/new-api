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
export type Balance = {
  paid_cents: number
  refunded_cents: number
  issued_cents: number
  pending_cents: number
  available_cents: number
  minimum_cents: number
  version: string
}

export type Recipient = {
  title_type: 'individual' | 'company' | 'organization'
  title: string
  tax_id: string
  email: string
}

export type Invoice = Recipient & {
  id: number
  user_id: number
  amount_cents: number
  status: 'pending' | 'issued' | 'rejected' | 'withdrawn'
  created_at: number
  reviewed_at: number
  reviewer_id: number
  reason: string
  invoice_number: string
  has_pdf: boolean
  confirmed_at: number
}

export type Review = 'issue' | 'reject' | 'pdf'
export type InvoiceAction = Review | 'apply' | 'withdraw' | 'download'
export type InvoiceChange =
  | {
      kind: 'apply'
      request: Recipient & { amount_cents: number; version: string }
    }
  | { kind: 'withdraw' | 'download'; invoice: Invoice }
  | {
      kind: Review
      invoice: Invoice
      invoice_number: string
      reason: string
      pdf?: File
    }
