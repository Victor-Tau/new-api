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
import { cleanup, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useEffect } from 'react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import type { TaskPluginOption } from '../../api'
import { channelSchema, type Channel } from '../../types'
import { ChannelsProvider, useChannels } from '../channels-provider'
import { ChannelTestDialog } from '../dialogs/channel-test-dialog'

const originalAuth = useAuthStore.getState().auth
const pluginOptions: TaskPluginOption[] = [
  {
    key: 'relay-x',
    name: 'Relay X',
    models: ['model-a'],
    provider: true,
    relayPaths: ['/v1/responses', '/v1/messages'],
  },
]

function OpenDialog(props: { channel: Channel }) {
  const { setCurrentRow } = useChannels()
  useEffect(() => {
    setCurrentRow(props.channel)
  }, [props.channel, setCurrentRow])
  return <ChannelTestDialog open onOpenChange={() => {}} />
}

function channel(type: number, setting = '') {
  return channelSchema.parse({
    id: 9,
    name: 'Test channel',
    type,
    key: '',
    status: 1,
    created_time: 1,
    test_time: 0,
    response_time: 0,
    balance_updated_time: 0,
    models: 'model-a',
    setting,
  })
}

beforeEach(() => {
  useAuthStore.setState({
    auth: {
      ...originalAuth,
      user: { id: 1, username: 'root', role: ROLE.SUPER_ADMIN },
    },
  })
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/task_plugin_options') {
      return { data: { success: true, data: pluginOptions } }
    }
    throw new Error(`Unexpected GET ${url}`)
  })
})

afterEach(() => {
  cleanup()
  useAuthStore.setState({ auth: originalAuth })
  vi.restoreAllMocks()
})

async function endpointOptions() {
  const user = userEvent.setup()
  await user.click(
    await screen.findByRole('combobox', { name: 'Endpoint Type' })
  )
  return within(await screen.findByRole('listbox'))
    .getAllByRole('option')
    .map((option) => option.textContent)
}

test('a plugin channel offers only the endpoints its plugin relays', async () => {
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={channel(61, '{"task_plugin_key":"relay-x"}')} />
      </ChannelsProvider>
    </QueryClientProvider>
  )

  await vi.waitFor(() =>
    expect(api.get).toHaveBeenCalledWith('/api/task_plugin_options')
  )
  expect(await endpointOptions()).toEqual([
    'Auto detect (default)',
    'OpenAI Responses (/v1/responses)',
    'Anthropic (/v1/messages)',
  ])
})

test('a built-in channel offers every endpoint', async () => {
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={channel(1)} />
      </ChannelsProvider>
    </QueryClientProvider>
  )

  const options = await endpointOptions()
  expect(options).toHaveLength(9)
  expect(options).toContain('OpenAI (/v1/chat/completions)')
  expect(api.get).not.toHaveBeenCalledWith('/api/task_plugin_options')
})

test('CPR checks capabilities without a model test and offers the three default relay paths', async () => {
  const user = userEvent.setup()
  vi.mocked(api.get).mockResolvedValueOnce({
    data: { success: true, data: { requests: 0, transport_status: 'ready' } },
  })
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={channel(65)} />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  const probe = await screen.findByRole('button', {
    name: 'Check CPR transport',
  })
  expect(api.get).not.toHaveBeenCalled()
  await user.click(probe)
  expect(
    await screen.findByText('No data in the last 15 minutes')
  ).toBeVisible()
  expect(screen.getByText(/CPR transport ready/)).toBeVisible()
  expect(api.get).toHaveBeenCalledExactlyOnceWith(
    '/api/channel/9/cpr/health',
    expect.anything()
  )
  expect(await endpointOptions()).toEqual([
    'Auto detect (default)',
    'OpenAI (/v1/chat/completions)',
    'OpenAI Responses (/v1/responses)',
    'Alpha Search (/v1/alpha/search)',
  ])
})

