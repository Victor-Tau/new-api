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
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, test, vi } from 'vitest'

import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import * as api from '../api'
import type { PlatformSection } from '../lib/platform-navigation'
import { PlatformConsole } from '../platform'

const org = {
  id: 7,
  name: 'Acme',
  path_key: 'acme',
  admin_member_id: 12,
  admin_group_ids: [4],
  admin_limit_type: 'monthly',
  admin_limit_quota: 100,
  status: 'active',
  root_url: 'https://example.com/acme/',
  login_url: 'https://example.com/acme/sign-in',
  base_url: 'https://example.com/acme/v1',
}
const group = {
  id: 4,
  code: 'chat',
  name: 'Chat',
  enabled: true,
  models: ['chat-mini'],
  base_ratio: 1,
  channel_ids: [6],
  version: 2,
}
const path = '/api/admin/organizations'
const terms = {
  contract: { version: 2, mode: 'floating', expires_at: 1800000000 },
  groups: [
    {
      model_group_id: 4,
      enabled: true,
      ratio: 0,
      position: 0,
      contract_id: 39,
    },
  ],
  overrides: [],
  prices: [],
}

afterEach(() => {
  vi.restoreAllMocks()
  useAuthStore.getState().auth.reset()
})

function page(
  options: {
    readonly?: boolean
    empty?: boolean
    section?: PlatformSection
  } = {}
) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  const read = vi
    .spyOn(api, 'getEnterprise')
    .mockImplementation(async (url) => {
      if (url === path) {
        return options.empty
          ? []
          : [
              org,
              {
                ...org,
                id: 8,
                name: 'North',
                path_key: 'north',
                status: 'suspended',
              },
            ]
      }
      if (url === '/api/admin/model-groups') return [group]
      if (url.endsWith('/reconciliation')) {
        return {
          balanced: url.endsWith('/8/reconciliation'),
          opening: 0,
          closing: 300,
          opening_reserved: 0,
          closing_reserved: 0,
          credits: 400,
          reversals: 100,
          refunds: 0,
          consumption: 0,
          reserved_delta: 0,
        }
      }
      if (url.endsWith('/contracts')) return { current: terms, latest: terms }
      throw new Error('Unexpected request')
    })
  const write = vi.fn().mockResolvedValue({})
  vi.spyOn(api, 'useEnterpriseWrite').mockReturnValue(write)
  useAuthStore.getState().auth.setUser({
    id: 1,
    username: 'staff',
    role: options.readonly ? ROLE.ADMIN : ROLE.SUPER_ADMIN,
    permissions: { admin_permissions: { organization: { read: true } } },
  })
  render(
    <QueryClientProvider client={client}>
      <PlatformConsole section={options.section ?? 'organizations'} />
    </QueryClientProvider>
  )
  return { user: userEvent.setup(), write, read }
}

test('a read-only operator can copy the login address without loading contracts or editing organizations', async () => {
  const { user, read } = page({ readonly: true })
  const row = await screen.findByRole('row', { name: /Acme/ })
  expect(
    screen.queryByRole('button', { name: 'Create organization' })
  ).toBeNull()
  await user.click(within(row).getByRole('button', { name: 'Site addresses' }))
  const dialog = within(await screen.findByRole('dialog'))
  await user.click(dialog.getByRole('button', { name: 'Copy login URL' }))
  expect(await navigator.clipboard.readText()).toBe(org.login_url)
  expect(read.mock.calls.every(([url]) => url === path)).toBe(true)
})

test('opening pricing without contract access does not load any enterprise data', async () => {
  const { read } = page({ readonly: true, section: 'pricing' })
  expect(
    await screen.findByText(
      'You do not have permission to perform this action.'
    )
  ).toBeVisible()
  expect(read).not.toHaveBeenCalled()
})

test('opening an organization rejects reserved paths and previews the canonical URL before submission', async () => {
  const { user, write } = page({ empty: true })
  await user.click(
    await screen.findByRole('button', { name: 'Create organization' })
  )
  const dialog = within(await screen.findByRole('dialog'))
  const input = dialog.getByLabelText('Site path')
  await user.type(dialog.getByLabelText('Organization name'), 'Acme')
  await user.type(dialog.getByLabelText('Administrator username'), 'alice')
  await user.type(dialog.getByLabelText('Reason'), 'Order 132')
  for (const reserved of ['Retail', 'platform', '../escape']) {
    fireEvent.change(input, { target: { value: reserved } })
    await user.click(
      dialog.getByRole('button', { name: 'Create organization' })
    )
    await waitFor(() => expect(input).toHaveAttribute('aria-invalid', 'true'))
    expect(write).not.toHaveBeenCalled()
  }
  fireEvent.change(input, { target: { value: 'AcME-企业' } })
  const root = `${window.location.origin}/acme-%E4%BC%81%E4%B8%9A/`
  expect(dialog.getByText(`${root}v1`)).toBeVisible()
  await user.click(dialog.getByRole('button', { name: 'Create organization' }))
  await waitFor(() =>
    expect(write).toHaveBeenCalledWith(
      'post',
      path,
      expect.objectContaining({
        name: 'Acme',
        path_key: 'acme-企业',
        admin: expect.objectContaining({ username: 'alice', limit_quota: 0 }),
      }),
      { organizationID: 0, action: 'create' }
    )
  )
})

