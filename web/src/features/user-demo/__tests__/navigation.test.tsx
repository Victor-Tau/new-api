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
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  Outlet,
  RouterProvider,
} from '@tanstack/react-router'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, afterAll, it, expect, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { Route as DemoRoute } from '@/routes/_authenticated/demo/$side'
import { useAuthStore } from '@/stores/auth-store'

import { DemoMenu } from '../menu'

vi.hoisted(() => {
  window.__NEW_API_SITE__ = {
    id: 1,
    kind: 'platform',
    root: '/platform/',
    retailRoot: '/retail/',
    split: true,
  }
})
afterEach(() => {
  useAuthStore.getState().auth.reset()
  vi.restoreAllMocks()
})
afterAll(() => {
  delete window.__NEW_API_SITE__
})

async function open(path: string, role: number) {
  useAuthStore.getState().auth.setUser({
    id: 1,
    username: 'tester',
    role,
    permissions: { admin_permissions: { organization: { read: true } } },
  })
  const root = createRootRoute({
    component: () => (
      <>
        <DemoMenu />
        <Outlet />
      </>
    ),
  })
  const dashboard = createRoute({
    getParentRoute: () => root,
    path: '/',
    component: () => <div>Dashboard</div>,
  })
  const forbidden = createRoute({
    getParentRoute: () => root,
    path: '/403',
    component: () => <div>Forbidden</div>,
  })
  const demo = createRoute({
    getParentRoute: () => root,
    path: '/demo/$side',
    beforeLoad: DemoRoute.options.beforeLoad as (ctx: {
      params: { side: string }
    }) => Promise<unknown>,
    component: () => <div>Authorized</div>,
  })
  const router = createRouter({
    routeTree: root.addChildren([dashboard, forbidden, demo]),
    history: createMemoryHistory({ initialEntries: [path] }),
  })
  render(<RouterProvider router={router} />)
}

it('hides both demo choices and blocks direct access for customers', async () => {
  const get = vi.spyOn(api, 'get')
  await open('/demo/enterprise', ROLE.USER)
  expect(await screen.findByText('Forbidden')).toBeVisible()
  expect(screen.queryByRole('button', { name: 'User testing demo' })).toBeNull()
  expect(get).not.toHaveBeenCalled()
})

it('only offers the granted domain and asks the platform to confirm before entering', async () => {
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  await open('/', ROLE.ADMIN)
  const button = await screen.findByRole('button', {
    name: 'User testing demo',
  })
  button.focus()
  await user.keyboard('{Enter}')
  expect(
    await screen.findByRole('menuitem', { name: 'B · Enterprise' })
  ).toBeVisible()
  expect(button).toHaveAttribute('aria-expanded', 'true')
  expect(screen.queryByRole('menuitem', { name: 'C · Personal' })).toBeNull()
  await user.click(screen.getByRole('menuitem', { name: 'B · Enterprise' }))
  expect(await screen.findByText('Authorized')).toBeVisible()
  expect(get).toHaveBeenCalledWith(
    '/api/demo/enterprise',
    expect.objectContaining({ disableDuplicate: true })
  )
})

it('rejects a direct personal demo visit by enterprise-only operators before reading any data', async () => {
  const get = vi.spyOn(api, 'get')
  await open('/demo/retail', ROLE.ADMIN)
  expect(await screen.findByText('Forbidden')).toBeVisible()
  expect(get).not.toHaveBeenCalled()
})
