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

import * as encryption from '@/features/auth/lib/password-encryption'
import { accountPasswordSchema } from '@/lib/password-policy'
import { ROLE } from '@/lib/roles'
import * as selectedSite from '@/lib/site'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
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
  vendor_id: 8,
  whitelist: ['chat-mini'],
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
    encrypted?: boolean
    section?: PlatformSection
    organizationRead?: boolean
    firstContract?: boolean
    legacyModels?: string[]
    channelRead?: boolean
    publication?: () => unknown
    members?: (path: string, page: number) => unknown
  } = {}
) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  client.setQueryData(STATUS_QUERY_KEY, {
    password_login_encryption_enabled: options.encrypted ?? false,
  })
  const read = vi
    .spyOn(api, 'getEnterprise')
    .mockImplementation(async (url, params) => {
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
      if (url.endsWith('/members') && options.members) {
        return options.members(url, Number(params?.p))
      }
      if (url === '/api/user/access/impact?code=chat') {
        return { eligible: { chat: 3 }, defaults: {}, review: 1 }
      }
      if (url === '/api/admin/model-groups/matrix') {
        return [
          {
            vendor: 'Vendor A',
            vendor_id: 8,
            model: 'chat-mini',
            channels: [6],
            base: 0,
            unit: 'request',
          },
          {
            vendor: 'Vendor A',
            vendor_id: 8,
            model: 'chat-large',
            channels: [6],
            base: null,
            unit: 'request',
          },
        ]
      }
      if (url === '/api/option/publication') {
        if (options.publication) return options.publication()
        return {
          expected_version: 4,
          checksum: 'digest',
          latest: {
            expires_at: Math.floor(Date.now() / 1000) + 600,
            checksum: 'older',
          },
          delivery: [{ target: 'enterprise', applied_at: 0, status: 409 }],
          draft: [
            { target: 'relay', channels: [{ id: 6 }] },
            { target: 'enterprise', channels: [{ id: 6 }] },
            { target: 'retail', groups: [{ ...group, retail_default: true }] },
          ],
        }
      }
      if (url === '/api/admin/model-groups/channels') {
        return [
          { id: 6, name: 'Primary' },
          { id: 9, name: 'Backup' },
        ]
      }
      if (url === '/api/admin/model-groups/choices') {
        return [
          { id: 8, name: 'Vendor A', models: ['chat-mini', 'chat-large'] },
          { id: 9, name: 'Vendor B', models: ['other'] },
        ]
      }
      if (url === '/api/admin/model-groups') {
        return options.legacyModels
          ? [
              {
                ...group,
                vendor_id: 0,
                models: options.legacyModels,
                whitelist: null,
              },
            ]
          : [group]
      }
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
      if (url.endsWith('/contracts')) {
        const contract = options.firstContract
          ? {
              ...terms,
              contract: { version: 0, mode: '', expires_at: 0 },
              groups: [],
            }
          : terms
        return { current: contract, latest: contract }
      }
      throw new Error('Unexpected request')
    })
  const write = vi.fn().mockResolvedValue({})
  vi.spyOn(api, 'useEnterpriseWrite').mockReturnValue(write)
  useAuthStore.getState().auth.setUser({
    id: 1,
    username: 'staff',
    role: options.readonly ? ROLE.ADMIN : ROLE.SUPER_ADMIN,
    permissions: {
      admin_permissions: {
        organization: { read: options.organizationRead ?? true },
        channel: { read: options.channelRead ?? false },
      },
    },
  })
  render(
    <QueryClientProvider client={client}>
      <PlatformConsole section={options.section ?? 'organizations'} />
    </QueryClientProvider>
  )
  return { user: userEvent.setup(), write, read, client }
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

const owner = {
  id: 12,
  user_id: 301,
  username: 'acme-admin',
  display_name: 'Acme Admin',
  status: 'pending',
  admin: true,
  group_ids: [4],
  limit_type: 'unlimited',
  limit_quota: 0,
}

