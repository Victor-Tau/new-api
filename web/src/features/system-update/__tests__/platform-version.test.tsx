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
import { act, render, screen, within } from '@testing-library/react'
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

import { UpdateCheckerSection } from '@/features/system-settings/maintenance/update-checker-section'
import zhCN from '@/i18n/locales/zh.json'
import { api } from '@/lib/api'
import { createAppQueryClient } from '@/lib/query-client'
import { ROLE } from '@/lib/roles'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { useAuthStore } from '@/stores/auth-store'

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
  runningVersion = 'v0.7.0'
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/system-update/status') {
      if (runningVersion === null) throw new Error('Status unavailable')
      return {
        data: {
          success: true,
          data: {
            managed,
            enabled,
            version: runningVersion,
            state: { phase: 'idle', active: runningVersion },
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
