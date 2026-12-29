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
import { afterEach, describe, expect, it, vi } from 'vitest'

import { gatewayAddress } from '../site-links'

describe('gateway addresses', () => {
  it('places the selected site between the proxy prefix and the API path', () => {
    expect(gatewayAddress('https://example.com/v1', '/retail/')).toBe(
      'https://example.com/retail/v1'
    )
    expect(gatewayAddress('https://example.com/api-proxy/v1/', '/acme/')).toBe(
      'https://example.com/api-proxy/acme/v1/'
    )
  })

  it('normalizes a Chinese tenant without adding its path twice', () => {
    const root = '/%E4%BC%81%E4%B8%9A1/'
    const endpoint = 'https://example.com' + root + 'v1/chat/completions'
    expect(
      gatewayAddress('https://example.com/企业1/v1/chat/completions', root)
    ).toBe(endpoint)
    expect(gatewayAddress(endpoint, root)).toBe(endpoint)
  })

  it('avoids credential-bearing addresses and falls back to the current site', () => {
    for (const url of [
      '',
      'javascript:alert(1)',
      'https://example.com?api_key=secret',
      'https://key@example.com',
    ]) {
      expect(gatewayAddress(url, '/acme/')).toBe(
        window.location.origin + '/acme/'
      )
    }
  })
})

describe('site-scoped browser links', () => {
  const original = window.__NEW_API_SITE__
  afterEach(() => {
    window.__NEW_API_SITE__ = original
    vi.resetModules()
  })

  it('keeps provider callback URLs on the selected retail deployment', async () => {
    window.__NEW_API_SITE__ = {
      id: 2,
      root: '/retail/',
      kind: 'retail',
      retailRoot: '/retail/',
    }
    vi.resetModules()
    const oauth = await import('../oauth')
    const providers = [
      ['github', oauth.buildGitHubOAuthUrl('client', 'a&b')],
      ['linuxdo', oauth.buildLinuxDOOAuthUrl('client', 'a&b')],
      ['discord', oauth.buildDiscordOAuthUrl('client', 'a&b')],
      [
        'oidc',
        oauth.buildOIDCOAuthUrl(
          'https://id.example.com/request',
          'client',
          'a&b'
        ),
      ],
    ]
    for (const [name, address] of providers) {
      const url = new URL(address)
      expect(url.searchParams.get('state')).toBe('a&b')
      expect(url.searchParams.get('redirect_uri')).toBe(
        window.location.origin + '/retail/oauth/' + name
      )
    }
    const { generateAffiliateLink } =
      await import('@/features/wallet/lib/affiliate')
    expect(generateAffiliateLink('a&b')).toBe(
      window.location.origin + '/retail/sign-up?aff=a%26b'
    )
  })

  it('keeps protected redirects and signed media on their originating organization', async () => {
    const root = '/%E4%BC%81%E4%B8%9A1/'
    window.__NEW_API_SITE__ = {
      id: 3,
      root,
      kind: 'organization',
      retailRoot: '/retail/',
    }
    vi.resetModules()
    const { siteMedia, gatewayBase } = await import('../site-links')
    const { sanitizeAuthRedirect } =
      await import('@/features/auth/lib/auth-redirect')
    const origin = window.location.origin
    expect(siteMedia('/logo.png')).toBe(root + 'logo.png')
    expect(siteMedia(root + 'logo.png')).toBe(root + 'logo.png')
    expect(siteMedia('https://cdn.example.com/brand.svg')).toBe(
      'https://cdn.example.com/brand.svg'
    )
    expect(gatewayBase()).toBe(origin + root.slice(0, -1))
    expect(
      sanitizeAuthRedirect(origin + root + 'dashboard?tab=usage#today', origin)
    ).toBe('/dashboard?tab=usage#today')
    expect(sanitizeAuthRedirect(origin + '/retail/wallet', origin)).toBeNull()
    expect(sanitizeAuthRedirect('/platform/channels', origin)).toBeNull()
    const { parseTaskArtifactsResponse } =
      await import('@/features/usage-logs/lib/task-artifacts')
    const signed =
      'v1/tasks/task-id/artifacts/file/content?access=' + 'a'.repeat(43)
    const read = (prefix: string) =>
      parseTaskArtifactsResponse({
        success: true,
        data: {
          artifacts: [
            {
              key: 'file',
              type: 'file',
              content_url: origin + prefix + signed,
            },
          ],
        },
      })
    expect(read(root).artifacts[0].content_url).toBe(origin + root + signed)
    expect(() => read('/other/')).toThrow()
  })

  it('shows the external retail path when an administrator configures callbacks on platform', async () => {
    window.__NEW_API_SITE__ = {
      id: 1,
      root: '/platform/',
      kind: 'platform',
      retailRoot: '/retail/',
    }
    vi.resetModules()
    const { buildOAuthCallbackUrl } =
      await import('@/features/system-settings/auth/oauth-callback-url')
    expect(
      buildOAuthCallbackUrl(
        'https://gateway.example.com/proxy/',
        'github',
        'base'
      )
    ).toBe('https://gateway.example.com/proxy/retail/oauth/github')
  })
})

