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

import type {
  ConfirmPaymentComplianceResponse,
  FetchUpstreamRatiosRequest,
  LogCleanupTask,
  SystemOptionsResponse,
  SystemTaskListResponse,
  SystemTaskFilters,
  SystemTaskSource,
  SystemTaskResponse,
  UpdateOptionRequest,
  UpdateOptionResponse,
  UpdatePasskeyDomainsRequest,
  UpdatePasskeyDomainsResponse,
  UpstreamChannelsResponse,
  UpstreamRatiosResponse,
} from './types'

function optionURL(path: string, retail: boolean) {
  return retail ? `${path}?source=retail` : path
}

export async function getSystemOptions(retail = false) {
  const res = await api.get<SystemOptionsResponse>(
    optionURL('/api/option/', retail)
  )
  return res.data
}

export async function updateSystemOption(
  request: UpdateOptionRequest,
  retail = false
) {
  const res = await api.put<UpdateOptionResponse>(
    optionURL('/api/option/', retail),
    request
  )
  return res.data
}

export async function updatePasskeyDomains(
  request: UpdatePasskeyDomainsRequest,
  retail = false
) {
  const res = await api.put<UpdatePasskeyDomainsResponse>(
    optionURL('/api/option/passkey/domains', retail),
    request,
    {
      validateStatus: (status) =>
        (status >= 200 && status < 300) || status === 409,
    }
  )
  return res.data
}

export async function confirmPaymentCompliance() {
  const res = await api.post<ConfirmPaymentComplianceResponse>(
    '/api/option/payment_compliance',
    { confirmed: true }
  )
  return res.data
}

export async function startLogCleanupTask(
  targetTimestamp: number,
  source?: SystemTaskSource
) {
  const res = await api.post<SystemTaskResponse<LogCleanupTask>>(
    '/api/system-task/log-cleanup',
    null,
    {
      params: {
        target_timestamp: targetTimestamp,
        ...(source ? { source } : {}),
      },
    }
  )
  return res.data
}

export async function getCurrentLogCleanupTask(source?: SystemTaskSource) {
  const res = await api.get<SystemTaskResponse<LogCleanupTask | null>>(
    '/api/system-task/current',
    {
      params: { type: 'log_cleanup', ...(source ? { source } : {}) },
    }
  )
  return res.data
}

export async function getSystemTask(taskId: string, source?: SystemTaskSource) {
  const res = await api.get<SystemTaskResponse<LogCleanupTask>>(
    `/api/system-task/${encodeURIComponent(taskId)}${source ? `?source=${source}` : ''}`
  )
  return res.data
}

export async function listSystemTasks(
  limit = 20,
  filters: SystemTaskFilters = {}
) {
  const res = await api.get<SystemTaskListResponse>('/api/system-task/list', {
    params: { limit, ...filters },
  })
  return res.data
}

export async function resetModelRatios() {
  const res = await api.post<UpdateOptionResponse>(
    '/api/option/rest_model_ratio'
  )
  return res.data
}

export async function getUpstreamChannels() {
  const res = await api.get<UpstreamChannelsResponse>(
    '/api/ratio_sync/channels'
  )
  return res.data
}

export async function fetchUpstreamRatios(request: FetchUpstreamRatiosRequest) {
  const res = await api.post<UpstreamRatiosResponse>(
    '/api/ratio_sync/fetch',
    request
  )
  return res.data
}
