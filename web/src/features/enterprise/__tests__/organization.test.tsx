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
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { useAuthStore } from '@/stores/auth-store'

import { OrganizationConsole } from '../organization'

const requests = vi.hoisted(() => ({
  read: vi.fn(),
  write: vi.fn(),
  download: vi.fn(),
}))

vi.mock('../api', () => ({
  getEnterprise: requests.read,
  useEnterpriseWrite: () => requests.write,
  exportEnterprise: requests.download,
}))

const key = {
  id: 4,
  user_id: 12,
  name: 'Automation',
  key: 'abcd**********1234',
  status: 1,
  group: 'standard',
  auto_groups: null,
  available_quota: 3000000,
  limit_quota: 5000000,
  used_quota: 1500000,
  reserved_quota: 500000,
  expired_time: -1,
  unlimited_quota: false,
}
const employee = {
  id: 7,
  username: 'alice',
  display_name: 'Alice',
  status: 'active',
  limit_type: 'monthly',
  limit_quota: 0,
  group_ids: [],
  admin: false,
}

let client: QueryClient

beforeEach(() => {
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  useAuthStore.getState().auth.setUser({ id: 12, username: 'owner', role: 1 })
})

afterEach(() => {
  cleanup()
  client.clear()
  useAuthStore.getState().auth.reset()
  vi.resetAllMocks()
})

function showConsole(admin = false, status = 'active') {
  requests.read.mockImplementation(async (path: string) => {
    switch (path) {
      case '/api/organization/overview':
        return {
          name: 'Example Inc.',
          member_id: 12,
          period: '2026-12',
          admin,
          status,
          limit_type: 'monthly',
          limit_quota: 500000,
          used: 100000,
          reserved: 0,
          remaining: 400000,
          ...(admin && {
            wallet: { organization_id: 17, balance: 1000000, reserved: 500000 },
            available: 500000,
          }),
        }
      case '/api/organization/registration':
        return { enabled: false }
      case '/api/organization/members':
        return [
          {
            ...employee,
            id: 12,
            username: 'owner',
            display_name: 'Owner',
            admin: true,
          },
          employee,
        ]
      case '/api/organization/members/groups':
        return [{ id: 10, code: 'standard', name: 'Standard' }]
      case '/api/organization/members/7/keys':
        return [key]
      case '/api/token/':
        return {
          items: [key, { ...key, id: 44, user_id: 44, name: 'Other person' }],
          total: 2,
        }
      case '/api/token/auto-groups':
        return { groups: ['standard', 'fast'], max_count: 2 }
      case '/api/pricing':
        return [
          {
            model_name: 'A',
            vendor_id: 7,
            vendor_name: 'Anthropic',
            prices: [
              {
                group: 'standard',
                mode: 'locked',
                version: 1,
                ratio: 0,
                billing_mode: 'per_call',
                model_price: 5,
              },
              {
                group: 'fast',
                mode: 'floating',
                version: 2,
                ratio: 0.8,
                billing_mode: 'per_call',
                model_price: 5,
              },
              {
                group: 'fast',
                mode: 'floating',
                version: 2,
                ratio: 0.9,
                billing_mode: 'per_call',
                model_price: 6,
              },
            ],
          },
          {
            model_name: 'B',
            vendor_id: 8,
            vendor_name: 'OpenAI',
            prices: [
              {
                group: 'other',
                mode: 'locked',
                version: 1,
                ratio: 1,
                billing_mode: 'per_call',
                model_price: 2,
              },
            ],
          },
          {
            model_name: 'Unavailable',
            vendor_id: 9,
            vendor_name: 'Empty vendor',
            prices: [],
          },
        ]
      default:
        throw new Error(`Unexpected request ${path}`)
    }
  })
  render(
    <QueryClientProvider client={client}>
      <OrganizationConsole />
    </QueryClientProvider>
  )
  return userEvent.setup()
}

it('limits employees to their own quota and keys without loading member records', async () => {
  const user = showConsole()
  await screen.findByText('My remaining limit')
  expect(
    screen.queryByText('Available organization balance')
  ).not.toBeInTheDocument()
  expect(screen.queryByRole('tab', { name: 'Members' })).not.toBeInTheDocument()
  expect(
    screen.queryByRole('tab', { name: 'Reconciliation' })
  ).not.toBeInTheDocument()
  await user.click(screen.getByRole('tab', { name: 'My API keys' }))
  expect(await screen.findByText('Automation')).toBeInTheDocument()
  expect(
    screen.getByRole('columnheader', { name: 'Key remaining quota' })
  ).toBeInTheDocument()
  expect(screen.queryByText('Other person')).not.toBeInTheDocument()
  expect(
    requests.read.mock.calls.some(([path]) => path.includes('/members'))
  ).toBe(false)
  expect(requests.write).not.toHaveBeenCalled()
})

