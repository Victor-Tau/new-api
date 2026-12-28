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
import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18next from 'i18next'
import { expect, test } from 'vitest'

import zh from '@/i18n/locales/zh.json'

import { RelayTimingDetails } from '../dialogs/relay-timing-details'
import { TimingMetricsCell } from '../timing-metrics-cell'

test.each([
  { text: 125, tool: 400, expected: '125 ms' },
  { text: 125, tool: 10, expected: '10 ms' },
  { text: 0, tool: 400, expected: '0 ms' },
  { text: Number.NaN, tool: 100, expected: '100 ms' },
  { text: 80, tool: -1, expected: '80 ms' },
])(
  'shows a single first output at $expected for text $text and tool $tool',
  ({ text, tool, expected }) => {
    render(
      <RelayTimingDetails
        timing={{
          elapsed_ms: 850,
          first_text_ms: text,
          first_tool_call_ms: tool,
        }}
      />
    )
    expect(screen.getByText('First output')).toBeVisible()
    expect(screen.getByText(expected)).toBeVisible()
    expect(screen.queryByText('First text')).toBeNull()
    expect(screen.queryByText('First tool call')).toBeNull()
  }
)

test('shows measured zeros, omits missing text and follows the selected language', async () => {
  i18next.addResourceBundle('zhCN', 'translation', zh.translation, true, true)
  const timing = { elapsed_ms: 1400, first_tool_call_ms: 0 }
  const details = render(<RelayTimingDetails timing={timing} />)
  expect(screen.getByText('0 ms')).toBeVisible()
  expect(screen.queryByText('First text')).not.toBeInTheDocument()
  expect(screen.queryByText('Upstream attempts')).not.toBeInTheDocument()
  details.rerender(
    <RelayTimingDetails
      timing={timing}
      stages={{
        request_encoding: 'gzip',
        attempt_count: 2,
        attempts: [
          {
            channel_id: 8,
            start_ms: 102,
            duration_ms: 90,
            upstream_conn_reused: false,
            status: 503,
            gateway_request_id: 'cpr-2',
            upstream_request_id: 'upstream-2',
            upload: {
              encoding: 'zstd',
              original_bytes: 32768,
              encoded_bytes: 128,
              encode_ms: 2,
            },
          },
        ],
      }}
    />
  )
  expect(screen.getByText('Upstream attempt 2')).toBeVisible()
  expect(screen.getByText('503')).toBeVisible()
  expect(screen.getByText('cpr-2')).toBeVisible()
  expect(screen.getByText('upstream-2')).toBeVisible()
  expect(screen.getByText('128')).toBeVisible()
  expect(screen.getByText('32.8k')).toBeVisible()
  expect(screen.getByText('2 ms')).toBeVisible()
  expect(screen.getByText('zstd')).toBeVisible()
  expect(screen.getByText('No')).toBeVisible()
  try {
    await act(async () => {
      await i18next.changeLanguage('zhCN')
    })
    expect(screen.getByText('首输出')).toBeVisible()
    expect(screen.getByText('CPR 请求 ID')).toBeVisible()
    expect(screen.getByText('请求压缩耗时')).toBeVisible()
    await act(async () => {
      await i18next.changeLanguage('invalid_locale')
    })
    expect(screen.getByText('First output')).toBeVisible()
  } finally {
    await act(async () => {
      await i18next.changeLanguage('en')
    })
    i18next.removeResourceBundle('zhCN', 'translation')
  }
})

