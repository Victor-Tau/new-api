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
import { QueryClientProvider, type QueryClient } from '@tanstack/react-query'
import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18n from 'i18next'
import {
  afterAll,
  afterEach,
  beforeAll,
  beforeEach,
  expect,
  test,
  vi,
} from 'vitest'

import type { GatewayStatus } from '@/features/cpr-gateways/api'
import { UpdateCheckerSection } from '@/features/system-settings/maintenance/update-checker-section'
import zhCN from '@/i18n/locales/zh.json'
import { api } from '@/lib/api'
import { createAppQueryClient } from '@/lib/query-client'
import { ROLE } from '@/lib/roles'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { useAuthStore } from '@/stores/auth-store'

import { statusKey, type UpdateState } from '../api'
import type { SystemRelease } from '../releases'
import { useSystemUpdateStore } from '../store'
import { SystemUpdateAction } from '../system-update-action'

vi.hoisted(() => {
  window.__NEW_API_SITE__ = {
    id: 1,
    kind: 'platform',
    root: '/platform/',
    retailRoot: '/retail/',
  }
})

let client: QueryClient
let runningVersion: string | null
let managed: boolean
let enabled: boolean
let coordinated: boolean | undefined
let operation: Partial<UpdateState>
let releaseOptions: Partial<SystemRelease>
const inventory = vi.fn<
  () => Promise<{
    aliases: string[]
    gateways: { alias: string; busy?: boolean }[]
    version?: string
  }>
>()
const probe =
  vi.fn<(alias: string) => Promise<Pick<GatewayStatus, 'state' | 'version'>>>()

beforeAll(() => {
  i18n.addResourceBundle('zhCN', 'translation', zhCN.translation, true, true)
  if (!HTMLElement.prototype.getAnimations) {
    Object.defineProperty(HTMLElement.prototype, 'getAnimations', {
      configurable: true,
      value: () => [],
    })
    return () => {
      Reflect.deleteProperty(HTMLElement.prototype, 'getAnimations')
    }
  }
})

beforeEach(() => {
  client = createAppQueryClient()
  client.setQueryData(STATUS_QUERY_KEY, { system_name: 'New API' })
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  managed = true
  enabled = true
  coordinated = undefined
  operation = {}
  releaseOptions = {}
  inventory.mockReset().mockResolvedValue({ aliases: [], gateways: [] })
  probe.mockReset()
  runningVersion = 'v0.7.0'
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/cpr-gateways/') {
      return { data: { success: true, data: await inventory() } }
    }
    if (url.startsWith('/api/cpr-gateways/')) {
      const alias = url.slice('/api/cpr-gateways/'.length)
      return { data: { success: true, data: await probe(alias) } }
    }
    if (url === '/api/verify/methods') {
      return {
        data: {
          success: true,
          data: {
            scope: 'system.update',
            methods: [{ method: '2fa', available: true }],
            oauth_providers: [],
            password_encryption_enabled: false,
          },
        },
      }
    }
    if (url === '/api/system-update/status') {
      if (runningVersion === null) throw new Error('Status unavailable')
      return {
        data: {
          success: true,
          data: {
            managed,
            enabled,
            coordinated,
            version: runningVersion,
            state: { phase: 'idle', active: runningVersion, ...operation },
          },
        },
      }
    }
    if (url === '/api/system-update/releases') {
      return {
        data: {
          success: true,
          data: [
            {
              tag_name: 'v0.7.1',
              draft: false,
              prerelease: false,
              body: 'Coordinated release',
              ...releaseOptions,
            },
          ],
        },
      }
    }
    throw new Error(`Unexpected request to ${url}`)
  })
})

afterEach(async () => {
  await act(() => i18n.changeLanguage('en'))
  client.clear()
  useAuthStore.getState().auth.reset()
  useSystemUpdateStore.setState({ snapshot: null })
  localStorage.clear()
})

afterAll(() => {
  delete window.__NEW_API_SITE__
})

test('platform header, maintenance and download use the running version when public config has none', async () => {
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={client}>
      <SystemUpdateAction />
      <UpdateCheckerSection />
    </QueryClientProvider>
  )

  const triggers = await screen.findAllByRole('button', {
    name: 'New version available: v0.7.1',
  })
  expect(triggers).toHaveLength(2)
  expect(within(triggers[1]).getByText('v0.7.0')).toBeVisible()
  await user.click(triggers[0])
  const dialog = within(await screen.findByRole('dialog'))
  expect(await dialog.findByText('v0.7.0')).toBeVisible()
  expect(
    await dialog.findByRole('button', { name: 'Download update' })
  ).toBeEnabled()
  await act(() => i18n.changeLanguage('zhCN'))
  expect(await dialog.findByRole('button', { name: '下载更新' })).toBeEnabled()
})

