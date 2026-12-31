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
import type { AxiosRequestConfig } from 'axios'

import type { PermissionCatalog } from '@/lib/admin-permissions'
import { api } from '@/lib/api'
import type { CustomOAuthBinding } from '@/lib/oauth'
import { requireServerSuccess } from '@/lib/server-error-message'

import type {
  DiscountSource,
  User,
  GetUsersParams,
  GetUsersResponse,
  SearchUsersParams,
  UserFormData,
  ManageUserAction,
  ManageUserQuotaPayload,
  UserGrowthAdjustment,
  ApiResponse,
  UserReferralPermissions,
} from './types'

// A step-up proof is single-use, so the request carrying it must never be
// replayed by the auth-refresh interceptor; it refreshes first instead.
function securityProofConfig(proofToken?: string): AxiosRequestConfig {
  if (!proofToken) return {}
  return {
    headers: { 'X-Security-Proof': proofToken },
    singleUseAuthorization: true,
  }
}

// ============================================================================
// User Management APIs
// ============================================================================

/**
 * Get paginated users list
 */
export async function getUsers(
  params: GetUsersParams = {}
): Promise<GetUsersResponse> {
  const { p = 1, page_size = 10, sort_by, sort_order } = params
  const res = await api.get('/api/user/', {
    params: {
      p,
      page_size,
      sort_by,
      sort_order,
    },
  })
  return res.data
}

/**
 * Search users by keyword or group
 */
export async function searchUsers(
  params: SearchUsersParams
): Promise<GetUsersResponse> {
  const {
    keyword = '',
    permission,
    price,
    status = '',
    p = 1,
    page_size = 10,
    sort_by,
    sort_order,
  } = params
  const queryParams = new URLSearchParams()
  queryParams.set('keyword', keyword)
  if (permission) queryParams.set('permission', permission)
  if (price) queryParams.set('price', price)
  if (status) queryParams.set('status', status)
  queryParams.set('p', String(p))
  queryParams.set('page_size', String(page_size))
  if (sort_by) queryParams.set('sort_by', sort_by)
  if (sort_order) queryParams.set('sort_order', sort_order)
  const res = await api.get(`/api/user/search?${queryParams.toString()}`)
  return res.data
}

/**
 * Get single user by ID
 */
export async function getUser(id: number): Promise<ApiResponse<User>> {
  const res = await api.get(`/api/user/${id}`)
  return res.data
}

export async function adjustUserGrowth(
  id: number,
  amount: number
): Promise<UserGrowthAdjustment> {
  const response = await api.put<
    ApiResponse<UserGrowthAdjustment> & { data: UserGrowthAdjustment }
  >(`/api/user/${id}/growth`, { amount })
  return requireServerSuccess(response.data).data
}

export async function createUser(
  data: UserFormData
): Promise<ApiResponse<User>> {
  const res = await api.post('/api/user/', data)
  return res.data
}

/** Changing the password requires an admin.user.update proof. */
export async function updateUser(
  data: UserFormData & { id: number },
  proofToken?: string
): Promise<ApiResponse<Partial<User>>> {
  const res = await api.put('/api/user/', data, securityProofConfig(proofToken))
  return res.data
}

/**
 * Delete a single user (hard delete); requires an `admin.user.delete` proof
 */
export async function deleteUser(
  id: number,
  proofToken: string
): Promise<ApiResponse> {
  const res = await api.delete(
    `/api/user/${id}`,
    securityProofConfig(proofToken)
  )
  return res.data
}

/**
 * Manage user (enable, disable, delete); requires an
 * `admin.user.manage` proof (`admin.user.delete` for deletion)
 */
export async function manageUser(
  id: number,
  action: ManageUserAction,
  proofToken: string,
  command?: { expected_version: number; reason: string; operation_id: string }
): Promise<ApiResponse<Partial<User>>> {
  const res = await api.post(
    '/api/user/manage',
    { id, action, ...command },
    securityProofConfig(proofToken)
  )
  return res.data
}

/**
 * Adjust user quota atomically (add/subtract/override)
 */
export async function adjustUserQuota(
  payload: ManageUserQuotaPayload
): Promise<ApiResponse<Partial<User>>> {
  const res = await api.post('/api/user/manage', payload)
  return res.data
}

/**
 * Reset user's Passkey registration; requires an `admin.user.passkey.reset` proof
 */
export async function resetUserPasskey(
  id: number,
  proofToken: string
): Promise<ApiResponse> {
  const res = await api.delete(
    `/api/user/${id}/reset_passkey`,
    securityProofConfig(proofToken)
  )
  return res.data
}

