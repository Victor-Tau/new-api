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

import { CopyButton } from '@/components/copy-button'
import { toIntlLocale } from '@/i18n/languages'
import { formatBytes, formatNumber, formatUseTime } from '@/lib/format'

import type { RelayOutputTiming, RelayStages } from '../../types'
import { UsageCount } from '../token-metrics-cell'
import { DetailRow, DetailSection } from './log-detail-layout'

function DurationRow(props: { label: string; ms?: number }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const ms = props.ms
  if (ms == null || !Number.isFinite(ms) || ms < 0) return null
  const exact = t('{{value}} ms', { value: formatNumber(ms, locale) })
  return (
    <DetailRow
      label={props.label}
      value={
        ms >= 1000 ? (
          <span title={exact}>{formatUseTime(ms / 1000)}</span>
        ) : (
          exact
        )
      }
      mono
    />
  )
}

function IdentifierRow(props: { label: string; value?: string }) {
  const { t } = useTranslation()
  if (!props.value) return null
  return (
    <DetailRow
      label={props.label}
      value={
        <span className='flex min-w-0 items-start gap-1'>
          <span className='min-w-0 break-all'>{props.value}</span>
          <CopyButton
            value={props.value}
            aria-label={t('Copy {{field}}', { field: props.label })}
            className='size-6'
          />
        </span>
      }
      mono
    />
  )
}

function AttemptDetails(props: {
  attempt: NonNullable<RelayStages['attempts']>[number]
  number: number
}) {
  const { t } = useTranslation()
  const attempt = props.attempt
  const ws = attempt.protocol === 'WS'
  const upload = attempt.upload
  const bytes = ws
    ? (upload?.original_bytes ?? upload?.encoded_bytes)
    : upload?.encoded_bytes
  return (
    <DetailSection
      label={t('Upstream attempt {{number}}', { number: props.number })}
    >
      <DetailRow label={t('Channel')} value={attempt.channel_id} mono />
      {attempt.protocol && (
        <DetailRow label={t('Protocol')} value={attempt.protocol} mono />
      )}
      {attempt.status != null && (
        <DetailRow
          label={ws ? t('WS handshake status') : t('Status Code')}
          value={attempt.status}
          mono
        />
      )}
      {attempt.upstream_conn_reused != null && (
        <DetailRow
          label={t('Connection reused')}
          value={attempt.upstream_conn_reused ? t('Yes') : t('No')}
        />
      )}
      {attempt.ws_turn != null && (
        <DetailRow label={t('WS turn')} value={attempt.ws_turn} mono />
      )}
      {attempt.previous_response_id_present != null && (
        <DetailRow
          label={t('Previous response ID supplied')}
          value={attempt.previous_response_id_present ? t('Yes') : t('No')}
        />
      )}
      <DurationRow label={t('Start after ingress')} ms={attempt.start_ms} />
      <DurationRow
        label={t('Acquire connection')}
        ms={attempt.upstream_connect_ms}
      />
      <DurationRow label={t('Send request')} ms={attempt.upstream_write_ms} />
      {ws && (
        <DurationRow
          label={
            attempt.ws_first_frame_ms != null
              ? t('Time to first WS frame')
              : t('Attempt duration')
          }
          ms={attempt.ws_first_frame_ms ?? attempt.duration_ms}
        />
      )}
      {!ws && (
        <>
          <DurationRow
            label={t('Time to first byte')}
            ms={attempt.upstream_ttfb_ms}
          />
          <DurationRow
            label={t('Time to headers or error')}
            ms={attempt.duration_ms}
          />
        </>
      )}
      {attempt.ws_compression && (
        <DetailRow
          label={t('WS compression')}
          value={
            attempt.ws_compression === 'none'
              ? t('Not negotiated')
              : attempt.ws_compression
          }
          mono
        />
      )}
      {!ws && upload && (
        <DetailRow
          label={t('Outbound encoding')}
          value={upload.encoding}
          mono
        />
      )}
      <DurationRow label={t('Request compression')} ms={upload?.encode_ms} />
      {upload?.encode_ms != null && upload.original_bytes != null && (
        <DetailRow
          label={t('Body before compression (bytes)')}
          value={<UsageCount value={upload.original_bytes} />}
          mono
        />
      )}
      {bytes != null && (
        <DetailRow
          label={ws ? t('WS message (bytes)') : t('Outbound body (bytes)')}
          value={<UsageCount value={bytes} />}
          mono
        />
      )}
      <IdentifierRow
        label={t('CPR request ID')}
        value={attempt.gateway_request_id}
      />
      <IdentifierRow
        label={ws ? t('Request correlation ID') : t('Upstream Request ID')}
        value={attempt.upstream_request_id}
      />
      <IdentifierRow
        label={t('Model response ID')}
        value={attempt.response_id}
      />
    </DetailSection>
  )
}