test('the user list is read-only, pages within one organization and resets on selection', async () => {
  const { user, read } = page({
    readonly: true,
    section: 'organization-users',
    members: (url, p) => {
      if (url === `${path}/8/members` && p === 1) {
        return [
          {
            ...owner,
            user_id: 888,
            display_name: 'North Admin',
            username: 'north-admin',
          },
        ]
      }
      if (url !== `${path}/7/members`) return []
      if (p === 2) {
        return [
          {
            ...owner,
            id: 50,
            user_id: 350,
            display_name: 'Last employee',
            username: 'last',
            admin: false,
            status: 'disabled',
          },
        ]
      }
      return [
        owner,
        ...Array.from({ length: 19 }, (_, index) => ({
          ...owner,
          id: 20 + index,
          user_id: 310 + index,
          username: `staff-${index}`,
          display_name: '',
          admin: false,
          status: 'active',
        })),
      ]
    },
  })
  const admin = within(await screen.findByRole('row', { name: /Acme Admin/ }))
  expect(admin.getByText('301')).toBeVisible()
  expect(admin.getByText('Administrator')).toBeVisible()
  expect(admin.getByText('Pending activation')).toBeVisible()
  expect(screen.queryByRole('columnheader', { name: 'Actions' })).toBeNull()
  expect(
    screen.queryByRole('button', { name: /Add member|Member keys/ })
  ).toBeNull()
  expect(screen.getByRole('button', { name: 'Previous' })).toBeDisabled()
  await user.click(screen.getByRole('button', { name: 'Next' }))
  const employee = within(
    await screen.findByRole('row', { name: /Last employee/ })
  )
  expect(employee.getByText('Disabled')).toBeVisible()
  expect(read).toHaveBeenCalledWith(`${path}/7/members`, {
    p: 2,
    page_size: 20,
  })
  expect(screen.getByRole('button', { name: 'Next' })).toBeDisabled()
  await user.selectOptions(
    screen.getByRole('combobox', { name: 'Organization' }),
    '8'
  )
  expect(await screen.findByText('North Admin')).toBeVisible()
  expect(screen.queryByText('Last employee')).toBeNull()
  expect(read).toHaveBeenCalledWith(`${path}/8/members`, {
    p: 1,
    page_size: 20,
  })
  expect(
    read.mock.calls.every(([url]) => url === path || url.endsWith('/members'))
  ).toBe(true)
})

test('a failed user list request clears the previous organization and retries only the selected one', async () => {
  let failed = false
  const { user, read } = page({
    section: 'organization-users',
    members: (url) => {
      if (url === `${path}/7/members`) return [owner]
      if (!failed) {
        failed = true
        throw new Error('Unavailable')
      }
      return []
    },
  })
  await screen.findByText('Acme Admin')
  await user.selectOptions(screen.getByLabelText('Organization'), '8')
  await screen.findByRole('alert')
  expect(screen.queryByText('Acme Admin')).toBeNull()
  await user.click(screen.getByRole('button', { name: 'Retry' }))
  expect(await screen.findByText('No members on this page')).toBeVisible()
  expect(read).toHaveBeenLastCalledWith(`${path}/8/members`, {
    p: 1,
    page_size: 20,
  })
})

test('an empty organization list never loads users', async () => {
  const { read } = page({ section: 'organization-users', empty: true })
  expect(await screen.findByText('No organizations on this page')).toBeVisible()
  expect(read.mock.calls.every(([url]) => url === path)).toBe(true)
})