test('a failed update status never enables download from stale public config and a recheck recovers', async () => {
  const user = userEvent.setup()
  client.setQueryData(STATUS_QUERY_KEY, { version: 'v0.6.1' })
  runningVersion = null
  render(
    <QueryClientProvider client={client}>
      <SystemUpdateAction />
    </QueryClientProvider>
  )
  await user.click(screen.getByRole('button'))
  const dialog = within(await screen.findByRole('dialog'))
  expect(await dialog.findByText('Cannot read update status')).toBeVisible()
  expect(dialog.getByText('Unknown version')).toBeVisible()
  await act(() => i18n.changeLanguage('zhCN'))
  expect(await dialog.findByText('无法读取更新状态')).toBeVisible()
  expect(dialog.getByRole('button', { name: '检查更新' })).toBeEnabled()
  expect(dialog.queryByRole('link', { name: '四服务升级步骤' })).toBeNull()
  await act(() => i18n.changeLanguage('en'))
  expect(dialog.queryByRole('button', { name: 'Download update' })).toBeNull()
  runningVersion = 'v0.7.1'
  await user.click(dialog.getByRole('button', { name: 'Check for updates' }))
  expect(await dialog.findByText('No updates available')).toBeVisible()
  expect(dialog.queryByText('Unknown version')).toBeNull()
  expect(dialog.queryByRole('button', { name: 'Download update' })).toBeNull()
})

test('opening maintenance refreshes a cached release against the running version after an external upgrade', async () => {
  const user = userEvent.setup()
  const now = Date.now()
  useSystemUpdateStore.getState().setSnapshot({
    release: { tag_name: 'v0.7.1', prerelease: false },
    lastCheckedAt: now,
    lastAttemptAt: now,
    error: null,
  })
  render(
    <QueryClientProvider client={client}>
      <UpdateCheckerSection />
    </QueryClientProvider>
  )
  const trigger = await screen.findByRole('button', {
    name: 'New version available: v0.7.1',
  })
  runningVersion = 'v0.7.1'
  await user.click(trigger)
  const dialog = within(await screen.findByRole('dialog'))
  expect(await dialog.findByText('No updates available')).toBeVisible()
  expect(dialog.queryByRole('button', { name: 'Download update' })).toBeNull()
  expect(within(trigger).getByText('v0.7.1')).toBeInTheDocument()
})

test('unmanaged deployments retain versions and link to the coordinated manual upgrade in both languages', async () => {
  managed = false
  enabled = false
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={client}>
      <SystemUpdateAction />
    </QueryClientProvider>
  )
  await user.click(
    await screen.findByRole('button', { name: 'New version available: v0.7.1' })
  )
  const dialog = within(await screen.findByRole('dialog'))
  expect(await dialog.findByText('v0.7.0')).toBeVisible()
  expect(
    await dialog.findByRole('link', { name: 'Four-service upgrade guide' })
  ).toHaveAttribute(
    'href',
    'https://github.com/Victor-Tau/new-api/blob/main/docs/deployment/deployment.md#在线升级'
  )
  expect(
    dialog.queryByText('Online updates require a signed Docker release.')
  ).toBeNull()
  expect(dialog.queryByRole('button', { name: 'Download update' })).toBeNull()
  expect(dialog.queryByRole('button', { name: 'Restart service' })).toBeNull()
  expect(
    dialog.getByRole('button', { name: 'Check for updates' })
  ).toBeEnabled()
  await act(() => i18n.changeLanguage('zhCN'))
  expect(
    await dialog.findByRole('link', { name: '四服务升级步骤' })
  ).toBeVisible()
  expect(dialog.getByText(/手动升级/)).toBeVisible()
  expect(await dialog.findByRole('region', { name: '发布说明' })).toBeVisible()
})

