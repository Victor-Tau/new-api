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
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

export type Rule = {
  id: number
  enabled: boolean
  error_code: string
  status_code: number
  channel_id: number
  action: 'audit' | 'block_session'
  duration_minutes: number
  user_message: string
}

export type AuditEvent = {
  id: number
  created_at: number
  user_id: number
  channel_id: number
  request_id: string
  inbound_session_id: string
  error_code: string
  status_code: number
  action: Rule['action'] | 'missing_session'
  rule_id: number
  expires_at: number
  released_at?: number
  released_by?: number
}

type Overview = { rules: Rule[]; events: AuditEvent[] }
type Blocks = { items: AuditEvent[]; total: number }
type Response<T> = { success: boolean; data: T }

const endpoint = '/api/risk-audit/'

export async function getAudit(): Promise<Overview> {
  const response = await api.get<Response<Overview>>(endpoint)
  return requireServerSuccess(response.data).data
}

export async function getBlocks(page: number, size: number): Promise<Blocks> {
  const response = await api.get<Response<Blocks>>(`${endpoint}blocks`, {
    params: { p: page, page_size: size },
  })
  return requireServerSuccess(response.data).data
}

export type Change =
  | { kind: 'save'; id?: number; rule: Omit<Rule, 'id'> }
  | { kind: 'order'; previous: number[]; ids: number[] }
  | { kind: 'delete'; rule: Rule }
  | { kind: 'unblock'; block: AuditEvent }

export async function updateAudit(change: Change): Promise<void> {
  switch (change.kind) {
    case 'order': {
      const result = await api.put(`${endpoint}order`, {
        previous: change.previous,
        ids: change.ids,
      })
      requireServerSuccess(result.data)
      return
    }
    case 'save': {
      const result = change.id
        ? await api.put(`${endpoint}rules/${change.id}`, change.rule)
        : await api.post(`${endpoint}rules`, change.rule)
      requireServerSuccess(result.data)
      return
    }
    case 'delete':
      requireServerSuccess(
        (await api.delete(`${endpoint}rules/${change.rule.id}`)).data
      )
      return
    case 'unblock':
      requireServerSuccess(
        (await api.delete(`${endpoint}blocks/${change.block.id}`)).data
      )
  }
}
