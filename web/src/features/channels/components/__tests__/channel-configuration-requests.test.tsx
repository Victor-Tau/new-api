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
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { CHANNEL_TYPE_OLLAMA } from '../../constants'
import { fixture } from './channel-configuration-fixture'
import { ConfigurationHarness } from './channel-configuration-harness'

test('request cards start closed and expand independently without losing edits', async () => {
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('tab', { name: /Request & Response/ }))

  for (const name of [
    'Override Rules',
    'Request processing',
    'Force service tier',
    'Field passthrough controls',
  ]) {
    expect(screen.getByRole('button', { name })).toHaveAttribute(
      'aria-expanded',
      'false'
    )
  }
  expect(screen.queryByRole('checkbox', { name: 'Sync' })).toBeNull()
  const processing = screen.getByRole('button', { name: 'Request processing' })
  processing.focus()
  await user.keyboard('{Enter}')
  expect(processing).toHaveAttribute('aria-expanded', 'true')
  const types = within(
    screen.getByRole('group', { name: 'Allowed request types' })
  )
  await user.click(types.getByText('Sync'))
  expect(types.getByRole('checkbox', { name: 'Sync' })).toBeChecked()
  const rules = screen.getByRole('button', { name: 'Override Rules' })
  await user.click(rules)
  expect(rules).toHaveAttribute('aria-expanded', 'true')
  expect(processing).toHaveAttribute('aria-expanded', 'true')
  await user.click(processing)
  expect(processing).toHaveAttribute('aria-expanded', 'false')
  expect(rules).toHaveAttribute('aria-expanded', 'true')
  await user.click(processing)
  expect(screen.getByRole('checkbox', { name: 'Sync' })).toBeChecked()
})

test('a new channel keeps both request filters after switching providers', async () => {
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness />)
  await user.click(screen.getByRole('option', { name: /^DeepSeek / }))
  await user.click(screen.getByRole('tab', { name: /Request & Response/ }))
  await user.click(screen.getByRole('button', { name: 'Request processing' }))
  await user.click(screen.getByRole('checkbox', { name: 'Sync' }))
  await user.click(screen.getByRole('checkbox', { name: 'Streaming (SSE)' }))
  await user.click(screen.getByRole('radio', { name: 'Blacklist' }))
  fireEvent.change(
    screen.getByRole('textbox', { name: /User-Agent keywords/ }),
    {
      target: { value: 'client-a' },
    }
  )
  await user.click(screen.getByRole('tab', { name: /Connection/ }))
  await user.click(screen.getByRole('button', { name: 'Change provider' }))
  await user.click(screen.getByRole('option', { name: /^OpenAI / }))
  fireEvent.change(screen.getByLabelText('API Key *'), {
    target: { value: 'test-key' },
  })
  await user.type(
    screen.getByRole('combobox', { name: 'Select models or add custom ones' }),
    'model-a,'
  )
  await user.keyboard('{Escape}')
  await user.click(screen.getByRole('button', { name: 'Create Channel' }))
  await waitFor(() => expect(post).toHaveBeenCalledOnce())
  const payload = post.mock.calls[0]?.[1] as { channel: { setting: string } }
  expect(JSON.parse(payload.channel.setting)).toMatchObject({
    request_types: ['sync', 'sse'],
    ua_filter_mode: 'denylist',
    ua_keywords: ['client-a'],
  })
})

test('SSE-only routing validates and saves a channel User-Agent allowlist', async () => {
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  const requestTab = screen.getByRole('tab', { name: /Request & Response/ })
  await user.click(requestTab)
  await user.click(screen.getByRole('button', { name: 'Request processing' }))
  const sse = screen.getByRole('checkbox', { name: 'Streaming (SSE)' })
  expect(sse).not.toBeChecked()
  sse.focus()
  await user.keyboard(' ')
  expect(sse).toBeChecked()
  expect(requestTab).toHaveAccessibleName(/Configured/)
  await user.click(screen.getByRole('radio', { name: 'Whitelist' }))
  const input = screen.getByRole('textbox', { name: /User-Agent keywords/ })
  const save = screen.getByRole('button', { name: 'Update Channel' })
  const processing = screen.getByRole('button', { name: 'Request processing' })
  await user.click(processing)
  expect(processing).toHaveAttribute('aria-expanded', 'false')
  await user.click(save)
  await waitFor(() => expect(input).toHaveAttribute('aria-invalid', 'true'))
  expect(put).not.toHaveBeenCalled()
  expect(processing).toHaveAttribute('aria-expanded', 'true')
  expect(input).toBeVisible()
  fireEvent.change(input, { target: { value: ' Codex/ \n\nSecond Client  ' } })
  await user.click(save)
  await waitFor(() => expect(put).toHaveBeenCalledOnce())
  const payload = put.mock.calls[0]?.[1] as { setting: string }
  expect(JSON.parse(payload.setting)).toMatchObject({
    request_types: ['sse'],
    ua_filter_mode: 'allowlist',
    ua_keywords: ['Codex/', 'Second Client'],
  })
})

