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
import { t } from 'i18next'

import { api } from '@/lib/api'
import {
  createServerError,
  requireServerSuccess,
} from '@/lib/server-error-message'
import { splitPlatform } from '@/lib/site'

import type { Balance, Invoice, InvoiceChange } from './types'

type Response<T> = { success: boolean; data: T }
type Counts = { pending: number; unconfirmed: number }
type Records = { items: Invoice[]; total: number }

const user = '/api/invoices'
const management = '/api/invoice-management'

export async function getCounts(): Promise<Counts> {
  const response = await api.get<Response<Counts>>(
    `${splitPlatform ? management : user}/counts`
  )
  return requireServerSuccess(response.data).data
}

export async function getBalance(): Promise<Balance> {
  const response = await api.get<Response<Balance>>(`${user}/balance`)
  return requireServerSuccess(response.data).data
}

export async function getInvoices(
  admin: boolean,
  page: number,
  size: number,
  status: string
): Promise<Records> {
  const response = await api.get<Response<Records>>(admin ? management : user, {
    params: { p: page, page_size: size, status: status || undefined },
  })
  return requireServerSuccess(response.data).data
}

async function download(invoice: Invoice): Promise<void> {
  const path = `${user}/${invoice.id}`
  const { data } = await api.get<Blob>(`${path}/pdf`, { responseType: 'blob' })
  if (data.type.startsWith('application/json')) {
    throw createServerError(JSON.parse(await data.text()))
  }
  if (data.type.split(';')[0] !== 'application/pdf' || !data.size) {
    throw new Error(t('Failed to download the invoice PDF.'))
  }
  const link = document.createElement('a')
  link.href = URL.createObjectURL(data)
  link.download = `invoice-${invoice.id}.pdf`
  document.body.append(link)
  try {
    link.click()
  } finally {
    link.remove()
    const revoke = URL.revokeObjectURL.bind(URL, link.href)
    window.setTimeout(revoke, 60_000)
  }
  if (!invoice.confirmed_at) {
    requireServerSuccess((await api.post(`${path}/confirm`)).data)
  }
}

export async function changeInvoice(change: InvoiceChange): Promise<void> {
  switch (change.kind) {
    case 'apply':
      requireServerSuccess((await api.post(user, change.request)).data)
      return
    case 'withdraw':
      requireServerSuccess(
        (await api.post(`${user}/${change.invoice.id}/withdraw`)).data
      )
      return
    case 'download':
      return download(change.invoice)
    case 'reject':
      requireServerSuccess(
        (
          await api.post(`${management}/${change.invoice.id}/reject`, {
            reason: change.reason,
          })
        ).data
      )
      return
    case 'issue':
    case 'pdf': {
      const data = new FormData()
      if (change.invoice_number) {
        data.append('invoice_number', change.invoice_number)
      }
      if (change.pdf) data.append('pdf', change.pdf)
      requireServerSuccess(
        (
          await api.post(
            `${management}/${change.invoice.id}/${change.kind}`,
            data
          )
        ).data
      )
    }
  }
}
