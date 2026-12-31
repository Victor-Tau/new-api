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
import { render, screen, within } from '@testing-library/react'
import { afterAll, afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { Route as DirectoryRoute } from '@/routes/_authenticated/administrators'
import { Route as BillingRoute } from '@/routes/_authenticated/billing/$section'
import { Route as SettingsRoute } from '@/routes/_authenticated/system-settings/billing/$section'
import { useAuthStore } from '@/stores/auth-store'

import { BusinessBilling } from '..'
import { BILLING_SECTION_IDS } from '../section-registry'

vi.hoisted(() => {
  window.__NEW_API_SITE__ = {
    id: 1,
    kind: 'platform',
    root: '/platform/',
    retailRoot: '/retail/',
    split: true,
  }
})
afterAll(() => {
  delete window.__NEW_API_SITE__
})
afterEach(() => {
  useAuthStore.getState().auth.reset()
  vi.restoreAllMocks()
})

type Guard = (ctx: { params: { section: string } }) => void

async function openPage(path: string, role: number) {
  useAuthStore.getState().auth.setUser({
    id: 1,
    username: 'operator',
    role,
    permissions: {
      admin_permissions: { retail: { read: true, accounts: true } },
    },
  })
  const root = createRootRoute()
  const authenticated = createRoute({
    getParentRoute: () => root,
    id: '_authenticated',
  })
  const getParentRoute = () => authenticated
  const routes = [
    createRoute({
      getParentRoute,
      path: '/dashboard/$section',
      component: () => <div>Model permission groups</div>,
    }),
    createRoute({
      getParentRoute,
      path: '/system-settings/billing/$section',
      beforeLoad: SettingsRoute.options.beforeLoad as Guard,
    }),
    createRoute({
      getParentRoute,
      path: '/billing/$section',
      beforeLoad: BillingRoute.options.beforeLoad as Guard,
      component: BusinessBilling,
    }),
    createRoute({
      getParentRoute,
      path: '/administrators/',
      beforeLoad: DirectoryRoute.options.beforeLoad as () => void,
    }),
    createRoute({
      getParentRoute,
      path: '/403',
      component: () => <div>Forbidden</div>,
    }),
  ]
  const router = createRouter({
    routeTree: root.addChildren([authenticated.addChildren(routes)]),
    history: createMemoryHistory({ initialEntries: [path] }),
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  return router
}

it.each([
  ['referral', 'Personal user management', 'Invitation and rebate management'],
  ['vip', 'Personal user management', 'VIP Management'],
  ['retail-pricing', 'Personal user management', 'Retail price groups'],
  ['discounts', 'Personal user management', 'Consumption discounts'],
  ['topup-discounts', 'Personal user management', 'Top-up discounts'],
  ['model-pricing', 'Model services', 'Model Pricing'],
])(
  'redirects old %s links to the new business page with its own title and breadcrumb even if options fail to load',
  async (id, group, title) => {
    expect(BILLING_SECTION_IDS).not.toContain(id)
    vi.spyOn(api, 'get').mockRejectedValue(new Error('offline'))
    const router = await openPage(
      `/system-settings/billing/${id}`,
      ROLE.SUPER_ADMIN
    )
    expect(await screen.findByRole('heading', { name: title })).toBeVisible()
    expect(router.state.location.pathname).toBe(`/billing/${id}`)
    const trail = screen.getByRole('navigation', { name: 'Breadcrumb' })
    expect(trail).toHaveTextContent(group)
    expect(within(trail).getByRole('link', { name: title })).toHaveAttribute(
      'aria-current',
      'page'
    )
    expect(await screen.findByText('Failed to load settings')).toBeVisible()
  }
)

it.each([
  '/billing/referral',
  '/billing/vip',
  '/billing/retail-pricing',
  '/billing/discounts',
  '/billing/topup-discounts',
  '/billing/group-pricing',
  '/billing/model-pricing',
  '/administrators',
])('denies direct access to %s for personal user managers', async (path) => {
  const get = vi.spyOn(api, 'get')
  await openPage(path, ROLE.ADMIN)
  expect(await screen.findByText('Forbidden')).toBeVisible()
  expect(get).not.toHaveBeenCalled()
})

it.each(['/billing/group-pricing', '/system-settings/billing/group-pricing'])(
  'redirects %s to model permissions without loading price settings',
  async (path) => {
    const router = await openPage(path, ROLE.SUPER_ADMIN)
    expect(await screen.findByText('Model permission groups')).toBeVisible()
    expect(router.state.location.pathname).toBe('/dashboard/model-groups')
  }
)
