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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { flexRender } from '@tanstack/react-table'
import { act, fireEvent, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterAll, afterEach, beforeEach, expect, test, vi } from 'vitest'

import { useDataTable } from '@/components/data-table'
import en from '@/i18n/locales/en.json'
import zh from '@/i18n/locales/zh.json'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import type { UsageLog } from '../../data/schema'
import type { LogOtherData } from '../../types'
import { useCommonLogsColumns } from '../columns/common-logs-columns'
import { UsageLogsProvider } from '../usage-logs-provider'

vi.mock('@lobehub/icons', () => ({}))
vi.hoisted(() => {
  vi.stubGlobal('localStorage', {
    getItem: () => null,
    setItem: () => undefined,
    removeItem: () => undefined,
  })
})
afterAll(() => vi.unstubAllGlobals())

function makeLog(other: LogOtherData, type = 2): UsageLog {
  return {
    id: 1,
    user_id: 1,
    created_at: 1,
    type,
    content: '',
    username: 'user',
    token_name: 'token',
    model_name: 'wan2.5-i2v-preview',
    quota: 5000,
    prompt_tokens: 0,
    completion_tokens: 0,
    use_time: 0,
    is_stream: false,
    channel: 1,
    channel_name: '',
    token_id: 1,
    group: 'default',
    ip: '',
    other: JSON.stringify(other),
    request_id: 'req-1',
    upstream_request_id: '',
  }
}

function DetailPreview(props: {
  other: LogOtherData
  isAdmin: boolean
  type?: number
  fields?: Partial<UsageLog>
}) {
  const { table } = useDataTable<UsageLog>({
    data: [{ ...makeLog(props.other, props.type), ...props.fields }],
    columns: useCommonLogsColumns(props.isAdmin, false),
    autoResetPageIndex: false,
    manualFiltering: true,
    manualSorting: true,
    withPaginationRowModel: false,
    columnVisibilityStorageKey: false,
    columnSizingStorageKey: false,
  })
  const cell = table
    .getRowModel()
    .rows[0].getAllCells()
    .find((item) => item.column.id === 'content')
  if (!cell) throw new Error('The log must have a content column')
  return flexRender(cell.column.columnDef.cell, cell.getContext())
}
const plugin = {
  key: 'incho',
  name: 'Incho',
  version: '1.0.1',
  author: { name: 'Plugin maintainer' },
}
const previousConfig = useSystemConfigStore.getState().config
let client: QueryClient
const i18n = createInstance()
beforeEach(async () => {
  await i18n.init({
    lng: 'en',
    resources: { en },
    interpolation: { escapeValue: false },
  })
  useSystemConfigStore
    .getState()
    .setConfig({ currency: { ...DEFAULT_CURRENCY_CONFIG } })
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  client.setQueryData(['status'], {}, { updatedAt: Date.now() + 60_000 })
  client.setQueryData(
    ['pricing', 0],
    { data: [], vendors: [] },
    { updatedAt: Date.now() + 60_000 }
  )
})
afterEach(() => {
  vi.restoreAllMocks()
  client.clear()
  useSystemConfigStore.getState().setConfig(previousConfig)
})
function renderPreview(
  other: LogOtherData,
  isAdmin = true,
  type?: number,
  fields?: Partial<UsageLog>
) {
  render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <UsageLogsProvider>
          <DetailPreview
            other={other}
            isAdmin={isAdmin}
            type={type}
            fields={fields}
          />
        </UsageLogsProvider>
      </QueryClientProvider>
    </I18nextProvider>
  )
  return screen.getByRole('button', { name: /./ })
}

test.each([false, true])(
  'shows and copies the full inbound session ID below the request ID (admin=%s)',
  async (isAdmin) => {
    const user = userEvent.setup()
    const writeText = vi
      .spyOn(navigator.clipboard, 'writeText')
      .mockResolvedValue()
    const sessionId = 'a'.repeat(256)
    const trigger = renderPreview({ model_price: 0.25 }, isAdmin, 2, {
      request_id: 'newapi_local',
      inbound_session_id: sessionId,
      upstream_request_id: 'remote',
    })
    await user.click(trigger)
    const dialog = within(await screen.findByRole('dialog'))
    const identifiers = dialog.getAllByText(/^(newapi_local|a{256}|remote)$/)
    expect(identifiers.map((node) => node.textContent)).toEqual([
      'newapi_local',
      sessionId,
      'remote',
    ])
    expect(dialog.getByText(sessionId)).toBeVisible()
    await user.click(
      dialog.getByRole('button', { name: 'Copy Inbound session ID' })
    )
    expect(writeText).toHaveBeenCalledWith(sessionId)
  }
)

