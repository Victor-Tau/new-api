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
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterAll, afterEach, expect, test, vi } from 'vitest'

import { DirectionProvider } from '@/context/direction-provider'
import { LogStatCards } from '@/features/dashboard/components/models/log-stat-cards'
import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { siteRoot } from '@/lib/site'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { useAuthStore } from '@/stores/auth-store'

import { AuthenticatedLayout } from '../authenticated-layout'
import { PublicHeader } from '../public-header'
import { SectionPageLayout } from '../section-page-layout'

vi.hoisted(() => {
  window.__NEW_API_SITE__ = {
    id: 1,
    kind: 'platform',
    root: '/platform/',
    retailRoot: '/retail/',
  }
})

afterAll(() => {
  delete window.__NEW_API_SITE__
})

afterEach(() => {
  useAuthStore.getState().auth.reset()
  vi.unstubAllGlobals()
})

async function openPlatform(role: number, showPublicHeader = false) {
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => ({
    data: { success: true, data: url === '/api/notice' ? '' : [] },
  }))
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  client.setQueryData(STATUS_QUERY_KEY, {
    system_name: 'New API',
    SidebarModulesAdmin: JSON.stringify({ personal: { enabled: false } }),
  })
  useAuthStore.getState().auth.setUser({
    id: 1,
    username: 'operator',
    role,
    permissions: { admin_permissions: { organization: { read: true } } },
    sidebar_modules: JSON.stringify({ console: { log: false } }),
  })
  const root = createRootRoute({
    component: () =>
      showPublicHeader ? (
        <PublicHeader siteName='Test site' showNotifications={false} />
      ) : (
        <AuthenticatedLayout />
      ),
  })
  const page = createRoute({ getParentRoute: () => root, path: '$' })
  const dashboard = createRoute({
    getParentRoute: () => root,
    path: '/dashboard/models',
    component: () => <LogStatCards />,
  })
  const router = createRouter({
    basepath: siteRoot,
    routeTree: root.addChildren([page, dashboard]),
    history: createMemoryHistory({
      initialEntries: ['/platform/usage-logs/common'],
    }),
  })
  await router.load()
  render(
    <QueryClientProvider client={client}>
      <DirectionProvider>
        <RouterProvider router={router} />
      </DirectionProvider>
    </QueryClientProvider>
  )
  return { get, user: userEvent.setup(), router }
}

test('platform admins can open request logs and permitted organizations from the same sidebar', async () => {
  const { get, user } = await openPlatform(ROLE.ADMIN)
  const toggle = await screen.findByRole('button', {
    name: 'Toggle Sidebar',
    expanded: true,
  })
  expect(screen.getByRole('link', { name: 'Skip to Main' })).toHaveAttribute(
    'href',
    '#content'
  )
  const main = screen.getByRole('main')
  expect(main).toHaveAttribute('id', 'content')
  expect(main).toHaveAttribute('tabindex', '-1')
  await user.keyboard('{Control>}b{/Control}')
  expect(toggle).toHaveAttribute('aria-expanded', 'false')
  await user.click(toggle)
  expect(toggle).toHaveAttribute('aria-expanded', 'true')
  const logs = screen.getByRole('link', { name: 'Request logs' })
  expect(logs).toHaveAttribute('href', '/platform/usage-logs/common')
  expect(logs).toHaveAttribute('aria-current', 'page')
  expect(screen.getByRole('link', { name: 'Dashboard' })).toHaveAttribute(
    'href',
    '/platform/dashboard/models'
  )
  expect(screen.getByRole('link', { name: 'Task Logs' })).toHaveAttribute(
    'href',
    '/platform/usage-logs/task'
  )
  expect(screen.getByRole('link', { name: 'Channels' })).toBeVisible()
  expect(screen.getByRole('link', { name: 'Personal users' })).toHaveAttribute(
    'href',
    '/platform/users'
  )
  expect(screen.queryByRole('link', { name: 'Security & Access' })).toBeNull()
  expect(
    screen.queryByRole('link', {
      name: /Wallet|Playground|API Keys|Invoices|Profile|Audit Logs|Model permission groups|Pricing matrix|Organization billing|System Settings/,
    })
  ).toBeNull()
  expect(get.mock.calls.map(([url]) => url)).not.toContain('/api/notice')
  expect(get.mock.calls.map(([url]) => url)).not.toContain(
    '/api/invoices/counts'
  )
  const list = screen.getByRole('link', { name: 'Organization list' })
  expect(list).toHaveAttribute('href', '/platform/dashboard/organizations')
  await user.click(list)
  await waitFor(() => expect(list).toHaveAttribute('aria-current', 'page'))
  expect(logs).not.toHaveAttribute('aria-current')
  const users = screen.getByRole('link', { name: 'Organization members' })
  expect(users).toHaveAttribute(
    'href',
    '/platform/dashboard/organization-users'
  )
  await user.click(users)
  await waitFor(() => expect(users).toHaveAttribute('aria-current', 'page'))
  expect(list).not.toHaveAttribute('aria-current')
})

