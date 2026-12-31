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
import i18next from 'i18next'
import { afterEach, beforeEach, expect, it, onTestFinished, vi } from 'vitest'

import { TooltipProvider } from '@/components/ui/tooltip'
import { api } from '@/lib/api'
import { Route as UsersRoute } from '@/routes/_authenticated/users/index'
import { useAuthStore } from '@/stores/auth-store'

import { UsersProvider } from '../users-provider'
import { UsersTable } from '../users-table'

const clients: QueryClient[] = []
const premiumSearchUrl =
  '/api/user/search?keyword=&permission=premium&p=1&page_size=20'

beforeEach(() => {
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
  localStorage.clear()
  useAuthStore.getState().auth.setUser({ id: 1, username: 'admin', role: 100 })
})

afterEach(() => {
  clients.splice(0).forEach((client) => client.clear())
  localStorage.clear()
  useAuthStore.getState().auth.reset()
})

const partner = 'manual-partner-'.repeat(8)

async function renderUsers(initialEntry = '/users/', discounts = true) {
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/user/access/options') {
      return {
        data: {
          success: true,
          data: {
            prices: ['default', 'sale'],
            groups: ['default', 'image', 'premium'].map((code) => ({
              code,
              name: code,
            })),
          },
        },
      }
    }
    return {
      data: {
        success: true,
        data: {
          items: [
            {
              id: 2,
              username: 'premium-user',
              display_name: '',
              status: 1,
              quota: 0,
              used_quota: 0,
              request_count: 0,
              group: 'VIP1',
              effective_groups: { premium: 'Premium' },
              price_group: 'sale',
              model_count: 2,
              active_discounts: discounts ? [partner, 'VIP1', 'campus'] : [],
              discount_sources: discounts
                ? { [partner]: 'manual', VIP1: 'VIP', campus: 'student' }
                : {},
            },
          ],
          total: 1,
        },
      },
    }
  })
  const root = createRootRoute()
  const auth = createRoute({ getParentRoute: () => root, id: '_authenticated' })
  const users = createRoute({
    getParentRoute: () => auth,
    path: 'users/',
    validateSearch: UsersRoute.options.validateSearch,
    component: () => (
      <TooltipProvider>
        <UsersProvider>
          <UsersTable />
        </UsersProvider>
      </TooltipProvider>
    ),
  })
  const router = createRouter({
    routeTree: root.addChildren([auth.addChildren([users])]),
    history: createMemoryHistory({ initialEntries: [initialEntry] }),
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  await router.load()
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  await screen.findByText('premium-user')
  expect(
    screen.queryByRole('button', { name: /^Role/ })
  ).not.toBeInTheDocument()
  expect(
    screen.queryByRole('columnheader', { name: 'Role' })
  ).not.toBeInTheDocument()
  return { get, router }
}

// The Permission groups column header is a sort menu with the same name; the
// filter chip is the one that opens a dialog.
function getGroupFilterTrigger() {
  const trigger = screen
    .getAllByRole('button', { name: /^Permission groups/ })
    .find((button) => button.getAttribute('aria-haspopup') === 'dialog')
  expect(trigger).toBeDefined()
  return trigger as HTMLElement
}

it('searches only the selected user group and lists all users again after the filter is cleared', async () => {
  const user = userEvent.setup()
  const { get, router } = await renderUsers()
  expect(get).toHaveBeenCalledWith('/api/user/', {
    params: { p: 1, page_size: 20 },
  })

  await user.click(getGroupFilterTrigger())
  await user.click(await screen.findByRole('option', { name: /^premium/ }))

  await waitFor(() => expect(get).toHaveBeenLastCalledWith(premiumSearchUrl))
  expect(router.state.location.search).toMatchObject({
    permission: ['premium'],
  })
  expect(getGroupFilterTrigger()).toHaveTextContent('premium')

  await user.click(screen.getByRole('option', { name: 'Clear filters' }))

  await waitFor(() =>
    expect(get).toHaveBeenLastCalledWith('/api/user/', {
      params: { p: 1, page_size: 20 },
    })
  )
  expect(router.state.location.search).not.toHaveProperty('permission')
})

it('shows and searches a user group named like a translated unit key verbatim', async () => {
  i18next.addResourceBundle('en', 'translation', { image: '张' }, true, true)
  onTestFinished(() => {
    i18next.removeResourceBundle('en', 'translation')
    i18next.addResourceBundle('en', 'translation', {})
  })
  const user = userEvent.setup()
  const { get } = await renderUsers()

  await user.click(getGroupFilterTrigger())
  const option = await screen.findByRole('option', { name: /^image/ })
  expect(within(option).getByTitle('image')).toHaveTextContent('image')
  await user.click(option)

  await waitFor(() =>
    expect(get).toHaveBeenLastCalledWith(
      '/api/user/search?keyword=&permission=image&p=1&page_size=20'
    )
  )
  expect(getGroupFilterTrigger()).toHaveTextContent('image')
  expect(screen.queryByText('张')).not.toBeInTheDocument()
})

it('restores the user group filter from the page URL on load', async () => {
  const { get } = await renderUsers('/users/?permission=%5B%22premium%22%5D')

  expect(get).toHaveBeenCalledWith(premiumSearchUrl)
  expect(get).not.toHaveBeenCalledWith('/api/user/', expect.anything())
  expect(getGroupFilterTrigger()).toHaveTextContent('premium')
})

it('combines the effective price and permission filters and ignores the legacy group', async () => {
  const { get } = await renderUsers(
    '/users/?group=%5B%22VIP1%22%5D&price=%5B%22sale%22%5D&permission=%5B%22premium%22%5D'
  )
  expect(get).toHaveBeenCalledWith(
    '/api/user/search?keyword=&permission=premium&price=sale&p=1&page_size=20'
  )
  expect(screen.queryByRole('columnheader', { name: 'User Group' })).toBeNull()
  expect(
    screen.getByRole('columnheader', { name: 'Price group' })
  ).toBeVisible()
  expect(screen.getByText('Premium')).toBeVisible()
})

it('lists every discount group in application order and shows where each came from', async () => {
  await renderUsers()
  expect(
    screen.getByRole('columnheader', { name: 'Discount groups' })
  ).toBeVisible()
  const groups = within(
    screen.getByRole('list', { name: 'Discount groups' })
  ).getAllByRole('listitem')
  expect(groups).toHaveLength(3)
  expect(within(groups[0]).getByText(partner)).toHaveClass('wrap-anywhere')
  expect(groups[0]).toHaveTextContent('Manual assignment')
  expect(groups[1]).toHaveTextContent('VIP1')
  expect(groups[1]).toHaveTextContent('Automatic VIP')
  expect(groups[2]).toHaveTextContent('campus')
  expect(groups[2]).toHaveTextContent('Automatic student discount')
})

it('shows None when the account has no eligible discounts', async () => {
  await renderUsers('/users/', false)
  expect(screen.getByRole('cell', { name: 'None' })).toBeVisible()
})
