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
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { CprGateways } from '..'

afterEach(() => {
  vi.restoreAllMocks()
  window.sessionStorage.clear()
})

const digest = 'a'.repeat(64)
function openPage(
  options: {
    available?: boolean
    busy?: boolean
    missing?: boolean
    empty?: boolean
    traffic?: { raw_bytes: number; wire_bytes: number }
    logs?: { at: number; event: string }[]
  } = {}
) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const replies: Record<string, unknown> = {
    '/api/cpr-gateways/': {
      available: options.available ?? true,
      version: 'v1.0.2',
      sha256: digest,
      prepared: [],
      aliases: options.empty ? [] : ['gateway-west', 'gateway-east'],
      gateways: options.empty
        ? []
        : [
            {
              alias: 'gateway-west',
              busy: options.busy ?? false,
              last_action: '',
              last_result: '',
              last_at: 0,
            },
          ],
    },
    '/api/cpr-gateways/gateway-west': options.missing
      ? { state: 'missing', sha256: '', version: '', logs: [] }
      : {
          state: 'active',
          sha256: 'b'.repeat(64),
          version: 'v1.0.1',
          transport_status: 'ready',
          transport: {
            allow_cache: false,
            max_raw_mib: 24,
            max_cache_mib: 128,
            ttl_seconds: 60,
            multi_copy: false,
            moved_images: false,
            chat: true,
            private_ws: true,
          },
          metrics: {
            cache_hits: 15,
            delta_transfers: 15,
            full_transfers: 24,
            ...options.traffic,
            saved_bytes: options.traffic
              ? Math.max(
                  0,
                  options.traffic.raw_bytes - options.traffic.wire_bytes
                )
              : 5000000,
            exchanges: 412,
            origin_posts: 389,
            transactions: 8,
            snapshots: 3,
            snapshot_bytes: 1024,
            active_uploads: 0,
            active_ws: 0,
            misses: 5,
            failures: 1,
          },
          logs: options.logs ?? [{ at: 1800000000, event: 'cache_cleared' }],
        },
    '/api/verify/methods': {
      scope: 'cpr.gateway',
      methods: [{ method: 'password', available: true }],
      oauth_providers: [],
      password_encryption_enabled: false,
    },
  }
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (!(url in replies)) throw new Error('Unexpected request')
    return { data: { success: true, data: replies[url] } }
  })
  render(
    <QueryClientProvider client={client}>
      <CprGateways />
    </QueryClientProvider>
  )
  return userEvent.setup()
}

test('an update binds verification and the command to the same host and package', async () => {
  const user = openPage()
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: {
          proof_token: 'one-use-proof',
          expires_at: Math.floor(Date.now() / 1000) + 120,
          method: 'password',
          scope: 'cpr.gateway',
        },
      },
    })
    .mockResolvedValueOnce({ status: 202, data: { success: true } })
  expect(await screen.findByText('412')).toBeVisible()
  expect(screen.getByText('Cache cleared')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Sync update' }))
  const confirm = within(await screen.findByRole('alertdialog'))
  expect(confirm.getByText(/v1\.0\.2/)).toBeVisible()
  await user.click(confirm.getByRole('button', { name: 'Sync update' }))
  expect(post).not.toHaveBeenCalled()
  await user.type(
    await screen.findByLabelText('Password', { selector: 'input' }),
    'test-only'
  )
  await user.click(screen.getByRole('button', { name: 'Verify' }))
  const context = {
    alias: 'gateway-west',
    action: 'update',
    replacement: '',
    sha256: digest,
  }
  await waitFor(() => expect(post).toHaveBeenCalledTimes(2))
  expect(post).toHaveBeenNthCalledWith(
    1,
    '/api/verify',
    expect.objectContaining({ scope: 'cpr.gateway', context }),
    expect.anything()
  )
  expect(post).toHaveBeenNthCalledWith(2, '/api/cpr-gateways/', context, {
    headers: { 'X-Security-Proof': 'one-use-proof' },
  })
})

test('only unused SSH aliases can be selected and cancelling verification sends no command', async () => {
  const user = openPage({ missing: true })
  const post = vi.spyOn(api, 'post')
  expect(await screen.findByRole('button', { name: 'Deploy' })).toBeEnabled()
  await user.click(screen.getByRole('button', { name: 'Add server' }))
  const dialog = within(await screen.findByRole('dialog'))
  expect(dialog.queryByRole('option', { name: 'gateway-west' })).toBeNull()
  await user.selectOptions(dialog.getByRole('combobox'), 'gateway-east')
  await user.click(dialog.getByRole('button', { name: 'Save' }))
  const input = await screen.findByLabelText('Password', { selector: 'input' })
  expect(input).toBeVisible()
  await user.keyboard('{Escape}')
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(post).not.toHaveBeenCalled()
})

