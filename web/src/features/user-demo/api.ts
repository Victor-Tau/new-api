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
import { t } from 'i18next'

import { encryptPassword } from '@/features/auth/lib/password-encryption'
import { hasPermission } from '@/lib/admin-permissions'
import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { createServerError } from '@/lib/server-error-message'
import { retailRoot, splitPlatform } from '@/lib/site'
import type { AuthUser } from '@/stores/auth-store'

export const sides = ['enterprise', 'retail'] as const
export type Side = (typeof sides)[number]
export type Session = {
  username: string
  site: string
  handle: string
  expires: number
}
export function allowed(user: AuthUser | null, side: Side) {
  const resource = side === 'enterprise' ? 'organization' : 'retail'
  return (
    splitPlatform &&
    !!user &&
    user.role >= ROLE.ADMIN &&
    hasPermission(user, resource, 'read')
  )
}

export class CustomerExpired extends Error {}

export async function personalSite() {
  const { data } = await api.get<{ success: boolean; data?: { url: string } }>(
    '/api/demo/retail',
    { disableDuplicate: true }
  )
  const target = data.data?.url
  if (data.success !== true || typeof target !== 'string') {
    throw createServerError(data)
  }
  const url = new URL(target)
  if (
    url.protocol !== 'https:' ||
    url.origin === window.location.origin ||
    target !== url.origin + retailRoot
  ) {
    throw new Error(t('Invalid parameters'))
  }
  return target
}

type Input = {
  action:
    | 'encryption'
    | 'login'
    | 'activate'
    | 'verify'
    | 'logout'
    | 'session'
    | 'overview'
    | 'keys'
    | 'create'
    | 'delete'
    | 'models'
  body?: object
  site?: string
  handle?: string
  id?: number
}

export async function execute<T>(side: Side, input: Input): Promise<T> {
  const { data } = await api.post<{
    success: boolean
    data: T
    customer_status?: number
    message?: string
  }>(`/api/demo/${side}`, input, {
    singleUseAuthorization: true,
    skipErrorHandler: true,
  })
  if (data.success !== true) {
    if (data.customer_status === 401) {
      throw new CustomerExpired(t('Test session expired. Sign in again.'))
    }
    if (data.customer_status === 403) {
      throw createServerError(data, t('Unauthorized, insufficient privileges'))
    }
    if (data.customer_status === 404) {
      throw createServerError(
        data,
        t('Check the registered organization path.')
      )
    }
    throw createServerError(
      data,
      t('Customer request failed (HTTP {{status}}).', {
        status: data.customer_status,
      })
    )
  }
  return data.data
}

export async function credentials(side: Side, site: string, password: string) {
  const key = await execute<{
    enabled: boolean
    kid: string
    public_key: string
  }>(side, { action: 'encryption', site })
  if (key.enabled === false) return { password }
  return encryptPassword(password, key)
}
