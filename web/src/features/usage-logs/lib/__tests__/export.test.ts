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
import { createInstance } from 'i18next'
import { describe, expect, test } from 'vitest'

import type { UsageLog } from '../../data/schema'
import { getLogCsvHeader, getLogCsvRow, toCsvLine } from '../export'

const consumeLog: UsageLog = {
  id: 1,
  user_id: 7,
  created_at: new Date(2026, 9, 12, 8, 30, 5).getTime() / 1000,
  type: 2,
  content: '',
  username: 'alice',
  token_name: 'prod',
  model_name: 'gpt-4o-mini',
  quota: 250000,
  prompt_tokens: 2008,
  completion_tokens: 16,
  use_time: 3,
  is_stream: true,
  channel: 162,
  channel_name: 'azure',
  token_id: 5,
  group: 'default',
  ip: '203.0.113.9',
  other: JSON.stringify({
    cache_tokens: 1906,
    cache_creation_tokens_5m: 10,
    cache_creation_tokens_1h: 5,
  }),
  request_id: 'req-1',
  upstream_request_id: '',
}

async function chineseTranslator() {
  const i18n = createInstance()
  await i18n.init({
    lng: 'zh',
    resources: {
      zh: {
        translation: {
          Time: '时间',
          User: '用户',
          Channel: '渠道',
          Consume: '消费',
          'Top-up': '充值',
          Yes: '是',
          'Recharged {{amount}}': '充值 {{amount}}',
        },
      },
    },
  })
  return i18n.t
}

describe('usage log CSV export', () => {
  test('header in the user view has no user or channel column', async () => {
    const t = await chineseTranslator()

    const header = getLogCsvHeader(false, t)

    expect(header[0]).toBe('时间')
    expect(header).not.toContain('用户')
    expect(header).not.toContain('渠道')
  })

  test('administrator row shows the user and channel next to the matching header', async () => {
    const t = await chineseTranslator()

    const header = getLogCsvHeader(true, t)
    const row = getLogCsvRow(consumeLog, true, t)

    expect(row).toHaveLength(header.length)
    expect(row[header.indexOf('用户')]).toBe('alice')
    expect(row[header.indexOf('渠道')]).toBe('#162 azure')
  })

  test('consume log row matches the log table values', async () => {
    const t = await chineseTranslator()

    expect(getLogCsvRow(consumeLog, false, t)).toEqual([
      '2026-10-12 08:30:05',
      '消费',
      'prod',
      'default',
      'gpt-4o-mini',
      '是',
      '2008',
      '16',
      '1906',
      '15',
      '$0.5',
      '3s',
      '203.0.113.9',
      'req-1',
      ...Array(8).fill(''),
      '',
    ])
  })

  test('cache write cell counts OpenAI 12-hour writes once as part of the total', async () => {
    const t = await chineseTranslator()
    const header = getLogCsvHeader(false, t)

    const row = getLogCsvRow(
      {
        ...consumeLog,
        other: JSON.stringify({
          cache_tokens: 1906,
          cache_creation_tokens: 1500,
          cache_creation_ratio: 1.25,
          cache_creation_tokens_12h: 1000,
          cache_creation_ratio_12h: 2.5,
        }),
      },
      false,
      t
    )

    expect(row[header.indexOf('Cache Write')]).toBe('1500')
  })

  test('top-up log row leaves usage cells empty and shows the translated content', async () => {
    const t = await chineseTranslator()
    const topup: UsageLog = {
      ...consumeLog,
      type: 1,
      content: 'Recharged $5',
      other: JSON.stringify({
        content_parts: [
          { key: 'Recharged {{amount}}', params: { amount: '$5' } },
        ],
      }),
    }

    const row = getLogCsvRow(topup, false, t)

    expect(row.slice(1, 2)).toEqual(['充值'])
    expect(row.slice(5, 12)).toEqual(['', '', '', '', '', '', ''])
    expect(row.at(-1)).toBe('充值 $5')
  })

  test('cells are quoted and text that starts a formula stays text', () => {
    expect(
      toCsvLine(['=HYPERLINK("x")', '-12.5', '+cmd', 'a"b', 'two\nlines'])
    ).toBe(`"'=HYPERLINK(""x"")","-12.5","'+cmd","a""b","two\nlines"\r\n`)
  })
})

test('error export includes the recorded cause and the full message', async () => {
  const t = await chineseTranslator()
  const row = getLogCsvRow(
    {
      ...consumeLog,
      type: 5,
      content: 'stream failed',
      error_detail: {
        status_code: 502,
        error_code: 'bad_response',
        stream_status: {
          response_status: 'incomplete',
          incomplete_reason: 'upstream_unavailable',
        },
      },
    },
    true,
    t
  )
  expect(row.at(-1)).toBe(
    '502 · bad_response · upstream_unavailable · incomplete · stream failed'
  )
})

