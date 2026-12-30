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
import { useQuery } from '@tanstack/react-query'
import type { TFunction } from 'i18next'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { toIntlLocale } from '@/i18n/languages'
import {
  formatBillingCurrencyFromUSD,
  formatQuotaWithCurrency,
} from '@/lib/currency'
import { siteRoot } from '@/lib/site'
import { useAuthStore } from '@/stores/auth-store'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { getEnterprise } from '../api'

export const organizationBase = '/api/organization'
export const pageSize = 20

export function useOrganizationScope() {
  const userID = useAuthStore((s) => s.auth.user?.id)
  return ['organization', siteRoot, userID] as const
}

export function useOrganizationData<T>(
  path: string,
  params?: Record<string, unknown>
) {
  const scope = useOrganizationScope()
  return useQuery({
    queryKey: [...scope, path, params],
    queryFn: () => getEnterprise<T>(path, params),
    gcTime: 0,
    retry: false,
  })
}

export function useOrganizationAmounts() {
  const { i18n } = useTranslation()
  useSystemConfigStore((s) => s.config.currency)
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const options = { locale, digitsSmall: 8, digitsLarge: 6, abbreviate: false }
  return {
    locale,
    quota: (value?: number | null) => formatQuotaWithCurrency(value, options),
    price: (value: number) => formatBillingCurrencyFromUSD(value, options),
  }
}

export type LimitType = 'monthly' | 'cumulative' | 'unlimited'
export type Member = {
  id: number
  username: string
  display_name: string
  status: 'active' | 'pending' | 'disabled'
  limit_type: LimitType
  limit_quota: number
  group_ids: number[]
  admin: boolean
}
export type MemberGroup = { id: number; code: string; name: string }
export type MemberAction =
  | 'set_registration'
  | 'issue_code'
  | 'create_member'
  | 'update_member'
  | 'disable_member'
  | 'restore_member'
  | 'resend_activation'
  | 'disable_key'
export type MemberTarget = {
  action: MemberAction
  member?: Member
  keyID?: number
  enabled?: boolean
}

export function memberSchema(t: TFunction, action: MemberAction) {
  const reason = z
    .string()
    .trim()
    .min(1, t('Enter a reason'))
    .max(512, t('Reason is too long'))
  return z
    .object({
      mode: z.enum(['single', 'multiple']),
      username: z.string().trim().max(20, t('Use at most 20 characters')),
      display_name: z.string().trim().max(20, t('Use at most 20 characters')),
      email: z.union([
        z.literal(''),
        z
          .string()
          .trim()
          .email(t('Invalid email address'))
          .max(50, t('Use at most 50 characters')),
      ]),
      reason,
      limit_type: z.enum(['monthly', 'cumulative', 'unlimited']),
      limit: quotaSchema(t),
      groups: z.array(z.string()),
    })
    .superRefine((v, ctx) => {
      if (action === 'create_member' && !v.username) {
        ctx.addIssue({
          code: 'custom',
          path: ['username'],
          message: t('Enter a username'),
        })
      }
    })
}

export type MemberForm = z.infer<ReturnType<typeof memberSchema>>

export function memberChange(target: MemberTarget, values: MemberForm) {
  const common = { action: target.action, reason: values.reason }
  const limit = values.limit_type === 'unlimited' ? 0 : Number(values.limit)
  const grants = {
    limit_type: values.limit_type,
    group_ids: values.groups.map(Number),
  }
  switch (target.action) {
    case 'issue_code':
      return { ...common, mode: values.mode }
    case 'set_registration':
      return { ...common, enabled: target.enabled }
    case 'create_member':
      return {
        ...common,
        ...grants,
        username: values.username,
        display_name: values.display_name,
        email: values.email,
        limit_quota: limit,
      }
    case 'update_member':
      return { ...common, ...grants, limit }
    case 'disable_key':
      return { ...common, key_id: target.keyID }
    default:
      return common
  }
}

function quotaSchema(t: TFunction) {
  return z
    .string()
    .regex(/^\d+$/, t('Enter a nonnegative whole number'))
    .refine(
      (v) => Number.isSafeInteger(Number(v)),
      t('Quota exceeds the supported range')
    )
}

export function keySchema(t: TFunction, groups: string[], max: number) {
  return z
    .object({
      name: z
        .string()
        .trim()
        .min(1, t('Please enter a name'))
        .refine(
          (v) => new TextEncoder().encode(v).length <= 50,
          t('Token name is too long')
        ),
      group: z
        .string()
        .refine(
          (v) => groups.length > 0 && (v === 'auto' || groups.includes(v)),
          t('Select a group')
        ),
      auto: z.enum(['inherit', 'custom']),
      order: z.array(z.string()),
      retry: z.boolean(),
      unlimited: z.boolean(),
      limit: quotaSchema(t),
      expires: z
        .date()
        .nullable()
        .refine(
          (v) => !v || v.getTime() > Date.now(),
          t('Choose a future expiration time')
        ),
    })
    .superRefine((v, ctx) => {
      if (v.group !== 'auto' || v.auto === 'inherit') return
      if (
        !v.order.length ||
        v.order.length > max ||
        new Set(v.order).size !== v.order.length ||
        v.order.some((g) => !groups.includes(g))
      ) {
        ctx.addIssue({
          code: 'custom',
          path: ['order'],
          message: t('Select one to {{max}} available groups', { max }),
        })
      }
    })
}

export type KeyForm = z.infer<ReturnType<typeof keySchema>>

export function reportSchema(t: TFunction) {
  const optionalID = (min: number) =>
    z
      .string()
      .trim()
      .refine(
        (v) =>
          !v ||
          (/^\d+$/.test(v) &&
            Number.isSafeInteger(Number(v)) &&
            Number(v) >= min),
        t('Invalid ID')
      )
  return z
    .object({
      member_id: optionalID(1),
      token_id: optionalID(0),
      model_group_id: optionalID(1),
      model: z.string().trim(),
      period: z
        .string()
        .trim()
        .regex(
          /^(?:\d{4}-(?:0[1-9]|1[0-2])|unlimited|cumulative)?$/,
          t('Enter YYYY-MM, cumulative or unlimited')
        ),
      status: z.string(),
      start: z.date().optional(),
      end: z.date().optional(),
    })
    .refine((v) => !v.start || !v.end || v.end > v.start, {
      path: ['end'],
      message: t('End time must be after start time'),
    })
}

export type ReportFields = z.infer<ReturnType<typeof reportSchema>>

export function reportParams(
  values: ReportFields,
  admin: boolean
): Record<string, string | number> {
  const params: Record<string, string | number> = {}
  for (const [name, value] of Object.entries(values)) {
    if (!value || (name === 'member_id' && !admin)) continue
    params[name] =
      value instanceof Date ? Math.floor(value.getTime() / 1000) : value
  }
  return params
}
