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
type SiteKind = 'platform' | 'retail' | 'organization'

type Site = {
  split?: boolean
  id: number
  root: string
  retailRoot: string
  kind: SiteKind
}

declare global {
  interface Window {
    __NEW_API_SITE__?: Site
  }
}

function validRoot(root: string) {
  try {
    const decoded = decodeURIComponent(root)
    return (
      /^\/[a-z0-9\p{Script=Han}](?:[a-z0-9\p{Script=Han}-]{0,30}[a-z0-9\p{Script=Han}])?\/$/u.test(
        decoded
      ) && '/' + encodeURIComponent(decoded.slice(1, -1)) + '/' === root
    )
  } catch {
    return false
  }
}

function resolveSite(): Site {
  const site =
    typeof window !== 'undefined' ? window.__NEW_API_SITE__ : undefined
  if (!site && String(import.meta.env.MODE) === 'test') {
    return { id: 0, root: '/', kind: 'retail', retailRoot: '/retail/' }
  }
  if (!site && import.meta.env.DEV) {
    return { id: 0, root: '/retail/', kind: 'retail', retailRoot: '/retail/' }
  }
  if (
    !site ||
    !Number.isSafeInteger(site.id) ||
    site.id <= 0 ||
    !validRoot(site.root) ||
    !validRoot(site.retailRoot) ||
    !['retail', 'platform', 'organization'].includes(site.kind) ||
    (site.root === '/platform/') !== (site.kind === 'platform') ||
    (site.root === site.retailRoot) !== (site.kind === 'retail')
  ) {
    throw new Error('Invalid site configuration')
  }
  return { ...site }
}

// Navigation, storage and requests use the immutable server selection, never
// a client-controlled pathname, query parameter or value from local storage.
const site = resolveSite()
export const splitPlatform = site.kind === 'platform' && site.split === true
export const siteID = site.id
export const siteRoot = site.root
export const siteKind = site.kind
export const retailRoot = site.retailRoot
export const siteKey = (key: string) => 'newapi:site:' + site.id + ':' + key

const root = siteRoot.slice(0, -1)
const decodedRoot = decodeURIComponent(root)

export function stripSitePath(value: string) {
  for (const prefix of [root, decodedRoot]) {
    if (value === prefix) return '/'
    if (
      value.startsWith(prefix + '/') ||
      value.startsWith(prefix + '?') ||
      value.startsWith(prefix + '#')
    ) {
      const suffix = value.slice(prefix.length)
      return suffix.startsWith('/') ? suffix : '/' + suffix
    }
  }
  return value
}

export function sitePath(value: string) {
  if (/^[a-z][\w+.-]*:/i.test(value) || value.startsWith('//')) return value
  const path = stripSitePath('/' + value.replace(/^\/+/, ''))
  if (
    path.includes('\\') ||
    [...path].some((char) => char.charCodeAt(0) < 32) ||
    path.startsWith('//') ||
    path
      .split(/[?#]/, 1)[0]
      .split('/')
      .some((segment) => /^(?:\.|%2e){1,2}$/i.test(segment))
  ) {
    throw new Error('Invalid site path')
  }
  return root + path
}

export function siteURL(value: string) {
  return new URL(sitePath(value), window.location.origin).toString()
}

// This client carries the session bearer and single-use security proofs.
// Only relative endpoints may be joined with the selected site's base URL.
export function siteEndpoint(value: string) {
  if (/^\s*[a-z][\w+.-]*:/i.test(value) || /^\s*\/\//.test(value)) {
    throw new Error('Invalid API origin')
  }
  const path = sitePath(value)
  if (!path.startsWith(siteRoot)) throw new Error('Invalid API path')
  return stripSitePath(path)
}
