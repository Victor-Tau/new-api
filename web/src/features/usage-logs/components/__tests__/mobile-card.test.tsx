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
import type { VisibilityState } from '@tanstack/react-table'
import {
  cleanup,
  render,
  screen,
  within,
  waitFor,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'

import { DataTableViewOptions, useDataTable } from '@/components/data-table'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { usageLogSchema, type UsageLog } from '../../data/schema'
import { useCommonLogsColumns } from '../columns/common-logs-columns'
import { UsageLogsMobileList } from '../usage-logs-mobile-card'
import {
  UsageLogsProvider,
  useLogsViewScope,
  useUsageLogsContext,
} from '../usage-logs-provider'

const longName = 'enterprise-production-failover-2026-without-any-short-alias'
const log = usageLogSchema.parse({
  id: 1,
  user_id: 2,
  created_at: 1788840000,
  type: 2,
  content: '',
  model_name: longName,
  username: 'production-admin',
  channel: 372,
  channel_name: longName,
  token_name: 'backend-production-token',
  group: 'enterprise-production',
  quota: 123456789,
  use_time: 1.5,
  prompt_tokens: 1200,
  completion_tokens: 800,
  other: JSON.stringify({
    cache_tokens: 300,
    cache_creation_tokens_5m: 200,
    model_ratio: 1,
  }),
})

function Fixture(props: {
  admin?: boolean
  visibility?: VisibilityState
  logs?: UsageLog[]
  loading?: boolean
  showViewOptions?: boolean
}) {
  const { isAdminView } = useLogsViewScope()
  const columns = useCommonLogsColumns(isAdminView, false)
  const context = useUsageLogsContext()
  const { table } = useDataTable({
    data: props.logs ?? [log],
    columns,
    initialColumnVisibility: { request_path: false, reasoning_effort: false },
    columnVisibility: props.showViewOptions
      ? undefined
      : (props.visibility ?? {}),
  })
  return (
    <>
      <button type='button' onClick={() => context.setSensitiveVisible(false)}>
        Hide sensitive data
      </button>
      <button type='button' onClick={() => context.setViewScope('self')}>
        Only mine
      </button>
      {props.showViewOptions && <DataTableViewOptions table={table} />}
      <UsageLogsMobileList
        table={table}
        logCategory='common'
        isLoading={props.loading}
      />
    </>
  )
}

function renderLogs(props: Parameters<typeof Fixture>[0] = {}) {
  useAuthStore.getState().auth.setUser({
    id: 1,
    username: 'viewer',
    role: props.admin === false ? ROLE.USER : ROLE.ADMIN,
  })
  return render(
    <QueryClientProvider
      client={
        new QueryClient({ defaultOptions: { queries: { retry: false } } })
      }
    >
      <UsageLogsProvider>
        <Fixture {...props} />
      </UsageLogsProvider>
    </QueryClientProvider>
  )
}

afterEach(() => {
  cleanup()
  useAuthStore.setState(useAuthStore.getInitialState(), true)
})

it('shows model mismatch evidence when tapping the mobile model badge', async () => {
  const user = userEvent.setup()
  renderLogs({
    logs: [
      {
        ...log,
        other: JSON.stringify({
          response_model: {
            requested_model: longName,
            upstream_model: 'mapped-model',
            returned_model: 'unexpected-model',
          },
        }),
      },
    ],
  })
  await user.click(
    screen.getByRole('button', {
      name: `Model: ${longName}, Response model: unexpected-model`,
    })
  )
  const dialog = await screen.findByRole('dialog', { name: 'Model' })
  expect(
    within(dialog).getByText('Response model: unexpected-model')
  ).toBeVisible()
  expect(within(dialog).getByText('mapped-model')).toBeVisible()
  expect(within(dialog).getByText('unexpected-model')).toBeVisible()
})

it('shows service tiers and subagent markers on mobile usage logs', () => {
  renderLogs({
    logs: [
      log,
      {
        ...log,
        id: 2,
        other: JSON.stringify({
          service_tier: 'priority',
          subagent_kind: 'thread_spawn',
        }),
      },
      {
        ...log,
        id: 3,
        other: JSON.stringify({
          service_tier: 'flex',
          subagent_kind: 'review',
        }),
      },
    ],
  })

  expect(screen.getByTitle('Service Tier: Priority')).toBeVisible()
  expect(screen.getByTitle('Service Tier: Flex')).toBeVisible()
  expect(screen.getByRole('img', { name: 'Subagent' })).toBeVisible()
  expect(screen.getByRole('img', { name: 'Review subagent' })).toBeVisible()
})

it('opens long channel text on tap and copies the complete value', async () => {
  const user = userEvent.setup()
  const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
  renderLogs()
  await user.click(
    screen.getByRole('button', { name: `Channel: ${longName} #372` })
  )
  const dialog = await screen.findByRole('dialog', { name: 'Channel' })
  expect(within(dialog).getByText(`${longName} #372`)).toHaveClass(
    '[overflow-wrap:anywhere]'
  )
  await user.click(
    within(dialog).getByRole('button', { name: 'Copy to clipboard' })
  )
  expect(copy).toHaveBeenCalledWith(`${longName} #372`)
  await user.keyboard('{Escape}')
  await waitFor(() =>
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  )
  expect(
    screen.getByRole('button', { name: `Channel: ${longName} #372` })
  ).toHaveFocus()
})

it.each([false, true])(
  'copies the full mobile model name with the keyboard without opening details when there is no mapping or difference (response observed: %s)',
  async (observed) => {
    const user = userEvent.setup()
    const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
    renderLogs({
      logs: [
        {
          ...log,
          other: observed
            ? JSON.stringify({
                response_model: {
                  requested_model: longName,
                  upstream_model: longName,
                  returned_model: longName,
                },
              })
            : log.other,
        },
      ],
    })
    const button = screen.getByRole('button', { name: `Model: ${longName}` })
    const modelText = within(button).getByText(longName)
    expect(modelText).toHaveClass(
      'line-clamp-2',
      'leading-5',
      '[overflow-wrap:anywhere]'
    )
    expect(modelText.closest('[data-slot="status-badge"]')).toHaveClass(
      'max-w-full',
      'min-h-6',
      'py-px'
    )
    button.focus()
    await user.keyboard('{Enter}')
    expect(copy).toHaveBeenCalledWith(longName)
    expect(
      screen.queryByRole('dialog', { name: 'Model' })
    ).not.toBeInTheDocument()
  }
)

it('hides sensitive names and disables full-text inspection when privacy is enabled', async () => {
  const user = userEvent.setup()
  renderLogs()
  await user.click(screen.getByRole('button', { name: 'Hide sensitive data' }))
  expect(screen.queryByText('production-admin')).not.toBeInTheDocument()
  expect(
    screen.queryByRole('button', { name: /Channel:/ })
  ).not.toBeInTheDocument()
  expect(
    screen.queryByRole('button', { name: /Token:/ })
  ).not.toBeInTheDocument()
})

it('respects hidden columns and omits admin fields in the self view', () => {
  renderLogs({
    admin: false,
    visibility: { token_name: false, model_name: false },
  })
  expect(
    screen.queryByRole('button', {
      name: /Channel:|User:|Token:|Group:|Model:/,
    })
  ).not.toBeInTheDocument()
  expect(screen.queryByText('enterprise-production')).not.toBeInTheDocument()
})

it('keeps input, output and cache quantities readable without empty metric cells', () => {
  renderLogs()
  const tokens = screen.getByRole('button', { name: /Token Breakdown/ })
  for (const count of ['1.2k', '800', '300', '200']) {
    expect(tokens).toHaveTextContent(count)
  }
})

it('shows both optional request columns in View and enables the selected one', async () => {
  const user = userEvent.setup()
  renderLogs({
    showViewOptions: true,
    logs: [
      {
        ...log,
        other: JSON.stringify({
          request_path: '/v1/messages',
          reasoning_effort: 'medium',
        }),
      },
    ],
  })
  expect(screen.queryByText('/v1/messages')).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'View' }))
  const endpoint = await screen.findByRole('menuitemcheckbox', {
    name: 'Endpoint',
  })
  expect(endpoint).toHaveAttribute('aria-checked', 'false')
  expect(
    screen.getByRole('menuitemcheckbox', { name: 'Reasoning Effort' })
  ).toHaveAttribute('aria-checked', 'false')
  await user.click(endpoint)
  await user.keyboard('{Escape}')
  expect(
    await screen.findByRole('button', { name: 'Endpoint: /v1/messages' })
  ).toBeVisible()
  expect(screen.queryByText('medium')).not.toBeInTheDocument()
})

