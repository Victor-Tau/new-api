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

import { QueryClientProvider } from '@tanstack/react-query'
import {
  createRouter,
  createRootRoute,
  createMemoryHistory,
  RouterContextProvider,
} from '@tanstack/react-router'
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterAll, afterEach, beforeEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { ChannelsProvider, useChannels } from '../channels-provider'
import { ChannelMutateDrawer } from '../drawers/channel-mutate-drawer'
import { RelayCredentials } from '../drawers/sections/relay-credentials'
import { fixture } from './channel-configuration-fixture'
import { ConfigurationHarness } from './channel-configuration-harness'

vi.hoisted(() => {
  window.__NEW_API_SITE__ = {
    id: 1,
    kind: 'platform',
    root: '/platform/',
    retailRoot: '/retail/',
    split: true,
  }
})

const path = '/api/option/service-config'
const saved = {
  revision: 'initial',
  origin: 'https://saved.example',
  source: 'environment',
  count: 1,
  published: true,
  blocked: false,
  local_block: false,
}

beforeEach(() => {
  vi.stubGlobal('crypto', webcrypto)
  useAuthStore.setState({
    auth: {
      ...useAuthStore.getState().auth,
      accessToken: 'fixture',
      accessExpiresAt: Math.floor(Date.now() / 1000) + 3600,
    },
  })
  const get = vi.mocked(api.get)
  const fallback = get.getMockImplementation()
  get.mockImplementation(async (url, config) => {
    if (url === path) return { data: { success: true, data: saved } }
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
    if (!fallback) throw new Error('Missing test fixture')
    return fallback(url, config)
  })
  vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: {
        scope: 'organization.manage',
        method: '2fa',
        expires_at: Math.floor(Date.now() / 1000) + 120,
        proof_token: 'one-time',
      },
    },
  })
})
afterEach(() => vi.unstubAllGlobals())
afterAll(() => {
  delete window.__NEW_API_SITE__
})

async function authorize() {
  fireEvent.change(
    await screen.findByLabelText('Authenticator code', { selector: 'input' }),
    { target: { value: '123456' } }
  )
  fireEvent.click(screen.getByRole('button', { name: 'Verify' }))
}

it('binds the exact replacement and channel to verification and never stores key values in Query', async () => {
  const post = vi.spyOn(api, 'request').mockResolvedValue({
    data: {
      success: true,
      data: { ...saved, source: 'managed', revision: 'next', count: 2 },
    },
  })
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  fireEvent.click(
    await screen.findByRole('button', { name: 'Replace credentials' })
  )
  expect(api.get).toHaveBeenCalledWith(
    path,
    expect.objectContaining({ params: { service: 'relay', channel_id: 42 } })
  )
  const first = screen.getByLabelText('Upstream key 1')
  expect(first).toHaveAttribute('type', 'password')
  expect(screen.getByRole('button', { name: 'Update Channel' })).toBeDisabled()
  expect(first).toHaveValue('')
  fireEvent.change(first, { target: { value: 'fixture-first' } })
  fireEvent.click(screen.getByRole('button', { name: 'Add key' }))
  fireEvent.change(screen.getByLabelText('Upstream key 2'), {
    target: { value: 'fixture-second' },
  })
  fireEvent.click(screen.getByRole('checkbox', { name: 'Disable key 2' }))
  fireEvent.click(screen.getByRole('button', { name: 'Save credentials' }))
  expect(post).not.toHaveBeenCalled()
  await authorize()
  await waitFor(() => expect(post).toHaveBeenCalledOnce())
  const request = post.mock.calls[0][0]
  expect(request).toMatchObject({
    url: path,
    method: 'post',
    singleUseAuthorization: true,
    headers: { 'X-Security-Proof': 'one-time' },
  })
  expect(JSON.parse(String(request.data))).toEqual({
    service: 'relay',
    channel_id: 42,
    revision: 'initial',
    action: 'replace',
    credential: {
      keys: ['fixture-first', 'fixture-second'],
      disabled: [1],
      allow_http: false,
      allowed_origins: [],
      mode: 'random',
    },
  })
  expect(api.post).toHaveBeenCalledWith(
    '/api/verify',
    expect.objectContaining({
      scope: 'organization.manage',
      context: {
        action: 'service_config',
        target_id: 42,
        organization_id: 0,
        site_id: 1,
        payload_sha256: createHash('sha256')
          .update(String(request.data))
          .digest('hex'),
      },
    }),
    expect.anything()
  )
  expect(await screen.findByText('Managed on the relay')).toBeVisible()
  expect(screen.queryByDisplayValue('fixture-first')).toBeNull()
  const cache = [
    ...fixture.client.getQueryCache().getAll(),
    ...fixture.client.getMutationCache().getAll(),
  ]
  expect(JSON.stringify(cache.map((entry) => entry.state))).not.toContain(
    'fixture-first'
  )
  expect(JSON.stringify(localStorage)).not.toContain('fixture-first')
})

