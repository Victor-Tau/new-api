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
import { act, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18next from 'i18next'
import { afterAll, afterEach, expect, test, vi } from 'vitest'

import { dashboardTabs } from '@/features/dashboard/section-registry'
import { useSidebarData } from '@/hooks/use-sidebar-data'
import zh from '@/i18n/locales/zh.json'
import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { ServiceMap } from '../service-map'

vi.hoisted(() => {
  window.__NEW_API_SITE__ = {
    split: true,
    id: 1,
    kind: 'platform',
    root: '/platform/',
    retailRoot: '/retail/',
  }
})

afterAll(() => {
  delete window.__NEW_API_SITE__
})

afterEach(async () => {
  await act(async () => {
    useAuthStore.getState().auth.reset()
    await i18next.changeLanguage('en')
  })
  i18next.removeResourceBundle('zhCN', 'translation')
})

const admin = { id: 1, username: 'operator', role: ROLE.ADMIN }
const counts = {
  retail: { from_platform: 3, to_relay: 12345 },
  enterprise: { from_platform: 8, to_relay: 0 },
  platform_to_relay: 12,
}

function renderMap() {
  const client = new QueryClient()
  render(
    <QueryClientProvider client={client}>
      <ServiceMap />
    </QueryClientProvider>
  )
  return userEvent.setup()
}

test('pending counts keep the panel busy and do not render provisional zeros', () => {
  vi.spyOn(api, 'get').mockReturnValue(new Promise(() => {}))
  renderMap()
  expect(screen.getByText('Service call counts')).toHaveAttribute(
    'aria-busy',
    'true'
  )
  expect(screen.queryByRole('figure')).not.toBeInTheDocument()
})

test('a complete response labels all five directed connections, including a real zero', async () => {
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValue({ data: { success: true, data: counts } })
  renderMap()
  const figure = within(
    await screen.findByRole('figure', { name: 'System architecture' })
  )
  expect(get).toHaveBeenCalledWith('/api/data/architecture')
  expect(figure.getAllByRole('img')).toHaveLength(5)
  for (const name of [
    'Platform service to Personal service · 3',
    'Platform service to Enterprise service · 8',
    'Platform service to Shared model service · 12',
    'Personal service to Shared model service · 12,345',
    'Enterprise service to Shared model service · 0',
  ]) {
    expect(figure.getByRole('img', { name })).toBeVisible()
  }
  expect(figure.getByText('12,345')).toBeVisible()
  expect(figure.getByText('0')).toBeVisible()
  expect(figure.getByText('Business and profile databases')).toBeVisible()
  const legend = figure
    .getByText('Management and configuration')
    .closest('figcaption')
  expect(legend).toHaveClass('flex-wrap', 'justify-start')
  expect(legend?.nextElementSibling).toHaveClass('service-map')
  expect(figure.getByText('Relay operations')).toBeVisible()
  for (const step of [
    'Authorize and audit commands',
    'Reserve and settle charges',
    'Check contracts and member limits',
    'Route requests to upstream providers',
    'Local configuration and receipts',
  ]) {
    expect(figure.getByText(step)).toBeVisible()
  }
  // Both grid orientations must anchor each label to the same connection.
  expect(
    figure.getByRole('img', { name: /Personal service to Shared/ })
  ).toHaveClass('[grid-area:retailRelay]')
  expect(
    figure.getByRole('img', { name: /Enterprise service to Shared/ })
  ).toHaveClass('[grid-area:enterpriseRelay]')
  expect(
    figure.getByRole('img', { name: /Platform service to Shared/ })
  ).toHaveClass('[grid-area:configure]')
})

test('refresh distinguishes an unreachable origin from a restricted edge and restores both', async () => {
  vi.spyOn(api, 'get')
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: { retail: { from_platform: 14, to_relay: null } },
      },
    })
    .mockResolvedValue({ data: { success: true, data: counts } })
  const user = renderMap()
  expect(
    await screen.findByRole('img', {
      name: 'Personal service to Shared model service · Not available',
    })
  ).toBeVisible()
  expect(
    screen.getByRole('img', {
      name: 'Platform service to Enterprise service · Restricted',
    })
  ).toBeVisible()
  expect(screen.queryByText('0')).not.toBeInTheDocument()
  await user.tab()
  expect(screen.getByRole('button', { name: 'Refresh' })).toHaveFocus()
  await user.keyboard('{Enter}')
  expect(await screen.findByText('12,345')).toBeVisible()
  expect(screen.queryByText('Not available')).not.toBeInTheDocument()
})

test('missing verification enrollment gives the avatar path instead of a generic failure', async () => {
  vi.spyOn(api, 'get').mockRejectedValue({
    response: { status: 403, data: { code: 'SECURITY_ENROLLMENT_REQUIRED' } },
  })
  renderMap()
  expect(
    await screen.findByText(/Open Security & Access from your avatar/)
  ).toBeVisible()
  expect(screen.queryByRole('figure')).not.toBeInTheDocument()
})

test('a rejected query shows a retry action without inventing counts', async () => {
  vi.spyOn(api, 'get')
    .mockResolvedValueOnce({ data: { success: false } })
    .mockResolvedValue({ data: { success: true, data: counts } })
  const user = renderMap()
  expect(await screen.findByText('Could not load service calls')).toBeVisible()
  expect(screen.queryByRole('figure')).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Retry' }))
  expect(await screen.findByRole('figure')).toBeVisible()
})

test('compact counts keep the exact accessible value when switching languages', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { ...counts, platform_to_relay: 1234567 } },
  })
  renderMap()
  expect(await screen.findByText('1.2M')).toBeVisible()
  expect(screen.getByRole('img', { name: /1,234,567/ })).toBeVisible()
  i18next.addResourceBundle('zhCN', 'translation', zh.translation)
  await act(async () => {
    await i18next.changeLanguage('zhCN')
  })
  expect(screen.getByText('123.5万')).toBeVisible()
  expect(
    screen.getByRole('img', { name: '平台服务 到 共享模型服务 · 1,234,567' })
  ).toBeVisible()
})

function DashboardLinks() {
  const { navGroups } = useSidebarData()
  return navGroups
    .flatMap((group) => group.items)
    .map(
      (item) =>
        'url' in item && (
          <a key={item.url} href={item.url}>
            {item.title}
          </a>
        )
    )
}

test('only enterprise log access opens the map without exposing retail analytics', () => {
  const user = {
    ...admin,
    permissions: { admin_permissions: { organization: { logs: true } } },
  }
  useAuthStore.getState().auth.setUser(user)
  render(<DashboardLinks />)
  expect(
    screen.getByRole('link', { name: 'System architecture' })
  ).toHaveAttribute('href', '/dashboard/architecture')
  expect(dashboardTabs(user)).toEqual(['architecture'])
  expect(dashboardTabs(admin)).toEqual([])
  expect(dashboardTabs({ ...admin, role: ROLE.SUPER_ADMIN })).toEqual([
    'models',
    'flow',
    'users',
    'architecture',
  ])
})
