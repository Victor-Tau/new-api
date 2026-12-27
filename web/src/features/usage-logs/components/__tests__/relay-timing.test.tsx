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
import { act, render, screen } from '@testing-library/react'
import i18next from 'i18next'
import { expect, test } from 'vitest'

import zh from '@/i18n/locales/zh.json'

import { pageTimingStats } from '../../lib/format'
import { RelayTimingDetails } from '../dialogs/relay-timing-details'

test('page percentiles use measured consume rows and separate the text sample', () => {
  const row = (elapsed: number, first?: number, status = 'ok') => ({
    type: 2,
    is_stream: true,
    other: JSON.stringify({
      timing: { elapsed_ms: elapsed, first_text_ms: first },
      stream_status: { status },
    }),
  })
  const stats = pageTimingStats([
    row(100, 0),
    row(50),
    row(500, 80),
    row(200),
    row(1000, 35, 'error'),
    { ...row(2000, 47), type: 5 },
    { type: 2, other: '{"frt":600}' },
  ])
  expect(stats.text).toEqual({ count: 2, p50: 40, p95: 80 })
  expect(stats.elapsed).toEqual({ count: 4, p50: 150, p95: 500 })
  expect(pageTimingStats([])).toEqual({ text: null, elapsed: null })
})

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
  expect(screen.getByText('32,768')).toBeVisible()
  expect(screen.getByText('2 ms')).toBeVisible()
  expect(screen.getByText('zstd')).toBeVisible()
  expect(screen.getByText('No')).toBeVisible()
  try {
    await act(async () => {
      await i18next.changeLanguage('zhCN')
    })
    expect(screen.getByText('首次工具调用')).toBeVisible()
    expect(screen.getByText('CPR 请求 ID')).toBeVisible()
    expect(screen.getByText('请求压缩耗时')).toBeVisible()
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