test.each([
  ['en', 'A risk rule blocked this session. Retries stopped.', 'Risk rule'],
  ['zh', '命中风险封禁规则，停止重试', '风险规则'],
])(
  'a risk block explains why retries stopped in %s',
  async (language, reason, source) => {
    i18n.addResourceBundle('zh', 'translation', zh.translation)
    await i18n.changeLanguage(language)
    const trigger = renderPreview({
      model_price: 0.25,
      admin_info: {
        request_policy: [
          {
            attempt: 1,
            elapsed_ms: 12,
            decision: {
              action: 'stop',
              reason: 'risk_session_blocked',
              source: 'risk_rule',
            },
          },
        ],
      },
    })
    fireEvent.click(trigger)
    const dialog = within(await screen.findByRole('dialog'))
    expect(dialog.getByText(reason)).toBeVisible()
    expect(dialog.getByText(`${i18n.t('Source')}: ${source}`)).toBeVisible()
  }
)

test('keeps log details open when the parent refreshes with unchanged data', async () => {
  const other = { model_price: 0.25 }
  const wrapper = ({ children }: { children: React.ReactNode }) => (
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    </I18nextProvider>
  )
  const { rerender } = render(<DetailPreview other={other} isAdmin />, {
    wrapper,
  })
  fireEvent.click(screen.getByRole('button', { name: 'Per-call · $0.25' }))
  expect(await screen.findByRole('dialog')).toBeVisible()
  expect(screen.queryByText('Inbound session ID')).not.toBeInTheDocument()
  rerender(<DetailPreview other={other} isAdmin />)
  expect(screen.getByRole('dialog')).toBeVisible()
})

test.each([
  {
    name: 'fixed expression zero price',
    other: {
      billing_mode: 'tiered_expr',
      billing_unit: 'request' as const,
      fixed_price: 0,
      matched_tier: 'free',
      expr_b64: btoa('tier("free", fixed(0))'),
    },
    expected: 'free · Per-call $0/request',
  },
  {
    name: 'fixed expression trace outside the display grammar',
    other: {
      billing_mode: 'tiered_expr',
      billing_unit: 'request' as const,
      fixed_price: 0.01,
      matched_tier: 'priority',
      expr_b64: btoa(
        'param("fast") == true ? tier("priority", fixed(0.01)) : tier("tokens", p * 2)'
      ),
    },
    expected: 'priority · Per-call $0.01/request',
  },
  {
    name: 'parsed token expression',
    other: {
      billing_mode: 'tiered_expr',
      matched_tier: 'standard',
      expr_b64: btoa('tier("standard", p * 2 + c * 10)'),
    },
    expected: 'standard · $2 / $10/M',
  },
  {
    name: 'per-call',
    other: { model_price: 0.25 },
    expected: 'Per-call · $0.25',
  },
  {
    name: 'standard',
    other: { model_ratio: 1, completion_ratio: 2 },
    expected: 'Standard · $2 / $4/M',
  },
  {
    name: 'zero price fallback',
    other: { model_price: 0, group_ratio: 1 },
    expected: 'Group Ratio 1x',
  },
  { name: 'missing price fallback', other: {}, expected: '—' },
])('$name stays visible without a plugin counter', ({ other, expected }) => {
  const preview = renderPreview({
    ...other,
    admin_info: { task_plugin: plugin },
  })
  expect(preview.textContent).toBe(expected)
})

