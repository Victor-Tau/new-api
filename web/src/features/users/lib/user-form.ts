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
import { z } from 'zod'

import { quotaUnitsToDollars } from '@/lib/format'

import { DEFAULT_GROUP } from '../constants'
import type { UserFormData, User } from '../types'

// ============================================================================
// Form Schema
// ============================================================================

export const userFormSchema = z.object({
  username: z.string().min(1, 'Username is required'),
  display_name: z.string().optional(),
  password: z.string().optional(),
  quota_dollars: z.number().min(0).optional(),
  growth_amount: z.number().optional(),
  group: z.string().optional(),
  permission_groups: z.array(z.string()).optional(),
  remark: z.string().optional(),
})

export type UserFormValues = z.infer<typeof userFormSchema>

export const growthAdjustmentSchema = z.object({
  amount: z.string().regex(/^\d+(?:\.\d{1,2})?$/, 'Invalid growth points'),
})

export type GrowthAdjustmentValues = z.infer<typeof growthAdjustmentSchema>

// ============================================================================
// Form Defaults
// ============================================================================

export const USER_FORM_DEFAULT_VALUES: UserFormValues = {
  username: '',
  display_name: '',
  password: '',
  quota_dollars: 0,
  group: DEFAULT_GROUP,
  remark: '',
}

// ============================================================================
// Form Data Transformation
// ============================================================================

/**
 * Transform form data to API payload
 */
export function transformFormDataToPayload(
  data: UserFormValues,
  userId?: number
): UserFormData & { id?: number } {
  const payload: UserFormData & { id?: number } = {
    username: data.username,
    display_name: data.display_name || data.username,
    password: data.password || undefined,
  }

  if (userId !== undefined) {
    // For update: quota is adjusted atomically via /api/user/manage, not sent here
    payload.group = data.group
    if (data.permission_groups) {
      payload.permission_groups = data.permission_groups
    }
    payload.remark = data.remark || undefined
    payload.id = userId
  }

  return payload
}

export function transformUserToFormDefaults(user: User): UserFormValues {
  return {
    username: user.username,
    display_name: user.display_name,
    password: '',
    quota_dollars: quotaUnitsToDollars(user.quota),
    growth_amount: user.growth_amount,
    group: user.group || DEFAULT_GROUP,
    permission_groups: user.permission_groups ?? undefined,
    remark: user.remark || '',
  }
}