it('respects independent endpoint and reasoning column choices on mobile', async () => {
  const user = userEvent.setup()
  const logs = [
    {
      ...log,
      other: JSON.stringify({
        request_path: '/v1/responses',
        reasoning_effort: 'high',
      }),
    },
  ]
  const view = renderLogs({ logs, visibility: { request_path: false } })
  expect(screen.queryByText('/v1/responses')).not.toBeInTheDocument()
  await user.click(
    screen.getByRole('button', { name: 'Reasoning Effort: high' })
  )
  expect(
    await screen.findByRole('dialog', { name: 'Reasoning Effort' })
  ).toHaveTextContent('high')
  view.unmount()
  renderLogs({ logs, visibility: { reasoning_effort: false } })
  expect(
    screen.getByRole('button', { name: 'Endpoint: /v1/responses' })
  ).toBeVisible()
  expect(screen.queryByText('high')).not.toBeInTheDocument()
})

it('shows the established empty state when no logs exist', () => {
  renderLogs({ logs: [] })
  expect(screen.getByText('No Logs Found')).toBeVisible()
})

it.each([false, true])(
  'keeps timing in the right column for streaming=%s',
  (streaming) => {
    renderLogs({
      logs: [
        {
          ...log,
          is_stream: streaming,
          use_time: 58,
          other: JSON.stringify({ frt: 58000 }),
        },
      ],
    })
    const row = screen
      .getByRole('button', { name: /^Time:/ })
      .closest('[data-slot="log-time-and-timing"]')
    expect(row).toHaveClass('grid', 'grid-cols-2')
    expect(
      screen.getByRole('button', { name: /^Time:/ }).parentElement
    ).toHaveClass('flex-col', 'justify-between')
    expect(
      within(row as HTMLElement)
        .getByText('Total duration')
        .closest('.col-start-2')
    ).not.toBeNull()
    if (streaming) {
      expect(
        within(row as HTMLElement).getByText('First response (legacy)')
      ).toBeVisible()
    }
  }
)

