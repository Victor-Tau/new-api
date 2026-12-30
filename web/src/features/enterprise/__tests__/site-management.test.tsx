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
import { createHash, webcrypto } from 'node:crypto'

import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  cleanup,
  render,
  renderHook,
  screen,
  waitFor,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'

import {
  ActivateAccount,
  ActivationDialog,
  OrganizationSignup,
} from '../activation'
import { EnterpriseVerification, useEnterpriseWrite } from '../api'

const http = vi.hoisted(() => ({
  get: vi.fn(),
  request: vi.fn(),
  post: vi.fn(),
}))
vi.mock('@/hooks/use-status', () => ({
  useStatus: () => ({ status: { turnstile_check: false } }),
}))
vi.mock('@/lib/http-client', () => ({ api: http }))
vi.mock('@/lib/auth-session', () => ({
  getFreshAuthHeaders: vi.fn().mockResolvedValue({}),
}))
vi.mock(import('@/lib/site'), async (importOriginal) => ({
  ...(await importOriginal()),
  siteID: 6,
  siteKey: (key: string) => key,
  siteRoot: '/acme/',
}))
vi.mock('@/features/auth/lib/password-encryption', () => ({
  encryptPassword: async () => ({
    password_encrypted: 'encrypted',
    encryption_key_id: 'key',
  }),
}))
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.clearAllMocks()
})

it('spends a proof only on the original bytes confirmed for this site and member', async () => {
  vi.stubGlobal('crypto', webcrypto)
  const verify = vi.fn().mockResolvedValue({ proof_token: 'proof' })
  const { result } = renderHook(useEnterpriseWrite, {
    wrapper: ({ children }) => (
      <EnterpriseVerification value={verify}>{children}</EnterpriseVerification>
    ),
  })
  http.request.mockResolvedValue({ data: { success: true, data: 4 } })
  const payload = { group_ids: [1, 2], reason: '批准' }
  const body = JSON.stringify(payload)
  const proof = { action: 'update_member', organizationID: 9, targetID: 11 }
  const request = result.current(
    'patch',
    '/api/organization/members/11',
    payload,
    proof
  )
  payload.group_ids.push(3)
  expect(await request).toBe(4)
  expect(verify).toHaveBeenCalledWith(
    expect.objectContaining({
      scope: 'organization.manage',
      context: {
        site_id: 6,
        organization_id: 9,
        target_id: 11,
        action: 'update_member',
        payload_sha256: createHash('sha256').update(body).digest('hex'),
      },
    })
  )
  expect(http.request).toHaveBeenCalledWith(
    expect.objectContaining({
      data: body,
      singleUseAuthorization: true,
      headers: expect.objectContaining({ 'X-Security-Proof': 'proof' }),
    })
  )
  verify.mockResolvedValue(null)
  await expect(
    result.current('patch', '/api/organization/members/11', payload, proof)
  ).rejects.toThrow()
  expect(http.request).toHaveBeenCalledTimes(1)
})

it('masks one-time credentials and keeps them out of the navigation address', async () => {
  const user = userEvent.setup()
  const close = vi.fn()
  render(
    <ActivationDialog token='temporary-activation-secret' onClose={close} />
  )
  const input = await screen.findByDisplayValue('temporary-activation-secret')
  expect(input.getAttribute('type')).toBe('password')
  expect(window.location.href).not.toContain('temporary-activation-secret')
  await user.keyboard('{Escape}')
  expect(close).toHaveBeenCalled()
})

it('submits an encrypted password once without retrying authentication', async () => {
  const user = userEvent.setup()
  http.post.mockResolvedValue({ data: { success: true } })
  render(<ActivateAccount encrypted />)
  await user.click(
    screen.getByRole('button', { name: 'Activate organization account' })
  )
  await user.type(await screen.findByLabelText('Activation code'), 'test-code')
  await user.type(screen.getByLabelText('New password'), 'secret-pass1')
  await user.type(screen.getByLabelText('Confirm password'), 'secret-pass1')
  await user.click(screen.getByRole('button', { name: 'Activate account' }))
  await waitFor(() =>
    expect(http.post).toHaveBeenCalledWith(
      '/api/organization/activate',
      {
        token: 'test-code',
        password_encrypted: 'encrypted',
        encryption_key_id: 'key',
      },
      expect.objectContaining({ skipAuthRefresh: true })
    )
  )
  expect(http.post).toHaveBeenCalledTimes(1)
})

