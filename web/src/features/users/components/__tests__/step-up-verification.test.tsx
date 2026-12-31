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
import type { Row } from '@tanstack/react-table'
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useEffect, useState } from 'react'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import type { User } from '../../types'
import { Administrators } from '../administrators'
import { DataTableRowActions } from '../data-table-row-actions'
import { UserAccess } from '../user-access'
import { UsersDeleteDialog } from '../users-delete-dialog'
import { UsersProvider, useUsers } from '../users-provider'

const target: User = {
  id: 2,
  username: 'managed-user',
  display_name: 'Managed user',
  status: 1,
  quota: 0,
  used_quota: 0,
  request_count: 0,
  group: 'default',
}

function mockVerification(
  scope: string,
  proofToken: string,
  version = () => 3
) {
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/user/access/options') {
      return {
        data: {
          success: true,
          data: {
            version: 3,
            groups: [],
            prices: ['default', 'sale'],
            discounts: [
              { name: 'VIP1', source: 'VIP' },
              { name: 'campus', source: 'student' },
              { name: 'partner', source: 'manual' },
              { name: 'bonus', source: 'manual' },
            ],
          },
        },
      }
    }
    if (url === '/api/user/2/access?') {
      return {
        data: {
          success: true,
          data: {
            version: version(),
            preferences: {},
            grants: [],
            effective_groups: {},
            price_group: 'default',
            active_discounts: ['campus', 'VIP1', 'partner'],
            discount_sources: {
              campus: 'student',
              VIP1: 'VIP',
              partner: 'manual',
            },
            order: ['campus'],
          },
        },
      }
    }
    if (url === '/api/verify/methods') {
      return {
        data: {
          success: true,
          data: {
            scope,
            methods: [{ method: '2fa', available: true }],
            oauth_providers: [],
            password_encryption_enabled: false,
          },
        },
      }
    }
    return { data: { success: true, data: [] } }
  })
  return {
    data: {
      success: true,
      data: {
        proof_token: proofToken,
        method: '2fa',
        scope,
        expires_at: Math.floor(Date.now() / 1000) + 60,
      },
    },
  }
}