test('an unavailable package leaves statistics readable and disables installation', async () => {
  openPage({ available: false })
  expect(await screen.findByText('412')).toBeVisible()
  expect(screen.getByRole('button', { name: 'Sync update' })).toBeDisabled()
})

test('a busy gateway cannot be modified or probed while its command runs', async () => {
  openPage({ busy: true })
  expect(await screen.findByRole('button', { name: 'Remove' })).toBeDisabled()
  expect(vi.mocked(api.get).mock.calls.map(([url]) => url)).not.toContain(
    '/api/cpr-gateways/gateway-west'
  )
})

test('an empty inventory allows setup and blocks registration until the client files are mounted', async () => {
  const user = openPage({ empty: true })
  const post = vi.spyOn(api, 'post')
  await screen.findByText('No remote servers')
  await user.click(screen.getByRole('button', { name: 'Add server' }))
  const dialog = within(await screen.findByRole('dialog'))
  await user.type(
    dialog.getByLabelText('Existing administrator SSH alias'),
    'west'
  )
  await user.type(dialog.getByLabelText('Gateway private IPv4'), '10.203.47.19')
  await user.type(
    dialog.getByLabelText('CPR HTTPS hostname'),
    'cpr.example.org'
  )
  await user.click(dialog.getByRole('button', { name: 'Generate commands' }))
  const prepare = await dialog.findByRole('button', {
    name: /Prepare the gateway/,
  })
  await user.click(prepare)
  const script = await navigator.clipboard.readText()
  expect(script).toContain('StrictHostKeyChecking=yes')
  expect(script).toContain('"listen":"10.203.47.19:8443"')
  expect(script).toContain('https://cpr.example.org')
  expect(script).not.toContain('BEGIN PRIVATE KEY')
  expect(dialog.queryByRole('button', { name: 'Save' })).toBeNull()
  await user.click(dialog.getByRole('button', { name: 'Check configuration' }))
  expect(await dialog.findByRole('alert')).toHaveTextContent(
    /Configuration not detected/
  )
  vi.mocked(api.get).mockResolvedValueOnce({
    data: {
      success: true,
      data: {
        aliases: ['west'],
        prepared: ['west'],
        gateways: [],
        available: true,
        version: 'v1.0.2',
        sha256: digest,
      },
    },
  })
  await user.click(dialog.getByRole('button', { name: 'Check configuration' }))
  expect(await dialog.findByRole('button', { name: 'Save' })).toBeEnabled()
  await user.keyboard('{Escape}')
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(
    screen.getByRole('button', { name: 'Passwordless SSH requirements' })
  ).toHaveAttribute('aria-expanded', 'true')
  expect(post).not.toHaveBeenCalled()
})

test('invalid SSH names and public addresses never produce shell commands', async () => {
  const user = openPage({ empty: true })
  await screen.findByText('No remote servers')
  await user.click(screen.getByRole('button', { name: 'Add server' }))
  const dialog = within(await screen.findByRole('dialog'))
  const alias = dialog.getByLabelText('Existing administrator SSH alias')
  await user.type(alias, 'west;id')
  const ip = dialog.getByLabelText('Gateway private IPv4')
  await user.type(ip, '8.8.8.8')
  await user.type(
    dialog.getByLabelText('CPR HTTPS hostname'),
    'cpr.example.org'
  )
  await user.click(dialog.getByRole('button', { name: 'Generate commands' }))
  await waitFor(() => expect(alias).toHaveAttribute('aria-invalid', 'true'))
  expect(ip).toHaveAttribute('aria-invalid', 'true')
  expect(dialog.queryByText('Copy command')).toBeNull()
})

test('gateway logs keep a fixed height while navigating the partial last page', async () => {
  const logs = Array.from({ length: 6 }, (_, i) => ({
    at: 1800000000 + i,
    event: i === 5 ? 'cache_cleared' : 'ready',
  }))
  const user = openPage({ logs })
  const section = await screen.findByRole('region', { name: 'Gateway logs' })
  expect(section).toHaveClass('h-96')
  const view = within(section)
  expect(view.getAllByText('Ready')).toHaveLength(5)
  expect(view.queryByText('Cache cleared')).toBeNull()
  expect(
    view.getByRole('button', { name: 'Go to previous page' })
  ).toBeDisabled()
  await user.click(view.getByRole('button', { name: 'Go to next page' }))
  expect(view.getByText('Cache cleared')).toBeVisible()
  expect(view.getByRole('button', { name: 'Go to next page' })).toBeDisabled()
  expect(section).toHaveClass('h-96')
  await user.click(view.getByRole('button', { name: 'Go to previous page' }))
  expect(view.getAllByText('Ready')).toHaveLength(5)
})