test('opens WS attempt details by keyboard and keeps request and response identifiers distinct', async () => {
  const user = userEvent.setup()
  render(
    <TimingMetricsCell
      isStream
      useTimeSec={4.35}
      completionTokens={130}
      timing={{
        transport: 'ws',
        elapsed_ms: 4350,
        first_event_ms: 150,
        first_reasoning_ms: 392,
        first_text_ms: 3280,
        first_tool_call_ms: 820,
        first_output_wait_ms: 670,
        output_events: 96736,
      }}
      stages={{
        request_encoding: 'identity',
        attempt_count: 1,
        upstream_engine_ms: 3600,
        upstream_api_overhead_ms: 110.25,
        attempts: [
          {
            channel_id: 8,
            start_ms: 4,
            duration_ms: 135,
            protocol: 'WS',
            upstream_conn_reused: true,
            upstream_request_id: 'ws-correlation',
            response_id: 'resp_1',
            ws_turn: 5,
            previous_response_id_present: true,
            ws_first_frame_ms: 135,
            ws_compression: 'none',
            upload: { encoding: 'identity', encoded_bytes: 12500 },
          },
        ],
      }}
    />
  )
  const trigger = screen.getByRole('button', { name: /Timing details/ })
  expect(trigger).toHaveTextContent('First output')
  expect(trigger).toHaveTextContent('0.8s')
  expect(screen.queryByText('Gateway timing')).not.toBeInTheDocument()
  await user.tab()
  expect(trigger).toHaveFocus()
  await user.keyboard('{Enter}')
  const card = await screen.findByRole('dialog', { name: 'Timing details' })
  expect(trigger).toHaveAttribute('aria-expanded', 'true')
  expect(card).toHaveClass('overflow-y-auto', 'max-w-[calc(100vw-2rem)]')
  // Focusing the first copy button would scroll past the gateway timings.
  await waitFor(() => expect(card).toHaveFocus())
  const popup = within(card)
  for (const label of [
    'First WS event',
    'First visible reasoning',
    '392 ms',
    'First output',
    '820 ms',
    'First output wait',
    '670 ms',
    '96.7k',
    'Time to first WS frame',
    '135 ms',
    'Not negotiated',
    'WS turn',
    'Previous response ID supplied',
    'Request correlation ID',
    'ws-correlation',
    'resp_1',
    '12.5k',
    'Engine time',
    'API overhead',
    '110.25 ms',
  ]) {
    expect(popup.getByText(label)).toBeVisible()
  }
  expect(popup.queryByText('CPR request ID')).not.toBeInTheDocument()
  expect(popup.queryByText('First SSE event')).not.toBeInTheDocument()
  expect(popup.queryByText('Time to headers or error')).not.toBeInTheDocument()
  expect(popup.queryByText('Acquire connection')).not.toBeInTheDocument()
  await user.click(
    popup.getByRole('button', { name: 'Copy Request correlation ID' })
  )
  expect(await navigator.clipboard.readText()).toBe('ws-correlation')
  await user.keyboard('{Escape}')
  await waitFor(() => expect(trigger).toHaveAttribute('aria-expanded', 'false'))
})

test('opens public timing on a compact cell without exposing admin details or legacy FRT', async () => {
  const user = userEvent.setup()
  render(
    <TimingMetricsCell
      isStream
      compact
      indicator='dot'
      useTimeSec={1.3}
      completionTokens={18}
      frtMs={66}
      timing={{ elapsed_ms: 1300, first_event_ms: 75, first_tool_call_ms: 390 }}
    />
  )
  await user.click(screen.getByText('Duration'))
  const card = within(
    await screen.findByRole('dialog', { name: 'Timing details' })
  )
  expect(card.getByText('First SSE event')).toBeVisible()
  expect(card.getByText('First output')).toBeVisible()
  expect(card.queryByText('First text')).not.toBeInTheDocument()
  expect(card.queryByText('First response')).not.toBeInTheDocument()
  expect(card.queryByText('Upstream attempts')).not.toBeInTheDocument()
  expect(card.queryByText('Upstream performance')).not.toBeInTheDocument()
})

