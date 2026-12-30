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
import { QueryClient } from '@tanstack/react-query'
import { afterEach, expect, it, vi } from 'vitest'

const originalSite = window.__NEW_API_SITE__

// Each document receives its own site descriptor. Browser storage is shared
// by origin, just as it is when two sites are open in adjacent tabs.
async function openSite(id: number) {
  vi.resetModules()
  window.__NEW_API_SITE__ = {
    id,
    root: '/tenant-' + id + '/',
    kind: 'organization',
    retailRoot: '/retail/',
  }
  return import('../auth-session-sync')
}

afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  if (originalSite) window.__NEW_API_SITE__ = originalSite
  else delete window.__NEW_API_SITE__
  localStorage.clear()
  sessionStorage.clear()
  vi.resetModules()
})

function simulateBroadcastChannel() {
  const channels = new Set<Channel>()
  class Channel extends EventTarget {
    readonly name: string
    constructor(name: string) {
      super()
      this.name = name
      channels.add(this)
    }
    postMessage(data: unknown) {
      for (const channel of channels) {
        if (channel !== this && channel.name === this.name) {
          channel.dispatchEvent(new MessageEvent('message', { data }))
        }
      }
    }
    close() {
      channels.delete(this)
    }
  }
  vi.stubGlobal('BroadcastChannel', Channel)
}

it('notifies only another tab on the same site even when two sites use the same session ID', async () => {
  simulateBroadcastChannel()
  const sender = await openSite(12)
  const own = await openSite(12)
  const foreign = await openSite(13)
  const notices = vi.fn()
  const otherNotices = vi.fn()
  const unsubscribe = own.subscribeAuthSessionEvents(notices)
  const unsubscribeForeign = foreign.subscribeAuthSessionEvents(otherNotices)
  try {
    sender.publishAuthSessionEvent('signed_out', 'shared')
    expect(notices).toHaveBeenCalledTimes(1)
    expect(notices).toHaveBeenCalledWith(
      expect.objectContaining({ kind: 'signed_out', sid: 'shared' })
    )
    expect(otherNotices).not.toHaveBeenCalled()
    unsubscribe()
    sender.publishAuthSessionEvent('authenticated', 'next')
    expect(notices).toHaveBeenCalledTimes(1)
  } finally {
    unsubscribe()
    unsubscribeForeign()
  }
})

it('rejects another site’s storage events even if the payload is copied under the local key', async () => {
  vi.stubGlobal('BroadcastChannel', undefined)
  const own = await openSite(21)
  const foreign = await openSite(22)
  const listener = vi.fn()
  const unsubscribe = own.subscribeAuthSessionEvents(listener)
  const writes = vi.spyOn(
    typeof Storage !== 'undefined' && localStorage instanceof Storage
      ? Storage.prototype
      : localStorage,
    'setItem'
  )
  try {
    foreign.publishAuthSessionEvent('authenticated', 'foreign')
    const [key, value] = writes.mock.calls[0]
    expect(localStorage.getItem(key)).toBeNull()
    for (const storageKey of [
      key,
      'newapi:site:21:new-api:auth-session:event',
    ]) {
      window.dispatchEvent(
        new StorageEvent('storage', { key: storageKey, newValue: value })
      )
    }
    expect(listener).not.toHaveBeenCalled()
    const sibling = await openSite(21)
    sibling.publishAuthSessionEvent('authenticated', 'sibling')
    const [localKey, localEvent] = writes.mock.calls[1]
    window.dispatchEvent(
      new StorageEvent('storage', { key: localKey, newValue: localEvent })
    )
    expect(listener).toHaveBeenCalledWith(
      expect.objectContaining({ sid: 'sibling' })
    )
  } finally {
    unsubscribe()
  }
})

it('keeps popup intent and post-login redirects private to the initiating site', async () => {
  await openSite(31)
  const origin = await import('@/features/auth/lib/oauth-callback-mode')
  origin.rememberOAuthLoginRedirect('state', '/keys')
  origin.markOAuthPopup(sessionStorage, 'oidc', 'state', 'verify')
  const context = { opener: { closed: false }, storage: sessionStorage }
  await openSite(32)
  const other = await import('@/features/auth/lib/oauth-callback-mode')
  expect(other.consumeOAuthLoginRedirect('state')).toBeNull()
  expect(other.resolveOAuthCallbackMode('oidc', 'state', context)).toBe('login')
  expect(origin.resolveOAuthCallbackMode('oidc', 'state', context)).toBe(
    'verify'
  )
  expect(origin.consumeOAuthLoginRedirect('state')).toBe('/keys')
  expect(origin.consumeOAuthLoginRedirect('state')).toBeNull()
})

