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
import type { VerificationOperation } from '@/features/auth/secure-verification'
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

export type GatewayCommand = Extract<
  VerificationOperation,
  { scope: 'cpr.gateway' }
>['context']

export type TransportSettings = NonNullable<GatewayCommand['transport']>

export type Gateway = {
  alias: string
  busy: boolean
  last_action: string
  last_result: string
  last_at: number
}

export type Inventory = {
  aliases: string[]
  prepared: string[]
  gateways: Gateway[]
  available: boolean
  version: string
  sha256: string
}

export type GatewayStatus = {
  state: 'active' | 'inactive' | 'failed' | 'missing' | 'unknown'
  sha256: string
  version: string
  has_transfer_metrics?: boolean
  transport?: TransportSettings
  transport_status?:
    | 'alias_mismatch'
    | 'ready'
    | 'out_of_sync'
    | 'upgrade'
    | 'unavailable'
    | 'invalid_profile'
  metrics?: {
    delta_transfers?: number
    full_transfers?: number
    cache_hits?: number
    saved_bytes?: number
    raw_bytes?: number
    wire_bytes?: number
    exchanges: number
    origin_posts: number
    misses: number
    failures: number
    transactions: number
    snapshots: number
    snapshot_bytes: number
    active_uploads: number
    active_ws: number
  }
  logs: { at: number; event: string }[]
}

const endpoint = '/api/cpr-gateways/'
type Response<T> = { success: boolean; data: T }

export async function listGateways(): Promise<Inventory> {
  const res = await api.get<Response<Inventory>>(endpoint)
  return requireServerSuccess(res.data).data
}

export async function probeGateway(
  alias: string,
  signal: AbortSignal
): Promise<GatewayStatus> {
  const res = await api.get<Response<GatewayStatus>>(
    endpoint + encodeURIComponent(alias),
    {
      signal,
      disableDuplicate: true,
    }
  )
  return requireServerSuccess(res.data).data
}

export async function sendCommand(
  command: GatewayCommand,
  proof: string
): Promise<void> {
  const res = await api.post(endpoint, command, {
    headers: { 'X-Security-Proof': proof },
  })
  requireServerSuccess(res.data)
}