test('entering the user list without organization read access makes no requests', async () => {
  const { read } = page({
    readonly: true,
    section: 'organization-users',
    organizationRead: false,
  })
  expect(
    await screen.findByText(
      'You do not have permission to perform this action.'
    )
  ).toBeVisible()
  expect(read).not.toHaveBeenCalled()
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

test('creating an organization checks the path and shows the generated sign-in details only until dismissed', async () => {
  const { user, write, client } = page({ empty: true })
  write.mockResolvedValueOnce(org)
  await user.click(
    await screen.findByRole('button', { name: 'Create organization' })
  )
  const dialog = within(await screen.findByRole('dialog'))
  const input = dialog.getByLabelText('Site path')
  await user.type(dialog.getByLabelText('Organization name'), 'Acme')
  await user.type(dialog.getByLabelText('Administrator username'), 'alice')
  await user.click(
    dialog.getByRole('button', { name: 'Generate strong password' })
  )
  const password = dialog.getByLabelText<HTMLInputElement>('Initial password')
  expect(password).toHaveAttribute('type', 'password')
  const generated = password.value
  expect(generated).toHaveLength(24)
  expect(accountPasswordSchema.safeParse(generated).success).toBe(true)
  await user.click(dialog.getByRole('button', { name: 'Show password' }))
  expect(password).toHaveAttribute('type', 'text')
  await user.click(
    dialog.getByRole('button', { name: 'Copy initial password' })
  )
  expect(await navigator.clipboard.readText()).toBe(generated)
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
        admin: expect.objectContaining({
          username: 'alice',
          password: generated,
          limit_quota: 0,
        }),
      }),
      { organizationID: 0, action: 'create' }
    )
  )
  const handover = within(
    await screen.findByRole('dialog', { name: 'Administrator sign-in details' })
  )
  expect(handover.getByText('alice')).toBeVisible()
  expect(handover.getByText(org.login_url)).toBeVisible()
  expect(handover.getByLabelText('Initial password')).toHaveAttribute(
    'type',
    'password'
  )
  expect(handover.getByLabelText('Initial password')).toHaveValue(generated)
  await user.click(handover.getByRole('button', { name: 'Copy username' }))
  expect(await navigator.clipboard.readText()).toBe('alice')
  await user.click(
    handover.getByRole('button', { name: 'Copy initial password' })
  )
  expect(await navigator.clipboard.readText()).toBe(generated)
  await user.keyboard('{Escape}')
  await waitFor(() => expect(screen.queryByDisplayValue(generated)).toBeNull())
  expect(window.location.href).not.toContain(generated)
  expect(
    JSON.stringify(
      client
        .getMutationCache()
        .getAll()
        .map((m) => m.state)
    )
  ).not.toContain(generated)
})

test('replacing an administrator rejects invalid initial passwords and sends only the encrypted password when required', async () => {
  const { user, write } = page({ encrypted: true })
  const encrypted = {
    password_encrypted: 'ciphertext',
    encryption_key_id: 'key-id',
  }
  const encrypt = vi
    .spyOn(encryption, 'encryptPassword')
    .mockResolvedValue(encrypted)
  write.mockResolvedValueOnce(org)
  const row = await screen.findByRole('row', { name: /Acme/ })
  await user.click(
    within(row).getByRole('button', { name: 'Replace administrator' })
  )
  const dialog = within(await screen.findByRole('dialog'))
  await user.type(dialog.getByLabelText('Administrator username'), 'alice')
  await user.type(dialog.getByLabelText('Reason'), 'Handover')
  const password = dialog.getByLabelText('Initial password')
  const submit = dialog.getByRole('button', { name: 'Replace administrator' })
  for (const value of ['', '12345678901234', ' '.repeat(20), 'x'.repeat(129)]) {
    fireEvent.change(password, { target: { value } })
    await user.click(submit)
    await waitFor(() =>
      expect(password).toHaveAttribute('aria-invalid', 'true')
    )
    expect(write).not.toHaveBeenCalled()
    expect(encrypt).not.toHaveBeenCalled()
  }
  const value = ' Abc123 '
  fireEvent.change(password, { target: { value } })
  await user.click(submit)
  await screen.findByRole('dialog', { name: 'Administrator sign-in details' })
  expect(encrypt).toHaveBeenCalledWith(value)
  expect(write).toHaveBeenCalledWith(
    'patch',
    `${path}/7`,
    expect.objectContaining({ admin: expect.objectContaining(encrypted) }),
    { action: 'replace_admin', organizationID: 7 }
  )
  expect(write.mock.calls[0][2].admin).not.toHaveProperty('password')
  expect(screen.getByLabelText('Initial password')).toHaveValue(value)
})