test('turning off a saved User-Agent blacklist clears its keywords and keeps unrelated settings', async () => {
  fixture.channel.setting = JSON.stringify({
    request_types: ['sync', 'websocket'],
    ua_filter_mode: 'denylist',
    ua_keywords: ['old', 'old agent'],
    responses_websocket_enabled: true,
  })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('tab', { name: /Request & Response/ }))
  await user.click(screen.getByRole('button', { name: 'Request processing' }))
  for (const name of ['Sync', 'WebSocket']) {
    const option = screen.getByRole('checkbox', { name })
    expect(option).toBeChecked()
    await user.click(option)
  }
  expect(screen.getByRole('radio', { name: 'Blacklist' })).toBeChecked()
  const keywords = { name: /User-Agent keywords/ }
  expect(screen.getByRole('textbox', keywords)).toHaveValue('old\nold agent')
  const off = screen.getByRole('radio', { name: 'No filter' })
  await user.click(off)
  expect(screen.queryByRole('textbox', keywords)).toBeNull()
  await user.click(screen.getByRole('radio', { name: 'Whitelist' }))
  expect(screen.getByRole('textbox', keywords)).toHaveValue('')
  await user.click(off)
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalledOnce())
  const payload = put.mock.calls[0]?.[1] as { setting: string }
  const saved = JSON.parse(payload.setting)
  expect(saved).not.toHaveProperty('request_types')
  expect(saved).not.toHaveProperty('ua_filter_mode')
  expect(saved).not.toHaveProperty('ua_keywords')
  expect(saved.responses_websocket_enabled).toBe(true)
})

test('request processing configuration does not mark the network category as configured', async () => {
  fixture.channel = {
    ...fixture.channel,
    setting: '{"thinking_to_content":true}',
    param_override: '{}',
    header_override: '{}',
  }
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  expect(
    screen.getByRole('tab', { name: /Other Settings/ })
  ).not.toHaveAccessibleName(/Configured/)
  await user.click(screen.getByRole('tab', { name: /Request & Response/ }))
  await user.click(screen.getByRole('button', { name: 'Request processing' }))
  expect(
    within(screen.getByRole('group', { name: 'Override Rules' })).queryByRole(
      'img',
      { name: 'Configured' }
    )
  ).not.toBeInTheDocument()
  const processing = screen.getByRole('group', { name: 'Request processing' })
  expect(
    within(processing).getByRole('img', { name: 'Configured' })
  ).toBeVisible()
  await user.click(screen.getByRole('switch', { name: 'Thinking to Content' }))
  expect(
    within(processing).queryByRole('img', { name: 'Configured' })
  ).not.toBeInTheDocument()
  expect(
    screen.getByRole('tab', { name: /Request & Response/ })
  ).not.toHaveAccessibleName(/Configured/)
})

test.each([1, 57, 58, 59, 60])(
  'provider %s marks a saved Responses WebSocket setting in Request & Response and clears the mark when disabled',
  async (type) => {
    fixture.channel = {
      ...fixture.channel,
      type,
      setting: '{"responses_websocket_enabled":true}',
    }
    const user = userEvent.setup()
    render(<ConfigurationHarness currentRow={fixture.channel} />)
    await screen.findByDisplayValue('Existing channel')
    const requestTab = screen.getByRole('tab', { name: /Request & Response/ })
    expect(requestTab).toHaveAccessibleName(/Configured/)
    expect(
      screen.getByRole('tab', { name: /Other Settings/ })
    ).not.toHaveAccessibleName(/Configured/)
    await user.click(requestTab)
    await user.click(screen.getByRole('button', { name: 'Request processing' }))
    const toggle = screen.getByRole('switch', {
      name: 'Enable Responses WebSocket',
    })
    expect(toggle).toBeChecked()
    await user.click(toggle)
    expect(toggle).not.toBeChecked()
    expect(requestTab).not.toHaveAccessibleName(/Configured/)
  }
)

test.each([
  [58, true],
  [1, false],
])(
  'provider %s explains the native-route limit under the Responses WebSocket toggle: %s',
  async (type, shown) => {
    fixture.channel = { ...fixture.channel, type }
    const user = userEvent.setup()
    render(<ConfigurationHarness currentRow={fixture.channel} />)
    await screen.findByDisplayValue('Existing channel')
    await user.click(screen.getByRole('tab', { name: /Request & Response/ }))
    await user.click(screen.getByRole('button', { name: 'Request processing' }))
    expect(
      screen.getByRole('switch', { name: 'Enable Responses WebSocket' })
    ).toBeVisible()
    const note = screen.queryByText(
      /applies only to \/v1\/responses routes without protocol conversion/
    )
    if (shown) {
      expect(note).toBeVisible()
    } else {
      expect(note).not.toBeInTheDocument()
    }
  }
)

