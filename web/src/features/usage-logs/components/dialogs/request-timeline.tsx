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
import { Fragment } from 'react'
import { useTranslation } from 'react-i18next'

import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import type { LogErrorDetail } from '../../data/schema'
import {
  failedAttempt,
  measured,
  numberedAttempts,
} from '../../lib/relay-attempts'
import type { RelayOutputTiming, RelayStages } from '../../types'
import { EarlierAttempts } from './log-detail-layout'

export interface TimelineProps {
  timing?: RelayOutputTiming
  stages?: RelayStages
  legacyDurationSec?: number
  legacyFirstMs?: number
  streamStatus?: LogErrorDetail['stream_status']
  error?: LogErrorDetail
}

type TimelineEvent = {
  label: string
  ms: number
  interval?: number
}

function isCPR(protocol?: string) {
  return (
    protocol === 'cpr-http' ||
    protocol === 'cpr-ws' ||
    protocol === 'direct-http' ||
    protocol === 'direct-ws'
  )
}

function verifiedInterval(
  stages: RelayStages | undefined,
  timing: RelayOutputTiming
) {
  const evidence = stages?.verified_cpr_interval
  const last = stages?.attempts?.at(-1)
  if (
    !evidence ||
    !last?.response_id ||
    !isCPR(last.upload?.protocol) ||
    evidence.attempt_number !== stages?.attempt_count ||
    evidence.response_id !== last.response_id ||
    !measured(evidence.created_to_in_progress_ms) ||
    !measured(timing.upstream_created_ms) ||
    !measured(timing.elapsed_ms) ||
    timing.upstream_in_progress_ms != null ||
    last.upstream_in_progress_ms != null ||
    (last.upstream_created_ms != null &&
      last.upstream_created_ms !== timing.upstream_created_ms) ||
    failedAttempt(last) ||
    !measured(last.start_ms) ||
    timing.upstream_created_ms < last.start_ms ||
    timing.upstream_created_ms + evidence.created_to_in_progress_ms >
      timing.elapsed_ms
  ) {
    return undefined
  }
  return evidence.created_to_in_progress_ms
}

function timelineEvents(props: TimelineProps, t: TFunction) {
  const events: TimelineEvent[] = []
  const add = (label: string, ms?: number, interval?: number) => {
    if (measured(ms)) events.push({ label, ms, interval })
  }
  const timing = props.timing
  if (!timing) {
    add(t('First response (legacy)'), props.legacyFirstMs)
    if (measured(props.legacyDurationSec)) {
      add(t('Total duration'), props.legacyDurationSec * 1000)
    }
    return events.sort((a, b) => a.ms - b.ms)
  }
  add(t('New API received the request'), 0)
  const attempts = numberedAttempts(props.stages)
  for (const { attempt, number } of attempts) {
    const start = attempt.start_ms
    if (!measured(start)) continue
    const cpr = isCPR(attempt.upload?.protocol)
    const label = (event: string) =>
      (props.stages?.attempt_count ?? 0) > 1
        ? t('Attempt {{number}} · {{event}}', { number, event })
        : event
    add(
      label(
        cpr
          ? t('New API started the CPR request')
          : t('New API started the upstream request')
      ),
      start
    )
    if (attempt.protocol === 'WS') {
      if (measured(attempt.ws_first_frame_ms)) {
        add(
          label(t('First WS frame received')),
          start + attempt.ws_first_frame_ms
        )
      }
    } else if (measured(attempt.upstream_ttfb_ms)) {
      add(
        label(
          cpr
            ? t('New API received the first byte from CPR')
            : t('First upstream byte received')
        ),
        start + attempt.upstream_ttfb_ms
      )
    }
  }
  const ws = timing.transport === 'ws'
  const merged =
    timing.first_event_is_created === true &&
    measured(timing.first_event_ms) &&
    timing.first_event_ms === timing.upstream_created_ms
  if (merged) {
    add(
      ws
        ? t('First WS event · response created')
        : t('First SSE event · response created'),
      timing.first_event_ms
    )
  } else {
    add(ws ? t('First WS event') : t('First SSE event'), timing.first_event_ms)
    add(t('Response created'), timing.upstream_created_ms)
  }
  const interval = verifiedInterval(props.stages, timing)
  if (interval != null && timing.upstream_created_ms != null) {
    add(
      t('Estimated upstream processing'),
      timing.upstream_created_ms + interval,
      interval
    )
  } else {
    add(t('Upstream processing observed'), timing.upstream_in_progress_ms)
  }
  add(t('First visible reasoning'), timing.first_reasoning_ms)
  add(t('First text'), timing.first_text_ms)
  add(t('First tool call'), timing.first_tool_call_ms)
  add(t('Total duration'), timing.elapsed_ms)
  return events.sort((a, b) => a.ms - b.ms)
}

