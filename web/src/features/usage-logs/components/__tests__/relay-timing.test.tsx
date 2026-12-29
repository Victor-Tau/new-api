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
import { expect, test, vi } from 'vitest'

import zh from '@/i18n/locales/zh.json'

import { RelayTimingDetails } from '../dialogs/relay-timing-details'
import { TimingMetricsCell } from '../timing-metrics-cell'

const attempt = {
  channel_id: 11,
  start_ms: 235.09,
  duration_ms: 815,
  upstream_ttfb_ms: 562.287,
  protocol: 'HTTP/2.0',
  response_id: 'response-a',
  upload: { protocol: 'cpr-http', encoding: 'cpr-delta' },
}
const stages = {
  request_encoding: 'gzip',
  attempt_count: 1,
  attempts: [attempt],
}
const timing = {
  elapsed_ms: 22234,
  first_event_ms: 1405.732,
  upstream_created_ms: 1405.732,
  first_reasoning_ms: 21334,
  first_tool_call_ms: 21336,
}

test('adds offsets before rounding, merges only confirmed events and sorts by raw time', () => {
  const view = render(<RelayTimingDetails timing={timing} stages={stages} />)
  expect(screen.getByText('797 ms')).toBeVisible()
  expect(screen.getAllByText('1,406 ms')).toHaveLength(2)
  expect(screen.queryByText(/processing/i)).toBeNull()
  view.rerender(
    <RelayTimingDetails
      timing={{
        ...timing,
        first_event_is_created: true,
        upstream_in_progress_ms: 1416.8,
        first_text_ms: 21336.2,
      }}
      stages={stages}
    />
  )
  const events = screen.getAllByRole('row').map((row) => row.textContent)
  expect(events.slice(1)).toEqual([
    'New API received the request0 ms',
    'New API started the CPR request235 ms',
    'New API received the first byte from CPR797 ms',
    'First SSE event · response created1,406 ms',
    'Upstream processing observed1,417 ms',
    'First visible reasoning21,334 ms',
    'First tool call21,336 ms',
    'First text21,336 ms',
    'Total duration22,234 ms',
  ])
  expect(screen.queryByText('First output')).toBeNull()
})

test('uses a verified interval only for the matching final response without an observation', () => {
  const interval = {
    attempt_number: 1,
    response_id: 'response-a',
    created_to_in_progress_ms: 11,
  }
  const historical = { ...stages, verified_cpr_interval: interval }
  const view = render(
    <RelayTimingDetails timing={timing} stages={historical} />
  )
  expect(screen.getByText('≈ 1,417 ms')).toBeVisible()
  expect(screen.getByText('+11 ms (interval)')).toBeVisible()
  expect(screen.getByText(/forwarding delays/i)).toBeVisible()
  view.rerender(
    <RelayTimingDetails
      timing={{ ...timing, upstream_in_progress_ms: 1721 }}
      stages={historical}
    />
  )
  expect(screen.getByText('1,721 ms')).toBeVisible()
  expect(screen.queryByText(/≈/)).toBeNull()
  for (const mismatch of [
    { attempt_number: 2 },
    { response_id: 'another' },
    { created_to_in_progress_ms: -1 },
  ]) {
    view.rerender(
      <RelayTimingDetails
        timing={timing}
        stages={{
          ...historical,
          verified_cpr_interval: { ...interval, ...mismatch },
        }}
      />
    )
    expect(screen.queryByText(/≈/)).toBeNull()
  }
  view.rerender(
    <RelayTimingDetails
      timing={{ ...timing, upstream_created_ms: undefined }}
      stages={historical}
    />
  )
  expect(screen.queryByText(/≈/)).toBeNull()
})

test('distinguishes measured zeros from missing data and follows locale changes', async () => {
  i18next.addResourceBundle('zhCN', 'translation', zh.translation, true, true)
  render(
    <RelayTimingDetails
      timing={{
        elapsed_ms: 1400,
        first_tool_call_ms: 0,
        first_event_ms: 0.05,
        first_text_ms: Number.NaN,
        first_reasoning_ms: -1,
      }}
    />
  )
  expect(screen.getAllByText('0 ms')).toHaveLength(2)
  expect(screen.getByText('<1 ms')).toBeVisible()
  expect(screen.queryByText('First text')).toBeNull()
  expect(screen.queryByText('First visible reasoning')).toBeNull()
  try {
    await act(async () => {
      await i18next.changeLanguage('zhCN')
    })
    expect(screen.getByText('首次工具调用')).toBeVisible()
    expect(screen.getByText('1,400 毫秒')).toBeVisible()
    await act(async () => {
      await i18next.changeLanguage('invalid_locale')
    })
    expect(screen.getByText('First tool call')).toBeVisible()
  } finally {
    await act(async () => {
      await i18next.changeLanguage('en')
    })
    i18next.removeResourceBundle('zhCN', 'translation')
  }
})