test.each([
  {
    tier: 'standard',
    billingUnit: 'token' as const,
    fixedPrice: undefined,
    expected: 'Dynamic Pricing · standard',
  },
  {
    tier: 'long_context',
    billingUnit: 'token' as const,
    fixedPrice: undefined,
    expected: 'Dynamic Pricing · long_context',
  },
  {
    tier: 'free_small_output',
    billingUnit: 'request' as const,
    fixedPrice: 0,
    expected: 'free_small_output · Per-call $0/request',
  },
])(
  'nested expression preserves the recorded $tier settlement in the list',
  ({ tier, billingUnit, fixedPrice, expected }) => {
    const expression = `len <= 272000
      ? (c > 5
        ? tier("standard", p * 2 + c * 10 + cr * 0.1 + cc * 2.5)
        : tier("free_small_output", fixed(0)))
      : (c > 5
        ? tier("long_context", p * 5 + c * 22.5 + cr * 0.5)
        : tier("free_small_output", fixed(0)))`
    const preview = renderPreview({
      billing_mode: 'tiered_expr',
      billing_unit: billingUnit,
      fixed_price: fixedPrice,
      matched_tier: tier,
      expr_b64: btoa(expression),
    })
    expect(preview.textContent).toBe(expected)
  }
)

test.each([
  { name: 'missing expression', expr: undefined },
  { name: 'invalid encoded expression', expr: '%' },
  {
    name: 'tier absent from the parsed expression',
    expr: btoa('tier("different", p * 99 + c * 99)'),
  },
])(
  'token pricing with $name preserves the saved tier without guessing prices',
  ({ expr }) => {
    const preview = renderPreview({
      billing_mode: 'tiered_expr',
      matched_tier: 'recorded',
      expr_b64: expr,
    })
    expect(preview.textContent).toBe('Dynamic Pricing · recorded')
  }
)

test.each([false, true])(
  'dynamic pricing without a saved tier uses a localized neutral fallback for task=%s',
  async (isTask) => {
    i18n.addResourceBundle('zh', 'translation', zh.translation)
    const preview = renderPreview({
      is_task: isTask,
      billing_mode: 'tiered_expr',
      expr_b64: btoa(
        isTask
          ? 'tier("base", u("clips") * 0.25)'
          : 'tier("base", p * 2 + c * 10)'
      ),
    })
    expect(preview.textContent).toBe(
      'Dynamic Pricing · Special billing expression'
    )
    await act(() => i18n.changeLanguage('zh'))
    expect(
      screen.getByRole('button', { name: '动态计费 · 特殊计费表达式' })
    ).toBeVisible()
  }
)

test('top-up content_parts render in the viewer language', async () => {
  i18n.addResourceBundle('zh', 'translation', {
    'Online top-up succeeded, amount added: {{quota}}, payment amount: {{amount}}':
      '在线充值成功，充值额度：{{quota}}，支付金额：{{amount}}',
  })
  await i18n.changeLanguage('zh')
  const preview = renderPreview(
    {
      content_parts: [
        {
          key: 'Online top-up succeeded, amount added: {{quota}}, payment amount: {{amount}}',
          params: { quota: '$10.000000', amount: '10.00' },
        },
      ],
    },
    false,
    1
  )
  expect(preview.textContent).toBe(
    '在线充值成功，充值额度：$10.000000，支付金额：10.00'
  )
})

test('quota saturation remains first and only billing adds to the counter', () => {
  const preview = renderPreview({
    model_price: 0.25,
    admin_info: {
      task_plugin: plugin,
      quota_saturation: {
        op: 'round',
        kind: 'overflow',
        original: 3e9,
        clamped: 2147483647,
      },
    },
  })
  expect(preview.textContent).toBe('Quota clamped+1')
})

test.each([true, false])(
  'plugin information in the opened dialog respects admin=%s',
  async (isAdmin) => {
    const preview = renderPreview(
      { model_price: 0.25, admin_info: { task_plugin: plugin } },
      isAdmin
    )
    expect(preview.textContent).toBe('Per-call · $0.25')
    fireEvent.click(preview)
    const dialog = within(await screen.findByRole('dialog'))
    if (isAdmin) {
      expect(dialog.getByText('Incho')).toBeVisible()
      expect(dialog.getByText('1.0.1')).toBeVisible()
      expect(dialog.getByText('Plugin maintainer')).toBeVisible()
    } else {
      expect(dialog.queryByText('Incho')).not.toBeInTheDocument()
      expect(dialog.queryByText('Plugin maintainer')).not.toBeInTheDocument()
    }
  }
)