function OpenDeleteDialog() {
  const users = useUsers()
  useEffect(() => {
    users.setCurrentRow(target)
    users.setOpen('delete')
    // The harness only seeds provider state once on mount.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])
  return null
}

function renderInProvider(children: React.ReactNode) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  return render(
    <QueryClientProvider client={client}>
      <UsersProvider>{children}</UsersProvider>
    </QueryClientProvider>
  )
}

async function completeTwoFactorVerification() {
  await userEvent.type(
    await screen.findByLabelText('Authenticator code or backup code'),
    '123456'
  )
  await userEvent.click(screen.getByRole('button', { name: 'Verify' }))
}

afterEach(() => {
  cleanup()
  useAuthStore.getState().auth.reset()
  vi.restoreAllMocks()
})

it('deleting a user sends the request only with a single-use proof for that user', async () => {
  const proof = mockVerification('admin.user.delete', 'delete-proof')
  const post = vi.spyOn(api, 'post').mockResolvedValue(proof)
  const del = vi
    .spyOn(api, 'delete')
    .mockResolvedValue({ data: { success: true } })
  renderInProvider(
    <>
      <OpenDeleteDialog />
      <UsersDeleteDialog />
    </>
  )
  await userEvent.click(await screen.findByRole('button', { name: 'Delete' }))
  await screen.findByLabelText('Authenticator code or backup code')
  expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  expect(del).not.toHaveBeenCalled()
  await completeTwoFactorVerification()
  await waitFor(() =>
    expect(del).toHaveBeenCalledWith(
      '/api/user/2',
      expect.objectContaining({
        headers: { 'X-Security-Proof': 'delete-proof' },
        singleUseAuthorization: true,
      })
    )
  )
  expect(post).toHaveBeenCalledWith(
    '/api/verify',
    expect.objectContaining({
      scope: 'admin.user.delete',
      context: { user_id: 2 },
    }),
    expect.anything()
  )
})

it('cancelling verification leaves the user untouched and returns to the confirmation', async () => {
  mockVerification('admin.user.delete', 'delete-proof')
  const del = vi.spyOn(api, 'delete')
  renderInProvider(
    <>
      <OpenDeleteDialog />
      <UsersDeleteDialog />
    </>
  )
  await userEvent.click(await screen.findByRole('button', { name: 'Delete' }))
  await screen.findByLabelText('Authenticator code or backup code')
  await userEvent.keyboard('{Escape}')
  await screen.findByRole('alertdialog')
  expect(del).not.toHaveBeenCalled()
})

it('disabling a user from the row menu binds the proof to the user and action', async () => {
  const proof = mockVerification('admin.user.manage', 'manage-proof')
  const post = vi.spyOn(api, 'post').mockImplementation(async (url) => {
    if (url === '/api/verify') return proof
    if (url === '/api/user/manage') return { data: { success: true } }
    throw new Error(`Unexpected POST ${url}`)
  })
  renderInProvider(
    <DataTableRowActions row={{ original: target } as Row<User>} />
  )
  await userEvent.click(screen.getByRole('button', { name: 'Open menu' }))
  await userEvent.click(
    await screen.findByRole('menuitem', { name: 'Disable' })
  )
  expect(post).not.toHaveBeenCalledWith(
    '/api/user/manage',
    expect.anything(),
    expect.anything()
  )
  await completeTwoFactorVerification()
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/user/manage',
      { id: 2, action: 'disable' },
      expect.objectContaining({
        headers: { 'X-Security-Proof': 'manage-proof' },
        singleUseAuthorization: true,
      })
    )
  )
  expect(post).toHaveBeenCalledWith(
    '/api/verify',
    expect.objectContaining({
      scope: 'admin.user.manage',
      context: { user_id: 2, action: 'disable' },
    }),
    expect.anything()
  )
})

it('requires a reason and proof before disabling the displayed version of a personal account', async () => {
  useAuthStore.getState().auth.setUser({
    id: 1,
    username: 'root',
    role: 100,
  })
  const proof = mockVerification('admin.user.manage', 'retail-proof')
  const post = vi.spyOn(api, 'post').mockImplementation(async (url) => {
    if (url === '/api/verify') return proof
    if (url === '/api/user/manage') return { data: { success: true } }
    throw new Error(`Unexpected POST ${url}`)
  })
  renderInProvider(
    <DataTableRowActions
      row={{ original: { ...target, version: 7 } } as Row<User>}
    />
  )
  expect(screen.getByRole('button', { name: 'Edit' })).toBeVisible()
  await userEvent.click(screen.getByRole('button', { name: 'Disable' }))
  await userEvent.click(await screen.findByRole('button', { name: 'Continue' }))
  expect(post).not.toHaveBeenCalled()
  await userEvent.type(
    await screen.findByRole('textbox', { name: 'Reason' }),
    '  Suspended by request  '
  )
  await userEvent.click(screen.getByRole('button', { name: 'Continue' }))
  await completeTwoFactorVerification()
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/user/manage',
      {
        id: 2,
        action: 'disable',
        expected_version: 7,
        reason: 'Suspended by request',
        operation_id: expect.any(String),
      },
      expect.objectContaining({
        headers: { 'X-Security-Proof': 'retail-proof' },
        singleUseAuthorization: true,
      })
    )
  )
})

it('offers no state changes to a read-only viewer of personal accounts', () => {
  useAuthStore.getState().auth.setUser({
    id: 1,
    username: 'viewer',
    role: 10,
  })
  renderInProvider(
    <DataTableRowActions
      row={{ original: { ...target, version: 7 } } as Row<User>}
    />
  )
  expect(screen.queryByRole('button')).not.toBeInTheDocument()
})