describe('authenticated streams', () => {
  const original = window.__NEW_API_SITE__
  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
    window.__NEW_API_SITE__ = original
    vi.resetModules()
  })

  it('uses the selected retail prefix when streaming a usage log export', async () => {
    window.__NEW_API_SITE__ = {
      id: 2,
      root: '/retail/',
      kind: 'retail',
      retailRoot: '/retail/',
    }
    vi.resetModules()
    const fetch = vi
      .fn()
      .mockResolvedValue(new Response('{"success":true,"data":{"count":0}}\n'))
    vi.stubGlobal('fetch', fetch)
    const { useAuthStore } = await import('@/stores/auth-store')
    const { exportLogs } = await import('@/features/usage-logs/api')
    const { auth } = useAuthStore.getState()
    useAuthStore.setState({
      auth: { ...auth, accessToken: 'site-test', accessExpiresAt: 4102444800 },
    })
    try {
      const signal = new AbortController().signal
      await expect(
        exportLogs({ type: 2 }, false, { signal, onLog: vi.fn() })
      ).resolves.toBe(0)
      expect(fetch).toHaveBeenCalledWith(
        '/retail/api/log/self/export?type=2',
        expect.objectContaining({
          signal,
          headers: expect.objectContaining({
            Authorization: 'Bearer site-test',
          }),
        })
      )
    } finally {
      useAuthStore.setState({ auth })
    }
  })

  it('sends the playground SSE request under the selected Chinese site', async () => {
    const root = '/%E4%BC%81%E4%B8%9A1/'
    window.__NEW_API_SITE__ = {
      id: 3,
      root,
      kind: 'organization',
      retailRoot: '/retail/',
    }
    vi.resetModules()
    const open = vi.spyOn(XMLHttpRequest.prototype, 'open')
    vi.spyOn(XMLHttpRequest.prototype, 'send').mockImplementation(
      () => undefined
    )
    const { renderHook, act } = await import('@testing-library/react/pure')
    const { useAuthStore } = await import('@/stores/auth-store')
    const { useStreamRequest } =
      await import('@/features/playground/hooks/use-stream-request')
    const { auth } = useAuthStore.getState()
    useAuthStore.setState({
      auth: { ...auth, accessToken: 'site-test', accessExpiresAt: 4102444800 },
    })
    const hook = renderHook(() => useStreamRequest())
    try {
      await act(async () => {
        await hook.result.current.sendStreamRequest(
          { model: 'X', stream: true, messages: [] },
          vi.fn(),
          vi.fn(),
          vi.fn()
        )
      })
      expect(open).toHaveBeenCalledWith('POST', root + 'pg/chat/completions')
    } finally {
      hook.unmount()
      useAuthStore.setState({ auth })
    }
  })
})
