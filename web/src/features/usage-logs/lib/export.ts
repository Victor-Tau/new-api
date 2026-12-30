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
import { formatLogQuota, formatTimestampToDate } from '@/lib/format'

import type { UsageLog } from '../data/schema'
import {
  firstSseMs,
  firstTextMs,
  getLogErrorDetail,
  logErrorSummary,
  logDurationSeconds,
  logTokenName,
  parseLogOther,
  renderLogContent,
  usageTokenCounts,
} from './format'
import {
  getLogTypeConfig,
  isDisplayableLogType,
  isTimingLogType,
} from './utils'

type Translate = (key: string, options?: Record<string, unknown>) => string

/**
 * Column titles of the exported log file. User and channel columns are only
 * in the administrator view, matching the log table.
 */
export function getLogCsvHeader(isAdmin: boolean, t: Translate): string[] {
  return [
    t('Time'),
    t('Type'),
    ...(isAdmin ? [t('User')] : []),
    t('Token'),
    t('Group'),
    t('Model'),
    ...(isAdmin ? [t('Channel')] : []),
    t('Stream'),
    t('Input Tokens'),
    t('Output Tokens'),
    t('Cache Read'),
    t('Cache Write'),
    t('Cost'),
    t('Duration'),
    t('IP'),
    t('Request ID'),
    t('Elapsed at log time (ms)'),
    ...(isAdmin
      ? [
          t('First event (ms)'),
          t('First visible reasoning (ms)'),
          t('First output wait (ms)'),
          t('First text (ms)'),
          t('First tool call (ms)'),
          t('Longest output gap (ms)'),
          t('Output events'),
        ]
      : [t('First SSE event (ms)'), t('First text (ms)')]),
    t('Stream end reason'),
    t('Response status'),
    t('Protocol'),
    t('Reasoning Effort'),
    t('Endpoint'),
    ...(isAdmin
      ? [
          t('Upstream attempts'),
          t('Last upstream TTFB (ms)'),
          t('Last WS first frame (ms)'),
          t('Read request body (ms)'),
          t('Channel selection (ms)'),
          t('Token estimation (ms)'),
          t('Usage settlement (ms)'),
        ]
      : []),
    t('Details'),
  ]
}

/** One log as the cells under getLogCsvHeader, shown as in the log table. */
export function getLogCsvRow(
  log: UsageLog,
  isAdmin: boolean,
  t: Translate
): string[] {
  const other = parseLogOther(log.other ?? '')
  const error = getLogErrorDetail(log, other)
  const timing = other?.timing
  const firstSse = firstSseMs(log.is_stream, timing)
  const stages = isAdmin ? other?.admin_info?.timing : undefined
  const stream = error?.stream_status ?? other?.stream_status
  const usage = isDisplayableLogType(log.type)
  const { cacheWrite } = usageTokenCounts(log, other)
  let protocol = ''
  if (timing?.transport === 'ws') protocol = 'WS'
  else if (firstSse != null) protocol = 'SSE'
  let channel = ''
  if (log.channel) {
    channel = log.channel_name
      ? `#${log.channel} ${log.channel_name}`
      : `#${log.channel}`
  }
  return [
    formatTimestampToDate(log.created_at),
    t(getLogTypeConfig(log.type).label),
    ...(isAdmin
      ? [
          log.source === 'enterprise'
            ? [
                t('Organization #{{id}}', { id: log.organization_id }),
                log.username || `#${log.user_id}`,
              ].join(' · ')
            : (log.username ?? ''),
        ]
      : []),
    logTokenName(log, t),
    log.group ?? '',
    log.model_name ?? '',
    ...(isAdmin ? [channel] : []),
    usage ? t(log.is_stream ? 'Yes' : 'No') : '',
    usage ? String(log.prompt_tokens ?? 0) : '',
    usage ? String(log.completion_tokens ?? 0) : '',
    usage ? String(other?.cache_tokens ?? 0) : '',
    usage ? String(cacheWrite) : '',
    usage ? formatLogQuota(log.quota ?? 0) : '',
    isTimingLogType(log.type) ? `${logDurationSeconds(log, other)}s` : '',
    log.ip ?? '',
    log.request_id ?? '',
    String(timing?.elapsed_ms ?? ''),
    ...(isAdmin
      ? [
          String(timing?.first_event_ms ?? ''),
          String(timing?.first_reasoning_ms ?? ''),
          String(timing?.first_output_wait_ms ?? ''),
          String(timing?.first_text_ms ?? ''),
          String(timing?.first_tool_call_ms ?? ''),
          String(timing?.stream_max_gap_ms ?? ''),
          String(timing?.output_events ?? ''),
        ]
      : [
          String(firstSse ?? ''),
          String(firstTextMs(log.is_stream, timing) ?? ''),
        ]),
    stream?.end_reason ?? '',
    stream?.response_status ?? '',
    protocol,
    other?.reasoning_effort ?? '',
    other?.request_path ?? '',
    ...(isAdmin
      ? [
          String(stages?.attempt_count ?? ''),
          String(stages?.attempts?.at(-1)?.upstream_ttfb_ms ?? ''),
          String(stages?.attempts?.at(-1)?.ws_first_frame_ms ?? ''),
          String(stages?.request_body_read_ms ?? ''),
          String(stages?.channel_select_ms ?? ''),
          String(stages?.token_count_ms ?? ''),
          String(stages?.settlement_ms ?? ''),
        ]
      : []),
    error
      ? logErrorSummary(error)
      : (renderLogContent(other, t) ?? log.content ?? ''),
  ]
}

/**
 * A CSV line with every cell quoted. Text a spreadsheet would run as a
 * formula gets a leading apostrophe, since logs carry user-entered names.
 */
export function toCsvLine(cells: string[]): string {
  const quoted = cells.map((cell) => {
    const text =
      /^[=+\-@\t\r]/.test(cell) && !/^-?\d+(\.\d+)?$/.test(cell)
        ? `'${cell}`
        : cell
    return `"${text.replaceAll('"', '""')}"`
  })
  return `${quoted.join(',')}\r\n`
}

/** Save CSV lines as a UTF-8 file that spreadsheet apps open correctly. */
export function downloadCsv(filename: string, lines: string[]): void {
  const blob = new Blob(['\uFEFF', ...lines], {
    type: 'text/csv;charset=utf-8',
  })
  const url = URL.createObjectURL(blob)
  const anchor = document.createElement('a')
  anchor.href = url
  anchor.download = filename
  anchor.click()
  URL.revokeObjectURL(url)
}