test('settings validate limits and bind the complete policy to verification', async () => {
  const user = openPage()
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: {
          proof_token: 'proof',
          expires_at: Math.floor(Date.now() / 1000) + 120,
          method: 'password',
          scope: 'cpr.gateway',
        },
      },
    })
    .mockResolvedValueOnce({ data: { success: true }, status: 202 })
  const save = await screen.findByRole('button', { name: 'Save and sync' })
  expect(save).toBeDisabled()
  expect(screen.getByText('75%')).toBeVisible()
  const raw = screen.getByRole('spinbutton', {
    name: 'Raw request limit (MiB)',
  })
  expect(raw).toHaveValue(24)
  expect(raw).toHaveAccessibleDescription(/32 MiB.*16 MiB/)
  for (const invalid of ['0', '65']) {
    await user.clear(raw)
    await user.type(raw, invalid)
    expect(raw).toHaveAttribute('aria-invalid', 'true')
    expect(save).toBeDisabled()
  }
  for (const valid of ['1', '64', '32']) {
    await user.clear(raw)
    await user.type(raw, valid)
    expect(raw).toHaveAttribute('aria-invalid', 'false')
    expect(save).toBeEnabled()
  }
  const size = screen.getByRole('spinbutton', {
    name: 'Maximum cache size (MiB)',
  })
  expect(size).toHaveValue(128)
  await user.clear(size)
  await user.type(size, '129')
  expect(save).toBeDisabled()
  await user.clear(size)
  await user.type(size, '64')
  await user.click(
    screen.getByRole('switch', { name: 'Allow short-term request caching' })
  )
  await user.click(
    screen.getByRole('switch', { name: 'Copy multiple matching ranges' })
  )
  await user.click(save)
  await user.click(
    within(await screen.findByRole('alertdialog')).getByRole('button', {
      name: 'Save and sync',
    })
  )
  expect(post).not.toHaveBeenCalled()
  await user.type(
    await screen.findByLabelText('Password', { selector: 'input' }),
    'test-only'
  )
  await user.click(screen.getByRole('button', { name: 'Verify' }))
  const context = {
    action: 'configure',
    alias: 'gateway-west',
    replacement: '',
    sha256: 'b'.repeat(64),
    transport: {
      allow_cache: true,
      max_raw_mib: 32,
      max_cache_mib: 64,
      ttl_seconds: 60,
      multi_copy: true,
      moved_images: false,
      chat: true,
      private_ws: true,
    },
  }
  await waitFor(() => expect(post).toHaveBeenCalledTimes(2))
  expect(post).toHaveBeenNthCalledWith(
    1,
    '/api/verify',
    expect.objectContaining({ scope: 'cpr.gateway', context }),
    expect.anything()
  )
  expect(post).toHaveBeenNthCalledWith(2, '/api/cpr-gateways/', context, {
    headers: { 'X-Security-Proof': 'proof' },
  })
})

test('cancelling a cache clear leaves the gateway untouched', async () => {
  const user = openPage({ logs: [] })
  const post = vi.spyOn(api, 'post')
  expect(await screen.findByText('No gateway logs yet')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Clear cache' }))
  const confirm = within(await screen.findByRole('alertdialog'))
  expect(confirm.getByText(/Clear snapshots/)).toBeVisible()
  await user.click(confirm.getByRole('button', { name: 'Cancel' }))
  expect(post).not.toHaveBeenCalled()
})

test.each([
  { traffic: { raw_bytes: 8000000, wire_bytes: 3000000 }, expected: '62.5%' },
  { traffic: { raw_bytes: 300, wire_bytes: 200 }, expected: '33.33%' },
  { traffic: { raw_bytes: 400, wire_bytes: 400 }, expected: '0%' },
  {
    traffic: { raw_bytes: 1000, wire_bytes: 1148 },
    expected: '-14.8% · Expanded',
  },
  { traffic: { raw_bytes: 0, wire_bytes: 0 }, expected: '—' },
  { traffic: undefined, expected: '—' },
])(
  'gateway traffic savings for $traffic display $expected',
  async ({ traffic, expected }) => {
    openPage({ traffic })
    const label = await screen.findByText('Traffic savings percentage')
    expect(label.nextElementSibling).toHaveTextContent(expected)
    expect(screen.getByText('75%')).toBeVisible()
  }
)