it('keeps platform invitations separate from customer creation and exposes a permission matrix only to root', async () => {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/authz/catalog') {
      return {
        data: {
          success: true,
          data: {
            roles: [],
            resources: [
              {
                resource: 'retail',
                label_key: 'Users',
                actions: [
                  {
                    action: 'read',
                    label_key: 'View',
                    description_key: 'Read personal accounts.',
                  },
                ],
              },
            ],
          },
        },
      }
    }
    if (url === '/api/admin/administrators') {
      return { data: { success: true, data: { items: [], total: 0 } } }
    }
    throw new Error('Unexpected route')
  })
  const post = vi.spyOn(api, 'post')
  renderInProvider(<Administrators />)
  expect(
    await screen.findByRole('heading', { name: 'Platform administrators' })
  ).toBeVisible()
  await userEvent.click(
    await screen.findByRole('button', { name: 'Invite administrator' })
  )
  expect(await screen.findByRole('textbox', { name: 'Email' })).toBeVisible()
  expect(screen.queryByLabelText('Password')).not.toBeInTheDocument()
  expect(screen.queryByLabelText('Quota')).not.toBeInTheDocument()
  await userEvent.click(screen.getByRole('button', { name: 'Save changes' }))
  expect(post).not.toHaveBeenCalled()
})

it('does not expose the platform administrator directory to a non-root user', () => {
  useAuthStore.getState().auth.setUser({ id: 2, username: 'reader', role: 10 })
  const get = vi.spyOn(api, 'get')
  renderInProvider(<Administrators />)
  expect(get).not.toHaveBeenCalled()
  expect(
    screen.queryByRole('heading', { name: 'Platform administrators' })
  ).not.toBeInTheDocument()
})

it('filters administrators independently and opens account status and permission controls for the matching operator', async () => {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
  const get = vi.spyOn(api, 'get').mockImplementation(async (url, config) => {
    if (url === '/api/authz/catalog') {
      return { data: { success: true, data: { roles: [], resources: [] } } }
    }
    if (url !== '/api/admin/administrators') throw new Error('Unexpected route')
    const params = config?.params as Record<string, string> | undefined
    const match = params?.keyword === 'ops' && params?.status === '2'
    return {
      data: {
        success: true,
        data: {
          items: match
            ? [
                {
                  id: 3,
                  username: 'ops-alice',
                  version: 1,
                  status: 2,
                  admin_permissions: {},
                },
              ]
            : [],
          total: match ? 1 : 0,
        },
      },
    }
  })
  renderInProvider(<Administrators />)
  await userEvent.type(
    await screen.findByRole('searchbox', { name: 'Administrator username' }),
    'ops{Enter}'
  )
  await userEvent.selectOptions(
    screen.getByRole('combobox', { name: 'Status' }),
    '2'
  )
  expect(await screen.findByText('ops-alice')).toBeVisible()
  expect(get.mock.calls.every(([url]) => !url.startsWith('/api/user'))).toBe(
    true
  )
  await userEvent.click(
    screen.getByRole('button', { name: 'Administrator access' })
  )
  expect(await screen.findByRole('dialog', { name: 'ops-alice' })).toBeVisible()
  expect(screen.getByRole('option', { name: 'Enabled' })).toBeInTheDocument()
})

