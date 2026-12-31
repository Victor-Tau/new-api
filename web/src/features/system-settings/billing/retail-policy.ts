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

function rateSchema(discount: boolean) {
  const scale = z
    .number()
    .min(0.000001)
    .max(discount ? 1 : 10000)
  const number = discount ? scale : z.union([z.literal(0), scale])
  return z.object({
    name: z.string().trim().min(1).max(128),
    global: number,
    models: z.record(z.string().trim().min(1).max(128), number).optional(),
    vendors: z.record(z.string().regex(/^[1-9]\d*$/), number).optional(),
  })
}
const policySchema = z.object({
  version: z.number().int().nonnegative().optional(),
  prices: z.array(rateSchema(false)).min(1),
  discounts: z.array(rateSchema(true)).max(48),
  customers: z.record(
    z.string(),
    z.object({
      price: z.string(),
      discounts: z.array(z.string()).optional(),
      order: z.array(z.string()).optional(),
    })
  ),
})
export type Policy = z.infer<typeof policySchema>
export type Rate = Policy['prices'][number]

export function studentDiscountGroups(rules?: string): string[] {
  if (!rules) return []
  try {
    const settings = z
      .object({ rules: z.array(z.object({ group: z.string() })).nullable() })
      .parse(JSON.parse(rules))
    return (settings.rules ?? []).map((rule) =>
      rule.group.replace(/^VIP[0-5]-/, '')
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
