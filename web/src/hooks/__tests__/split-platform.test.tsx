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
import { renderHook } from '@testing-library/react'
import { afterAll, afterEach, expect, it, vi } from 'vitest'

import { useAuthStore } from '@/stores/auth-store'

import { useSidebarData } from '../use-sidebar-data'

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
})

it('shows the personal directory only with its own read grant and hides customer endpoints', () => {
  useAuthStore.getState().auth.setUser({
    id: 1,
    username: 'operator',
    role: 10,
    permissions: { admin_permissions: { retail: { read: true } } },
  })
  const links = renderHook(() =>
    useSidebarData()
  ).result.current.navGroups.flatMap((group) => group.items)
  expect(links).toContainEqual(
    expect.objectContaining({ title: 'Personal users', url: '/users' })
  )
  expect(links.map((item) => item.url)).not.toContain('/usage-logs/common')
  expect(links.map((item) => item.url)).not.toContain('/subscriptions')
  expect(links.map((item) => item.url)).toContain('/security')
})
it('does not infer permission to view personal users from the organization role', () => {
  useAuthStore.getState().auth.setUser({
    id: 2,
    username: 'viewer',
    role: 10,
    permissions: { admin_permissions: { organization: { read: true } } },
  })
  const links = renderHook(() =>
    useSidebarData()
  ).result.current.navGroups.flatMap((group) =>
    group.items.map((item) => item.url)
  )
  expect(links).toContain('/dashboard/organization-users')
  expect(links).not.toContain('/users')
})

it.each(['retail', 'organization'])(
  'allows %s log readers to open the common request log',
  (resource) => {
    useAuthStore.getState().auth.setUser({
      id: 3,
      username: 'reader',
      role: 10,
      permissions: { admin_permissions: { [resource]: { logs: true } } },
    })
    const links = renderHook(() =>
      useSidebarData()
    ).result.current.navGroups.flatMap((group) =>
      group.items.map((item) => item.url)
    )
    expect(links).toContain('/usage-logs/common')
    expect(links).not.toContain('/users')
    expect(links).not.toContain('/keys')
  }
)

it('shows billing management without a customer wallet or API keys', () => {
  useAuthStore.getState().auth.setUser({
    id: 4,
    username: 'reviewer',
    role: 10,
    permissions: { admin_permissions: { retail: { billing_read: true } } },
  })
  const links = renderHook(() =>
    useSidebarData()
  ).result.current.navGroups.flatMap((group) =>
    group.items.map((item) => item.url)
  )
  expect(links).toEqual(
    expect.arrayContaining([
      '/subscriptions',
      '/invoice-management',
      '/redemption-codes',
    ])
  )
  expect(links).not.toContain('/wallet')
  expect(links).not.toContain('/keys')
  expect(links).not.toContain('/invoices')
})