it('binds a batch price replacement to the selected accounts and submits just that field', async () => {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'owner', role: 100 })
  const proof = mockVerification('admin.user.access', 'price-proof')
  const post = vi.spyOn(api, 'post').mockResolvedValue(proof)
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  function TableLayout() {
    const [mobile, setMobile] = useState(false)
    return (
      <>
        <button type='button' onClick={() => setMobile(true)}>
          Resize
        </button>
        <UserAccess
          key={mobile ? 'cards' : 'table'}
          users={[target, { ...target, id: 8 }]}
        />
      </>
    )
  }
  renderInProvider(<TableLayout />)
  const resize = screen.getByText('Resize')
  await userEvent.click(
    screen.getByRole('button', { name: 'Access and pricing' })
  )
  await userEvent.selectOptions(
    await screen.findByLabelText('Change one setting'),
    'price'
  )
  expect(
    screen.queryByRole('option', { name: 'Discount order' })
  ).not.toBeInTheDocument()
  await userEvent.selectOptions(screen.getByLabelText('Price group'), 'sale')
  fireEvent.click(resize)
  await userEvent.click(
    screen.getByRole('button', { name: 'Change price group' })
  )
  expect(put).not.toHaveBeenCalled()
  await completeTwoFactorVerification()
  const change = { ids: [2, 8], action: 'price', values: ['sale'], version: 3 }
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      '/api/user/access/pricing',
      change,
      expect.objectContaining({
        singleUseAuthorization: true,
        headers: { 'X-Security-Proof': 'price-proof' },
      })
    )
  )
  expect(post).toHaveBeenCalledWith(
    '/api/verify',
    expect.objectContaining({ scope: 'admin.user.access', context: change }),
    expect.anything()
  )
})

it('changes the personal order of eligible discounts only after verification', async () => {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'owner', role: 100 })
  const proof = mockVerification('admin.user.access', 'discount-proof')
  vi.spyOn(api, 'post').mockResolvedValue(proof)
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  renderInProvider(<UserAccess users={[target]} />)
  await userEvent.click(
    screen.getByRole('button', { name: 'Access and pricing' })
  )
  expect(await screen.findByText('Automatic student discount')).toBeVisible()
  await userEvent.selectOptions(
    await screen.findByLabelText('Change one setting'),
    'order'
  )
  expect(screen.queryByText('bonus')).not.toBeInTheDocument()
  expect(screen.getByRole('button', { name: 'Move campus up' })).toBeDisabled()
  await userEvent.click(screen.getByRole('button', { name: 'Move VIP1 up' }))
  expect(screen.getByRole('button', { name: 'Move VIP1 up' })).toBeDisabled()
  await userEvent.click(screen.getByRole('button', { name: 'Discount order' }))
  expect(put).not.toHaveBeenCalled()
  await completeTwoFactorVerification()
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      '/api/user/access/pricing',
      {
        ids: [2],
        action: 'order',
        values: ['VIP1', 'campus', 'partner'],
        version: 3,
      },
      expect.objectContaining({
        headers: { 'X-Security-Proof': 'discount-proof' },
      })
    )
  )
})

it.each([
  ['discount_add', 'bonus', 'partner'],
  ['discount_remove', 'partner', 'bonus'],
])(
  'offers only applicable manual groups for %s',
  async (action, available, excluded) => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'owner', role: 100 })
    mockVerification('admin.user.access', 'discount-proof')
    renderInProvider(<UserAccess users={[target]} />)
    await userEvent.click(
      screen.getByRole('button', { name: 'Access and pricing' })
    )
    await screen.findByText('Automatic student discount')
    await userEvent.selectOptions(
      await screen.findByLabelText('Change one setting'),
      action
    )
    await userEvent.click(
      screen.getByRole('combobox', { name: 'Discount groups' })
    )
    expect(await screen.findByRole('option', { name: available })).toBeVisible()
    for (const name of [excluded, 'VIP1', 'campus']) {
      expect(screen.queryByRole('option', { name })).not.toBeInTheDocument()
    }
  }
)

it('blocks conflicting detail and option versions until refreshed', async () => {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'owner', role: 100 })
  let version = 2
  mockVerification('admin.user.access', 'discount-proof', () => version)
  renderInProvider(<UserAccess users={[target]} />)
  await userEvent.click(
    screen.getByRole('button', { name: 'Access and pricing' })
  )
  const refresh = await screen.findByRole('button', { name: 'Refresh' })
  expect(screen.getByLabelText('Change one setting')).toBeDisabled()
  version = 3
  await userEvent.click(refresh)
  await waitFor(() =>
    expect(screen.getByLabelText('Change one setting')).toBeEnabled()
  )
  expect(
    screen.queryByRole('button', { name: 'Refresh' })
  ).not.toBeInTheDocument()
})