test('managed deployments that cannot install still explain the signed release requirement', async () => {
  enabled = false
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={client}>
      <SystemUpdateAction />
    </QueryClientProvider>
  )
  await user.click(
    await screen.findByRole('button', { name: 'New version available: v0.7.1' })
  )
  const dialog = within(await screen.findByRole('dialog'))
  expect(
    await dialog.findByText('Online updates require a signed Docker release.')
  ).toBeVisible()
  expect(
    dialog.queryByRole('link', { name: 'Four-service upgrade guide' })
  ).toBeNull()
  expect(dialog.queryByRole('button', { name: 'Download update' })).toBeNull()
  await act(() => i18n.changeLanguage('zhCN'))
  expect(
    await dialog.findByText('在线更新需要使用已签名的 Docker 发布版本。')
  ).toBeVisible()
  expect(dialog.queryByRole('button', { name: '下载更新' })).toBeNull()
})
async function openUpdateFromMaintenance() {
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={client}>
      <SystemUpdateAction />
      <UpdateCheckerSection />
    </QueryClientProvider>
  )
  const buttons = await screen.findAllByRole('button', {
    name: 'New version available: v0.7.1',
  })
  expect(inventory).not.toHaveBeenCalled()
  await user.click(buttons[1])
  await screen.findByRole('dialog')
  return user
}

test('only the open root dialog probes registered gateways and shows the running versions', async () => {
  coordinated = true
  const aliases = [
    'east',
    'west',
    'empty',
    'unknown',
    'offline',
    'stopped',
    'updating',
    'old',
  ]
  inventory.mockResolvedValue({
    version: 'v9.9.9',
    aliases: aliases.slice(0, -1),
    gateways: aliases.map((alias) => ({ alias, busy: alias === 'updating' })),
  })
  let concurrent = 0
  let peak = 0
  probe.mockImplementation(async (alias) => {
    concurrent++
    peak = Math.max(peak, concurrent)
    await Promise.resolve()
    concurrent--
    if (alias === 'east') return { state: 'active', version: 'v1.3.0' }
    if (alias === 'west') return { state: 'active', version: 'v1.4.0' }
    if (alias === 'empty') return { state: 'missing', version: 'v8.0.0' }
    if (alias === 'unknown') return { state: 'unknown', version: 'v8.0.0' }
    if (alias === 'stopped') return { state: 'inactive', version: 'v8.0.0' }
    throw new Error('Private SSH diagnostics')
  })
  const user = await openUpdateFromMaintenance()
  const section = within(
    await screen.findByRole('region', { name: 'Private gateway versions' })
  )
  expect(await section.findByText('v1.3.0')).toBeVisible()
  expect(section.getByText('v1.4.0')).toBeVisible()
  expect(section.getByText('Not installed')).toBeVisible()
  expect(section.getByText('Gateway status unknown')).toBeVisible()
  expect(section.getByText('Inactive')).toBeVisible()
  expect(section.getByText('Gateway probe failed')).toBeVisible()
  expect(section.getByText('Gateway operation in progress')).toBeVisible()
  expect(section.getByText('SSH alias unavailable')).toBeVisible()
  expect(
    section.queryByText(/v8.0.0|v9.9.9|Private SSH diagnostics/)
  ).toBeNull()
  expect(peak).toBeLessThanOrEqual(4)
  expect(probe).toHaveBeenCalledTimes(6)
  expect(probe).not.toHaveBeenCalledWith('old')
  expect(probe).not.toHaveBeenCalledWith('updating')
  probe.mockResolvedValue({ state: 'active', version: 'v1.5.0' })
  await user.click(
    section.getByRole('button', { name: 'Refresh gateway versions' })
  )
  expect(await section.findAllByText('v1.5.0')).toHaveLength(6)
  expect(section.queryByText('v1.3.0')).toBeNull()
  await act(() =>
    useAuthStore
      .getState()
      .auth.setUser({ id: 2, username: 'admin', role: ROLE.ADMIN })
  )
  expect(screen.queryByText('Private gateway versions')).toBeNull()
  expect(screen.queryByText('east')).toBeNull()
  await user.keyboard('{Escape}')
  const entries = await screen.findAllByRole('button', {
    name: 'New version available: v0.7.1',
  })
  await user.click(entries[0])
  expect(
    await screen.findByText('Only the root administrator can install updates.')
  ).toBeVisible()
  expect(screen.queryByRole('button', { name: 'Download update' })).toBeNull()
  expect(inventory).toHaveBeenCalledTimes(2)
  expect(probe).toHaveBeenCalledTimes(12)
})