test('a custom CPR channel only offers matching routes and runs Alpha Search synchronously on explicit selection', async () => {
  const user = userEvent.setup()
  vi.mocked(api.get).mockResolvedValueOnce({
    data: { success: true, time: 0.5, cpr_path: 'private' },
  })
  const settings = JSON.stringify({
    advanced_custom: {
      advanced_routes: [
        { incoming_path: '/v1/alpha/search', models: ['model-a'] },
        { incoming_path: '/v1/responses', models: ['model-b'] },
        { incoming_path: '/v1/messages', models: ['model-a'] },
        { incoming_path: '/v1/models' },
      ],
    },
  })
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={{ ...channel(65), settings }} />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  const toggle = await screen.findByRole('switch', { name: 'Stream Mode' })
  await user.click(toggle)
  expect(toggle).toBeChecked()
  expect(await endpointOptions()).toEqual([
    'Auto detect (default)',
    'Alpha Search (/v1/alpha/search)',
    'Anthropic (/v1/messages)',
  ])
  await user.click(
    screen.getByRole('option', { name: 'Alpha Search (/v1/alpha/search)' })
  )
  expect(toggle).not.toBeChecked()
  expect(toggle).toHaveAttribute('aria-disabled', 'true')
  expect(api.get).not.toHaveBeenCalled()
  await user.click(screen.getByRole('button', { name: 'Test Connection' }))
  expect(await screen.findByText(/Private transfer/)).toBeVisible()
  expect(api.get).toHaveBeenCalledExactlyOnceWith(
    '/api/channel/test/9',
    expect.objectContaining({
      params: { model: 'model-a', endpoint_type: 'openai-alpha-search' },
    })
  )
})

test('a model without a matching CPR endpoint is skipped and cannot be deleted as failed', async () => {
  const user = userEvent.setup()
  vi.mocked(api.get).mockResolvedValueOnce({
    data: { success: false, error_code: 'cpr_test_endpoint_unavailable' },
  })
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={channel(65)} />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  await user.click(
    await screen.findByRole('button', { name: /Test all .*models/ })
  )
  expect(await screen.findByText(/No matching CPR test route/)).toBeVisible()
  expect(screen.getByText('Not tested')).toBeVisible()
  expect(
    screen.queryByRole('button', { name: /Delete failed models/ })
  ).toBeNull()
})

test('only an explicit CPR generation test reports its actual delivery path', async () => {
  const user = userEvent.setup()
  vi.mocked(api.get).mockResolvedValueOnce({
    data: { success: true, time: 0.5, cpr_path: 'private' },
  })
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={channel(65)} />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  expect(await screen.findByText(/may incur charges/)).toBeVisible()
  expect(api.get).not.toHaveBeenCalled()
  const models = screen.getByRole('region', { name: 'Channel models' })
  await user.click(
    within(models).getByRole('button', { name: 'Test Connection' })
  )
  expect(await screen.findByText(/Private transfer/)).toBeVisible()
  expect(api.get).toHaveBeenCalledExactlyOnceWith(
    '/api/channel/test/9',
    expect.objectContaining({ params: { model: 'model-a' } })
  )
})

test('CPR runs one model at a time and excludes local capacity rejections from failed models', async () => {
  const user = userEvent.setup()
  let release!: () => void
  const first = new Promise<void>((resolve) => {
    release = resolve
  })
  vi.mocked(api.get)
    .mockImplementationOnce(async () => {
      await first
      return { data: { success: false, cpr_local_busy: true } }
    })
    .mockResolvedValue({
      data: { success: true, time: 0.5, cpr_path: 'private' },
    })
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={{ ...channel(65), models: 'model-a,b,c,d,e' }} />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  const batch = { name: /Test all .*models/ }
  await user.click(await screen.findByRole('button', batch))
  expect(
    await screen.findByRole('button', { name: 'Stop testing' })
  ).toBeEnabled()
  expect(api.get).toHaveBeenCalledTimes(1)
  release()
  expect(await screen.findByRole('button', batch)).toBeEnabled()
  expect(api.get).toHaveBeenCalledTimes(5)
  expect(screen.getByText('Not tested')).toBeVisible()
  expect(screen.getByText(/Local CPR capacity is busy/)).toBeVisible()
  expect(screen.getAllByText(/Private transfer/)).toHaveLength(4)
  expect(
    screen.queryByRole('button', { name: /Delete failed models/ })
  ).toBeNull()
})

test('other channel types still test five models concurrently', async () => {
  const user = userEvent.setup()
  let release!: () => void
  const pending = new Promise<void>((resolve) => {
    release = resolve
  })
  vi.mocked(api.get).mockImplementation(async () => {
    await pending
    return { data: { success: true, time: 0.5 } }
  })
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <OpenDialog channel={{ ...channel(1), models: 'model-a,b,c,d,e' }} />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  const batch = { name: /Test all .*models/ }
  await user.click(await screen.findByRole('button', batch))
  expect(api.get).toHaveBeenCalledTimes(5)
  release()
  expect(await screen.findByRole('button', batch)).toBeEnabled()
})
