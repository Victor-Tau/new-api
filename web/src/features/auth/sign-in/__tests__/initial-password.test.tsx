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
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterAll, afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/http-client'

import { UserAuthForm } from '../components/user-auth-form'

const finishLogin = vi.hoisted(() => {
  window.__NEW_API_SITE__ = {
    id: 7,
    kind: 'organization',
    root: '/acme/',
    retailRoot: '/retail/',
  }
  return vi.fn()
})

vi.mock('@/hooks/use-status', () => ({
  useStatus: () => ({ status: { password_login_enabled: true } }),
}))
vi.mock('@/features/auth/hooks/use-auth-redirect', () => ({
  useAuthRedirect: () => ({ handleLoginResult: finishLogin }),
}))
vi.mock('@/features/auth/components/oauth-providers', () => ({
  OAuthProviders: () => null,
}))

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})
afterAll(() => {
  delete window.__NEW_API_SITE__
})

it('requires a new password before the first administrator session can start', async () => {
  const user = userEvent.setup()
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValueOnce({
      data: { success: true, data: { activation_token: 'one-time' } },
    })
    .mockResolvedValueOnce({ data: { success: true } })
  render(<UserAuthForm />)
  const username = screen.getByPlaceholderText('Enter your username or email')
  const password = screen.getByPlaceholderText('Enter password')
  await user.type(username, 'alice')
  await user.type(password, 'first sign-in only')
  await user.click(screen.getByRole('button', { name: 'Sign in' }))
  expect(
    await screen.findByRole('dialog', { name: 'Change initial password' })
  ).toBeVisible()
  expect(password).toHaveValue('')
  expect(finishLogin).not.toHaveBeenCalled()
  await user.type(screen.getByLabelText('New password'), 'Own passphrase1')
  await user.type(screen.getByLabelText('Confirm password'), 'Own passphrase1')
  await user.click(screen.getByRole('button', { name: 'Change password' }))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(post).toHaveBeenLastCalledWith(
    '/api/organization/activate',
    { token: 'one-time', password: 'Own passphrase1' },
    expect.objectContaining({ skipAuthRefresh: true })
  )
  expect(post).toHaveBeenCalledTimes(2)
  expect(username).toHaveValue('alice')
  expect(password).toHaveValue('')
  expect(finishLogin).not.toHaveBeenCalled()
})
