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
import { useTranslation } from 'react-i18next'

import type { UsageLog } from '../../data/schema'
import { numberedAttempts } from '../../lib/relay-attempts'
import type { RelayStages } from '../../types'
import { useLogSensitivity } from '../usage-logs-provider'
import {
  DetailSection,
  IdentifierRow,
  EarlierAttempts,
  AttemptSummary,
} from './log-detail-layout'

export function RequestIdentifiers(props: {
  log: UsageLog
  stages?: RelayStages
}) {
  const { t } = useTranslation()
  const visible = useLogSensitivity()
  if (visible === false) return null
  const log = props.log
  const stages = visible ? props.stages : undefined
  const attempts = numberedAttempts(stages).filter(
    ({ attempt }) =>
      attempt.gateway_request_id ||
      attempt.upstream_request_id ||
      attempt.response_id
  )
  if (
    !log.request_id &&
    !log.inbound_session_id &&
    !log.upstream_request_id &&
    !attempts.length
  ) {
    return null
  }
  const duplicate = attempts.some(({ attempt }) =>
    [
      attempt.upstream_request_id,
      attempt.gateway_request_id,
      attempt.response_id,
    ].includes(log.upstream_request_id)
  )
  return (
    <DetailSection label={t('Request identifiers')}>
      <IdentifierRow label={t('New API request ID')} value={log.request_id} />
      <IdentifierRow
        label={t('Inbound session ID')}
        value={log.inbound_session_id}
      />
      {!duplicate && (
        <IdentifierRow
          label={t('Upstream Request ID')}
          value={log.upstream_request_id}
        />
      )}
      <EarlierAttempts stages={stages} />
      {attempts.map(({ attempt, number }) => (
        <div key={number} className='min-w-0 space-y-1 border-t pt-2'>
          <h4 className='text-xs font-medium'>
            {t('Upstream attempt {{number}}', { number })}
          </h4>
          <AttemptSummary attempt={attempt} />
          <IdentifierRow
            label={t('CPR request ID')}
            value={attempt.gateway_request_id}
          />
          <IdentifierRow
            label={
              attempt.protocol === 'WS'
                ? t('WS request correlation ID')
                : t('Upstream Request ID')
            }
            value={attempt.upstream_request_id}
          />
          <IdentifierRow
            label={t('Model response ID')}
            value={attempt.response_id}
          />
        </div>
      ))}
    </DetailSection>
  )
}