function FailureSummary(props: TimelineProps) {
  const { t } = useTranslation()
  const stream = props.error?.stream_status ?? props.streamStatus
  const interrupted =
    (stream?.status && stream.status !== 'ok') ||
    (stream?.response_status && stream.response_status !== 'completed')
  const failure = props.error || interrupted
  const reason = [
    props.error?.status_code,
    props.error?.error_code || props.error?.error_type,
    stream?.response_status,
    stream?.incomplete_reason,
    stream?.upstream_error_type,
    stream?.end_reason,
  ]
    .filter(Boolean)
    .join(' · ')
  return (
    <div className='text-destructive space-y-1 text-xs wrap-anywhere empty:hidden'>
      {failure && (
        <p>
          {[t('Failed or interrupted'), reason || props.error?.message]
            .filter(Boolean)
            .join(' · ')}
        </p>
      )}
      {props.stages?.rejection && (
        <p>
          {t('Rejection reason')} · {props.stages.rejection}
        </p>
      )}
      {numberedAttempts(props.stages).map(({ attempt, number, last }) => {
        if (
          !failedAttempt(attempt) &&
          ((last && !failure) ||
            attempt.upload?.fallback_reason === 'cache_miss')
        ) {
          return null
        }
        let phase = t('Upstream request')
        if (
          attempt.protocol === 'WS' &&
          attempt.upstream_write_ms == null &&
          attempt.status !== 101 &&
          !attempt.upstream_conn_reused
        ) {
          phase = t('WS handshake')
        } else if (last && interrupted) {
          phase = t('Stream')
        }
        return (
          <p key={number}>
            {[
              t('Attempt {{number}} failed', { number }),
              phase,
              attempt.status,
              attempt.upload?.fallback_reason,
            ]
              .filter(Boolean)
              .join(' · ')}
          </p>
        )
      })}
    </div>
  )
}

export function RequestTimeline(props: TimelineProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const events = timelineEvents(props, t)
  const format = (value: number) => {
    if (value > 0 && value < 1) return `<${t('{{value}} ms', { value: 1 })}`
    return t('{{value}} ms', { value: formatNumber(Math.round(value), locale) })
  }
  return (
    <>
      <p className='text-muted-foreground text-xs'>
        {t(
          'Milliseconds since New API received this request. Total duration is captured when the log is written.'
        )}
      </p>
      <FailureSummary {...props} />
      <EarlierAttempts stages={props.stages} />
      <Table className='[&_td]:text-xs [&_th]:text-xs'>
        <TableHeader>
          <TableRow>
            <TableHead className='h-7'>{t('Event')}</TableHead>
            <TableHead className='h-7 text-right whitespace-normal'>
              {t('Since request start')}
            </TableHead>
          </TableRow>
        </TableHeader>
        <TableBody className='[&>tr]:h-auto'>
          {events.map(({ label, ms, interval }) => (
            <Fragment key={label}>
              {interval != null && (
                <TableRow className='text-muted-foreground'>
                  <TableCell className='py-1.5 pl-4 whitespace-normal'>
                    {t('↳ CPR creation to processing')}
                  </TableCell>
                  <TableCell className='py-1.5 text-right tabular-nums'>
                    {t('+{{time}} (interval)', { time: format(interval) })}
                  </TableCell>
                </TableRow>
              )}
              <TableRow>
                <TableCell className='py-1.5 whitespace-normal'>
                  {label}
                </TableCell>
                <TableCell className='py-1.5 text-right tabular-nums'>
                  {interval == null
                    ? format(ms)
                    : t('≈ {{time}}', { time: format(ms) })}
                </TableCell>
              </TableRow>
            </Fragment>
          ))}
        </TableBody>
      </Table>
      {events.some((event) => event.interval != null) && (
        <p className='text-muted-foreground text-xs'>
          {t('The two forwarding delays may differ.')}
        </p>
      )}
      {measured(props.timing?.upstream_in_progress_ms) && (
        <p className='text-muted-foreground text-xs'>
          {t(
            'Processing is observed at the gateway. The exact start of model computation is unknown.'
          )}
        </p>
      )}
    </>
  )
}
