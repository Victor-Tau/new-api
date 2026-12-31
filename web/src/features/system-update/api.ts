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
import { queryOptions } from '@tanstack/react-query'
import { isAxiosError } from 'axios'

import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import { selectLatestRelease, type SystemRelease } from './releases'

export type UpdateCheckErrorCode =
  | 'network'
  | 'rate-limit'
  | 'timeout'
  | 'payload'

export class UpdateCheckError extends Error {
  constructor(public readonly code: UpdateCheckErrorCode) {
    super(code)
    this.name = 'UpdateCheckError'
  }
}

export async function fetchLatestSystemRelease(
  signal: AbortSignal
): Promise<SystemRelease | null> {
  const controller = new AbortController()
  const cancel = () => controller.abort()
  signal.addEventListener('abort', cancel, { once: true })
  if (signal.aborted) controller.abort()
  const timeout = setTimeout(cancel, 10_000)

  try {
    // The upstream catalog https://api.github.com/repos/QuantumNous/new-api/releases?per_page=100
    // cannot authorize updates for this distribution.
    const response = await api.get('/api/system-update/releases', {
      signal: controller.signal,
    })
    const releases: unknown = requireServerSuccess(response.data).data
    try {
      return selectLatestRelease(releases)
    } catch {
      throw new UpdateCheckError('payload')
    }
  } catch (error) {
    if (
      isAxiosError(error) &&
      [403, 429].includes(error.response?.status ?? 0)
    ) {
      throw new UpdateCheckError('rate-limit')
    }
    if (signal.aborted) throw error
    if (controller.signal.aborted) throw new UpdateCheckError('timeout')
    if (error instanceof UpdateCheckError) throw error
    throw new UpdateCheckError('network')
  } finally {
    clearTimeout(timeout)
    signal.removeEventListener('abort', cancel)
  }
}

export type UpdateState = {
  events?: { phase: UpdateState['phase']; at: number }[]
  progress?: number
  active: string
  previous?: string
  rollback_blocked?: boolean
  pending?: string
  phase:
    | 'idle'
    | 'downloading'
    | 'ready'
    | 'restarting'
    | 'starting'
    | 'backing_up'
    | 'switching'
    | 'syncing_gateways'
    | 'checking'
    | 'recovering'
    | 'recovered'
    | 'recovery_failed'
    | 'succeeded'
    | 'failed'
    | 'rolled_back'
  id?: string
}
export type UpdateInfo = {
  managed: boolean
  coordinated?: boolean
  enabled: boolean
  commit: string
  built_at: string
  version: string
  state: UpdateState
}

export function isApplyingUpdate(phase?: UpdateState['phase']): boolean {
  switch (phase) {
    case 'restarting':
    case 'starting':
    case 'backing_up':
    case 'switching':
    case 'syncing_gateways':
    case 'checking':
    case 'recovering':
      return true
    default:
      return false
  }
}

export function isUpdateRunning(phase?: UpdateState['phase']): boolean {
  return phase === 'downloading' || isApplyingUpdate(phase)
}

export const statusKey = ['system-update-status'] as const

export const updateStatusQueryOptions = queryOptions({
  queryKey: statusKey,
  queryFn: async ({ signal }): Promise<UpdateInfo> => {
    try {
      const response = await api.get('/api/system-update/status', {
        signal,
        timeout: 5000,
        // React Query shares this request. A command invalidates and cancels
        // the old poll, so its replacement must not reuse that HTTP promise.
        disableDuplicate: true,
      })
      const info: UpdateInfo = requireServerSuccess(response.data).data
      if (info?.state && typeof info.version === 'string') return info
    } catch {
      signal.throwIfAborted()
    }
    // A background status check must not redirect the entire console on 500.
    throw new Error('Cannot read update status')
  },
  staleTime: 5 * 60 * 1000,
  retry: false,
  meta: { errorToast: false },
})