it('keeps suspended administrators in read-only reporting and makes no key requests', async () => {
  showConsole(true, 'suspended')
  await screen.findByText('Available organization balance')
  expect(
    screen.queryByRole('tab', { name: 'My API keys' })
  ).not.toBeInTheDocument()
  expect(screen.queryByRole('tab', { name: 'Members' })).not.toBeInTheDocument()
  expect(
    screen.getByRole('tab', { name: 'Reconciliation' })
  ).toBeInTheDocument()
  expect(screen.getByRole('tab', { name: 'Ledger' })).toBeInTheDocument()
  expect(requests.read.mock.calls.map(([path]) => path)).toEqual([
    '/api/organization/overview',
  ])
})

it('lets an administrator revoke an employee key without offering to reveal or copy it', async () => {
  const user = showConsole(true)
  await user.click(await screen.findByRole('tab', { name: 'Members' }))
  const owner = await screen.findByRole('row', { name: /Owner/ })
  expect(within(owner).queryByRole('button')).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Member keys' }))
  const dialog = await screen.findByRole('dialog')
  expect(await within(dialog).findByText(/abcd\*+1234/)).toBeInTheDocument()
  expect(
    within(dialog).queryByRole('button', { name: /Copy|Reveal/ })
  ).not.toBeInTheDocument()
  expect(
    within(dialog).getByRole('button', { name: 'Disable key' })
  ).toBeEnabled()
  expect(requests.write).not.toHaveBeenCalled()
})

it('creates a member with no grants and a zero monthly limit and binds verification to the organization', async () => {
  const user = showConsole(true)
  requests.write.mockResolvedValue({})
  await user.click(await screen.findByRole('tab', { name: 'Members' }))
  await user.click(await screen.findByRole('button', { name: 'Add member' }))
  const dialog = await screen.findByRole('dialog')
  await user.type(await within(dialog).findByLabelText('Username'), 'employee')
  await user.type(within(dialog).getByLabelText('Reason'), 'New hire')
  await user.click(within(dialog).getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(requests.write).toHaveBeenCalledWith(
      'post',
      '/api/organization/members',
      expect.objectContaining({
        username: 'employee',
        limit_type: 'monthly',
        limit_quota: 0,
        group_ids: [],
        reason: 'New hire',
      }),
      expect.objectContaining({ action: 'create_member', organizationID: 17 })
    )
  )
})

it('requires an explicit group and sends an absolute limit without echoing balances', async () => {
  const user = showConsole()
  await user.click(await screen.findByRole('tab', { name: 'My API keys' }))
  const create = await screen.findByRole('button', { name: 'Create API key' })
  await waitFor(() => expect(create).toBeEnabled())
  await user.click(create)
  const dialog = await screen.findByRole('dialog')
  await user.type(await within(dialog).findByLabelText('Key name'), 'reports')
  await user.click(within(dialog).getByRole('button', { name: 'Save' }))
  expect(await within(dialog).findByRole('alert')).toBeInTheDocument()
  expect(requests.write).not.toHaveBeenCalled()
  await user.selectOptions(within(dialog).getByLabelText('Model group'), 'auto')
  await user.click(within(dialog).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(requests.write).toHaveBeenCalledOnce())
  const [method, path, body] = requests.write.mock.calls[0]
  expect([method, path]).toEqual(['post', '/api/token/'])
  expect(body).toMatchObject({
    name: 'reports',
    group: 'auto',
    limit_quota: 0,
    unlimited_quota: false,
  })
  expect(body).not.toHaveProperty('auto_groups')
  expect(body).not.toHaveProperty('remain_quota')
})

it('shows each model once and lets members inspect every price, including zero and same-group alternatives', async () => {
  const user = showConsole()
  await user.click(await screen.findByRole('tab', { name: 'Model List' }))
  const select = await screen.findByRole('combobox', { name: 'Quote for A' })
  expect(screen.getAllByText('A')).toHaveLength(1)
  expect(screen.getByText('0×')).toBeInTheDocument()
  expect(screen.getByText('Free')).toBeVisible()
  expect(within(select).getAllByRole('option')).toHaveLength(3)
  await user.selectOptions(select, '1')
  expect(screen.getByText('0.8×')).toBeVisible()
  await user.selectOptions(select, '2')
  expect(screen.getByText('0.9×')).toBeVisible()
  const row = screen.getByRole('row', { name: /A .*Anthropic/ })
  await user.click(within(row).getByRole('button', { name: 'Price details' }))
  expect(await screen.findByRole('dialog')).toHaveTextContent('0.9×')
})