it('opens a password change after initial sign-in and keeps the challenge out of the page', async () => {
  const user = userEvent.setup()
  const close = vi.fn()
  http.post.mockResolvedValueOnce({ data: { success: false } })
  http.post.mockResolvedValueOnce({ data: { success: true } })
  render(
    <ActivateAccount
      encrypted
      passwordChange={{ token: 'private-challenge', close }}
    />
  )
  expect(
    await screen.findByRole('dialog', { name: 'Change initial password' })
  ).toBeVisible()
  expect(screen.queryByLabelText('Activation code')).toBeNull()
  expect(screen.queryByDisplayValue('private-challenge')).toBeNull()
  await user.type(screen.getByLabelText('New password'), 'New passphrase1')
  await user.type(screen.getByLabelText('Confirm password'), 'New passphrase1')
  const submit = screen.getByRole('button', { name: 'Change password' })
  await user.click(submit)
  expect(await screen.findByRole('alert')).toBeVisible()
  expect(close).not.toHaveBeenCalled()
  expect(http.post).toHaveBeenCalledTimes(1)
  expect(http.post).toHaveBeenCalledWith(
    '/api/organization/activate',
    {
      token: 'private-challenge',
      password_encrypted: 'encrypted',
      encryption_key_id: 'key',
    },
    expect.objectContaining({ skipAuthRefresh: true })
  )
  await user.click(submit)
  await waitFor(() => expect(close).toHaveBeenCalledOnce())
})

it('asks for a new username only for an organization-wide activation code', async () => {
  const user = userEvent.setup()
  http.post.mockResolvedValue({ data: { success: true } })
  render(<ActivateAccount encrypted />)
  await user.click(
    screen.getByRole('button', { name: 'Activate organization account' })
  )
  expect(screen.queryByLabelText('Username')).not.toBeInTheDocument()
  await user.type(
    await screen.findByLabelText('Activation code'),
    'join.example'
  )
  await user.type(await screen.findByLabelText('Username'), 'new-hire')
  await user.type(screen.getByLabelText('New password'), 'Member92!')
  await user.type(screen.getByLabelText('Confirm password'), 'Member92!')
  await user.click(screen.getByRole('button', { name: 'Activate account' }))
  await waitFor(() =>
    expect(http.post).toHaveBeenCalledWith(
      '/api/organization/activate',
      {
        token: 'join.example',
        username: 'new-hire',
        password_encrypted: 'encrypted',
        encryption_key_id: 'key',
      },
      expect.objectContaining({ skipAuthRefresh: true })
    )
  )
})

it('offers self-registration only when the organization allows it and sends no invitation or privileges', async () => {
  const user = userEvent.setup()
  const client = new QueryClient()
  http.get.mockResolvedValue({
    data: { success: true, data: { enabled: true } },
  })
  http.post.mockResolvedValue({ data: { success: true } })
  render(
    <QueryClientProvider client={client}>
      <OrganizationSignup encrypted />
    </QueryClientProvider>
  )
  await user.click(await screen.findByRole('button', { name: 'Sign up' }))
  expect(http.get).toHaveBeenCalledWith(
    '/api/organization/registration',
    expect.anything()
  )
  expect(screen.queryByLabelText('Activation code')).not.toBeInTheDocument()
  await user.type(await screen.findByLabelText('Username'), 'new-member')
  await user.type(screen.getByLabelText('New password'), 'Member92!')
  await user.type(screen.getByLabelText('Confirm password'), 'Member92!')
  await user.click(screen.getByRole('button', { name: 'Sign up' }))
  await waitFor(() =>
    expect(http.post).toHaveBeenCalledWith(
      '/api/organization/register',
      {
        username: 'new-member',
        password_encrypted: 'encrypted',
        encryption_key_id: 'key',
      },
      expect.objectContaining({ skipAuthRefresh: true })
    )
  )
  await waitFor(() =>
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  )
  http.get.mockResolvedValue({
    data: { success: true, data: { enabled: false } },
  })
  await client.invalidateQueries()
  await waitFor(() =>
    expect(
      screen.queryByRole('button', { name: 'Sign up' })
    ).not.toBeInTheDocument()
  )
})
