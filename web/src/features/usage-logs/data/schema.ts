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
/**
 * Zod schemas for common logs
 * This file should only contain Zod schemas and types inferred from them
 */
import { z } from 'zod'

export const logErrorDetailSchema = z.object({
  status_code: z.number().optional(),
  error_code: z.string().optional(),
  error_type: z.string().optional(),
  message: z.string().optional(),
  stream_status: z
    .object({
      status: z.string().optional(),
      response_status: z.string().optional(),
      upstream_error_type: z.string().optional(),
      incomplete_reason: z.string().optional(),
      end_reason: z.string().optional(),
      error_count: z.number().optional(),
      end_error: z.string().optional(),
      errors: z.array(z.string()).optional(),
    })
    .optional(),
})

export type LogErrorDetail = z.infer<typeof logErrorDetailSchema>

// Usage log schema
export const usageLogSchema = z.object({
  source: z.enum(['retail', 'enterprise']).optional(),
  site_id: z.number().optional(),
  organization_id: z.number().optional(),
  member_id: z.number().optional(),
  id: z.number(),
  user_id: z.number(),
  created_at: z.number(),
  type: z.number(),
  content: z.string(),
  error_detail: logErrorDetailSchema.optional(),
  username: z.string().default(''),
  token_name: z.string().default(''),
  model_name: z.string().default(''),
  quota: z.number().default(0),
  prompt_tokens: z.number().default(0),
  completion_tokens: z.number().default(0),
  use_time: z.number().default(0),
  is_stream: z.boolean().default(false),
  channel: z.number().default(0),
  channel_name: z.string().nullish().default(''),
  token_id: z.number().default(0),
  group: z.string().default(''),
  ip: z.string().default(''),
  other: z.string().default(''),
  request_id: z.string().default(''),
  inbound_session_id: z.string().optional(),
  upstream_request_id: z.string().default(''),
})

export type UsageLog = z.infer<typeof usageLogSchema>
