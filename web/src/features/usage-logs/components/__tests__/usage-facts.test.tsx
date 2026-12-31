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
import { render, screen, within } from '@testing-library/react'
import i18next from 'i18next'
import { afterEach, beforeAll, describe, expect, test } from 'vitest'

import type { UsageLog } from '../../data/schema'
import type { LogOtherData } from '../../types'
import { DetailsDialog } from '../dialogs/details-dialog'
import { UsageLogsProvider } from '../usage-logs-provider'

const i18nKeys = {
  'Log Details': 'Log Details',
  Consume: 'Consume',
  'Billing Details': 'Billing Details',
  'Billing Mode': 'Billing Mode',
  'Per-token': 'Per-token',
  'Dynamic Pricing': 'Dynamic Pricing',
  'Matched Tier': 'Matched Tier',
  'Group Ratio': 'Group Ratio',
  'Total Cost': 'Total Cost',
  'Usage parameters': 'Usage parameters',
}

function makeLog(other: LogOtherData): UsageLog {
  return {
    id: 1,
    user_id: 1,
    created_at: 1,
    type: 2,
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

function renderDetails(
  other: LogOtherData,
  promptTokens = 0,
  isAdmin = false,
  type = 2
): QueryClient {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const freshAt = Date.now() + 60_000
  queryClient.setQueryData(['status'], {}, { updatedAt: freshAt })
  queryClient.setQueryData(
    ['pricing', 0],
    { data: [], vendors: [] },
    { updatedAt: freshAt }
  )

  render(
    <QueryClientProvider client={queryClient}>
      <UsageLogsProvider>
        <DetailsDialog
          log={{ ...makeLog(other), prompt_tokens: promptTokens, type }}
          isAdmin={isAdmin}
          isRoot={false}
          open
          onOpenChange={() => undefined}
        />
      </UsageLogsProvider>
    </QueryClientProvider>
  )
  return queryClient
}

function rowValue(label: string): string | null {
  return screen.getByText(label).nextElementSibling?.textContent ?? null
}

test('shows the base, ordered discounts and actual retail debit separately', () => {
  const client = renderDetails(
    {
      model_ratio: 1,
      group_ratio: 0.076,
      base_usd: '100',
      charged_usd: '7.6',
      retail_steps: [
        { name: 'sale', ratio: 0.1, amount_usd: '10' },
        { name: 'VIP1', ratio: 0.95, amount_usd: '9.5' },
        { name: 'student', ratio: 0.8, amount_usd: '7.6' },
      ],
    },
    1000,
    true
  )
  expect(rowValue('Model base amount')).toBe('$100')
  expect(rowValue('sale × 0.1')).toBe('$10')
  expect(rowValue('VIP1 × 0.95')).toBe('$9.5')
  expect(rowValue('student × 0.8')).toBe('$7.6')
  expect(rowValue('Actual charge')).toBe('$7.6')
  client.clear()
})

test('shows a recovered personal task refund at its original price', () => {
  const client = renderDetails(
    {
      task_id: 'public',
      base_usd: '5',
      charged_usd: '0.5',
      retail_steps: [{ name: 'sale', ratio: 0.1, amount_usd: '0.5' }],
    },
    0,
    true,
    6
  )
  expect(rowValue('Model base amount')).toBe('$5')
  expect(rowValue('sale × 0.1')).toBe('$0.5')
  expect(screen.queryByText('Actual charge')).not.toBeInTheDocument()
  expect(screen.getAllByText('Refund').length).toBeGreaterThan(0)
  client.clear()
})

test.each([true, false])(
  'log details exclude transfer rows and restrict attempt IDs when admin is %s',
  (isAdmin) => {
    const client = renderDetails(
      {
        admin_info: {
          timing: {
            request_encoding: 'identity',
            attempt_count: 2,
            attempts: [
              {
                channel_id: 65,
                start_ms: 0,
                duration_ms: 200,
                gateway_request_id: 'gateway-2',
                upload: {
                  protocol: 'cpr-http',
                  encoding: 'cpr-full-refill',
                  original_bytes: 100,
                  encoded_bytes: 110,
                  reused_bytes: 0,
                  fallback_reason: 'cache_miss',
                },
              },
            ],
          },
        },
      },
      0,
      isAdmin
    )
    expect(screen.queryByText('Transfer protocol')).toBeNull()
    expect(screen.queryByText('CPR private HTTP')).toBeNull()
    expect(screen.queryByText('Fallback reason')).toBeNull()
    if (isAdmin) {
      expect(screen.getByText('gateway-2')).toBeVisible()
      expect(screen.getByText('Upstream attempt 2')).toBeVisible()
    } else {
      expect(screen.queryByText('gateway-2')).toBeNull()
    }
    client.clear()
  }
)

test('shows the recorded request and response models in log details', () => {
  const queryClient = renderDetails({
    response_model: {
      requested_model: 'requested-model',
      upstream_model: 'mapped-model',
      returned_model: 'unexpected-model',
    },
  })
  expect(screen.getByText('Response model: unexpected-model')).toBeVisible()
  expect(rowValue('Request Model')).toBe('requested-model')
  expect(rowValue('Upstream Model')).toBe('mapped-model')
  expect(screen.getByText('unexpected-model')).toBeVisible()
  queryClient.clear()
})

test('splits OpenAI cache writes into 30-minute and 12-hour rows with their prices', () => {
  const queryClient = renderDetails(
    {
      model_ratio: 5,
      completion_ratio: 4,
      group_ratio: 1,
      cache_tokens: 2000,
      cache_ratio: 0.1,
      cache_creation_tokens: 1500,
      cache_creation_ratio: 1.25,
      cache_creation_tokens_12h: 1000,
      cache_creation_ratio_12h: 2.5,
    },
    4000
  )
  expect(screen.getByText('500').previousElementSibling).toHaveTextContent(
    'Cache Write (30m)'
  )
  expect(screen.getByText('1,000').previousElementSibling).toHaveTextContent(
    'Cache Write (12h)'
  )
  expect(screen.queryByText('Cache Write')).toBeNull()
  expect(screen.getByText('$12.5/M').previousElementSibling).toHaveTextContent(
    'Cache Write (30m)'
  )
  expect(screen.getByText('$25/M').previousElementSibling).toHaveTextContent(
    'Cache Write (12h)'
  )
  queryClient.clear()
})

test('keeps one cache write row and no cache prices for OpenAI logs without 12-hour writes', () => {
  const queryClient = renderDetails(
    {
      model_ratio: 5,
      completion_ratio: 4,
      group_ratio: 1,
      cache_tokens: 2000,
      cache_ratio: 0.1,
      cache_creation_tokens: 1500,
      cache_creation_ratio: 1.25,
    },
    4000
  )
  expect(rowValue('Cache Write')).toBe('1.5k')
  expect(screen.queryByText('Cache Write (30m)')).toBeNull()
  expect(screen.queryByText('Cache Creation (30m)')).toBeNull()
  expect(screen.queryByText('Cache Creation')).toBeNull()
  queryClient.clear()
})

test('shows matching GPT cache duration labels in billing details and the tier table', () => {
  const queryClient = renderDetails(
    {
      billing_mode: 'tiered_expr',
      expr_b64: btoa(
        'tier("base", p * 4 + c * 20 + cr * 0.4 + cc * 5 + cc12h * 10)'
      ),
      matched_tier: 'base',
      cache_tokens: 1418,
      cache_creation_tokens: 2133,
      billing_tokens: { p: 3, c: 972, cr: 1418, cc: 2133, cc12h: 0 },
      group_ratio: 1,
    },
    3554
  )
  expect(
    screen.getByRole('columnheader', { name: 'Cache Write (30m)' })
  ).toBeVisible()
  expect(
    screen.getByRole('columnheader', { name: 'Cache Write (12h)' })
  ).toBeVisible()
  expect(screen.getByText('$5/M').previousElementSibling).toHaveTextContent(
    'Cache Write (30m)'
  )
  expect(screen.getByText('$10/M').previousElementSibling).toHaveTextContent(
    'Cache Write (12h)'
  )
  const billable = within(
    screen.getByRole('group', { name: 'Billable token breakdown' })
  )
  expect(
    billable.getByText('Cache Write (30m)').nextElementSibling
  ).toHaveTextContent('2.1k')
  expect(billable.queryByText('Cache Write')).not.toBeInTheDocument()
  queryClient.clear()
})

test('shows explicitly free cache writes as zero in the tier table', () => {
  const queryClient = renderDetails(
    {
      billing_mode: 'tiered_expr',
      expr_b64: btoa('tier("base", p * 4 + c * 20 + cc * 0 + cc12h * 0)'),
      matched_tier: 'base',
      cache_creation_tokens: 100,
    },
    200
  )
  const table = within(screen.getByRole('table'))
  expect(
    table.getByRole('columnheader', { name: 'Cache Write (30m)' })
  ).toBeVisible()
  expect(
    table.getByRole('columnheader', { name: 'Cache Write (12h)' })
  ).toBeVisible()
  expect(table.getAllByRole('cell').slice(-2)).toEqual([
    expect.objectContaining({ textContent: '$0.0000' }),
    expect.objectContaining({ textContent: '$0.0000' }),
  ])
  queryClient.clear()
})

describe('usage facts billing details', () => {
  test('shows the settled image count and a per-image price', () => {
    const queryClient = renderDetails({
      billing_mode: 'tiered_expr',
      expr_b64: btoa('tier("image", fixed(0.04)) * image_count'),
      billing_unit: 'request',
      fixed_price: 0.04,
      image_count: 2,
      matched_tier: 'image',
    })
    expect(
      screen.getByText('Billable image count').parentElement
    ).toHaveTextContent('2')
    expect(screen.getAllByText(/\/image/).length).toBeGreaterThan(0)
    queryClient.clear()
  })
  const queryClients: QueryClient[] = []

  test('shows actual billable image and cache tokens while retaining the aggregate cache count', () => {
    queryClients.push(
      renderDetails(
        {
          billing_mode: 'tiered_expr',
          expr_b64: btoa(
            'tier("standard", p * 5 + cr * 1.25 + img * 8 + img_cr * 2 + c * 30)'
          ),
          matched_tier: 'standard',
          cache_tokens: 300,
          image_cache_tokens: 200,
          billing_tokens: { p: 300, cr: 100, img: 400, img_cr: 200, c: 100 },
        },
        1000
      )
    )
    const billable = within(
      screen.getByRole('group', { name: 'Billable token breakdown' })
    )
    expect(
      billable.getByText('Image Cache').nextElementSibling
    ).toHaveTextContent('200')
    expect(
      billable.getByText('Cache Read').nextElementSibling
    ).toHaveTextContent('100')
    expect(billable.getByText('Image In').nextElementSibling).toHaveTextContent(
      '400'
    )
    expect(
      screen.getByText('Reported input tokens').nextElementSibling
    ).toHaveTextContent('1,000')
    expect(
      screen
        .getAllByText('Cache Read')
        .some((label) => label.nextElementSibling?.textContent === '300')
    ).toBe(true)
  })

  beforeAll(() => {
    i18next.addResourceBundle('en', 'translation', i18nKeys)
  })

  afterEach(() => {
    for (const queryClient of queryClients) {
      queryClient.clear()
    }
    queryClients.length = 0
  })

  test('renders one raw-key row per usage fact before total cost', () => {
    const expression = 'tier("720P", u("seconds") * 5)'
    queryClients.push(
      renderDetails({
        group_ratio: 1,
        billing_mode: 'tiered_expr',
        expr_b64: Buffer.from(expression, 'utf8').toString('base64'),
        matched_tier: '720P',
        usage_facts: {
          resolution: '720P',
          seconds: 5,
        },
      })
    )

    expect(screen.getByText('Usage parameters')).toBeInTheDocument()
    expect(rowValue('resolution')).toBe('720P')
    expect(rowValue('seconds')).toBe('5')
    expect(rowValue('Billing Mode')).toBe('Dynamic Pricing')
    expect(rowValue('Matched Tier')).toBe('720P')

    const usageHeader = screen.getByText('Usage parameters')
    const totalCost = screen.getByText('Total Cost')
    expect(
      usageHeader.compareDocumentPosition(totalCost) &
        Node.DOCUMENT_POSITION_FOLLOWING
    ).toBeTruthy()
  })

  test('does not render usage parameter rows when usage_facts is absent', () => {
    queryClients.push(
      renderDetails({
        group_ratio: 1,
      })
    )

    expect(screen.queryByText('Usage parameters')).toBeNull()
    expect(screen.queryByText('resolution')).toBeNull()
    expect(screen.queryByText('seconds')).toBeNull()
    expect(screen.getByText('Total Cost')).toBeInTheDocument()
  })

  test('does not render usage parameter rows when usage_facts is empty', () => {
    queryClients.push(
      renderDetails({
        group_ratio: 1,
        usage_facts: {},
      })
    )

    expect(screen.queryByText('Usage parameters')).toBeNull()
    expect(screen.queryByText('resolution')).toBeNull()
    expect(screen.queryByText('seconds')).toBeNull()
    expect(screen.getByText('Total Cost')).toBeInTheDocument()
  })
})

test('keeps timing out of log details and abbreviates token quantities while retaining the exact count', () => {
  const queryClient = renderDetails(
    {
      timing: { elapsed_ms: 3456, first_event_ms: 150 },
      model_ratio: 1,
    },
    96736
  )
  expect(screen.queryByText('Response Time')).not.toBeInTheDocument()
  expect(screen.queryByText('Gateway timing')).not.toBeInTheDocument()
  expect(screen.getByText('96.7k')).toHaveAttribute('title', '96,736')
  queryClient.clear()
})