test('an empty gateway list does not block a coordinated update and differs from a failed list', async () => {
  coordinated = true
  managed = false
  inventory.mockResolvedValueOnce({ aliases: ['reserved'], gateways: [] })
  const user = await openUpdateFromMaintenance()
  expect(
    await screen.findByText(/No private gateways are configured/)
  ).toBeVisible()
  expect(probe).not.toHaveBeenCalled()
  expect(screen.queryByText(/no update manager/)).toBeNull()
  expect(screen.getByRole('button', { name: 'Download update' })).toBeEnabled()
  inventory.mockRejectedValueOnce({ response: { status: 500 } })
  await user.click(
    screen.getByRole('button', { name: 'Refresh gateway versions' })
  )
  expect(
    await screen.findByText('Could not load private gateways.')
  ).toBeVisible()
  expect(screen.queryByText(/No private gateways are configured/)).toBeNull()
  await act(() => i18n.changeLanguage('zhCN'))
  expect(screen.getByText('无法读取私有网关列表。')).toBeVisible()
  expect(screen.getByText('私有网关版本')).toBeVisible()
})

async function verifyOperation(user: ReturnType<typeof userEvent.setup>) {
  await user.type(
    await screen.findByLabelText('Authenticator code or backup code'),
    '123456'
  )
  await user.click(screen.getByRole('button', { name: 'Verify' }))
}

function mockUpdateActions(dropRestartResponse = false) {
  const commands: unknown[] = []
  vi.spyOn(api, 'post').mockImplementation(async (url, data, config) => {
    if (url === '/api/verify') {
      return {
        data: {
          success: true,
          data: {
            scope: 'system.update',
            method: '2fa',
            expires_at: Math.floor(Date.now() / 1000) + 60,
            proof_token: 'proof',
          },
        },
      }
    }
    expect(url).toBe('/api/system-update/')
    expect(config?.headers?.['X-Security-Proof']).toBe('proof')
    commands.push(data)
    if (operation.phase !== 'ready') {
      operation = {
        ...operation,
        id: 'attempt',
        phase: 'ready',
        pending: 'v0.7.1',
      }
    } else {
      operation = { ...operation, id: 'attempt', phase: 'backing_up' }
      runningVersion = null
      if (dropRestartResponse) throw { response: { status: 503 } }
    }
    return { data: { success: true, data: { ...operation } } }
  })
  return commands
}

async function confirmInstall(user: ReturnType<typeof userEvent.setup>) {
  await user.click(
    await screen.findByRole('button', { name: 'Install update' })
  )
  const confirmation = within(await screen.findByRole('alertdialog'))
  expect(
    confirmation.getByText(/A failed backup stops the update/)
  ).toBeVisible()
  await user.click(confirmation.getByRole('button', { name: 'Install update' }))
  await verifyOperation(user)
}

test('a coordinated update verifies both commands and reconnects through backup, switching, gateway sync and recovery', async () => {
  coordinated = true
  releaseOptions = {
    minimum_version: 'v0.6.0',
    docker_only: false,
    rollback_safe: false,
  }
  operation = { previous: 'v0.6.9' }
  const commands = mockUpdateActions()
  const user = await openUpdateFromMaintenance()
  expect(screen.getByText('Coordinated system update')).toBeVisible()
  expect(screen.queryByRole('button', { name: /Roll back to/ })).toBeNull()
  await user.click(
    await screen.findByRole('button', { name: 'Download update' })
  )
  await verifyOperation(user)
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Install update' })).toBeEnabled()
  )
  await confirmInstall(user)
  expect(await screen.findByText(/Connection interrupted/)).toBeVisible()
  expect(screen.getByText('Disconnected')).toBeVisible()
  expect(screen.getByText(/Backing up databases/)).toBeVisible()
  expect(screen.queryByRole('button', { name: 'Install update' })).toBeNull()
  runningVersion = 'v0.7.0'
  operation.phase = 'switching'
  expect(
    await screen.findByText(
      /Switching all four services/,
      {},
      { timeout: 5000 }
    )
  ).toBeVisible()
  expect(screen.queryByText(/Connection interrupted/)).toBeNull()
  expect(screen.getByRole('button', { name: 'Install update' })).toBeDisabled()
  const stages = [
    ['syncing_gateways', /Updating installed private gateways/],
    ['checking', /Checking that all four services/],
    ['recovering', /Restoring the previous deployment/],
    ['recovered', /Update failed. The previous version is running again/],
  ] as const
  for (const [phase, description] of stages) {
    operation.phase = phase
    await act(() => client.invalidateQueries({ queryKey: statusKey }))
    expect(await screen.findByText(description)).toBeVisible()
    expect(screen.queryByRole('button', { name: /Roll back to/ })).toBeNull()
  }
  expect(screen.getByText('Previous version restored')).toBeVisible()
  expect(screen.getByRole('button', { name: 'Download update' })).toBeEnabled()
  expect(commands).toEqual([
    { action: 'download', target: 'v0.7.1', channel: 'stable' },
    { action: 'restart', target: 'v0.7.1', channel: 'stable' },
  ])
})

