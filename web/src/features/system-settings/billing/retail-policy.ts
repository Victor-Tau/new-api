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

export function validMultiplier(value: number, max: number) {
  return (value === 0 && max > 1) || (value >= 0.000001 && value <= max)
}

function rateSchema(discount: boolean) {
  const number = z
    .number()
    .refine((n) => validMultiplier(n, discount ? 1 : 10000))
  const name = z
    .string()
    .trim()
    .min(1)
    .refine((n) => [...n].length <= 128)
  return z.object({
    name,
    global: number,
    models: z.record(name, number).optional(),
    vendors: z.record(z.string().regex(/^[1-9]\d*$/), number).optional(),
  })
}
const policySchema = z.object({
  version: z.number().int().nonnegative(),
  prices: z.array(rateSchema(false)).min(1),
  discounts: z.array(rateSchema(true)).max(48),
  used_prices: z.array(z.string()),
  used_discounts: z.array(z.string()),
})
export type Policy = z.infer<typeof policySchema>
export type Rate = Policy['prices'][number]
export const isVipName = (name: string) => /^VIP[0-5]$/.test(name)

// Match SplitUserGroup. Only canonical, standalone VIP levels can name a discount.
export function validDiscountName(name: string) {
  return isVipName(name) || !/^VIP[0-5](?:$|[-－—_·].)/i.test(name)
}

export function validRate(rate: Rate, discount: boolean) {
  return [
    rate.global,
    ...Object.values(rate.vendors ?? {}),
    ...Object.values(rate.models ?? {}),
  ].every((value) => validMultiplier(value, discount ? 1 : 10000))
}

export function studentDiscountGroups(rules?: string): string[] {
  if (!rules) return []
  try {
    const settings = z
      .object({ rules: z.array(z.object({ group: z.string() })).nullable() })
      .parse(JSON.parse(rules))
    return (settings.rules ?? []).map((rule) =>
      rule.group.replace(/^VIP[0-5][-－—_·](?=.)/i, '')
    )
  } catch {
    return []
  }
}

export function parsePolicy(raw: string) {
  try {
    return policySchema.parse(JSON.parse(raw))
  } catch {
    return null
  }
}

export function moveRate<T>(items: T[], index: number, offset: number) {
  const next = [...items]
  const [item] = next.splice(index, 1)
  next.splice(index + offset, 0, item)
  return next
}
