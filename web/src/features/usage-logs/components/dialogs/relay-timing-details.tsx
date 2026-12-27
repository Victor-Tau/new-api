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

import { toIntlLocale } from '@/i18n/languages'
import { formatBytes, formatNumber } from '@/lib/format'

import type { RelayOutputTiming, RelayStages } from '../../types'
import { DetailRow, DetailSection } from './log-detail-layout'

export function RelayTimingDetails(props: {
  timing: RelayOutputTiming
  stages?: RelayStages
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const timing = props.timing
  const stages = props.stages
  const attempts = stages?.attempts ?? []
  const duration = (label: string, value?: number) =>
    value != null && Number.isFinite(value) ? (
      <DetailRow
        label={label}
        value={t('{{value}} ms', { value: formatNumber(value, locale) })}
        mono
      />
    ) : null

  return (
    <>
      <DetailSection label={t('Gateway timing')}>
        {duration(t('Elapsed at log time'), timing.elapsed_ms)}
        {duration(t('First SSE event'), timing.first_event_ms)}
        {duration(t('First text'), timing.first_text_ms)}
        {duration(t('First tool call'), timing.first_tool_call_ms)}
        {duration(t('Longest output gap'), timing.stream_max_gap_ms)}
        {timing.output_events != null && (
          <DetailRow
            label={t('Output events')}
            value={formatNumber(timing.output_events, locale)}
            mono
          />
        )}
        {stages && (
          <>
            {duration(t('Queue wait'), stages.queue_ms)}
            {duration(t('Read request body'), stages.request_body_read_ms)}
            {duration(t('Channel selection'), stages.channel_select_ms)}
            {duration(t('Token estimation'), stages.token_count_ms)}
            {duration(t('Usage settlement'), stages.settlement_ms)}
            <DetailRow
              label={t('Request encoding')}
              value={stages.request_encoding}
              mono
            />
            {stages.content_length != null && (
              <DetailRow
                label='Content-Length'
                value={formatBytes(stages.content_length, locale)}
                mono
              />
            )}
            {stages.request_body_bytes != null && (
              <DetailRow
                label={t('Decoded body')}
                value={formatBytes(stages.request_body_bytes, locale)}
                mono
              />
            )}
            {stages.rejection && (
              <DetailRow
                label={t('Rejection reason')}
                value={stages.rejection}
                mono
              />
            )}
            <DetailRow
              label={t('Upstream attempts')}
              value={formatNumber(stages.attempt_count, locale)}
              mono
            />
          </>
        )}
      </DetailSection>
      {stages &&
        attempts.map((attempt, index) => {
          const number = stages.attempt_count - attempts.length + index + 1
          return (
            <DetailSection
              key={number}
              label={t('Upstream attempt {{number}}', { number })}
            >
              <DetailRow label={t('Channel')} value={attempt.channel_id} mono />
              {attempt.status != null && (
                <DetailRow
                  label={t('Status Code')}
                  value={attempt.status}
                  mono
                />
              )}
              {attempt.gateway_request_id && (
                <DetailRow
                  label={t('CPR request ID')}
                  value={attempt.gateway_request_id}
                  mono
                />
              )}
              {attempt.upstream_request_id && (
                <DetailRow
                  label={t('Upstream Request ID')}
                  value={attempt.upstream_request_id}
                  mono
                />
              )}
              {attempt.upload && (
                <DetailRow
                  label={t('Outbound encoding')}
                  value={attempt.upload.encoding}
                  mono
                />
              )}
              {duration(t('Request compression'), attempt.upload?.encode_ms)}
              {attempt.upload?.encode_ms != null &&
                attempt.upload.original_bytes != null && (
                  <DetailRow
                    label={t('Body before compression (bytes)')}
                    value={formatNumber(attempt.upload.original_bytes, locale)}
                    mono
                  />
                )}
              {attempt.upload?.encoded_bytes != null && (
                <DetailRow
                  label={t('Outbound body (bytes)')}
                  value={formatNumber(attempt.upload.encoded_bytes, locale)}
                  mono
                />
              )}
              {attempt.protocol && (
                <DetailRow
                  label={t('Protocol')}
                  value={attempt.protocol}
                  mono
                />
              )}
              {attempt.upstream_conn_reused != null && (
                <DetailRow
                  label={t('Connection reused')}
                  value={attempt.upstream_conn_reused ? t('Yes') : t('No')}
                />
              )}
              {duration(t('Start after ingress'), attempt.start_ms)}
              {duration(t('Acquire connection'), attempt.upstream_connect_ms)}
              {duration(t('Send request'), attempt.upstream_write_ms)}
              {duration(t('Time to first byte'), attempt.upstream_ttfb_ms)}
              {duration(t('Time to headers or error'), attempt.duration_ms)}
            </DetailSection>
          )
        })}
    </>
  )
}