test('the dashboard sidebar link loads the registered all-user analytics endpoint', async () => {
  const { get, user } = await openPlatform(ROLE.ADMIN)
  await user.click(await screen.findByRole('link', { name: 'Dashboard' }))
  await waitFor(() =>
    expect(get).toHaveBeenCalledWith('/api/data/', expect.anything())
  )
  expect(get).not.toHaveBeenCalledWith('/api/data/self', expect.anything())
})

test('on a narrow screen the sidebar opens on demand and closes after choosing an enterprise page', async () => {
  vi.stubGlobal('innerWidth', 390)
  const { user } = await openPlatform(ROLE.SUPER_ADMIN)
  const toggle = await screen.findByRole('button', {
    name: 'Toggle Sidebar',
    expanded: false,
  })
  await waitFor(() =>
    expect(screen.queryByRole('link', { name: 'Request logs' })).toBeNull()
  )
  await user.click(toggle)
  const close = await screen.findByRole('button', { name: 'Close menu' })
  await user.click(close)
  await waitFor(() =>
    expect(screen.queryByRole('dialog', { name: 'Sidebar' })).toBeNull()
  )
  expect(toggle).toHaveAttribute('aria-expanded', 'false')
  await user.click(toggle)
  const pricing = await screen.findByRole('link', { name: 'Pricing matrix' })
  expect(toggle).toHaveAttribute('aria-expanded', 'true')
  expect(pricing).toHaveClass('min-h-11', 'h-auto')
  expect(pricing).toHaveAttribute('href', '/platform/dashboard/pricing')
  expect(
    screen.getByRole('link', { name: 'Model permission groups' })
  ).toHaveAttribute('href', '/platform/dashboard/model-groups')
  expect(
    screen.getByRole('link', { name: 'Organization billing' })
  ).toHaveAttribute('href', '/platform/dashboard/billing')
  expect(screen.getByRole('link', { name: 'Audit Logs' })).toHaveAttribute(
    'href',
    '/platform/usage-logs/audit'
  )
  await user.click(pricing)
  await waitFor(() =>
    expect(screen.queryByRole('dialog', { name: 'Sidebar' })).toBeNull()
  )
})

test('platform security stays in the account menu even when personal navigation is hidden', async () => {
  const { user, router } = await openPlatform(ROLE.ADMIN)
  await user.click(await screen.findByRole('button', { name: 'Account menu' }))
  await user.click(
    await screen.findByRole('menuitem', { name: 'Security & Access' })
  )
  await waitFor(() => expect(router.state.location.pathname).toBe('/security'))
})

// Note: .agents/notes/implemented/testing/2026-12-31-console-layout.md
test('a long section title wraps without displacing the primary action', () => {
  const title = 'Long section name '.repeat(4).trim()
  render(
    <SectionPageLayout stackActionsOnMobile fixedContent>
      <SectionPageLayout.Title>{title}</SectionPageLayout.Title>
      <SectionPageLayout.Actions>
        <a href='#edit'>Edit group</a>
      </SectionPageLayout.Actions>
      <SectionPageLayout.Content>Details</SectionPageLayout.Content>
    </SectionPageLayout>
  )
  const heading = screen.getByRole('heading', { name: title })
  expect(heading).toHaveClass('wrap-anywhere')
  expect(heading).not.toHaveClass('truncate')
  expect(screen.getByRole('link', { name: 'Edit group' })).toBeVisible()
  expect(screen.getByText('Details')).toHaveClass(
    'overflow-auto',
    'sm:overflow-hidden'
  )
})

test('closing the mobile site menu with Escape restores keyboard focus to the trigger', async () => {
  const { user } = await openPlatform(ROLE.ADMIN, true)
  const trigger = await screen.findByRole('button', {
    name: 'Toggle navigation menu',
    expanded: false,
  })
  trigger.focus()
  await user.keyboard('{Enter}')
  const menu = await screen.findByRole('dialog', { name: 'Test site' })
  expect(trigger).toHaveAttribute('aria-expanded', 'true')
  expect(within(menu).getByRole('link', { name: 'Home' })).toBeVisible()
  expect(
    within(menu).getByRole('navigation', { name: 'Site navigation' })
  ).toHaveClass('overflow-y-auto')
  await user.keyboard('{Escape}')
  await waitFor(() => expect(trigger).toHaveFocus())
  expect(trigger).toHaveAttribute('aria-expanded', 'false')
  expect(screen.queryByRole('dialog')).toBeNull()
})
