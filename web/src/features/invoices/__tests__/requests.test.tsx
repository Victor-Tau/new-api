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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { InvoiceManagement, Invoices } from '..'
import type { Balance, Invoice } from '../types'

const request: Invoice = {
  id: 6,
  user_id: 11,
  title_type: 'individual',
  title: 'Alex',
  tax_id: '',
  email: '',
  amount_cents: 60000,
  created_at: 1800000000,
  status: 'pending',
  reason: '',
  reviewed_at: 0,
  reviewer_id: 0,
  invoice_number: '',
  has_pdf: false,
  confirmed_at: 0,
}

afterEach(() => {
  cleanup()
  useAuthStore.getState().auth.reset()
  vi.restoreAllMocks()
})

function renderPage(items: Invoice[], admin = false) {
  const balance: Balance = {
    paid_cents: 200000,
    issued_cents: 50000,
    pending_cents: 60000,
    minimum_cents: 50000,
    available_cents: 90000,
    version: 'first',
  }
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/invoices/balance') {
      return { data: { success: true, data: { ...balance } } }
    }
    if (url === '/api/invoices/counts') {
      return { data: { success: true, data: { pending: 1, unconfirmed: 0 } } }
    }
    if (url === (admin ? '/api/invoice-management' : '/api/invoices')) {
      return { data: { success: true, data: { total: items.length, items } } }
    }
    throw new Error('Unexpected request')
  })
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true } })
  useAuthStore
    .getState()
    .auth.setUser({ id: 11, username: 'Alex', role: admin ? 10 : 1 })
  render(
    <QueryClientProvider client={client}>
      {admin ? <InvoiceManagement /> : <Invoices />}
    </QueryClientProvider>
  )
  return { user: userEvent.setup(), balance, get, post }
}

test('a stale application keeps its draft but requires review of the new allowance before resubmitting', async () => {
  const { user, balance, post } = renderPage([])
  expect(await screen.findByText('No invoice requests')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Request invoice' }))
  const dialog = within(await screen.findByRole('dialog'))
  expect(dialog.getByRole('button', { name: '2,000' })).toBeDisabled()
  await user.click(dialog.getByRole('button', { name: 'All available' }))
  expect(dialog.getByLabelText('Invoice amount (CNY)')).toHaveValue('900')
  await user.type(dialog.getByLabelText('Invoice title'), 'Alex')
  const submit = dialog.getByRole('button', { name: 'Submit request' })
  balance.version = 'second'
  balance.available_cents = 70001
  post.mockResolvedValueOnce({
    data: { success: false, message: 'Allowance changed' },
  })
  await user.click(submit)
  const accept = await dialog.findByRole('button', {
    name: 'Use updated allowance',
  })
  expect(post).toHaveBeenCalledWith(
    '/api/invoices',
    expect.objectContaining({ amount_cents: 90000, version: 'first' })
  )
  expect(submit).toBeDisabled()
  await user.click(accept)
  await user.click(dialog.getByRole('button', { name: 'All available' }))
  await user.click(submit)
  await waitFor(() =>
    expect(post).toHaveBeenLastCalledWith('/api/invoices', {
      title_type: 'individual',
      title: 'Alex',
      tax_id: '',
      email: '',
      amount_cents: 70001,
      version: 'second',
    })
  )
})

test('returned requests prefill editable details and expose the reason', async () => {
  const { user } = renderPage([
    { ...request, status: 'rejected', reason: 'Please correct the title.' },
  ])
  await user.click(await screen.findByRole('button', { name: 'Reapply' }))
  const dialog = within(await screen.findByRole('dialog'))
  expect(dialog.getByText('Please correct the title.')).toBeVisible()
  expect(dialog.getByLabelText('Invoice title')).toHaveValue('Alex')
  expect(dialog.getByLabelText('Invoice amount (CNY)')).toHaveValue('600')
})

test('withdrawing a pending request requires confirmation and only targets that request', async () => {
  const { user, post } = renderPage([request])
  await user.click(await screen.findByRole('button', { name: 'Withdraw' }))
  const dialog = within(await screen.findByRole('alertdialog'))
  expect(post).not.toHaveBeenCalled()
  await user.click(dialog.getByRole('button', { name: 'Withdraw' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith('/api/invoices/6/withdraw')
  )
})

test('finance starts on pending requests and must supply a reason to return one', async () => {
  const { user, get, post } = renderPage([request], true)
  await user.click(
    await screen.findByRole('button', { name: 'Return request' })
  )
  expect(get).toHaveBeenCalledWith(
    '/api/invoice-management',
    expect.objectContaining({
      params: { p: 1, page_size: 20, status: 'pending' },
    })
  )
  const dialog = within(await screen.findByRole('dialog'))
  const submit = dialog.getByRole('button', { name: 'Return request' })
  await user.click(submit)
  const reason = dialog.getByLabelText('Reason for return')
  await waitFor(() => expect(reason).toHaveAttribute('aria-invalid', 'true'))
  expect(post).not.toHaveBeenCalled()
  await user.type(reason, 'Verify tax ID')
  await user.click(submit)
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith('/api/invoice-management/6/reject', {
      reason: 'Verify tax ID',
    })
  )
})

test('finance submits an invoice number with leading zeros and its PDF together', async () => {
  const { user, post } = renderPage([request], true)
  await user.click(
    await screen.findByRole('button', { name: 'Mark as issued' })
  )
  const dialog = within(await screen.findByRole('dialog'))
  const submit = dialog.getByRole('button', { name: 'Mark as issued' })
  const number = dialog.getByLabelText('Invoice number (optional)')
  await user.type(number, '0000123')
  await user.click(submit)
  await waitFor(() => expect(number).toHaveAttribute('aria-invalid', 'true'))
  expect(post).not.toHaveBeenCalled()
  await user.type(number, '4')
  const file = new File(['%PDF-1.7\n%%EOF'], 'invoice.pdf', {
    type: 'application/pdf',
  })
  await user.upload(dialog.getByLabelText('Invoice PDF (optional)'), file)
  await user.click(submit)
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/invoice-management/6/issue',
      expect.any(FormData)
    )
  )
  const body = post.mock.calls[0][1] as FormData
  expect(body.get('invoice_number')).toBe('00001234')
  expect(body.get('pdf')).toBe(file)
})

test('finance cannot download or overwrite an attached PDF', async () => {
  renderPage([{ ...request, status: 'issued', has_pdf: true }], true)
  expect(await screen.findByText('PDF available')).toBeVisible()
  expect(
    screen.queryByRole('button', { name: 'Download PDF' })
  ).not.toBeInTheDocument()
  expect(
    screen.queryByRole('button', { name: 'Attach PDF' })
  ).not.toBeInTheDocument()
})

test('supplementing an issued invoice requires a PDF before submitting', async () => {
  const { user, post } = renderPage([{ ...request, status: 'issued' }], true)
  await user.click(await screen.findByRole('button', { name: 'Attach PDF' }))
  const dialog = within(await screen.findByRole('dialog'))
  const submit = dialog.getByRole('button', { name: 'Attach PDF' })
  await user.click(submit)
  const input = dialog.getByLabelText('Invoice PDF')
  await waitFor(() => expect(input).toHaveAttribute('aria-invalid', 'true'))
  expect(post).not.toHaveBeenCalled()
  await user.upload(
    input,
    new File(['%PDF-1.7\n%%EOF'], 'invoice.pdf', { type: 'application/pdf' })
  )
  await user.click(submit)
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/invoice-management/6/pdf',
      expect.any(FormData)
    )
  )
})