it('verifies each emergency operation separately and uses the last confirmed revision', async () => {
  const post = vi
    .spyOn(api, 'request')
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: { ...saved, revision: 'blocked', blocked: true },
      },
    })
    .mockResolvedValueOnce({
      data: { success: true, data: { ...saved, revision: 'restored' } },
    })
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  fireEvent.click(
    await screen.findByRole('button', { name: 'Emergency disable' })
  )
  await authorize()
  fireEvent.click(await screen.findByRole('button', { name: 'Resume channel' }))
  await authorize()
  await waitFor(() => expect(post).toHaveBeenCalledTimes(2))
  expect(
    post.mock.calls.map(([request]) => JSON.parse(String(request.data)))
  ).toEqual([
    {
      service: 'relay',
      channel_id: 42,
      revision: 'initial',
      action: 'disable',
    },
    { service: 'relay', channel_id: 42, revision: 'blocked', action: 'resume' },
  ])
  expect(api.post).toHaveBeenCalledTimes(2)
})

it('requires a fresh proof before sending a connectivity check', async () => {
  vi.mocked(api.post).mockResolvedValueOnce({
    data: {
      success: true,
      data: {
        scope: 'organization.manage',
        method: '2fa',
        proof_token: 'expired',
        expires_at: 1,
      },
    },
  })
  const post = vi.spyOn(api, 'request')
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  fireEvent.click(
    await screen.findByRole('button', { name: 'Check connectivity' })
  )
  await authorize()
  await waitFor(() => expect(api.post).toHaveBeenCalledOnce())
  await screen.findByText('Verification proof was not returned')
  expect(post).not.toHaveBeenCalled()
})

it('does not request relay status for non-root channel editors', async () => {
  useAuthStore.setState({
    auth: {
      ...useAuthStore.getState().auth,
      user: { id: 8, username: 'operator', role: ROLE.ADMIN },
    },
  })
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  expect(
    screen.queryByRole('button', { name: 'Replace credentials' })
  ).toBeNull()
  expect(api.get).not.toHaveBeenCalledWith(path, expect.anything())
})

it('keeps revocation effective and requires a replacement before testing the channel', async () => {
  const post = vi.spyOn(api, 'request').mockResolvedValue({
    data: {
      success: true,
      data: { ...saved, source: 'revoked', count: 0, revision: 'revoked' },
    },
  })
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  fireEvent.click(
    await screen.findByRole('button', { name: 'Revoke credentials' })
  )
  await authorize()
  expect(await screen.findByText('Credentials revoked')).toBeVisible()
  expect(
    screen.getByRole('button', { name: 'Check connectivity' })
  ).toBeDisabled()
  expect(
    screen.getByRole('button', { name: 'Configure credentials' })
  ).toBeEnabled()
  expect(JSON.parse(String(post.mock.calls[0][0].data))).toEqual({
    service: 'relay',
    channel_id: 42,
    revision: 'initial',
    action: 'revoke',
  })
})