it('uses independent refresh locks for distinct site IDs', async () => {
  const request = vi.fn().mockResolvedValue({ kind: 'anonymous' })
  vi.stubGlobal('navigator', { locks: { request } })
  for (const id of [41, 42, 41]) {
    await openSite(id)
    const auth = await import('../auth-session')
    await auth.refreshAuthentication()
  }
  expect(request.mock.calls.map(([name]) => name)).toEqual([
    'newapi:site:41:new-api:auth-refresh',
    'newapi:site:42:new-api:auth-refresh',
    'newapi:site:41:new-api:auth-refresh',
  ])
})

async function openAuthenticatedSite(
  id: number,
  root: string,
  kind: NonNullable<Window['__NEW_API_SITE__']>['kind']
) {
  vi.resetModules()
  window.__NEW_API_SITE__ = { id, root, kind, retailRoot: '/retail/' }
  const account = kind === 'organization' ? id : 1
  const bundle = {
    access_token: 'access-' + id,
    token_type: 'Bearer',
    access_expires_at: 4102444800,
    user: {
      id: account,
      username: 'user-' + account,
      ...(kind === 'platform' && { role: 100 }),
      ...(kind === 'organization' && { role: 1 }),
    },
    session: {
      sid: 'session-' + id,
      current: true,
      login_method: 'password',
      ip: '',
      user_agent: 'browser',
      created_at: 1,
      last_active_at: 1,
      expires_at: 4102444800,
    },
  }

  // Keep the real refresh client and site-specific base URL. Replace only
  // transport so that no browser request ever leaves the test.
  const { default: axios } = await import('axios')
  const create = axios.create
  const requests = vi.fn()
  const mock = vi.spyOn(axios, 'create').mockImplementationOnce((options) =>
    create({
      ...options,
      adapter: async (config) => {
        requests(
          axios.getUri(config),
          config.withCredentials,
          config.headers.get('X-Auth-Session')
        )
        return {
          status: 200,
          statusText: 'OK',
          headers: {},
          config,
          data: {
            success: true,
            data: { ...bundle, access_token: 'rotated-' + id },
          },
        }
      },
    })
  )
  const auth = await import('../auth-session')
  expect(mock).toHaveBeenCalledTimes(1)
  mock.mockRestore()
  auth.applyAuthBundle(bundle, false)
  const { useAuthStore } = await import('@/stores/auth-store')
  expect(useAuthStore.getState().auth.user?.role).toBe(
    kind === 'platform' ? 100 : 1
  )
  const client = new QueryClient()
  client.setQueryData(['account'], id)
  const theme = await import('../theme-storage')
  theme.writeThemePreference(theme.THEME_STORAGE_KEYS.preset, root)

  // A second document on this site receives sign-out notifications.
  vi.resetModules()
  const sibling = await import('../auth-session-sync')
  const notices = vi.fn()
  const unsubscribe = sibling.subscribeAuthSessionEvents(notices)
  return { id, root, auth, client, requests, theme, notices, unsubscribe }
}

it('keeps four browser sites signed in independently during refresh and sign-out', async () => {
  simulateBroadcastChannel()
  const tabs = [
    await openAuthenticatedSite(1, '/platform/', 'platform'),
    await openAuthenticatedSite(2, '/retail/', 'retail'),
    await openAuthenticatedSite(3, '/acme/', 'organization'),
    await openAuthenticatedSite(
      4,
      '/' + encodeURIComponent('企业1') + '/',
      'organization'
    ),
  ]
  const signedOut = new Set<number>()
  try {
    for (const current of tabs) {
      const { id, root, auth, client, requests } = current
      expect((await auth.refreshAuthentication()).kind).toBe('authenticated')
      expect(requests).toHaveBeenCalledTimes(1)
      expect(requests).toHaveBeenCalledWith(
        root + 'api/user/auth/refresh',
        true,
        'session-' + id
      )
      expect(auth.getCommonHeaders().Authorization).toBe('Bearer rotated-' + id)
      auth.clearAuthenticatedClientState(client)
      signedOut.add(id)
      for (const tab of tabs) {
        const cleared = signedOut.has(tab.id)
        expect(tab.auth.getCommonHeaders().Authorization).toBe(
          cleared ? undefined : 'Bearer access-' + tab.id
        )
        expect(tab.client.getQueryData(['account'])).toBe(
          cleared ? undefined : tab.id
        )
        expect(tab.notices).toHaveBeenCalledTimes(cleared ? 1 : 0)
        if (cleared) {
          expect(tab.notices).toHaveBeenCalledWith(
            expect.objectContaining({
              kind: 'signed_out',
              sid: 'session-' + tab.id,
            })
          )
        }
        expect(localStorage.getItem(tab.theme.THEME_STORAGE_KEYS.preset)).toBe(
          tab.root
        )
      }
    }
  } finally {
    for (const tab of tabs) {
      tab.unsubscribe()
      tab.client.clear()
    }
  }
})