test('a failed password generator preserves the manual value and encryption failure never falls back to plaintext', async () => {
  const { user, write } = page({ encrypted: true })
  const row = await screen.findByRole('row', { name: /Acme/ })
  await user.click(
    within(row).getByRole('button', { name: 'Replace administrator' })
  )
  const dialog = within(await screen.findByRole('dialog'))
  const password = dialog.getByLabelText('Initial password')
  const value = 'a manual passphrase!9'
  await user.type(dialog.getByLabelText('Administrator username'), 'alice')
  await user.type(dialog.getByLabelText('Reason'), 'Handover')
  await user.type(password, value)
  vi.spyOn(crypto, 'getRandomValues').mockImplementationOnce(() => {
    throw new Error('unavailable')
  })
  await user.click(
    dialog.getByRole('button', { name: 'Generate strong password' })
  )
  expect(password).toHaveValue(value)
  expect(password).toHaveAttribute('aria-invalid', 'true')
  const encrypt = vi
    .spyOn(encryption, 'encryptPassword')
    .mockRejectedValue(new Error('unavailable'))
  const submit = dialog.getByRole('button', { name: 'Replace administrator' })
  await user.click(submit)
  await waitFor(() => expect(encrypt).toHaveBeenCalledWith(value))
  await waitFor(() => expect(submit).toBeEnabled())
  expect(write).not.toHaveBeenCalled()
  expect(password).toHaveValue(value)
})

const identityConflict =
  'This username or email is already in use. Choose an unused username and use a different email or leave it blank.'

test.each([
  {
    code: 'ORGANIZATION_INITIAL_PASSWORD_INVALID',
    email: '',
    field: 'Initial password',
    message:
      'Use a letter and a digit, plus mixed case or a special character.',
  },
  {
    code: 'ORGANIZATION_SITE_PATH_CONFLICT',
    email: '',
    field: 'Site path',
    message:
      'This site path is reserved or already in use. Choose a different path.',
  },
  {
    code: 'ORGANIZATION_IDENTITY_CONFLICT',
    email: '',
    field: 'Administrator username',
    message: 'This username is already in use. Choose a different username.',
  },
  {
    code: 'ORGANIZATION_IDENTITY_CONFLICT',
    email: 'alice@example.com',
    field: '',
    message: identityConflict,
  },
])(
  'provisioning an administrator shows $code inline with email "$email" and preserves the form without retrying',
  async ({ code, email, field, message }) => {
    const replace = code === 'ORGANIZATION_IDENTITY_CONFLICT'
    const action = replace ? 'Replace administrator' : 'Create organization'
    const { user, write, client } = page({ empty: !replace })
    const status = code === 'ORGANIZATION_INITIAL_PASSWORD_INVALID' ? 400 : 409
    const password = 'private passphrase!9'
    write.mockRejectedValueOnce({
      isAxiosError: true,
      config: { data: { admin: { password } } },
      message: `Request failed with status code ${status}`,
      response: {
        status,
        data: {
          success: false,
          code,
          message_key:
            code === 'ORGANIZATION_IDENTITY_CONFLICT'
              ? identityConflict
              : message,
        },
      },
    })
    const source = replace
      ? within(await screen.findByRole('row', { name: /Acme/ }))
      : screen
    await user.click(await source.findByRole('button', { name: action }))
    const dialog = within(await screen.findByRole('dialog'))
    const inputs = {
      ...(replace ? {} : { 'Organization name': 'Acme', 'Site path': 'acme' }),
      'Administrator username': 'alice',
      'Initial password': password,
      'Email (optional)': email,
      Reason: 'Order 132',
    }
    for (const [label, value] of Object.entries(inputs)) {
      if (!value) continue
      fireEvent.change(dialog.getByLabelText(label), { target: { value } })
    }
    const submit = dialog.getByRole('button', { name: action })
    await user.click(submit)
    expect(await dialog.findByText(message)).toBeVisible()
    if (field) {
      expect(dialog.getByLabelText(field)).toHaveAttribute(
        'aria-invalid',
        'true'
      )
    } else {
      expect(dialog.getByRole('alert')).toHaveTextContent(message)
      expect(dialog.getByLabelText('Administrator username')).toBeValid()
    }
    for (const [label, value] of Object.entries(inputs)) {
      expect(dialog.getByLabelText(label)).toHaveValue(value)
    }
    await waitFor(() => expect(submit).toBeEnabled())
    expect(write).toHaveBeenCalledTimes(1)
    expect(
      JSON.stringify(
        client
          .getMutationCache()
          .getAll()
          .map((m) => m.state)
      )
    ).not.toContain(password)
  }
)

