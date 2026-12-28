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

import type { Rule } from '../api'

export const ruleFormSchema = z
  .object({
    enabled: z.boolean(),
    error_code: z
      .string()
      .regex(
        /^[a-zA-Z0-9][a-zA-Z0-9_.:-]{0,127}$/,
        'Start with a letter or digit. Use up to 128 letters, digits, dots, underscores, colons or hyphens.'
      ),
    channel_id: z
      .string()
      .refine(
        (value) => /^\d*$/.test(value) && Number.isSafeInteger(Number(value)),
        'Enter a positive channel ID or leave it blank.'
      ),
    status_code: z
      .string()
      .regex(
        /^(?:0|[45]\d{2})?$/,
        'Enter an HTTP status from 400 to 599 or leave it blank.'
      ),
    action: z.enum(['audit', 'block_session']),
    duration_minutes: z.string(),
    user_message: z
      .string()
      .trim()
      .refine(
        (value) => [...value].length <= 512 && !/\p{Cc}/u.test(value),
        'Use a single line of up to 512 characters.'
      ),
  })
  .superRefine((values, ctx) => {
    if (
      values.action === 'block_session' &&
      (!/^\d+$/.test(values.duration_minutes) ||
        Number(values.duration_minutes) > 525600)
    ) {
      ctx.addIssue({
        code: 'custom',
        path: ['duration_minutes'],
        message: 'Enter a whole number from 0 to 525600 minutes.',
      })
    }
  })

export type RuleFormValues = z.infer<typeof ruleFormSchema>

export function ruleValues(rule?: Rule): RuleFormValues {
  return {
    enabled: rule?.enabled ?? true,
    error_code: rule?.error_code ?? '',
    channel_id: rule?.channel_id ? String(rule.channel_id) : '',
    status_code: rule?.status_code ? String(rule.status_code) : '',
    action: rule?.action ?? 'audit',
    user_message: rule?.user_message ?? '',
    duration_minutes:
      rule?.action === 'block_session' ? String(rule.duration_minutes) : '1440',
  }
}

export function rulePayload(values: RuleFormValues): Omit<Rule, 'id'> {
  return {
    ...values,
    channel_id: Number(values.channel_id),
    status_code: Number(values.status_code),
    duration_minutes:
      values.action === 'block_session' ? Number(values.duration_minutes) : 0,
  }
}
