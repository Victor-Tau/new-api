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
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { OrganizationLedger } from '../organization-reports'

const requests = vi.hoisted(() => ({ read: vi.fn(), download: vi.fn() }))
vi.mock('../api', () => ({
  getEnterprise: requests.read,
  exportEnterprise: requests.download,
}))

let client: QueryClient

beforeEach(() => {
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  requests.read.mockResolvedValue({
    total: 1,
    reserved: 0,
    charged: 2000,
    refunded: 0,
    review: 0,
    items: [
      {
        id: 7,
        created_at: 1710000000,
        token_id: 3,
        member_id: 5,
        model: 'A',
        status: 'settled',
        net: 2000,
        ratio: 0,
        request_id: 'request-7',
      },
    ],
  })
})

afterEach(() => {
  cleanup()
  client.clear()
  vi.resetAllMocks()
})

it('exports all matching pages for the same organization and keeps the zero key filter', async () => {
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={client}>
      <OrganizationLedger
        path='/api/admin/organizations/8'
        kind='usage'
        admin
      />
    </QueryClientProvider>
  )
  await user.type(screen.getByLabelText('Member ID'), '5')
  await user.type(screen.getByLabelText('Key ID'), '0')
  await user.type(screen.getByLabelText('Model'), 'A')
  await user.click(screen.getByRole('button', { name: 'Apply filters' }))
  await user.click(
    await screen.findByRole('button', { name: 'Export filtered CSV' })
  )
  const filters = { member_id: '5', token_id: '0', model: 'A' }
  expect(requests.read).toHaveBeenLastCalledWith(
    '/api/admin/organizations/8/usage',
    { ...filters, p: 1, page_size: 20 }
  )
  await waitFor(() =>
    expect(requests.download).toHaveBeenCalledWith(
      '/api/admin/organizations/8/usage/export',
      filters
    )
  )
})

it('hides the employee scope selector and rejects an invalid period without fetching it', async () => {
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={client}>
      <OrganizationLedger
        path='/api/organization'
        kind='ledger'
        admin={false}
      />
    </QueryClientProvider>
  )
  expect(screen.queryByLabelText('Member ID')).not.toBeInTheDocument()
  await user.type(screen.getByLabelText('Billing period'), '2026-13')
  await user.click(screen.getByRole('button', { name: 'Apply filters' }))
  expect(await screen.findByRole('alert')).toBeInTheDocument()
  expect(requests.read).toHaveBeenCalledTimes(1)
})
