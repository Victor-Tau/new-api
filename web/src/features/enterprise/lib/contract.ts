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

import { formatTimestamp, parseTimestampFromInput } from '@/lib/format'

import { validRatio, reasonField, type ModelGroup } from './platform'

type Access = { model_group_id: number; enabled: boolean; ratio?: number }
type GroupTerms = Access & { position: number }
type Exception = Access & { model: string }

export type Quote = {
  model_group_id: number
  sample_quota?: number
  price: {
    revision: string
    model: string
    billing_model: string
    channel_id: number
    ratio: number
    ratio_source: 'group' | 'contract' | 'model'
    billing_mode: 'tiered_expr' | 'per_call' | 'ratio'
    expression?: string
    model_price: number
    model_ratio: number
    completion_ratio: number
    tools: { name: string; price_per_thousand: number }[]
  }
}
export type ContractView = {
  contract: {
    version: number
    mode: 'floating' | 'locked'
    effective_at: number
    expires_at: number
  }
  groups: GroupTerms[]
  overrides: Exception[]
  prices: Quote[]
  preview_hash?: string
  previous_prices?: Quote[]
  previous_groups?: GroupTerms[]
  previous_overrides?: Exception[]
}
export type Versions = { current: ContractView; latest: ContractView }

const term = z.object({
  mode: z.enum(['disabled', 'inherit', 'custom']),
  ratio: z.string(),
})
const group = term.extend({
  model_group_id: z.number(),
  position: z.string(),
  exceptions: z.array(term.extend({ model: z.string() })),
})

export const contractSchema = z
  .object({
    mode: z.enum(['floating', 'locked']),
    effective_at: z.string(),
    expires_at: z.string(),
    groups: z.array(group),
    reason: reasonField,
  })
  .superRefine((v, ctx) => {
    const start = parseTimestampFromInput(v.effective_at)
    const end = parseTimestampFromInput(v.expires_at)
    if (!Number.isSafeInteger(start) || start < 0) {
      ctx.addIssue({
        code: 'custom',
        path: ['effective_at'],
        message: 'Choose a start time.',
      })
    }
    if (!Number.isSafeInteger(end) || end <= start) {
      ctx.addIssue({
        code: 'custom',
        path: ['expires_at'],
        message: 'End time must be after start time',
      })
    }
    function checkRatio(item: z.infer<typeof term>, path: (number | string)[]) {
      if (item.mode === 'custom' && !validRatio(item.ratio)) {
        ctx.addIssue({
          code: 'custom',
          path: [...path, 'ratio'],
          message: 'Enter a non-negative ratio.',
        })
      }
    }
    v.groups.forEach((item, i) => {
      if (item.mode === 'disabled') return
      checkRatio(item, ['groups', i])
      if (
        !/^\d+$/.test(item.position) ||
        !Number.isSafeInteger(Number(item.position))
      ) {
        ctx.addIssue({
          code: 'custom',
          path: ['groups', i, 'position'],
          message: 'Enter a non-negative whole number.',
        })
      }
      item.exceptions.forEach((entry, j) =>
        checkRatio(entry, ['groups', i, 'exceptions', j])
      )
    })
  })

export type ContractForm = z.infer<typeof contractSchema>

function access(
  entry: Access | undefined,
  fallback: 'disabled' | 'inherit'
): z.infer<typeof term> {
  if (!entry) return { mode: fallback, ratio: '' }
  if (!entry.enabled) return { mode: 'disabled', ratio: '' }
  if (entry.ratio === undefined) return { mode: 'inherit', ratio: '' }
  return { mode: 'custom', ratio: String(entry.ratio) }
}

export function contractDefaults(
  groups: ModelGroup[],
  latest: ContractView
): ContractForm {
  const start = Math.max(
    Math.floor(Date.now() / 1000),
    latest.contract.expires_at
  )
  return {
    mode: latest.contract.mode || 'locked',
    effective_at: formatTimestamp(start).replace(' ', 'T'),
    expires_at: '',
    reason: '',
    groups: groups.map((g, i) => {
      const previous = latest.groups.find(
        (entry) => entry.model_group_id === g.id
      )
      const exceptions = new Map(
        latest.overrides
          .filter((row) => row.model_group_id === g.id)
          .map((row) => [row.model, row])
      )
      return {
        ...access(g.enabled ? previous : undefined, 'disabled'),
        model_group_id: g.id,
        position: String(previous?.position ?? i),
        exceptions: g.models.map((model) => ({
          model,
          ...access(exceptions.get(model), 'inherit'),
        })),
      }
    }),
  }
}

export function contractDraft(values: ContractForm, expectedVersion: number) {
  function encode(entry: z.infer<typeof term>) {
    return {
      enabled: entry.mode !== 'disabled',
      ...(entry.mode === 'custom' ? { ratio: Number(entry.ratio) } : {}),
    }
  }
  return {
    mode: values.mode,
    reason: values.reason,
    expected_version: expectedVersion,
    effective_at: parseTimestampFromInput(values.effective_at),
    expires_at: parseTimestampFromInput(values.expires_at),
    groups: values.groups.map((row) => ({
      ...encode(row),
      model_group_id: row.model_group_id,
      position: row.mode === 'disabled' ? 0 : Number(row.position),
    })),
    overrides: values.groups.flatMap((row) =>
      row.mode === 'disabled'
        ? []
        : row.exceptions
            .filter((item) => item.mode !== 'inherit')
            .map((item) => ({
              ...encode(item),
              model_group_id: row.model_group_id,
              model: item.model,
            }))
    ),
  }
}