test('a zero ratio stays free and editing a model exception invalidates the preview before independent publication', async () => {
  const { user, write } = page({ section: 'pricing' })
  await user.click(
    await screen.findByRole('button', { name: 'Acme · Chat · 0×' })
  )
  const dialog = within(await screen.findByRole('dialog'))
  fireEvent.change(dialog.getByLabelText('Expires at'), {
    target: { value: '2099-01-01T00:00' },
  })
  await user.type(dialog.getByLabelText('Reason'), 'Renewal')
  const preview = {
    ...terms,
    contract: { ...terms.contract, version: 3 },
    preview_hash: 'v3',
  }
  write.mockResolvedValue(preview)
  await user.click(dialog.getByRole('button', { name: 'Preview changes' }))
  await dialog.findByRole('button', { name: 'Publish contract' })
  expect(write).toHaveBeenCalledWith(
    'post',
    `${path}/7/contracts/preview`,
    expect.objectContaining({
      expected_version: 2,
      groups: [{ model_group_id: 4, enabled: true, ratio: 0, position: 0 }],
    })
  )
  await user.selectOptions(dialog.getByLabelText('chat-mini'), 'disabled')
  expect(dialog.queryByRole('button', { name: 'Publish contract' })).toBeNull()
  await user.click(dialog.getByRole('button', { name: 'Preview changes' }))
  await user.click(
    await dialog.findByRole('button', { name: 'Publish contract' })
  )
  await waitFor(() =>
    expect(write).toHaveBeenLastCalledWith(
      'post',
      `${path}/7/contracts/publish`,
      expect.objectContaining({
        expected_version: 2,
        preview_hash: 'v3',
        overrides: [{ model_group_id: 4, model: 'chat-mini', enabled: false }],
      }),
      { organizationID: 7, action: 'publish_contract' }
    )
  )
})

test('administrator grants bind the proof to the current administrator and preserve the existing limits', async () => {
  const { user, write } = page()
  const row = await screen.findByRole('row', { name: /Acme/ })
  await user.click(
    within(row).getByRole('button', { name: 'Administrator access' })
  )
  const dialog = within(await screen.findByRole('dialog'))
  await user.type(dialog.getByLabelText('Reason'), 'Review')
  await user.click(dialog.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(write).toHaveBeenCalledWith(
      'patch',
      `${path}/7`,
      {
        action: 'admin_grants',
        admin_member_id: 12,
        limit_type: 'monthly',
        limit_quota: 100,
        group_ids: [4],
        reason: 'Review',
      },
      { action: 'admin_grants', targetID: 12, organizationID: 7 }
    )
  )
})

test('a reversal requires an original credit and a separate business reference', async () => {
  const { user, write } = page({ section: 'billing' })
  await user.click(
    await screen.findByRole('button', { name: 'Reverse credit' })
  )
  const dialog = within(await screen.findByRole('dialog'))
  await user.type(dialog.getByLabelText('Operation ID'), 'adjust-1')
  await user.type(dialog.getByLabelText('Amount in quota units'), '400')
  await user.type(dialog.getByLabelText('Reason'), 'Duplicate payment')
  const submit = dialog.getByRole('button', { name: 'Reverse credit' })
  await user.click(submit)
  const reference = dialog.getByLabelText('Original credit ID')
  await waitFor(() => expect(reference).toHaveAttribute('aria-invalid', 'true'))
  expect(write).not.toHaveBeenCalled()
  await user.type(reference, 'payment-1')
  await user.click(submit)
  await waitFor(() =>
    expect(write).toHaveBeenCalledWith(
      'post',
      `${path}/7/reversals`,
      {
        operation_id: 'adjust-1',
        reference: 'payment-1',
        amount: 400,
        reason: 'Duplicate payment',
      },
      { action: 'reverse', organizationID: 7 }
    )
  )
})

test('saving a zero-priced model group preserves its version and sends an empty channel allowlist explicitly', async () => {
  const { user, write } = page({ section: 'model-groups' })
  await user.click(await screen.findByRole('button', { name: 'Edit' }))
  const dialog = within(await screen.findByRole('dialog'))
  expect(dialog.getByLabelText('Group code')).toHaveAttribute('readonly')
  fireEvent.change(dialog.getByLabelText('Base ratio'), {
    target: { value: '0' },
  })
  await user.clear(dialog.getByLabelText('Channel IDs'))
  await user.type(dialog.getByLabelText('Reason'), 'Route retired')
  await user.click(dialog.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(write).toHaveBeenCalledWith(
      'put',
      '/api/admin/model-groups/4',
      expect.objectContaining({
        version: 2,
        base_ratio: 0,
        channel_ids: [],
        models: ['chat-mini'],
      }),
      { action: 'model_group', organizationID: 0, targetID: 4 }
    )
  )
})

test('choosing a suspended organization still loads its own reconciliation', async () => {
  const { user, read } = page({ section: 'billing' })
  await screen.findByText('Balance mismatch')
  await user.selectOptions(screen.getByLabelText('Organization'), '8')
  expect(await screen.findByText('Balanced')).toBeVisible()
  expect(screen.queryByText('Balance mismatch')).toBeNull()
  expect(read).toHaveBeenCalledWith(`${path}/8/reconciliation`, {})
})
