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
import type { TFunction } from 'i18next'

import { formatNumber } from '@/lib/format'

import type { RelayAttempt, RelayUpload } from '../types'

export function protocolName(protocol: string, t: TFunction): string {
  switch (protocol) {
    case 'cpr-http':
      return t('CPR private HTTP')
    case 'cpr-ws':
      return t('CPR private WebSocket')
    case 'direct-http':
      return t('Direct HTTP')
    case 'direct-ws':
      return t('Direct WebSocket')
    default:
      return protocol
  }
}

export function fallbackReason(
  reason: string,
  t: TFunction,
  resource?: string
): string {
  switch (reason) {
    case 'not_sampled':
      return t('Outside the private transfer sample')
    case 'route_disabled':
      return t('Private transfer is disabled for this route')
    case 'unsupported_request':
      return t('Private transfer does not support this request')
    case 'offline':
      return t('CPR gateway offline')
    case 'capability_unavailable':
      return t('Required gateway capability unavailable')
    case 'encoder_busy':
      return resource === 'encoder'
        ? t('Request encoder busy')
        : t('Legacy resource busy (type unknown)')
    case 'upload_buffer_busy':
      return t('Upload buffer busy')
    case 'remote_upload_busy':
      return t('CPR upload capacity reached')
    case 'ws_session_busy':
      return t('CPR WebSocket session limit reached')
    case 'cache_disabled':
      return t('Request caching disabled')
    case 'no_session':
      return t('No session identifier')
    case 'cache_busy':
      return t('Request cache busy')
    case 'no_snapshot':
      return t('No previous snapshot')
    case 'no_match':
      return t('No reusable segments found')
    case 'cache_miss':
      return t('Gateway snapshot missing')
    case 'ws_disabled':
      return t('Private WebSocket is disabled')
    default:
      return reason
  }
}

export function validSize(bytes?: number): bytes is number {
  return bytes != null && Number.isSafeInteger(bytes) && bytes >= 0
}

export function transferProtocol(attempt: RelayAttempt) {
  if (attempt.upload?.protocol) return attempt.upload.protocol
  if (attempt.protocol === 'WS') return 'WS'
  if (attempt.protocol?.startsWith('HTTP')) return 'HTTP'
  return attempt.protocol
}

// formatBytes uses decimal units and one fractional digit. Transfer
// comparisons use binary units to match the encoding thresholds.
export function transferSize(
  bytes: number | undefined,
  locale: string | undefined
) {
  if (!validSize(bytes)) return '—'
  if (bytes < 1024) return `${formatNumber(bytes, locale)} B`
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB']
  const index = Math.min(units.length - 1, Math.floor(Math.log2(bytes) / 10))
  const value = Intl.NumberFormat(locale, {
    minimumFractionDigits: 2,
    maximumFractionDigits: 2,
  }).format(bytes / 1024 ** index)
  return `${value} ${units[index]}`
}

export function savings(
  upload: Pick<RelayUpload, 'original_bytes' | 'encoded_bytes'>,
  locale: string | undefined,
  t: TFunction,
  summary = false
) {
  const original = upload.original_bytes
  const sent = upload.encoded_bytes
  if (!validSize(original) || original === 0 || !validSize(sent)) return '—'
  const percent = `${formatNumber(((original - sent) * 100) / original, locale)}%`
  if (sent > original) return t('{{percent}} · Expanded', { percent })
  return summary ? t('Saved {{percent}}', { percent }) : percent
}
