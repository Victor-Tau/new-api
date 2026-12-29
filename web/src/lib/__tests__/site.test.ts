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
import { afterEach, describe, it, expect, vi } from 'vitest'

afterEach(() => {
  delete window.__NEW_API_SITE__
  vi.resetModules()
})

describe('server-selected site', () => {
  it('keeps encoded tenant paths and isolates keys on the same origin', async () => {
    const root = '/%E4%BC%81%E4%B8%9A1/'
    window.__NEW_API_SITE__ = {
      id: 9,
      kind: 'organization',
      root,
      retailRoot: '/retail/',
    }
    const org = await import('../site')
    expect(org.sitePath('/api/user/login')).toBe(root + 'api/user/login')
    expect(org.sitePath('/企业1/v1/models?x=1')).toBe(root + 'v1/models?x=1')
    expect(org.siteURL('/v1')).toBe(window.location.origin + root + 'v1')
    expect(org.siteEndpoint(root + 'api/user/auth')).toBe('/api/user/auth')
    expect(org.stripSitePath(root + 'dashboard/overview')).toBe(
      '/dashboard/overview'
    )
    expect(org.siteEndpoint('/retail/api')).toBe('/retail/api')
    for (const invalid of [
      'https://other.example/api',
      '//other.example/api',
      '/../retail/api',
      '/%2e./api',
      '/\\other.example/',
    ]) {
      expect(() => org.siteEndpoint(invalid)).toThrow()
    }
    vi.resetModules()
    window.__NEW_API_SITE__ = {
      id: 2,
      kind: 'retail',
      root: '/retail/',
      retailRoot: '/retail/',
    }
    const retail = await import('../site')
    expect(retail.sitePath('/api/user/login')).toBe('/retail/api/user/login')
    expect(retail.sitePath('/retail/v1')).toBe('/retail/v1')
    expect(retail.siteKey('status')).not.toBe(org.siteKey('status'))
    expect(org.siteRoot).toBe(root)
  })
  it('refuses a forged root or kind', async () => {
    window.__NEW_API_SITE__ = {
      id: 8,
      kind: 'organization',
      root: '/platform/',
      retailRoot: '/retail/',
    }
    await expect(import('../site')).rejects.toThrow(
      'Invalid site configuration'
    )
  })
})
