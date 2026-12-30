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
import assert from 'node:assert/strict'

import { describe, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'

import { resolveLogsViewAccess } from '../components/usage-logs-provider'
import { buildApiParams, fetchLogsByCategory } from '../lib/utils'

describe('usage log access tier', () => {
  test('keeps users and elevated self views on the self tier', () => {
    assert.equal(resolveLogsViewAccess(ROLE.USER, 'all'), 'self')
    assert.equal(resolveLogsViewAccess(ROLE.ADMIN, 'self'), 'self')
    assert.equal(resolveLogsViewAccess(ROLE.SUPER_ADMIN, 'self'), 'self')
  })

  test('distinguishes admin and root while viewing all logs', () => {
    assert.equal(resolveLogsViewAccess(ROLE.ADMIN, 'all'), 'admin')
    assert.equal(resolveLogsViewAccess(ROLE.SUPER_ADMIN, 'all'), 'root')
  })

  test('sends source and organization filters only for authorized views', () => {
    const query = {
      page: 2,
      pageSize: 20,
      searchParams: {
        source: 'enterprise',
        organizationId: 8,
        username: 'same',
      },
    }
    expect(buildApiParams({ ...query, isAdmin: true })).toMatchObject({
      source: 'enterprise',
      organization_id: '8',
      username: 'same',
    })
    const self = buildApiParams({ ...query, isAdmin: false })
    for (const key of ['source', 'organization_id', 'username']) {
      expect(self).not.toHaveProperty(key)
    }
  })

  test.each([
    ['common', true, '/api/log/'],
    ['drawing', true, '/api/mj/'],
    ['task', true, '/api/task'],
    ['common', false, '/api/log/self'],
    ['drawing', false, '/api/mj/self'],
    ['task', false, '/api/task/self'],
  ] as const)(
    'requests the registered %s list route for admin=%s',
    async (logCategory, isAdmin, endpoint) => {
      const get = vi.spyOn(api, 'get').mockResolvedValue({
        data: { success: true, data: { items: [], total: 0 } },
      })
      await fetchLogsByCategory({
        logCategory,
        isAdmin,
        page: 1,
        pageSize: 20,
        searchParams: {},
        columnFilters: [],
      })
      expect(get.mock.calls[0]?.[0].split('?')[0]).toBe(endpoint)
    }
  )
})