it('rejects unapproved HTTP and keeps entered keys out of the channel draft', async () => {
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  fireEvent.click(
    await screen.findByRole('button', { name: 'Replace credentials' })
  )
  fireEvent.change(screen.getByLabelText('Upstream key 1'), {
    target: { value: 'credential-only' },
  })
  const origins = screen.getByLabelText('Additional allowed origins')
  fireEvent.change(origins, { target: { value: 'http://test.example' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save credentials' }))
  await waitFor(() => expect(origins).toHaveAttribute('aria-invalid', 'true'))
  expect(api.post).not.toHaveBeenCalled()
  fireEvent.click(
    within(
      screen.getByRole('group', { name: 'Upstream credentials' })
    ).getByRole('button', { name: 'Cancel' })
  )
  fireEvent.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalledOnce())
  expect(JSON.stringify(put.mock.calls[0][1])).not.toContain('credential-only')
})

function NewChannel() {
  const { open, currentRow } = useChannels()
  return (
    <ChannelMutateDrawer
      open
      onOpenChange={() => {}}
      currentRow={open === 'update-channel' ? currentRow : null}
    />
  )
}

it('opens the saved channel from creation and checks connectivity for its saved address', async () => {
  const router = createRouter({
    routeTree: createRootRoute(),
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  const user = userEvent.setup()
  vi.mocked(api.post).mockResolvedValueOnce({
    data: { success: true, data: { ids: [42] } },
  })
  const write = vi
    .spyOn(api, 'request')
    .mockResolvedValueOnce({ data: { success: true, data: saved } })
  render(
    <QueryClientProvider client={fixture.client}>
      <RouterContextProvider router={router}>
        <ChannelsProvider>
          <NewChannel />
        </ChannelsProvider>
      </RouterContextProvider>
    </QueryClientProvider>
  )
  fireEvent.click(
    await screen.findByRole('option', { name: 'OpenAI Built-in #1' })
  )
  expect(screen.getByText(/Save this channel first/)).toBeVisible()
  expect(api.get).not.toHaveBeenCalledWith(path, expect.anything())
  fireEvent.change(screen.getByLabelText('Name *'), {
    target: { value: 'Existing channel' },
  })
  const models = screen.getByRole('combobox', {
    name: 'Select models or add custom ones',
  })
  await user.click(models)
  await user.paste('custom-model,')
  await user.keyboard('{Escape}')
  fireEvent.click(screen.getByRole('button', { name: 'Create Channel' }))
  expect(await screen.findByText(/Saved upstream address/)).toHaveTextContent(
    'https://saved.example'
  )
  expect(screen.getByText(/may incur upstream charges/)).toBeVisible()
  const probe = screen.getByRole('button', { name: 'Check connectivity' })
  await waitFor(() => expect(probe).toBeEnabled())
  fireEvent.click(probe)
  await authorize()
  expect(await screen.findByText('Connectivity check passed')).toBeVisible()
  expect(JSON.parse(String(write.mock.calls[0][0].data))).toEqual({
    service: 'relay',
    channel_id: 42,
    revision: 'initial',
    action: 'probe',
  })
})

it('discards a pending confirmation on close without sending a command', async () => {
  const write = vi.spyOn(api, 'request')
  const view = render(<ConfigurationHarness currentRow={fixture.channel} />)
  fireEvent.click(
    await screen.findByRole('button', { name: 'Revoke credentials' })
  )
  await screen.findByLabelText('Authenticator code', { selector: 'input' })
  view.unmount()
  expect(write).not.toHaveBeenCalled()
  expect(api.post).not.toHaveBeenCalled()
})

it.each([2, 5, 51])(
  'explains the reachability-only check for channel type %i',
  async (channelType) => {
    render(
      <QueryClientProvider client={fixture.client}>
        <RelayCredentials
          channelId={42}
          channelType={channelType}
          fixedMode={false}
          dirty={false}
          disabled={false}
          onBusyChange={vi.fn()}
        />
      </QueryClientProvider>
    )
    expect(
      await screen.findByText(/only checks whether the upstream responds/)
    ).toBeVisible()
    expect(screen.queryByText(/may incur upstream charges/)).toBeNull()
  }
)
