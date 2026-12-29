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

it('notifies only another tab on the same site even when two sites use the same session ID', async () => {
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
