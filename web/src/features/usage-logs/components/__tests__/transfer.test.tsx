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
import { render, screen, within, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, test } from 'vitest'

import { TransferMetricsCell, TransferRows } from '../dialogs/transfer-details'

const upload = {
  protocol: 'cpr-http',
  encoding: 'cpr-delta',
  original_bytes: 2189980,
  encoded_bytes: 27440,
  reused_bytes: 2162688,
  encode_ms: 0.026,
}
const attempt = {
  channel_id: 11,
  start_ms: 100,
  duration_ms: 900,
  status: 200,
  protocol: 'HTTP/2.0',
  gateway_request_id: 'gateway-id',
  upload,
}
const stages = {
  request_encoding: 'identity',
  attempt_count: 1,
  attempts: [attempt],
}

test('summarizes binary units and opens exact bytes and machine values by keyboard', async () => {
  const user = userEvent.setup()
  render(<TransferMetricsCell stages={stages} />)
  const trigger = screen.getByRole('button', { name: /Transfer details/ })
  expect(trigger).toHaveTextContent('2.09 MiB → 26.80 KiB')
  expect(trigger).toHaveTextContent('Saved 98.75%')
  await user.tab()
  await user.keyboard('{Enter}')
  const panel = await screen.findByRole('dialog', { name: 'Transfer details' })
  expect(panel).toHaveClass('overflow-y-auto', 'max-w-[calc(100vw-2rem)]')
  const details = within(panel)
  for (const label of [
    '2,189,980 B',
    '27,440 B',
    '2,162,688 B',
    '0.026 ms',
    'HTTP/2.0',
    'cpr-delta',
    'cpr-http',
  ]) {
    expect(details.getByText(label)).toBeVisible()
  }
  // The reuse share and savings both round to 98.75% for this sample.
  expect(details.getAllByText('98.75%')).toHaveLength(2)
  expect(details.queryByText('gateway-id')).toBeNull()
  await user.keyboard('{Escape}')
  await waitFor(() => expect(trigger).toHaveFocus())
})

test.each([
  [100, 100, '0%'],
  [100, 110, '-10% · Expanded'],
  [0, 110, '—'],
  [-1, 50, '—'],
  [Number.NaN, 50, '—'],
  [10, undefined, '—'],
  [undefined, 10, '—'],
] as const)(
  'original %s and payload %s show savings %s',
  (original, encoded, expected) => {
    render(
      <TransferRows
        upload={{
          ...upload,
          original_bytes: original,
          encoded_bytes: encoded,
          reused_bytes: undefined,
        }}
      />
    )
    expect(
      screen.getByText('Compression ratio').nextElementSibling
    ).toHaveTextContent(expected)
  }
)

test('keeps the miss and refill separate and uses only the last attempt for the summary', async () => {
  const user = userEvent.setup()
  render(
    <TransferMetricsCell
      stages={{
        ...stages,
        attempt_count: 10,
        attempts: [
          {
            ...attempt,
            status: 409,
            upload: { ...upload, fallback_reason: 'cache_miss' },
          },
          {
            ...attempt,
            upload: {
              ...upload,
              encoding: 'cpr-full-zstd-refill',
              encoded_bytes: 80000,
              fallback_reason: 'cache_miss',
            },
          },
        ],
      }}
    />
  )
  const trigger = screen.getByRole('button', { name: /Transfer details/ })
  expect(trigger).toHaveTextContent('cpr-full-zstd-refill')
  expect(trigger).not.toHaveTextContent('cpr-delta')
  expect(trigger).toHaveTextContent('Attempt 10 of 10')
  await user.click(trigger)
  const panel = within(await screen.findByRole('dialog'))
  for (const label of [
    'Earlier attempts omitted',
    'Transfer details · attempt 9',
    'Transfer details · attempt 10',
    '27,440 B',
    '80,000 B',
  ]) {
    expect(panel.getByText(label)).toBeVisible()
  }
})

test('does not replace a failed attempt without payload data with an older success', () => {
  render(
    <TransferMetricsCell
      stages={{
        ...stages,
        attempt_count: 2,
        attempts: [
          attempt,
          {
            channel_id: 11,
            start_ms: 1100,
            duration_ms: 100,
            status: 503,
            protocol: 'WS',
          },
        ],
      }}
    />
  )
  const trigger = screen.getByRole('button', { name: /Transfer details/ })
  expect(trigger).toHaveTextContent('503')
  expect(trigger).not.toHaveTextContent('cpr-delta')
  expect(trigger).not.toHaveTextContent('%')
})

test.each([
  ['encoder_busy', undefined, 'Legacy resource busy (type unknown)'],
  ['encoder_busy', 'encoder', 'Request encoder busy'],
  ['upload_buffer_busy', 'upload_buffer', 'Upload buffer busy'],
  ['remote_upload_busy', 'remote_upload', 'CPR upload capacity reached'],
])(
  'shows a successful direct upload after %s (%s)',
  (reason, resource, label) => {
    render(
      <TransferMetricsCell
        stages={{
          ...stages,
          attempts: [
            {
              ...attempt,
              upload: {
                ...upload,
                protocol: 'direct-http',
                encoding: 'identity',
                encoded_bytes: upload.original_bytes,
                fallback_reason: reason,
                resource,
              },
            },
          ],
        }}
      />
    )
    const trigger = screen.getByRole('button', { name: /Transfer details/ })
    expect(trigger).toHaveTextContent(`Sent directly · ${label}`)
    expect(trigger).not.toHaveTextContent('Failed')
  }
)

test('ordinary WS compression does not prove a payload size or CPR transport', () => {
  render(
    <TransferMetricsCell
      stages={{
        ...stages,
        attempts: [
          {
            ...attempt,
            protocol: 'WS',
            status: 101,
            ws_compression: 'permessage-deflate',
            upload: { encoding: 'unknown', original_bytes: 8000 },
          },
        ],
      }}
    />
  )
  const trigger = screen.getByRole('button', { name: /Transfer details/ })
  expect(trigger).toHaveTextContent('WS')
  expect(trigger).not.toHaveTextContent('CPR')
  expect(trigger).not.toHaveTextContent('%')
})