it('filters the authorized catalog by vendor, model and group without listing unpriced vendors', async () => {
  const user = showConsole()
  await user.click(await screen.findByRole('tab', { name: 'Model List' }))
  const vendor = await screen.findByRole('combobox', { name: 'Vendor' })
  expect(
    within(vendor).queryByRole('option', { name: 'Empty vendor' })
  ).toBeNull()
  await user.selectOptions(vendor, '7')
  expect(screen.queryByText('B')).toBeNull()
  const search = screen.getByRole('searchbox')
  await user.type(search, 'fast')
  expect(screen.getByText('A')).toBeVisible()
  expect(screen.getByText('0.8×')).toBeVisible()
  await user.selectOptions(vendor, '8')
  expect(screen.getByText('No matching models')).toBeVisible()
  await user.clear(search)
  expect(screen.getByText('B')).toBeVisible()
  expect(screen.queryByText('A')).toBeNull()
})

it('saves a fixed-group key without submitting its secret, remaining balance or an empty Auto list', async () => {
  const user = showConsole()
  await user.click(await screen.findByRole('tab', { name: 'My API keys' }))
  const edit = await screen.findByRole('button', { name: 'Edit' })
  await waitFor(() => expect(edit).toBeEnabled())
  await user.click(edit)
  const dialog = await screen.findByRole('dialog')
  await user.selectOptions(within(dialog).getByLabelText('Model group'), 'fast')
  await user.click(within(dialog).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(requests.write).toHaveBeenCalledOnce())
  const [method, path, body] = requests.write.mock.calls[0]
  expect([method, path]).toEqual(['put', '/api/token/'])
  expect(body).toMatchObject({ id: 4, group: 'fast', limit_quota: 5000000 })
  expect(body).not.toHaveProperty('auto_groups')
  expect(body).not.toHaveProperty('key')
  expect(body).not.toHaveProperty('remain_quota')
})

it('requires confirmation before deleting the signed-in employee’s own key', async () => {
  const user = showConsole()
  await user.click(await screen.findByRole('tab', { name: 'My API keys' }))
  await user.click(await screen.findByRole('button', { name: 'Delete' }))
  const dialog = await screen.findByRole('alertdialog')
  expect(requests.write).not.toHaveBeenCalled()
  await user.click(within(dialog).getByRole('button', { name: 'Continue' }))
  await waitFor(() =>
    expect(requests.write).toHaveBeenCalledWith('delete', '/api/token/4', {})
  )
})

it('lets only an administrator create a single-use or reusable activation code', async () => {
  const user = showConsole(true)
  requests.write.mockResolvedValue({ activation_token: 'join.secret' })
  await user.click(await screen.findByRole('tab', { name: 'Members' }))
  await user.click(
    await screen.findByRole('button', { name: 'Create activation code' })
  )
  const dialog = await screen.findByRole('alertdialog')
  const mode = within(dialog).getByRole('combobox', { name: 'Code usage' })
  expect(mode).toHaveValue('single')
  await user.selectOptions(mode, 'multiple')
  await user.type(within(dialog).getByLabelText('Reason'), 'Team onboarding')
  await user.click(within(dialog).getByRole('button', { name: 'Continue' }))
  await waitFor(() =>
    expect(requests.write).toHaveBeenCalledWith(
      'post',
      '/api/organization/members/enrollment',
      { action: 'issue_code', mode: 'multiple', reason: 'Team onboarding' },
      { action: 'issue_code', organizationID: 17, targetID: 0 }
    )
  )
  expect(await screen.findByDisplayValue('join.secret')).toHaveAttribute(
    'type',
    'password'
  )
  expect(screen.getByText(/multiple members/)).toBeVisible()
})

it('binds a self-registration change to its organization and the confirmed setting', async () => {
  const user = showConsole(true)
  requests.write.mockResolvedValue({})
  await user.click(await screen.findByRole('tab', { name: 'Members' }))
  await user.click(
    await screen.findByRole('button', { name: 'Enable self-registration' })
  )
  const dialog = await screen.findByRole('alertdialog')
  await user.type(within(dialog).getByLabelText('Reason'), 'Team signup')
  await user.click(within(dialog).getByRole('button', { name: 'Continue' }))
  await waitFor(() =>
    expect(requests.write).toHaveBeenCalledWith(
      'post',
      '/api/organization/members/enrollment',
      { action: 'set_registration', enabled: true, reason: 'Team signup' },
      { action: 'set_registration', organizationID: 17, targetID: 0 }
    )
  )
})

it('keeps organization sections visible on small screens and supports keyboard selection', async () => {
  const user = showConsole(true)
  const tabs = await screen.findByRole('tablist', {
    name: 'Organization console',
  })
  expect(tabs).toHaveClass('flex-wrap', 'group-data-horizontal/tabs:h-auto')
  expect(screen.getByRole('heading', { name: 'Example Inc.' })).toHaveClass(
    'wrap-anywhere'
  )
  const first = within(tabs).getByRole('tab', {
    name: 'Overview',
    selected: true,
  })
  first.focus()
  await user.keyboard('{ArrowRight}{Enter}')
  expect(
    within(tabs).getByRole('tab', { name: 'Members', selected: true })
  ).toHaveFocus()
  expect(await screen.findByRole('row', { name: /Owner/ })).toBeVisible()
})
