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
import { sitePath, siteRoot } from './site'

const versionPath = /\/(?:v1|v1beta)(?:\/.*)?$/

// A configured gateway may include a reverse proxy path and an API version.
// Keep both, inserting the site between them exactly once.
export function gatewayAddress(raw?: unknown, root = siteRoot): string {
  const origin =
    typeof window === 'undefined'
      ? 'https://api.example.com'
      : window.location.origin
  const mount = new URL(root, origin).pathname.replace(/\/+$/, '')
  const fallback = mount ? origin + mount + '/' : origin
  if (typeof raw !== 'string' || !raw.trim()) return fallback
  try {
    const address = raw.trim()
    const url = new URL(address)
    if (
      !['http:', 'https:'].includes(url.protocol) ||
      url.username ||
      url.password ||
      url.search ||
      url.hash ||
      address.includes('\\') ||
      /%(?:2f|5c|25)/i.test(url.pathname)
    )
      return fallback

    const path = url.pathname.replace(versionPath, '').replace(/\/+$/, '')
    const base = path.endsWith(mount) ? path : path + mount
    const api = url.pathname.match(versionPath)?.[0]
    const suffix = api ?? (mount || address.endsWith('/') ? '/' : '')
    return url.origin + base + suffix
  } catch {
    return fallback
  }
}

// SDK clients and chat presets append their own protocol path.
export function gatewayBase(raw?: unknown): string {
  return gatewayAddress(raw).replace(versionPath, '').replace(/\/+$/, '')
}

// Rebase local media before the browser resolves it against a deep SPA URL.
// External CDN assets and browser-generated data/blob URLs keep their source.
export function siteMedia(src?: string | null): string {
  if (!src || /^(?:data:(?:image|audio|video)\/|blob:)/i.test(src))
    return src ?? ''
  if (typeof window === 'undefined') return src
  try {
    const url = new URL(src, window.location.origin)
    if (
      !['http:', 'https:'].includes(url.protocol) ||
      url.username ||
      url.password
    ) {
      return ''
    }
    if (url.origin !== window.location.origin) return src
    const path = sitePath(url.pathname) + url.search + url.hash
    return src.startsWith('/') ? path : url.origin + path
  } catch {
    return ''
  }
}