test.each([
  {
    expression: 'tier("music", u("clips") * 0.25)',
    tier: 'music',
    expected: 'music · clips $0.25/unit',
  },
  {
    expression:
      'u("mode") == "pro" ? tier("pro", u("seconds") * 0.8) : tier("std", u("seconds") * 0.4)',
    tier: 'pro',
    expected: 'pro · seconds $0.8/second',
  },
  {
    expression: 'tier("tokens", u("tokens") * 9.8 / 1000000)',
    tier: 'tokens',
    expected: 'tokens · tokens $9.8/1M token',
  },
  {
    expression: 'tier("free", u("clips") * 0)',
    tier: 'free',
    expected: 'free · clips $0/unit',
  },
  {
    expression: 'tier("mixed", 0.1 + u("clips") * 0.25 + u("units") * 0.14)',
    tier: 'mixed',
    expected:
      'mixed · clips $0.25/unit · units $0.14/credit · Additional charge $0.1/request',
  },
])(
  'task expression $tier shows its recorded unit price',
  ({ expression, tier, expected }) => {
    client.setQueryData(['pricing', 0], {
      data: [
        {
          model_name: 'wan2.5-i2v-preview',
          billing_expr: 'tier("current", u("clips") * 99)',
          billing_usage_schema: {
            clips: { type: 'number', unit: 'count' },
            seconds: { type: 'number', unit: 'second' },
            tokens: { type: 'number', unit: 'token' },
            units: { type: 'number', unit: 'credit' },
            mode: { enum: ['pro', 'std'] },
          },
        },
      ],
      vendors: [],
    })
    const preview = renderPreview({
      is_task: true,
      billing_mode: 'tiered_expr',
      expr_b64: Buffer.from(expression).toString('base64'),
      matched_tier: tier,
      model_price: 0,
      admin_info: { task_plugin: plugin },
    })
    expect(preview.textContent).toBe(expected)
  }
)

test('task log prices use localized unit labels from pricing metadata', async () => {
  client.setQueryData(['pricing', 0], {
    data: [
      {
        model_name: 'wan2.5-i2v-preview',
        billing_usage_schema: {
          images: {
            type: 'number',
            unit: 'count',
            unitLabel: { en: 'image', zh: '张' },
          },
        },
      },
    ],
    vendors: [],
  })
  const preview = renderPreview({
    is_task: true,
    billing_mode: 'tiered_expr',
    expr_b64: btoa('tier("images", u("images") * 0.25)'),
    matched_tier: 'images',
  })
  expect(preview).toHaveTextContent('images · images $0.25/image')
  await act(() => i18n.changeLanguage('zh-CN'))
  expect(
    screen.getByRole('button', { name: /images · images/ })
  ).toHaveTextContent('images · images $0.25/张')
})

test('task log prices select the executing provider’s schema', () => {
  client.setQueryData(['pricing', 0], {
    data: [
      {
        model_name: 'wan2.5-i2v-preview',
        billing_usage_schema: { seconds: { type: 'number', unit: 'second' } },
        billing_plugin_variants: [
          {
            plugin_key: 'beta',
            plugin_name: 'Beta',
            billing_expr: 'tier("images", u("images") * 0.25)',
            billing_usage_schema: {
              images: {
                type: 'number',
                unit: 'count',
                unitLabel: { en: 'image' },
              },
            },
          },
        ],
      },
    ],
    vendors: [],
  })
  const preview = renderPreview({
    is_task: true,
    billing_mode: 'tiered_expr',
    expr_b64: btoa('tier("images", u("images") * 0.25)'),
    matched_tier: 'images',
    admin_info: {
      task_plugin: { key: 'beta', name: 'Beta', version: '1.0.0' },
    },
  })
  expect(preview).toHaveTextContent('images · images $0.25/image')
})

test.each(['missing schema', 'unsupported expression', 'unknown tier'])(
  'task pricing with %s preserves the saved tier without guessing prices',
  (scenario) => {
    if (scenario !== 'missing schema') {
      client.setQueryData(['pricing', 0], {
        data: [
          {
            model_name: 'wan2.5-i2v-preview',
            billing_usage_schema: { clips: { type: 'number', unit: 'count' } },
          },
        ],
        vendors: [],
      })
    }
    const expression =
      scenario === 'unsupported expression'
        ? 'tier("music", max(u("clips"), 1) * 0.25)'
        : 'tier("music", u("clips") * 0.25)'
    const preview = renderPreview({
      is_task: true,
      billing_mode: 'tiered_expr',
      expr_b64: Buffer.from(expression).toString('base64'),
      matched_tier: scenario === 'unknown tier' ? 'old' : 'music',
    })
    expect(preview.textContent).toBe(
      `Dynamic Pricing · ${scenario === 'unknown tier' ? 'old' : 'music'}`
    )
  }
)