export function RelayTimingDetails(props: {
  timing?: RelayOutputTiming
  stages?: RelayStages
  legacyDurationSec?: number
  legacyFirstMs?: number
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const timing = props.timing
  const stages = props.stages
  if (!timing) {
    return (
      <DetailSection label={t('Timing')}>
        {props.legacyDurationSec != null && (
          <DetailRow
            label={t('Duration')}
            value={formatUseTime(props.legacyDurationSec)}
            mono
          />
        )}
        <DurationRow label={t('First response')} ms={props.legacyFirstMs} />
      </DetailSection>
    )
  }
  const ws = timing.transport === 'ws'
  const attempts = stages?.attempts ?? []
  return (
    <>
      <DetailSection label={t('Gateway timing')}>
        <DurationRow label={t('Elapsed at log time')} ms={timing.elapsed_ms} />
        <DurationRow
          label={ws ? t('First WS event') : t('First SSE event')}
          ms={timing.first_event_ms}
        />
        <DurationRow
          label={t('First visible reasoning')}
          ms={timing.first_reasoning_ms}
        />
        <DurationRow label={t('First text')} ms={timing.first_text_ms} />
        <DurationRow
          label={t('First tool call')}
          ms={timing.first_tool_call_ms}
        />
        <DurationRow
          label={t('First output wait')}
          ms={timing.first_output_wait_ms}
        />
        {timing.first_output_wait_ms != null && (
          <p className='text-muted-foreground text-xs'>
            {t(
              'From the first event to the first text or tool call, whichever comes first.'
            )}
          </p>
        )}
        <DurationRow
          label={t('Longest output gap')}
          ms={timing.stream_max_gap_ms}
        />
        {timing.output_events != null && (
          <DetailRow
            label={t('Output events')}
            value={<UsageCount value={timing.output_events} />}
            mono
          />
        )}
        {stages && (
          <>
            <DurationRow label={t('Queue wait')} ms={stages.queue_ms} />
            <DurationRow
              label={t('Read request body')}
              ms={stages.request_body_read_ms}
            />
            <DurationRow
              label={t('Channel selection')}
              ms={stages.channel_select_ms}
            />
            <DurationRow
              label={t('Token estimation')}
              ms={stages.token_count_ms}
            />
            <DurationRow
              label={t('Usage settlement')}
              ms={stages.settlement_ms}
            />
            {!ws && (
              <DetailRow
                label={t('Request encoding')}
                value={stages.request_encoding}
                mono
              />
            )}
            {!ws && stages.content_length != null && (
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
              value={<UsageCount value={stages.attempt_count} />}
              mono
            />
          </>
        )}
      </DetailSection>
      {stages &&
        attempts.map((attempt, index) => {
          const number = stages.attempt_count - attempts.length + index + 1
          return (
            <AttemptDetails key={number} attempt={attempt} number={number} />
          )
        })}
      {stages &&
        (stages.upstream_response_ms != null ||
          stages.upstream_api_overhead_ms != null ||
          stages.upstream_engine_ms != null) && (
          <DetailSection label={t('Upstream performance')}>
            <DurationRow
              label={t('Upstream response time')}
              ms={stages.upstream_response_ms}
            />
            <DurationRow
              label={t('Engine time')}
              ms={stages.upstream_engine_ms}
            />
            <DurationRow
              label={t('API overhead')}
              ms={stages.upstream_api_overhead_ms}
            />
          </DetailSection>
        )}
    </>
  )
}