it('retains the user avatar and model badge in the mobile summary', () => {
  renderLogs()
  expect(screen.getByText('P')).toBeVisible()
  const modelButton = screen.getByRole('button', { name: `Model: ${longName}` })
  expect(modelButton.querySelector('[data-slot="status-badge"]')).not.toBeNull()
})

it('omits unused token and throughput placeholders for async jobs', () => {
  renderLogs({
    logs: [
      {
        ...log,
        prompt_tokens: 0,
        completion_tokens: 0,
        other: JSON.stringify({ is_task: true }),
      },
    ],
  })
  expect(screen.getByText('Async')).toBeVisible()
  expect(screen.queryByText('Input')).not.toBeInTheDocument()
  const timing = screen
    .getByRole('button', { name: /^Time:/ })
    .closest('[data-slot="log-time-and-timing"]')
  expect(within(timing as HTMLElement).queryByText('—')).not.toBeInTheDocument()
})

it('labels a task whose result was returned in the response as synchronous', () => {
  renderLogs({
    logs: [
      {
        ...log,
        prompt_tokens: 0,
        completion_tokens: 0,
        other: JSON.stringify({ is_task: true, task_sync: true }),
      },
    ],
  })
  expect(screen.getByText('Sync')).toBeVisible()
  expect(screen.queryByText('Async')).not.toBeInTheDocument()
})

it('shows mapped model names in full when inspecting a mobile model badge', async () => {
  const user = userEvent.setup()
  renderLogs({
    logs: [
      {
        ...log,
        other: JSON.stringify({
          is_model_mapped: true,
          upstream_model_name:
            'provider-production-mapped-model-with-a-long-name',
        }),
      },
    ],
  })
  await user.click(screen.getByRole('button', { name: `Model: ${longName}` }))
  const dialog = await screen.findByRole('dialog', { name: 'Model' })
  expect(within(dialog).getByText('Actual Model')).toBeVisible()
  expect(
    within(dialog).getByText(
      'provider-production-mapped-model-with-a-long-name'
    )
  ).toBeVisible()
})

it('shows loading placeholders without displaying stale log fields', () => {
  renderLogs({ loading: true })
  expect(screen.getByRole('status', { name: 'Loading' })).toHaveAttribute(
    'aria-busy',
    'true'
  )
  expect(
    screen.queryByRole('button', { name: /^Model:/ })
  ).not.toBeInTheDocument()
})

it('labels a no-output upstream failure apart from other errors', () => {
  const errorLog = { ...log, type: 5, quota: 0, content: 'status_code=500' }
  renderLogs({
    logs: [
      { ...errorLog, id: 11 },
      {
        ...errorLog,
        id: 12,
        content: 'status_code=400, Invalid signature',
        other: JSON.stringify({ empty_failure: true }),
      },
    ],
  })
  expect(screen.getAllByText('Error')).toHaveLength(1)
  expect(screen.getAllByText('No-output failure')).toHaveLength(1)
})