test('the first SSE event replaces first output without changing the admin timeline', async () => {
  const user = userEvent.setup()
  render(
    <TimingMetricsCell
      isAdmin
      isStream
      useTimeSec={22.234}
      completionTokens={130}
      timing={{ ...timing, first_text_ms: 21000 }}
      frtMs={50}
    />
  )
  const trigger = screen.getByRole('button', { name: /Timing details/ })
  expect(trigger).toHaveTextContent('First SSE')
  expect(trigger).toHaveTextContent('1.41s')
  expect(trigger).not.toHaveTextContent('First output')
  await user.click(trigger)
  const popup = within(await screen.findByRole('dialog'))
  expect(popup.getByText('First text')).toBeVisible()
  expect(popup.getByText('First tool call')).toBeVisible()
})

test('the self view shows only first SSE, first text and total duration even with an unfiltered log', () => {
  render(
    <TimingMetricsCell
      isAdmin={false}
      isStream
      useTimeSec={22.234}
      completionTokens={130}
      timing={{ ...timing, first_event_ms: 0, first_text_ms: 21980 }}
      stages={stages}
      frtMs={50}
    />
  )
  expect(
    screen.getAllByText(/^(First|Total)/).map((node) => node.textContent)
  ).toEqual(['First SSE', 'First token', 'Total duration'])
  expect(screen.getByText('0s')).toBeVisible()
  expect(screen.getByText('21.98s')).toBeVisible()
  expect(screen.getByText('22.23s')).toBeVisible()
  expect(screen.queryByRole('button')).toBeNull()
})

test.each([
  {
    kind: 'WS',
    timing: { ...timing, transport: 'ws' as const, first_text_ms: 0 },
  },
  { kind: 'missing SSE', timing: { elapsed_ms: 22234, first_text_ms: 0 } },
])(
  'the self view keeps measured first text without a first SSE for $kind',
  (record) => {
    render(
      <TimingMetricsCell
        isAdmin={false}
        isStream
        useTimeSec={22.234}
        completionTokens={12}
        timing={record.timing}
      />
    )
    expect(screen.getByText('First token')).toBeVisible()
    expect(screen.getByText('0s')).toBeVisible()
    expect(screen.queryByText('First SSE')).toBeNull()
    expect(screen.queryByText('First WS')).toBeNull()
  }
)

test.each([
  { kind: 'legacy', isStream: true, timing: undefined },
  {
    kind: 'non-streaming',
    isStream: false,
    timing: { ...timing, first_text_ms: 110 },
  },
  {
    kind: 'WS',
    isStream: true,
    timing: { ...timing, transport: 'ws' as const },
  },
  {
    kind: 'tool-only without SSE',
    isStream: true,
    timing: { elapsed_ms: 1000, first_tool_call_ms: 150 },
  },
  {
    kind: 'invalid timings',
    isStream: true,
    timing: { ...timing, first_event_ms: -1, first_text_ms: Number.NaN },
  },
])('the self view shows only total duration for a $kind log', (record) => {
  render(
    <TimingMetricsCell
      isAdmin={false}
      isStream={record.isStream}
      useTimeSec={1}
      completionTokens={12}
      timing={record.timing}
      frtMs={50}
    />
  )
  expect(screen.getByText('Total duration')).toBeVisible()
  expect(screen.getByText('1s')).toBeVisible()
  expect(screen.queryByText(/First/)).toBeNull()
  expect(screen.queryByRole('button')).toBeNull()
})

