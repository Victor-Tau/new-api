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
import { webcrypto } from 'node:crypto'

import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { ServiceConfiguration } from '../service-configuration'

const path = '/api/option/service-config'
const secret = {
  name: 'site.SMTPToken',
  kind: 'secret',
  secret: true,
  configured: true,
}
const timeout = {
  name: 'RELAY_TIMEOUT',
  kind: 'number',
  max: 86400,
  value: '45',
  configured: true,
}
const fixed = { name: 'SQL_DSN', kind: 'fixed', secret: true, configured: true }

afterEach(() => vi.unstubAllGlobals())
async function open(phase = 'active') {
  const client = new QueryClient()
  vi.stubGlobal('crypto', webcrypto)
  useAuthStore.setState({
    auth: {
      ...useAuthStore.getState().auth,
      accessToken: 'fixture',
      accessExpiresAt: Math.floor(Date.now() / 1000) + 3600,
    },
  })
  const get = vi.spyOn(api, 'get').mockImplementation(async (url, config) => {
    if (url === '/api/verify/methods') {
      return {
        data: {
          success: true,
          data: {
            scope: 'organization.manage',
            methods: [{ method: '2fa', available: true }],
            oauth_providers: [],
            password_encryption_enabled: false,
          },
        },
      }
    }
    if (url !== path) throw new Error('Unexpected request')
    const fields =
      (config?.params as { service?: string } | undefined)?.service === 'relay'
        ? [timeout]
        : [
            secret,
            fixed,
            { ...timeout, pending: phase !== 'active', next: '48' },
          ]
    return { data: { success: true, data: { phase, revision: 'v1', fields } } }
  })
  vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: {
        scope: 'organization.manage',
        method: '2fa',
        expires_at: Math.floor(Date.now() / 1000) + 120,
        proof_token: 'single-use',
      },
    },
  })
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={client}>
      <ServiceConfiguration />
    </QueryClientProvider>
  )
  const trigger = screen.getByRole('button', { name: 'Service configuration' })
  expect(trigger).toHaveAttribute('aria-expanded', 'false')
  trigger.focus()
  await user.keyboard('{Enter}')
  await screen.findByText(secret.name, { selector: 'h4' })
  return { client, get, user }
}

it('keeps saved secrets out of cached status and binds a replacement to the target service', async () => {
  const send = vi.spyOn(api, 'request').mockResolvedValue({
    data: {
      success: true,
      data: {
        phase: 'saved',
        revision: 'v2',
        fields: [{ ...secret, pending: true }],
      },
    },
  })
  const { client, user } = await open()
  const input = screen.getByLabelText('New value')
  expect(input).toHaveAttribute('type', 'password')
  expect(input).toHaveValue('')
  fireEvent.change(input, { target: { value: 'mail-private-key' } })
  await user.click(screen.getByRole('button', { name: 'Save' }))
  expect(send).not.toHaveBeenCalled()
  fireEvent.change(
    await screen.findByLabelText('Authenticator code', { selector: 'input' }),
    { target: { value: '123456' } }
  )
  await user.click(screen.getByRole('button', { name: 'Verify' }))
  await screen.findByText('Saved · restart pending')
  expect(send).toHaveBeenCalledTimes(1)
  expect(send).toHaveBeenCalledWith(
    expect.objectContaining({
      url: path,
      singleUseAuthorization: true,
      data: JSON.stringify({
        service: 'platform',
        action: 'save',
        revision: 'v1',
        changes: { 'site.SMTPToken': 'mail-private-key' },
      }),
    })
  )
  expect(screen.getByLabelText('New value')).toHaveValue('')
  expect(
    JSON.stringify(client.getQueryData(['service-configuration', 'platform']))
  ).not.toContain('mail-private-key')
})

it('shows installation bindings as status only and changes the field list for the selected service', async () => {
  const { user, get } = await open()
  await user.selectOptions(screen.getByLabelText('Setting'), 'SQL_DSN')
  expect(screen.queryByLabelText('New value')).toBeNull()
  await user.selectOptions(screen.getByLabelText('Target service'), 'relay')
  expect(
    await screen.findByRole('heading', { name: timeout.name })
  ).toBeVisible()
  expect(get).toHaveBeenLastCalledWith(
    path,
    expect.objectContaining({ params: { service: 'relay' } })
  )
  expect(screen.queryByRole('option', { name: 'SQL_DSN' })).toBeNull()
  await user.type(screen.getByRole('searchbox'), 'absent')
  expect(screen.getByText('No results found')).toBeVisible()
})

it('keeps startup failures visible and cancels restart without sending a command', async () => {
  const send = vi.spyOn(api, 'request')
  const { user } = await open('failed')
  expect(
    screen.getByText('Startup failed. Previous settings restored.')
  ).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Restart service' }))
  const dialog = await screen.findByRole('alertdialog')
  await user.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  expect(send).not.toHaveBeenCalled()
})
