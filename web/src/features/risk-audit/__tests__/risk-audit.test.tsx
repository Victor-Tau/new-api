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
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { RiskAudit } from '..'
import type { Rule } from '../api'

afterEach(() => {
  vi.restoreAllMocks()
})

function renderPage(rules: Rule[] = []) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  const event = {
    id: 42,
    created_at: 1800000000,
    user_id: 3,
    channel_id: 8,
    request_id: 'req-123',
    inbound_session_id: 'sample-session',
    action: 'block_session',
    error_code: 'cyber-policy',
    status_code: 403,
    expires_at: 0,
    rule_id: 2,
  }
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/risk-audit/') {
      return {
        data: {
          success: true,
          data: {
            rules,
            events: [
              {
                ...event,
                action: 'missing_session',
                inbound_session_id: '',
                status_code: 0,
              },
            ],
          },
        },
      }
    }
    if (url === '/api/risk-audit/blocks') {
      return { data: { success: true, data: { total: 1, items: [event] } } }
    }
    throw new Error('Unexpected request')
  })
  render(
    <QueryClientProvider client={client}>
      <RiskAudit />
    </QueryClientProvider>
  )
  return userEvent.setup()
}

test('the cyber-policy example is editable and validates before creating a rule', async () => {
  const user = renderPage()
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true } })
  await user.click(await screen.findByRole('button', { name: /cyber-policy/ }))
  const dialog = within(await screen.findByRole('dialog'))
  expect(dialog.getByLabelText('Upstream error code')).toHaveValue(
    'cyber-policy'
  )
  expect(dialog.getByRole('radio', { name: 'Block session' })).toBeChecked()
  expect(post).not.toHaveBeenCalled()
  const status = dialog.getByLabelText('HTTP status')
  const save = dialog.getByRole('button', { name: 'Save' })
  fireEvent.change(status, { target: { value: '200' } })
  await user.click(save)
  await waitFor(() => expect(status).toHaveAttribute('aria-invalid', 'true'))
  expect(post).not.toHaveBeenCalled()
  fireEvent.change(status, { target: { value: '403' } })
  fireEvent.change(dialog.getByLabelText('Block duration (minutes)'), {
    target: { value: '60' },
  })
  const message = dialog.getByLabelText('Message to user')
  fireEvent.change(message, { target: { value: '界'.repeat(513) } })
  await user.click(save)
  await waitFor(() => expect(message).toHaveAttribute('aria-invalid', 'true'))
  expect(post).not.toHaveBeenCalled()
  fireEvent.change(message, {
    target: { value: '  Please contact support.  ' },
  })
  await user.click(save)
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith('/api/risk-audit/rules', {
      enabled: true,
      error_code: 'cyber-policy',
      channel_id: 0,
      status_code: 403,
      action: 'block_session',
      duration_minutes: 60,
      user_message: 'Please contact support.',
    })
  )
})

const firstRule: Rule = {
  id: 5,
  error_code: 'policy',
  enabled: true,
  action: 'audit',
  channel_id: 0,
  status_code: 0,
  duration_minutes: 0,
  user_message: 'Contact support.',
}

const secondRule: Rule = {
  ...firstRule,
  id: 3,
  action: 'block_session',
  enabled: false,
  user_message: '',
}

test('the saved priority is shown as-is and the drag handle supports arrow keys and cancellation', async () => {
  const user = renderPage([firstRule, secondRule])
  const handle = await screen.findByRole('button', {
    name: 'Drag #5 to reorder',
  })
  expect(screen.getByRole('button', { name: 'Move #5 up' })).toBeDisabled()
  expect(screen.getByRole('button', { name: 'Move #3 down' })).toBeDisabled()
  handle.focus()
  await user.keyboard('{ArrowDown}')
  expect(screen.getByRole('button', { name: 'Move #3 up' })).toBeDisabled()
  expect(screen.getByRole('button', { name: 'Add rule' })).toBeDisabled()
  await user.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(screen.getByRole('button', { name: 'Move #5 up' })).toBeDisabled()
  expect(screen.getByRole('button', { name: 'Add rule' })).toBeEnabled()
})

test('saving the order includes disabled rules and a failed save preserves the draft', async () => {
  const user = renderPage([firstRule, secondRule])
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: false, message: 'Conflict' } })
  await user.click(await screen.findByRole('button', { name: 'Move #3 up' }))
  const save = screen.getByRole('button', { name: 'Save order' })
  await user.click(save)
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith('/api/risk-audit/order', {
      previous: [5, 3],
      ids: [3, 5],
    })
  )
  await waitFor(() => expect(save).toBeEnabled())
  expect(screen.getByRole('button', { name: 'Move #5 down' })).toBeDisabled()
})

test('editing an audit rule can clear its custom message', async () => {
  const user = renderPage([firstRule])
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  await user.click(await screen.findByRole('button', { name: 'Edit rule #5' }))
  const dialog = within(await screen.findByRole('dialog'))
  const message = dialog.getByLabelText('Message to user')
  expect(message).toHaveValue('Contact support.')
  await user.clear(message)
  await user.click(dialog.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      '/api/risk-audit/rules/5',
      expect.objectContaining({ user_message: '' })
    )
  )
})

test('an absent session is logged and lifting a block requires confirmation', async () => {
  const user = renderPage()
  const remove = vi
    .spyOn(api, 'delete')
    .mockResolvedValue({ data: { success: true } })
  await user.click(await screen.findByRole('tab', { name: /Recent events/ }))
  expect(await screen.findByText('No session to block')).toBeVisible()
  expect(screen.getByText('— · Channel #8')).toBeVisible()
  expect(screen.queryByRole('button', { name: 'Unblock' })).toBeNull()
  await user.click(screen.getByRole('tab', { name: /Active blocks/ }))
  expect(await screen.findByText('sample-session')).toBeVisible()
  expect(screen.getByText('HTTP 403 · Channel #8')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Unblock' }))
  const dialog = within(await screen.findByRole('alertdialog'))
  expect(remove).not.toHaveBeenCalled()
  await user.click(dialog.getByRole('button', { name: 'Unblock' }))
  await waitFor(() =>
    expect(remove).toHaveBeenCalledWith('/api/risk-audit/blocks/42')
  )
})