test('labels legacy first frame as first response in both summary and timing popover', async () => {
  const user = userEvent.setup()
  render(
    <TimingMetricsCell
      isStream
      useTimeSec={1.5}
      completionTokens={13}
      frtMs={250}
    />
  )
  await user.click(screen.getByText('First response'))
  const card = within(
    await screen.findByRole('dialog', { name: 'Timing details' })
  )
  expect(card.getByText('First response')).toBeVisible()
  expect(card.getByText('250 ms')).toBeVisible()
  expect(card.queryByText('First text')).not.toBeInTheDocument()
  expect(card.queryByText('First token')).not.toBeInTheDocument()
  expect(card.queryByText('First SSE event')).not.toBeInTheDocument()
})

test('distinguishes the WS handshake from a turn that failed before a response frame', () => {
  render(
    <RelayTimingDetails
      timing={{ transport: 'ws', elapsed_ms: 130 }}
      stages={{
        request_encoding: 'identity',
        attempt_count: 1,
        attempts: [
          {
            channel_id: 8,
            start_ms: 2,
            duration_ms: 125,
            status: 101,
            protocol: 'WS',
            upstream_connect_ms: 76,
            upstream_conn_reused: false,
            ws_compression: 'permessage-deflate',
            upload: { encoding: 'unknown', original_bytes: 52000 },
          },
        ],
      }}
    />
  )
  expect(screen.getByText('WS handshake status')).toBeVisible()
  expect(screen.getByText('101')).toBeVisible()
  expect(screen.getByText('125 ms')).toBeVisible()
  expect(screen.getByText('permessage-deflate')).toBeVisible()
  expect(screen.getByTitle('52,000')).toHaveTextContent('52.0k')
  expect(screen.queryByText('Time to first WS frame')).not.toBeInTheDocument()
  expect(screen.queryByText('First WS event')).not.toBeInTheDocument()
  expect(screen.queryByText('Outbound body (bytes)')).not.toBeInTheDocument()
})

test('shows private WebSocket payload sizes and actual byte reuse separately from compression', () => {
  render(
    <RelayTimingDetails
      timing={{ transport: 'ws', elapsed_ms: 500 }}
      stages={{
        request_encoding: 'identity',
        attempt_count: 1,
        attempts: [
          {
            channel_id: 65,
            start_ms: 5,
            duration_ms: 300,
            protocol: 'WS',
            upload: {
              protocol: 'cpr-ws',
              encoding: 'cpr-delta-zstd',
              original_bytes: 8000,
              encoded_bytes: 800,
              reused_bytes: 6000,
            },
          },
        ],
      }}
    />
  )
  expect(screen.getByText('CPR private WebSocket')).toBeVisible()
  expect(screen.getByText('cpr-delta-zstd')).toBeVisible()
  expect(screen.getByText('8 KB')).toHaveAttribute('title', '8,000 bytes')
  expect(screen.getByText('800 B')).toBeVisible()
  expect(screen.getByText('90%')).toBeVisible()
  expect(screen.getByText('75%')).toBeVisible()
  expect(screen.queryByText('Fallback reason')).toBeNull()
  expect(screen.queryByText('WS message (bytes)')).toBeNull()
})

test('unknown wire size and zero original length never produce false percentages', () => {
  render(
    <RelayTimingDetails
      timing={{ transport: 'ws', elapsed_ms: 500 }}
      stages={{
        request_encoding: 'identity',
        attempt_count: 1,
        attempts: [
          {
            channel_id: 65,
            start_ms: 5,
            duration_ms: 300,
            protocol: 'WS',
            upload: {
              protocol: 'direct-ws',
              encoding: 'unknown',
              original_bytes: 0,
              fallback_reason: 'ws_disabled',
            },
          },
        ],
      }}
    />
  )
  expect(screen.getByText('Direct WebSocket')).toBeVisible()
  expect(screen.getByText('Private WebSocket is disabled')).toBeVisible()
  expect(screen.getByText('0 B')).toBeVisible()
  expect(screen.getAllByText('N/A')).toHaveLength(3)
  expect(screen.queryByText(/%/)).toBeNull()
})