test('opens by keyboard, shows WS frame and event separately, and resets diagnostics after closing', async () => {
  const user = userEvent.setup()
  const clicked = vi.fn()
  render(
    <div onClick={clicked}>
      <TimingMetricsCell
        isAdmin
        isStream
        useTimeSec={4.35}
        completionTokens={130}
        timing={{
          transport: 'ws',
          elapsed_ms: 4350,
          first_event_ms: 150,
          first_text_ms: 3280,
          first_tool_call_ms: 820,
          first_output_wait_ms: 670,
          output_events: 96736,
        }}
        stages={{
          ...stages,
          upstream_engine_ms: 3600,
          upstream_api_overhead_ms: 110.25,
          attempts: [
            {
              ...attempt,
              start_ms: 4,
              protocol: 'WS',
              ws_first_frame_ms: 135,
              ws_turn: 5,
              upstream_request_id: 'ws-correlation',
            },
          ],
        }}
      />
    </div>
  )
  const trigger = screen.getByRole('button', { name: /Timing details/ })
  expect(trigger).toHaveTextContent('First WS')
  expect(trigger).toHaveTextContent('0.15s')
  expect(trigger).not.toHaveTextContent('First SSE')
  await user.tab()
  await user.keyboard('{Enter}')
  const panel = await screen.findByRole('dialog', { name: 'Request timeline' })
  expect(panel).toHaveClass('overflow-y-auto', 'max-w-[calc(100vw-2rem)]')
  await waitFor(() => expect(panel).toHaveFocus())
  const popup = within(panel)
  for (const label of [
    'First WS event',
    '139 ms',
    '150 ms',
    '820 ms',
    '3,280 ms',
  ]) {
    expect(popup.getByText(label)).toBeVisible()
  }
  expect(popup.queryByText('Gateway timing')).toBeNull()
  const toggle = popup.getByRole('button', { name: 'View detailed timing' })
  expect(toggle).toHaveAttribute('aria-expanded', 'false')
  toggle.focus()
  await user.keyboard('{Enter}')
  expect(toggle).toHaveAttribute('aria-expanded', 'true')
  for (const label of [
    'Gateway timing',
    'Time to first WS frame',
    '135 ms',
    'First output wait',
    '670 ms',
    '96.7k',
    'WS turn',
    'Engine time',
    'API overhead',
    '110.25 ms',
  ]) {
    expect(popup.getByText(label)).toBeVisible()
  }
  for (const label of [
    'First SSE event',
    'Time to headers or error',
    'ws-correlation',
    'response-a',
    'cpr-delta',
  ]) {
    expect(popup.queryByText(label)).toBeNull()
  }
  await user.keyboard('{Escape}')
  await waitFor(() => expect(trigger).toHaveFocus())
  await user.click(trigger)
  expect(
    await screen.findByRole('button', { name: 'View detailed timing' })
  ).toHaveAttribute('aria-expanded', 'false')
  expect(clicked).not.toHaveBeenCalled()
})

test('uses legacy units without inferring ingress, output or lifecycle events', async () => {
  const user = userEvent.setup()
  render(
    <TimingMetricsCell
      isAdmin
      isStream
      useTimeSec={1.5}
      completionTokens={13}
      frtMs={250}
    />
  )
  await user.click(screen.getByText('First response (legacy)'))
  const popup = within(await screen.findByRole('dialog'))
  expect(popup.getByText('First response (legacy)')).toBeVisible()
  expect(popup.getByText('250 ms')).toBeVisible()
  expect(popup.getByText('1,500 ms')).toBeVisible()
  expect(popup.queryByText('0 ms')).toBeNull()
  expect(popup.queryByText('First SSE event')).toBeNull()
})

test('labels retries, truncated history and an interrupted turn without inventing success', () => {
  render(
    <RelayTimingDetails
      timing={{ transport: 'ws', elapsed_ms: 500 }}
      stages={{
        ...stages,
        attempt_count: 10,
        attempts: [
          { ...attempt, status: 503 },
          {
            ...attempt,
            protocol: 'WS',
            status: 101,
            upstream_ttfb_ms: undefined,
          },
        ],
      }}
      streamStatus={{ status: 'error', end_reason: 'client_abort' }}
    />
  )
  expect(screen.getByText('Earlier attempts omitted')).toBeVisible()
  expect(screen.getByText(/Attempt 9 failed/)).toHaveTextContent('503')
  expect(screen.getByText(/client_abort/)).toBeVisible()
  expect(screen.queryByText('First WS event')).toBeNull()
  expect(screen.queryByText(/completed/i)).toBeNull()
})