test('a first enterprise contract starts locked and allows explicit floating prices', async () => {
  const { user } = page({ section: 'pricing', firstContract: true })
  await user.click(
    await screen.findByRole('button', { name: 'Acme · Chat · Disabled' })
  )
  const mode = within(await screen.findByRole('dialog')).getByLabelText(
    'Pricing mode'
  )
  expect(mode).toHaveValue('locked')
  await user.selectOptions(mode, 'floating')
  expect(mode).toHaveValue('floating')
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
      mode: 'floating',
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

test('a read-only operator expands a draft by keyboard without loading the matrix or seeing write actions', async () => {
  vi.spyOn(selectedSite, 'splitPlatform', 'get').mockReturnValue(true)
  const { user, read } = page({
    section: 'model-groups',
    readonly: true,
    channelRead: true,
  })
  const summary = await screen.findByRole('button', {
    name: /Chat/,
    expanded: false,
  })
  expect(summary).toHaveTextContent('Enabled')
  expect(summary).toHaveTextContent('Models 1 · Channels 1')
  expect(screen.queryByText('chat-mini')).toBeNull()
  expect(
    screen.queryByRole('button', {
      name: /Edit|Create model group|Review configuration/,
    })
  ).toBeNull()
  summary.focus()
  await user.keyboard('{Enter}')
  expect(summary).toHaveAttribute('aria-expanded', 'true')
  expect(screen.getByText('Model allowlist')).toBeVisible()
  expect(screen.getByText('#6')).toBeVisible()
  expect(screen.getByText('Open to personal users by default')).toBeVisible()
  await user.keyboard(' ')
  expect(summary).toHaveAttribute('aria-expanded', 'false')
  expect(summary).toHaveFocus()
  expect(read).not.toHaveBeenCalledWith('/api/admin/model-groups/matrix')
  expect(read).not.toHaveBeenCalledWith('/api/option/publication')
})

test('a new draft only saves its chosen channels, without publishing', async () => {
  const { user, write } = page({ section: 'model-groups' })
  await user.click(
    await screen.findByRole('button', { name: 'Create model group' })
  )
  const dialog = within(await screen.findByRole('dialog'))
  await user.type(dialog.getByLabelText('Group code'), 'support')
  await user.type(dialog.getByLabelText('Display name'), 'Support')
  await dialog.findByRole('option', { name: 'Vendor A' })
  await user.selectOptions(dialog.getByLabelText('Vendor'), '8')
  await user.click(dialog.getByRole('switch', { name: 'Enabled' }))
  const picker = dialog.getByLabelText('Search by channel name or ID')
  await user.click(picker)
  await user.type(picker, '9')
  await user.click(await screen.findByRole('option', { name: /Backup/ }))
  expect(await dialog.findByText(/#9 · Backup/)).toBeVisible()
  await user.type(dialog.getByLabelText('Reason'), 'New service')
  await user.click(dialog.getByRole('button', { name: 'Save draft' }))
  await waitFor(() =>
    expect(write).toHaveBeenCalledWith(
      'post',
      '/api/admin/model-groups',
      expect.objectContaining({
        version: 0,
        channel_ids: [9],
        vendor_id: 8,
        enabled: true,
        retail_default: false,
        public: false,
      }),
      { action: 'model_group', organizationID: 0, targetID: 0 }
    )
  )
  expect(write).toHaveBeenCalledTimes(1)
})

test('saving a permission group preserves its vendor and removes all channels without setting a price', async () => {
  const { user, write } = page({ section: 'model-groups' })
  await user.click(await screen.findByRole('button', { name: 'Edit' }))
  const dialog = within(await screen.findByRole('dialog'))
  expect(dialog.getByLabelText('Group code')).toHaveAttribute('readonly')
  expect(dialog.queryByLabelText('Base ratio')).toBeNull()
  expect(
    await dialog.findByRole('option', { name: 'Vendor A' })
  ).toBeInTheDocument()
  await user.click(
    dialog.getByRole('switch', { name: 'Open to personal users by default' })
  )
  const picker = dialog.getByLabelText('Search by channel name or ID')
  await user.click(picker)
  await user.type(picker, 'Primary')
  await user.click(await screen.findByRole('option', { name: /Primary/ }))
  await user.type(dialog.getByLabelText('Reason'), 'Route retired')
  await user.click(dialog.getByRole('button', { name: 'Save draft' }))
  await waitFor(() =>
    expect(write).toHaveBeenCalledWith(
      'put',
      '/api/admin/model-groups/4',
      expect.objectContaining({
        version: 2,
        vendor_id: 8,
        channel_ids: [],
        retail_default: true,
        whitelist: ['chat-mini'],
        blacklist: [],
      }),
      { action: 'model_group', organizationID: 0, targetID: 4 }
    )
  )
})

test('the first vendor assignment keeps just the old models from that vendor', async () => {
  const { user, write } = page({
    section: 'model-groups',
    legacyModels: ['chat-mini', 'other'],
  })
  await user.click(await screen.findByRole('button', { name: 'Edit' }))
  const dialog = within(await screen.findByRole('dialog'))
  await dialog.findByRole('option', { name: 'Vendor A' })
  await user.selectOptions(dialog.getByLabelText('Vendor'), '8')
  await user.type(dialog.getByLabelText('Reason'), 'Migrate')
  await user.click(dialog.getByRole('button', { name: 'Save draft' }))
  await waitFor(() =>
    expect(write).toHaveBeenCalledWith(
      'put',
      '/api/admin/model-groups/4',
      expect.objectContaining({ vendor_id: 8, whitelist: ['chat-mini'] }),
      expect.anything()
    )
  )
})

test('a legacy group with no matching model needs an explicit selection before saving', async () => {
  const { user, write } = page({
    section: 'model-groups',
    legacyModels: ['chat-mini'],
  })
  await user.click(await screen.findByRole('button', { name: 'Edit' }))
  const dialog = within(await screen.findByRole('dialog'))
  await dialog.findByRole('option', { name: 'Vendor B' })
  const vendor = dialog.getByLabelText('Vendor')
  await user.selectOptions(vendor, '8')
  await user.selectOptions(vendor, '9')
  await user.type(dialog.getByLabelText('Reason'), 'Migrate')
  const save = dialog.getByRole('button', { name: 'Save draft' })
  await user.click(save)
  expect(
    await dialog.findByText('Select at least one target model')
  ).toBeVisible()
  expect(dialog.queryByText('chat-mini')).toBeNull()
  expect(write).not.toHaveBeenCalled()
  const input = dialog
    .getAllByRole('combobox')
    .find((item) => item.tagName === 'INPUT')
  if (!input) throw new Error('Missing allowlist selector')
  await user.click(input)
  await user.click(await screen.findByRole('option', { name: 'other' }))
  await user.keyboard('{Escape}')
  await user.click(save)
  await waitFor(() =>
    expect(write).toHaveBeenCalledWith(
      'put',
      '/api/admin/model-groups/4',
      expect.objectContaining({ vendor_id: 9, whitelist: ['other'] }),
      expect.anything()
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

test('a platform root confirms the reviewed configuration and can see a failed subscription', async () => {
  vi.spyOn(selectedSite, 'splitPlatform', 'get').mockReturnValue(true)
  const { user, write } = page({ section: 'model-groups' })
  const publication = await screen.findByRole('button', {
    name: /Published configuration/,
    expanded: false,
  })
  expect(publication).toHaveTextContent('Unpublished changes')
  expect(publication).toHaveTextContent('Expires within 2 hours')
  expect(publication).toHaveTextContent('Failed')
  expect(screen.queryByText('Expires at')).toBeNull()
  await user.click(publication)
  expect(screen.getByText('Expires at')).toBeVisible()
  expect(screen.getByText(/409/)).toBeVisible()
  await user.click(publication)
  expect(publication).toHaveAttribute('aria-expanded', 'false')
  await user.click(screen.getByRole('button', { name: 'Review configuration' }))
  const confirm = within(await screen.findByRole('alertdialog'))
  await user.click(
    confirm.getByRole('button', { name: 'Configuration details' })
  )
  expect(confirm.getByText(/"id": 6/)).toBeVisible()
  expect(await confirm.findByText(/Grant to 3 users/)).toBeVisible()
  expect(write).not.toHaveBeenCalled()
  await user.click(confirm.getByRole('button', { name: 'Publish' }))
  await waitFor(() =>
    expect(write).toHaveBeenCalledWith(
      'post',
      '/api/option/publication',
      { expected_version: 4, checksum: 'digest' },
      { action: 'publish_policy', organizationID: 0 }
    )
  )
})

test('the vendor matrix distinguishes free routes from denied models and opens the same editor', async () => {
  const { user } = page({ section: 'model-groups' })
  await user.click(
    await screen.findByRole('tab', { name: 'Permission matrix' })
  )
  expect(await screen.findByText('Authorized')).toBeVisible()
  expect(screen.getByText('No access')).toBeVisible()
  await user.click(screen.getByRole('button', { name: /Chat · chat-mini/ }))
  expect(await screen.findByLabelText('Group code')).toHaveValue('chat')
})

test('expired configuration stays visible after every service acknowledges the unchanged draft', async () => {
  vi.spyOn(selectedSite, 'splitPlatform', 'get').mockReturnValue(true)
  page({
    section: 'model-groups',
    publication: () => ({
      checksum: 'same',
      expected_version: 6,
      latest: { checksum: 'same', expires_at: 1 },
      draft: ['retail', 'enterprise', 'relay'].map((target) => ({
        target,
        channels: null,
      })),
      delivery: ['retail', 'enterprise', 'relay'].map((target) => ({
        target,
        status: 200,
        applied_at: 1,
      })),
    }),
  })
  const summary = await screen.findByRole('button', {
    name: /Published configuration/,
    expanded: false,
  })
  expect(summary).toHaveTextContent('Expired')
  expect(summary).not.toHaveTextContent('Unpublished changes')
  expect(summary).not.toHaveTextContent('Applied')
})

test('initial publication failure offers a retry and does not hide drafts', async () => {
  vi.spyOn(selectedSite, 'splitPlatform', 'get').mockReturnValue(true)
  const publication = vi
    .fn()
    .mockRejectedValueOnce(new Error('Unavailable'))
    .mockResolvedValue({
      checksum: 'first',
      expected_version: 0,
      latest: { expires_at: 0, checksum: '' },
      draft: [],
      delivery: [],
    })
  const { user } = page({ section: 'model-groups', publication })
  expect(
    await screen.findByText('Could not load publication status')
  ).toBeVisible()
  expect(screen.getByRole('button', { name: /Chat/ })).toBeVisible()
  await user.click(
    screen.getByRole('button', { name: 'Refresh configuration' })
  )
  expect(await screen.findByText('Not published')).toBeVisible()
  expect(screen.queryByText('Applied')).toBeNull()
})

test('refreshing receipts marks the current version applied only after the final service confirms', async () => {
  vi.spyOn(selectedSite, 'splitPlatform', 'get').mockReturnValue(true)
  const expires = Math.floor(Date.now() / 1000) + 86400
  const snapshot = {
    checksum: 'active',
    expected_version: 7,
    latest: { checksum: 'active', expires_at: expires },
    draft: ['retail', 'enterprise', 'relay'].map((target) => ({
      target,
      channels: [],
    })),
  }
  const earlier = [
    { target: 'retail', status: 200, applied_at: 100 },
    { target: 'enterprise', status: 200, applied_at: 101 },
  ]
  const publication = vi
    .fn()
    .mockResolvedValueOnce({
      ...snapshot,
      delivery: [...earlier, { target: 'relay', status: 0, applied_at: 0 }],
    })
    .mockResolvedValue({
      ...snapshot,
      delivery: [...earlier, { target: 'relay', status: 200, applied_at: 102 }],
    })
  const { user, write } = page({ section: 'model-groups', publication })
  const status = await screen.findByRole('button', {
    name: /Published configuration/,
    expanded: false,
  })
  expect(status).toHaveTextContent('Pending')
  expect(status).not.toHaveTextContent('Applied')
  await user.click(status)
  expect(screen.getByText('Version v7')).toBeVisible()
  await user.click(
    screen.getByRole('button', { name: 'Refresh configuration' })
  )
  await waitFor(() => expect(status).toHaveTextContent('Applied'))
  expect(status).not.toHaveTextContent('Pending')
  expect(screen.getByText('Model services')).toBeVisible()
  expect(write).not.toHaveBeenCalled()
})