test('shows the failure code in the list and separates a failed response from a done stream', async () => {
  const preview = renderPreview({}, true, 5, {
    error_detail: {
      status_code: 502,
      error_code: 'cyber_policy',
      error_type: 'new_api_error',
      message: 'Upstream stream did not complete',
      stream_status: {
        status: 'error',
        response_status: 'failed',
        end_reason: 'done',
        upstream_error_type: 'invalid_request',
      },
    },
  })
  expect(preview).toHaveTextContent('502 · cyber_policy')
  fireEvent.click(preview)
  const dialog = within(await screen.findByRole('dialog'))
  for (const value of [
    '502',
    'cyber_policy',
    'new_api_error',
    'invalid_request',
    'failed',
    'done',
    'Upstream stream did not complete',
  ]) {
    expect(dialog.getByText(value)).toBeVisible()
  }
})

test('reads older error records from other and preserves the full message', async () => {
  const message = 'bad input '.repeat(80).trim()
  const preview = renderPreview(
    { status_code: 400, error_code: 'bad_request', error_type: 'validation' },
    false,
    5,
    { content: message }
  )
  expect(preview).toHaveTextContent('400 · bad_request')
  fireEvent.click(preview)
  const dialog = within(await screen.findByRole('dialog'))
  expect(dialog.getByText('validation')).toBeVisible()
  expect(dialog.getByText(message)).toBeVisible()
  expect(dialog.queryByText('Stream Status')).toBeNull()
})

test('keeps the original error visible when structured fields are absent', () => {
  expect(
    renderPreview({}, true, 5, { content: 'legacy failure' })
  ).toHaveTextContent('legacy failure')
})

test('shows the incomplete reason and removes only the repeated status prefix on older servers', async () => {
  const preview = renderPreview(
    {
      status_code: 502,
      stream_status: {
        status: 'error',
        response_status: 'incomplete',
        incomplete_reason: 'upstream_unavailable',
        end_reason: 'eof',
        end_error: 'connection closed',
      },
    },
    true,
    5,
    { content: 'status_code=502, Upstream stream did not complete' }
  )
  expect(preview).toHaveTextContent('502 · upstream_unavailable')
  expect(preview).not.toHaveTextContent('status_code=502')
  fireEvent.click(preview)
  const dialog = within(await screen.findByRole('dialog'))
  expect(dialog.getByText('upstream_unavailable')).toBeVisible()
  expect(dialog.getByText('connection closed')).toBeVisible()
  expect(dialog.getByText('Upstream stream did not complete')).toBeVisible()
})

test('groups WS identifiers, deduplicates the top-level match and restores focus after copying', async () => {
  const user = userEvent.setup()
  const remote = `upstream-${'a'.repeat(200)}`
  const trigger = renderPreview(
    {
      model_price: 0.25,
      admin_info: {
        timing: {
          request_encoding: 'identity',
          attempt_count: 10,
          attempts: [
            {
              channel_id: 11,
              status: 503,
              start_ms: 0,
              duration_ms: 100,
              gateway_request_id: 'gateway-example',
            },
            {
              channel_id: 11,
              status: 101,
              protocol: 'WS',
              start_ms: 101,
              duration_ms: 200,
              upstream_request_id: remote,
              response_id: 'response-example',
            },
          ],
        },
      },
    },
    true,
    2,
    { request_id: 'local-ws-2', upstream_request_id: remote }
  )
  trigger.focus()
  await user.keyboard('{Enter}')
  const dialog = within(await screen.findByRole('dialog'))
  expect(dialog.getByText('Request identifiers')).toBeVisible()
  expect(dialog.getByText('Earlier attempts omitted')).toBeVisible()
  for (const label of [
    'Upstream attempt 9',
    'Upstream attempt 10',
    'gateway-example',
    'response-example',
    'local-ws-2',
    remote,
  ]) {
    expect(dialog.getByText(label)).toBeVisible()
  }
  expect(dialog.queryByText('Upstream Request ID')).toBeNull()
  await user.click(
    dialog.getByRole('button', { name: 'Copy WS request correlation ID' })
  )
  expect(await navigator.clipboard.readText()).toBe(remote)
  await user.keyboard('{Escape}')
  await vi.waitFor(() => expect(trigger).toHaveFocus())
})