/**
 * Reset user's Two-Factor Authentication setup; requires an
 * `admin.user.2fa.disable` proof
 */
export async function resetUserTwoFA(
  id: number,
  proofToken: string
): Promise<ApiResponse> {
  const res = await api.delete(
    `/api/user/${id}/2fa`,
    securityProofConfig(proofToken)
  )
  return res.data
}

/**
 * Get all available groups
 */
export async function getGroups(
  scope?: 'permissions'
): Promise<ApiResponse<string[]>> {
  const res = scope
    ? await api.get('/api/group/', { params: { scope } })
    : await api.get('/api/group/')
  return res.data
}

/**
 * Get the permission catalog (resources, actions, and role baselines).
 * Source of truth lives in the backend authz package.
 */
export async function getPermissionCatalog(): Promise<PermissionCatalog> {
  const res = await api.get('/api/authz/catalog')
  requireServerSuccess(res.data)
  return {
    resources: res.data?.data?.resources ?? [],
    roles: res.data?.data?.roles ?? [],
  }
}

// ============================================================================
// Admin Binding Management APIs
// ============================================================================

/**
 * Get user's custom OAuth bindings (admin)
 */
export async function getUserOAuthBindings(
  userId: number
): Promise<ApiResponse<CustomOAuthBinding[]>> {
  const res = await api.get(`/api/user/${userId}/oauth/bindings`)
  return res.data
}

/**
 * Clear a user's built-in binding (admin); requires an
 * `admin.user.binding.clear` proof bound to the binding type
 */
export async function adminClearUserBinding(
  userId: number,
  bindingType: string,
  proofToken: string
): Promise<ApiResponse> {
  const res = await api.delete(
    `/api/user/${userId}/bindings/${bindingType}`,
    securityProofConfig(proofToken)
  )
  return res.data
}

/**
 * Unbind custom OAuth for a user (admin); requires an
 * `admin.user.binding.clear` proof bound to the provider ID
 */
export async function adminUnbindCustomOAuth(
  userId: number,
  providerId: number,
  proofToken: string
): Promise<ApiResponse> {
  const res = await api.delete(
    `/api/user/${userId}/oauth/bindings/${providerId}`,
    securityProofConfig(proofToken)
  )
  return res.data
}

export async function getUserReferralPermissions(
  id: number
): Promise<UserReferralPermissions> {
  const result = await api.get<
    ApiResponse<UserReferralPermissions> & { data: UserReferralPermissions }
  >(`/api/user/${id}/referral`)
  return requireServerSuccess(result.data).data
}

export async function updateUserReferralPermissions(
  id: number,
  permissions: UserReferralPermissions,
  proofToken: string
): Promise<void> {
  const result = await api.put<ApiResponse>(
    `/api/user/${id}/referral`,
    permissions,
    securityProofConfig(proofToken)
  )
  requireServerSuccess(result.data)
}

export type AccessOptions = {
  legacy?: string[]
  version: number
  groups: { code: string; name: string; retail_default: boolean }[]
  prices: string[]
  discounts: { name: string; source: DiscountSource }[]
}
export type AccessDetail = {
  version: number
  grants: string[] | null
  preferences: { excluded?: string[]; closed?: boolean; inherited?: string[] }
  effective_groups: Record<string, string>
  price_group: string
  active_discounts: string[]
  discount_sources: Record<string, DiscountSource>
  order: string[] | null
  review: boolean
  preview: {
    model: string
    groups: string[]
    channel_id: number
    base: number
    final: number
    steps: { name: string; ratio: number; source: string }[]
  }[]
}
export type AccessChange = {
  ids: number[]
  action: string
  values: string[]
  version?: number
  token_id?: number
}
export type KeySummary = {
  id: number
  name: string
  status: number
  expired_time: number
}

async function accessData<T>(path: string): Promise<T> {
  const result = await api.get<ApiResponse<T> & { data: T }>(
    `/api/user/${path}`
  )
  return requireServerSuccess(result.data).data
}
export const accessOptions = {
  queryKey: ['user-access', 'options'],
  queryFn: () => accessData<AccessOptions>('access/options'),
  gcTime: 0,
}
export const getAccessDetail = (id: number, query: string) =>
  accessData<AccessDetail>(`${id}/access?${query}`)
export const getManagedKeys = (id: number) =>
  accessData<KeySummary[]>(`${id}/keys`)
export async function changeAccess(change: AccessChange, proof: string) {
  const path =
    change.version === undefined
      ? '/api/user/access'
      : '/api/user/access/pricing'
  return requireServerSuccess(
    (await api.put(path, change, securityProofConfig(proof))).data
  )
}