test('user CSV includes only first SSE, first text and total durations even for a full log', async () => {
  const t = await chineseTranslator()
  const record = {
    ...consumeLog,
    other: JSON.stringify({
      frt: 93,
      timing: {
        elapsed_ms: 1250,
        first_event_ms: 0,
        first_text_ms: 992,
        first_tool_call_ms: 910,
        stream_max_gap_ms: 48,
        output_events: 21,
      },
      admin_info: {
        timing: {
          attempt_count: 2,
          attempts: [
            { upstream_ttfb_ms: 54 },
            {
              upstream_ttfb_ms: 7.5,
              gateway_request_id: 'gateway-private',
              upstream_request_id: 'remote-private',
              upload: { protocol: 'cpr-ws', encoding: 'private-encoding' },
            },
          ],
        },
      },
    }),
  }
  const header = getLogCsvHeader(false, t)
  const row = getLogCsvRow(record, false, t)
  expect(row).toHaveLength(header.length)
  expect(row[header.indexOf('Duration')]).toBe('1.25s')
  expect(row[header.indexOf('Elapsed at log time (ms)')]).toBe('1250')
  expect(row[header.indexOf('First SSE event (ms)')]).toBe('0')
  expect(row[header.indexOf('First text (ms)')]).toBe('992')
  expect(row[header.indexOf('Protocol')]).toBe('SSE')
  expect(header.filter((key) => key.endsWith('(ms)'))).toEqual([
    'Elapsed at log time (ms)',
    'First SSE event (ms)',
    'First text (ms)',
  ])
  expect(header).not.toContain('Output events')
  expect(header).not.toContain('Upstream attempts')
  for (const value of ['93', '910', '48', '21', '7.5']) {
    expect(row).not.toContain(value)
  }
  expect(row.join(',')).not.toMatch(
    /gateway-private|remote-private|cpr-ws|private-encoding/
  )
  const admin = getLogCsvHeader(true, t)
  const values = getLogCsvRow(record, true, t)
  expect(values).toHaveLength(admin.length)
  expect(values[admin.indexOf('First tool call (ms)')]).toBe('910')
  expect(values[admin.indexOf('First text (ms)')]).toBe('992')
  expect(values[admin.indexOf('Last upstream TTFB (ms)')]).toBe('7.5')
  expect(values[admin.indexOf('Upstream attempts')]).toBe('2')
})

test('user CSV leaves first text blank on a tool-only stream', async () => {
  const t = await chineseTranslator()
  const header = getLogCsvHeader(false, t)
  const row = getLogCsvRow(
    {
      ...consumeLog,
      other: JSON.stringify({
        timing: { elapsed_ms: 500, first_event_ms: 30, first_tool_call_ms: 50 },
      }),
    },
    false,
    t
  )
  expect(row[header.indexOf('First SSE event (ms)')]).toBe('30')
  expect(row[header.indexOf('First text (ms)')]).toBe('')
})

test('user CSV keeps WS first text while first event and detailed timings are admin-only', async () => {
  const t = await chineseTranslator()
  const ws = {
    ...consumeLog,
    other: JSON.stringify({
      request_path: '/v1/responses',
      reasoning_effort: 'high',
      timing: {
        transport: 'ws',
        elapsed_ms: 2500,
        first_event_ms: 212,
        first_text_ms: 0,
        first_reasoning_ms: 400,
        first_output_wait_ms: 1234.56,
      },
      admin_info: { timing: { attempts: [{ ws_first_frame_ms: 200 }] } },
    }),
  }
  const header = getLogCsvHeader(false, t)
  const wsRow = getLogCsvRow(ws, false, t)
  expect(wsRow[header.indexOf('First SSE event (ms)')]).toBe('')
  expect(wsRow[header.indexOf('First text (ms)')]).toBe('0')
  expect(wsRow[header.indexOf('Elapsed at log time (ms)')]).toBe('2500')
  for (const value of ['212', '400', '1234.56', '200']) {
    expect(wsRow).not.toContain(value)
  }
  expect(wsRow[header.indexOf('Endpoint')]).toBe('/v1/responses')
  expect(wsRow[header.indexOf('Reasoning Effort')]).toBe('high')
  expect(wsRow[header.indexOf('Protocol')]).toBe('WS')
  expect(header).not.toContain('Last WS first frame (ms)')
  const admin = getLogCsvHeader(true, t)
  const values = getLogCsvRow(ws, true, t)
  expect(values[admin.indexOf('First event (ms)')]).toBe('212')
  expect(values[admin.indexOf('First visible reasoning (ms)')]).toBe('400')
  expect(values[admin.indexOf('First output wait (ms)')]).toBe('1234.56')
  expect(values[admin.indexOf('Last WS first frame (ms)')]).toBe('200')
})
