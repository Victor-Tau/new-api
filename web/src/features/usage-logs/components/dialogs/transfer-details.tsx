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
import { useTranslation } from 'react-i18next'

import { toIntlLocale } from '@/i18n/languages'
import { formatBytes, formatNumber } from '@/lib/format'

import type { RelayStages, RelayUpload } from '../../types'
import { useUsageLogsContext } from '../usage-logs-provider'
import { DetailRow, DetailSection } from './log-detail-layout'

function protocolName(protocol: string, t: TFunction): string {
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

function fallbackReason(reason: string, t: TFunction): string {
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
      return t('Request encoder busy')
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
      return t('Gateway snapshot missing, full request resent')
    case 'ws_disabled':
      return t('Private WebSocket is disabled')
    default:
      return reason
  }
}

function validSize(bytes?: number): bytes is number {
  return bytes != null && Number.isSafeInteger(bytes) && bytes >= 0
}

export function TransferRows(props: { upload: RelayUpload }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const upload = props.upload
  if (!upload.protocol) return null
  const original = upload.original_bytes
  const sent = upload.encoded_bytes
  const reused = upload.reused_bytes
  const size = (bytes?: number) => {
    if (!validSize(bytes)) return t('N/A')
    const exact = t('{{bytes}} bytes', { bytes: formatNumber(bytes, locale) })
    return <span title={exact}>{formatBytes(bytes, locale)}</span>
  }
  // Include the frame and any refill overhead. A negative value means that
  // transfer took more bytes than the original request.
  const compression =
    validSize(original) && original > 0 && validSize(sent)
      ? (original - sent) / original
      : undefined
  const delta =
    validSize(original) &&
    original > 0 &&
    validSize(reused) &&
    reused <= original
      ? reused / original
      : undefined
  const percent = (value?: number) =>
    value == null ? t('N/A') : `${formatNumber(value * 100, locale)}%`
  return (
    <>
      <DetailRow
        label={t('Transfer protocol')}
        value={
          <span title={upload.protocol}>
            {protocolName(upload.protocol, t)}
          </span>
        }
      />
      <DetailRow label={t('Outbound encoding')} value={upload.encoding} mono />
      <DetailRow label={t('Original size')} value={size(original)} mono />
      <DetailRow label={t('Transfer size')} value={size(sent)} mono />
      <DetailRow
        label={t('Compression ratio')}
        value={percent(compression)}
        mono
      />
      <DetailRow label={t('Delta hit rate')} value={percent(delta)} mono />
      {upload.fallback_reason && (
        <DetailRow
          label={t('Fallback reason')}
          value={
            <span title={upload.fallback_reason}>
              {fallbackReason(upload.fallback_reason, t)}
            </span>
          }
        />
      )}
    </>
  )
}

export function TransferDetails(props: { stages: RelayStages }) {
  const { t } = useTranslation()
  const { sensitiveVisible } = useUsageLogsContext()
  if (!sensitiveVisible) return null
  const attempts = props.stages.attempts ?? []
  return (
    <>
      {attempts.map((attempt, index) => {
        if (!attempt.upload?.protocol) return null
        const number = props.stages.attempt_count - attempts.length + index + 1
        return (
          <DetailSection
            key={number}
            label={t('Transfer details · attempt {{number}}', { number })}
          >
            <DetailRow label={t('Channel')} value={attempt.channel_id} mono />
            <TransferRows upload={attempt.upload} />
          </DetailSection>
        )
      })}
    </>
  )
}