test('losing the restart response never replays it and recovery failure requires manual intervention', async () => {
  coordinated = true
  operation = { phase: 'ready', pending: 'v0.7.1', previous: 'v0.6.9' }
  const commands = mockUpdateActions(true)
  const user = await openUpdateFromMaintenance()
  await confirmInstall(user)
  expect(await screen.findByText(/Connection interrupted/)).toBeVisible()
  runningVersion = 'v0.7.0'
  operation.phase = 'recovery_failed'
  enabled = false
  operation.events = [{ phase: 'recovering', at: 1 }]
  expect(
    await screen.findByText(/Automatic recovery failed/, {}, { timeout: 5000 })
  ).toBeVisible()
  expect(screen.getByText('Recovery failed')).toBeVisible()
  expect(screen.queryByText(/signed Docker release/)).toBeNull()
  expect(screen.queryByText('Private gateway versions')).toBeNull()
  expect(
    screen.queryByRole('button', {
      name: /Install update|Roll back to|Download update/,
    })
  ).toBeNull()
  await user.click(screen.getByRole('button', { name: 'Check for updates' }))
  await waitFor(() =>
    expect(
      screen.getByRole('button', { name: 'Check for updates' })
    ).toBeEnabled()
  )
  expect(commands).toEqual([
    { action: 'restart', target: 'v0.7.1', channel: 'stable' },
  ])
})

test('a switch in another tab refreshes the version and probes the gateways again on completion', async () => {
  coordinated = true
  inventory.mockResolvedValue({
    aliases: ['east'],
    gateways: [{ alias: 'east' }],
  })
  probe
    .mockResolvedValueOnce({ state: 'active', version: 'v0.6.1' })
    .mockResolvedValueOnce({ state: 'active', version: 'v0.7.1' })
  await openUpdateFromMaintenance()
  expect(await screen.findByText('v0.6.1')).toBeVisible()
  operation = { phase: 'backing_up', pending: 'v0.7.1' }
  await act(() => client.invalidateQueries({ queryKey: statusKey }))
  expect(await screen.findByText(/Backing up databases/)).toBeVisible()
  expect(screen.queryByText('Private gateway versions')).toBeNull()
  operation = { phase: 'succeeded', previous: 'v0.7.0' }
  runningVersion = 'v0.7.1'
  await act(() => client.invalidateQueries({ queryKey: statusKey }))
  expect(await screen.findByText('Update completed')).toBeVisible()
  const section = within(
    await screen.findByRole('region', { name: 'Private gateway versions' })
  )
  expect(await section.findByText('v0.7.1')).toBeVisible()
  expect(probe).toHaveBeenCalledTimes(2)
  expect(screen.queryByText('v0.6.1')).toBeNull()
  expect(
    screen.queryByRole('button', { name: /Roll back to|Download update/ })
  ).toBeNull()
  expect(screen.getByText('No updates available')).toBeVisible()
})

test('a failed download leaves the current version running and allows a new download', async () => {
  coordinated = true
  operation = { phase: 'failed' }
  await openUpdateFromMaintenance()
  expect(
    await screen.findByText(/update stopped before switching versions/)
  ).toBeVisible()
  expect(screen.getByRole('button', { name: 'Download update' })).toBeEnabled()
  expect(screen.getByRole('button', { name: 'Install update' })).toBeDisabled()
})

test.each([
  ['v0.6.0', /manual upgrade of all four services/],
  ['v0.7.1', /Update to v0.7.1 or later/],
] as const)(
  'a Docker-only coordinated release blocks download with minimum %s',
  async (minimum, message) => {
    coordinated = true
    releaseOptions = {
      minimum_version: minimum,
      docker_only: true,
      rollback_safe: false,
    }
    const user = await openUpdateFromMaintenance()
    expect(await screen.findByText(message)).toBeVisible()
    const button = screen.getByRole('button', { name: 'Download update' })
    expect(button).toBeDisabled()
    await user.click(button)
    expect(
      vi
        .mocked(api.get)
        .mock.calls.some(([url]) => url === '/api/verify/methods')
    ).toBe(false)
    expect(
      screen.queryByText(/Back up the database before installing/)
    ).toBeNull()
  }
)
