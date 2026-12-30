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

import {
  ACCOUNT_PASSWORD_MAX_LENGTH,
  countPasswordCharacters,
} from '@/lib/password-policy'
import { retailRoot } from '@/lib/site'

export const organizationsPath = '/api/admin/organizations'
export const modelGroupsPath = '/api/admin/model-groups'

export type Organization = {
  id: number
  name: string
  path_key: string
  root_url: string
  login_url: string
  base_url: string
  status: 'suspended' | 'active'
  admin_member_id: number
  admin_limit_type: 'monthly' | 'cumulative' | 'unlimited'
  admin_limit_quota: number
  admin_group_ids: number[]
}

export type ModelGroup = {
  id: number
  code: string
  name: string
  enabled: boolean
  base_ratio: number
  version: number
  models: string[]
  channel_ids: number[]
}

const reservedPaths = new Set([
  'platform',
  'retail',
  'api',
  'v1',
  'v1beta',
  'pg',
  'mj',
  'dashboard',
  'oauth',
  'assets',
  decodeURIComponent(retailRoot.slice(1, -1)),
])

export function siteSegment(input: string) {
  const key = input
    .normalize('NFC')
    .replaceAll(/[A-Z]/g, (c) => c.toLowerCase())
  if (
    reservedPaths.has(key) ||
    !/^[a-z0-9\p{Script=Han}](?:[a-z0-9\p{Script=Han}-]{0,30}[a-z0-9\p{Script=Han}])?$/u.test(
      key
    )
  ) {
    return ''
  }
  return key
}

const required = z.string().trim().min(1, 'Required')
export const reasonField = required.max(
  512,
  'Use a single line of up to 512 characters.'
)
const identifier = required.max(128, 'Use up to 128 characters.')
const quota = z.string().refine(isQuota, 'Enter a non-negative whole number.')
const limitFields = {
  limit_type: z.enum(['monthly', 'cumulative', 'unlimited']),
  limit_quota: z.string(),
  reason: reasonField,
}
function validLimit(value: { limit_type: string; limit_quota: string }) {
  return value.limit_type === 'unlimited' || isQuota(value.limit_quota)
}
const invalidLimit = {
  path: ['limit_quota'],
  message: 'Enter a non-negative whole number.',
}

export function isQuota(value: string) {
  return /^\d+$/.test(value) && Number.isSafeInteger(Number(value))
}

export function adminSchema(create: boolean) {
  return z
    .object({
      ...limitFields,
      username: required.max(20, 'Use up to 20 characters.'),
      password: z.string().refine((value) => {
        const length = countPasswordCharacters(value)
        return (
          length >= 15 &&
          length <= ACCOUNT_PASSWORD_MAX_LENGTH &&
          value.trim() !== ''
        )
      }, 'Enter a password of 15–128 characters that is not all whitespace.'),
      display_name: z.string().trim().max(20, 'Use up to 20 characters.'),
      email: z
        .string()
        .trim()
        .max(50, 'Enter a valid email address.')
        .email('Enter a valid email address.')
        .or(z.literal('')),
      name: create ? identifier : z.string(),
      path_key: z
        .string()
        .refine(
          (value) => !create || !!siteSegment(value),
          'Enter a valid, non-reserved site path.'
        ),
    })
    .refine(validLimit, invalidLimit)
}

export function generateInitialPassword() {
  // 18 random bytes encode to 24 characters without Base64 padding.
  return btoa(
    String.fromCharCode(...crypto.getRandomValues(new Uint8Array(18)))
  )
}

export const grantsSchema = z
  .object({
    ...limitFields,
    group_ids: z
      .string()
      .refine(
        (v) => splitList(v).every((id) => isQuota(id) && Number(id) > 0),
        'Enter positive model group IDs.'
      ),
  })
  .refine(validLimit, invalidLimit)

export function splitList(value: string) {
  return [
    ...new Set(
      value
        .split(/[,，\n]/)
        .map((v) => v.trim())
        .filter(Boolean)
    ),
  ]
}

export function validRatio(text: string) {
  // Preserve explicit zero and reject underflow instead of accidentally granting free usage.
  return (
    /^(?:\d+(?:\.\d*)?|\.\d+)(?:e[+-]?\d+)?$/i.test(text) &&
    Number.isFinite(Number(text)) &&
    (Number(text) > 0 || !/[1-9]/.test(text.split(/e/i)[0]))
  )
}

export const groupSchema = z.object({
  name: identifier,
  code: required.refine(
    (v) =>
      [...v].length <= 64 && !/[\s,*]/.test(v) && v.toLowerCase() !== 'auto',
    'Use up to 64 characters without whitespace, commas or asterisks. Auto is reserved.'
  ),
  enabled: z.boolean(),
  base_ratio: z.string().refine(validRatio, 'Enter a non-negative ratio.'),
  models: z
    .string()
    .refine(
      (v) =>
        splitList(v).every(
          (model) => [...model].length <= 255 && !model.includes('*')
        ),
      'Use exact model names without wildcards.'
    ),
  channel_ids: z
    .string()
    .refine(
      (v) => splitList(v).every((id) => isQuota(id) && Number(id) > 0),
      'Enter positive channel IDs.'
    ),
  reason: reasonField,
})

export type Adjustment = 'credit' | 'reverse' | 'refund'

export function adjustmentSchema(action: Adjustment) {
  return z
    .object({
      operation_id: identifier,
      amount: quota.refine(
        (value) =>
          Number(value) > 0 &&
          (action !== 'refund' || Number(value) <= 2147483647),
        'Enter a positive amount within the supported range.'
      ),
      reason: reasonField,
      reference: action === 'credit' ? z.string() : identifier,
      charge_id: action === 'refund' ? identifier : z.string(),
    })
    .refine((values) => values.operation_id !== values.reference, {
      path: ['reference'],
      message: 'Use a new operation ID.',
    })
}
