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
import { ChevronDown } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { toIntlLocale } from '@/i18n/languages'
import { formatBytes, formatNumber, formatUseTime } from '@/lib/format'

import { numberedAttempts } from '../../lib/relay-attempts'
import type { RelayOutputTiming, RelayStages } from '../../types'
import { UsageCount } from '../token-metrics-cell'
import { DetailRow, DetailSection, AttemptSummary } from './log-detail-layout'
import { RequestTimeline, type TimelineProps } from './request-timeline'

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

function AttemptDetails(props: {
  attempt: NonNullable<RelayStages['attempts']>[number]
  number: number
}) {
  const { t } = useTranslation()
  const attempt = props.attempt
  const ws = attempt.protocol === 'WS'
  return (
    <DetailSection
      label={t('Upstream attempt {{number}}', { number: props.number })}
    >
      <AttemptSummary attempt={attempt} />
      {attempt.protocol && (
        <DetailRow label={t('Protocol')} value={attempt.protocol} mono />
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
    </DetailSection>
  )
}

export function RelayTimingDetails(props: TimelineProps) {
  const { t } = useTranslation()
  const timing = props.timing
  const showDetails =
    timing &&
    (props.stages ||
      timing.first_output_wait_ms != null ||
      timing.stream_max_gap_ms != null ||
      timing.output_events != null)
  return (
    <>
      <RequestTimeline {...props} />
      {timing && showDetails && (
        <Collapsible>
          <CollapsibleTrigger
            render={
              <Button
                variant='outline'
                size='sm'
                className='w-full justify-between text-xs [&[aria-expanded=true]>svg]:rotate-180'
              />
            }
          >
            {t('View detailed timing')}
            <ChevronDown aria-hidden='true' />
          </CollapsibleTrigger>
          <CollapsibleContent className='space-y-3 pt-3'>
            <Diagnostics timing={timing} stages={props.stages} />
          </CollapsibleContent>
        </Collapsible>
      )}
    </>
  )
}

function Diagnostics(props: {
  timing: RelayOutputTiming
  stages?: RelayStages
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const timing = props.timing
  const stages = props.stages
  const ws = timing.transport === 'ws'
  return (
    <>
      <DetailSection label={t('Gateway timing')}>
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
      {numberedAttempts(stages).map(({ attempt, number }) => (
        <AttemptDetails key={number} attempt={attempt} number={number} />
      ))}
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
