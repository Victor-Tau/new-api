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
import { afterEach, expect, it, vi } from 'vitest'

import { customerSite } from '../customer-site'

afterEach(() => vi.unstubAllGlobals())

it('loads an encoded customer root from its own API without sending cookies', async () => {
  const root = '/%E4%BC%81/'
  const data = { id: 3, root, kind: 'organization', retailRoot: '/shop/' }
  const read = vi.fn().mockResolvedValue(Response.json(data))
  vi.stubGlobal('fetch', read)
  await expect(customerSite(root + 'dashboard/overview')).resolves.toEqual(data)
  expect(read).toHaveBeenCalledWith(root + 'api/site/bootstrap', {
    cache: 'no-store',
    credentials: 'omit',
    mode: 'same-origin',
    redirect: 'error',
  })
})

it('rejects unknown paths, platform pages and mismatched customer identities', async () => {
  const read = vi.fn()
  vi.stubGlobal('fetch', read)
  await expect(customerSite('//outside.test')).rejects.toThrow()
  expect(read).not.toHaveBeenCalled()
  for (const response of [
    new Response(null, { status: 404 }),
    Response.json({ id: 1, root: '/shop/', kind: 'platform' }),
    Response.json({ id: 2, root: '/retail/', kind: 'retail' }),
  ]) {
    read.mockResolvedValueOnce(response)
    await expect(customerSite('/shop/')).rejects.toThrow()
  }
})