test('configuration from fields unsupported by the selected provider stays unmarked', async () => {
  fixture.channel = {
    ...fixture.channel,
    type: 61,
    setting:
      '{"task_plugin_key":"video-a","force_format":true,"responses_websocket_enabled":true}',
    settings:
      '{"allow_speed":true,"allow_service_tier":true,"upstream_model_update_check_enabled":true,"ollama_openai_chat":true}',
  }
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  expect(
    screen.getByRole('tab', { name: /Request & Response/ })
  ).not.toHaveAccessibleName(/Configured/)
  expect(
    screen.getByRole('tab', { name: /Other Settings/ })
  ).not.toHaveAccessibleName(/Configured/)
  expect(
    screen.queryByRole('switch', {
      name: 'Use OpenAI-compatible Ollama chat API',
    })
  ).not.toBeInTheDocument()
})

test('an Ollama channel marks a saved OpenAI-compatible chat setting in Request & Response and saves the toggled value', async () => {
  fixture.channel = {
    ...fixture.channel,
    type: CHANNEL_TYPE_OLLAMA,
    settings: '{"ollama_openai_chat":true}',
  }
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  const requestTab = screen.getByRole('tab', { name: /Request & Response/ })
  expect(requestTab).toHaveAccessibleName(/Configured/)
  await user.click(requestTab)
  await user.click(screen.getByRole('button', { name: 'Request processing' }))
  const toggle = screen.getByRole('switch', {
    name: 'Use OpenAI-compatible Ollama chat API',
  })
  expect(toggle).toBeChecked()
  await user.click(toggle)
  expect(toggle).not.toBeChecked()
  expect(requestTab).not.toHaveAccessibleName(/Configured/)
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  const payload = put.mock.calls[0]?.[1] as { settings: string }
  expect(JSON.parse(payload.settings)).toMatchObject({
    ollama_openai_chat: false,
  })
})

test('a saved upstream TLS verification skip marks Other Settings and turning it off saves the setting without it', async () => {
  fixture.channel = {
    ...fixture.channel,
    setting: '{"tls_insecure_skip_verify":true}',
  }
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  const otherTab = screen.getByRole('tab', { name: /Other Settings/ })
  expect(otherTab).toHaveAccessibleName(/Configured/)
  await user.click(otherTab)
  const toggle = screen.getByRole('switch', {
    name: 'Skip Upstream TLS Verification',
  })
  expect(toggle).toBeChecked()
  await user.click(toggle)
  expect(toggle).not.toBeChecked()
  expect(otherTab).not.toHaveAccessibleName(/Configured/)
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  const payload = put.mock.calls[0]?.[1] as { setting: string }
  expect(JSON.parse(payload.setting)).not.toHaveProperty(
    'tls_insecure_skip_verify'
  )
})

test('turning on the upstream TLS verification skip saves it in the channel setting', async () => {
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('tab', { name: /Other Settings/ }))
  const toggle = screen.getByRole('switch', {
    name: 'Skip Upstream TLS Verification',
  })
  expect(toggle).not.toBeChecked()
  await user.click(toggle)
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  const payload = put.mock.calls[0]?.[1] as { setting: string }
  expect(JSON.parse(payload.setting)).toMatchObject({
    tls_insecure_skip_verify: true,
  })
})

test('an invalid edit switches categories and replaces configured styling with the field error', async () => {
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('tab', { name: /Other Settings/ }))
  fireEvent.change(screen.getByLabelText('Proxy Address'), {
    target: { value: 'invalid-proxy' },
  })
  await user.click(screen.getByRole('tab', { name: /Connection & Models/ }))
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() =>
    expect(screen.getByLabelText('Proxy Address')).toHaveFocus()
  )
  expect(
    screen.getByRole('tab', { name: /Other Settings/ })
  ).toHaveAccessibleName(/Error/)
  const block = screen.getByRole('group', { name: 'Channel Extra Settings' })
  expect(within(block).getByRole('img', { name: 'Error' })).toBeVisible()
  expect(
    within(block).queryByRole('img', { name: 'Configured' })
  ).not.toBeInTheDocument()
  expect(block).toHaveClass('border-destructive/50')
  fireEvent.change(screen.getByLabelText('Proxy Address'), {
    target: { value: '' },
  })
  await waitFor(() =>
    expect(
      within(block).queryByRole('img', { name: 'Error' })
    ).not.toBeInTheDocument()
  )
  expect(
    within(block).queryByRole('img', { name: 'Configured' })
  ).not.toBeInTheDocument()
})