it('shows only first SSE and total duration on a self-view tool-only stream', () => {
  renderLogs({
    admin: false,
    logs: [
      {
        ...log,
        is_stream: true,
        use_time: 0,
        other: JSON.stringify({
          frt: 50,
          timing: {
            elapsed_ms: 850,
            first_event_ms: 120,
            first_tool_call_ms: 410,
          },
        }),
      },
    ],
  })
  expect(screen.getByText('First SSE')).toBeVisible()
  expect(screen.getByText('0.12s')).toBeVisible()
  expect(screen.getByText('0.85s')).toBeVisible()
  expect(screen.queryByText('First token')).toBeNull()
  expect(screen.queryByText('0.41s')).toBeNull()
  expect(screen.queryByText('0.05s')).toBeNull()
  expect(screen.queryByRole('button', { name: /Timing details/ })).toBeNull()
})

it('hides the detailed timeline when an administrator switches to their own logs', async () => {
  const user = userEvent.setup()
  renderLogs({
    logs: [
      {
        ...log,
        is_stream: true,
        other: JSON.stringify({
          timing: { elapsed_ms: 850, first_event_ms: 120, first_text_ms: 300 },
        }),
      },
    ],
  })
  await user.click(screen.getByRole('button', { name: /Timing details/ }))
  expect(await screen.findByText('First text')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Only mine' }))
  expect(screen.queryByText('First text')).toBeNull()
  expect(screen.queryByRole('button', { name: /Timing details/ })).toBeNull()
  expect(screen.getByText('First SSE')).toBeVisible()
  expect(screen.getByText('First token')).toBeVisible()
  expect(screen.getByText('0.3s')).toBeVisible()
  expect(screen.getByText('0.85s')).toBeVisible()
})

const transferLog = {
  ...log,
  content: 'Example',
  other: JSON.stringify({
    timing: { elapsed_ms: 200 },
    admin_info: {
      timing: {
        request_encoding: 'identity',
        attempt_count: 1,
        attempts: [
          {
            channel_id: 11,
            start_ms: 12,
            duration_ms: 180,
            status: 200,
            protocol: 'HTTP/2.0',
            upload: {
              protocol: 'cpr-http',
              encoding: 'cpr-delta',
              original_bytes: 5000,
              encoded_bytes: 1200,
            },
          },
        ],
      },
    },
  }),
}

it('places transfer between timing and details and removes an open panel when sensitive data is hidden', async () => {
  const user = userEvent.setup()
  renderLogs({ logs: [transferLog], showViewOptions: true })
  const timing = screen.getByRole('button', { name: /Timing details/ })
  const transfer = screen.getByRole('button', { name: /Transfer details/ })
  const details = screen.getByTitle('Click to view full details')
  expect(
    timing.compareDocumentPosition(transfer) & Node.DOCUMENT_POSITION_FOLLOWING
  ).toBeTruthy()
  expect(
    transfer.compareDocumentPosition(details) & Node.DOCUMENT_POSITION_FOLLOWING
  ).toBeTruthy()
  expect(transfer).toHaveClass('whitespace-normal')
  await user.click(transfer)
  expect(
    await screen.findByRole('dialog', { name: 'Transfer details' })
  ).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Hide sensitive data' }))
  expect(screen.queryByText('cpr-delta')).toBeNull()
  expect(screen.queryByRole('button', { name: /Transfer details/ })).toBeNull()
  await user.click(screen.getByRole('button', { name: 'View' }))
  expect(
    screen.queryByRole('menuitemcheckbox', { name: 'Data transfer' })
  ).toBeNull()
})

it.each([{ admin: false }, { admin: true, visibility: { transfer: false } }])(
  'respects transfer visibility for %o',
  (options) => {
    renderLogs({ ...options, logs: [transferLog] })
    expect(screen.queryByText('cpr-delta')).toBeNull()
    expect(
      screen.queryByRole('button', { name: /Transfer details/ })
    ).toBeNull()
  }
)

it('inserts transfer in the table column menu and honors a manual hide', async () => {
  const user = userEvent.setup()
  renderLogs({ showViewOptions: true, logs: [transferLog] })
  await user.click(screen.getByRole('button', { name: 'View' }))
  const transfer = await screen.findByRole('menuitemcheckbox', {
    name: 'Data transfer',
  })
  const items = screen.getAllByRole('menuitemcheckbox')
  expect(items.slice(-3).map((item) => item.textContent)).toEqual([
    'Timing',
    'Data transfer',
    'Details',
  ])
  expect(transfer).toHaveAttribute('aria-checked', 'true')
  await user.click(transfer)
  await user.keyboard('{Escape}')
  expect(screen.queryByRole('button', { name: /Transfer details/ })).toBeNull()
  expect(screen.getByRole('button', { name: /Timing details/ })).toBeVisible()
})
