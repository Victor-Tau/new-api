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
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { CPR_DEFAULT_ROUTES } from '../../lib/advanced-custom'
import { AdvancedCustomEditorDialog } from '../dialogs/advanced-custom-editor-dialog'
import { originalAuth, fixture } from './channel-configuration-fixture'
import { ConfigurationHarness } from './channel-configuration-harness'

test('the model list tab saves a Codex upstream path alongside the OpenAI list route', async () => {
  const openAIModels = {
    incoming_path: '/v1/models',
    upstream_path: '/openai-models',
    converter: 'none',
  }
  const save = vi.fn()
  const user = userEvent.setup()
  render(
    <AdvancedCustomEditorDialog
      open
      value={JSON.stringify({ advanced_routes: [openAIModels] })}
      onOpenChange={vi.fn()}
      onSave={save}
    />
  )

  const modelListTab = screen.getByRole('tab', { name: /Model List/ })
  modelListTab.focus()
  await user.keyboard('{Enter}')
  expect(modelListTab).toHaveAttribute('aria-selected', 'true')
  const codexCatalog = within(
    screen.getByRole('region', { name: 'Codex model catalog' })
  )
  await user.click(
    codexCatalog.getByRole('button', { name: 'Add management route' })
  )
  const upstream = codexCatalog.getByRole('textbox')
  await user.clear(upstream)
  await user.type(upstream, '/v1/models')
  await user.click(screen.getByRole('button', { name: 'Save changes' }))

  expect(JSON.parse(save.mock.calls[0][0]).advanced_routes).toEqual([
    expect.objectContaining(openAIModels),
    expect.objectContaining({
      incoming_path: '/v1/codex/models',
      upstream_path: '/v1/models',
      converter: 'none',
    }),
  ])
})

test('CPR edits discover only from the bound profile and protect saved credentials', async () => {
  fixture.channel = {
    ...fixture.channel,
    type: 65,
    settings: '{"cpr":{"profile":"east"}}',
  }
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true, data: ['preview-model'] } })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  const profile = await screen.findByDisplayValue('east')
  await user.click(screen.getByRole('button', { name: 'Fetch from Upstream' }))
  expect(
    await screen.findByRole('checkbox', { name: 'preview-model' })
  ).toBeVisible()
  expect(post).toHaveBeenCalledWith(
    '/api/channel/fetch_models',
    expect.objectContaining({
      type: 65,
      channel_id: 42,
      base_url: 'https://saved.example',
      cpr_profile: 'east',
      advanced_custom: CPR_DEFAULT_ROUTES,
      header_override: undefined,
      proxy: undefined,
    }),
    expect.anything()
  )
  fireEvent.change(profile, { target: { value: 'west' } })
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  expect(
    await screen.findByText('Changing the CPR target requires a new key')
  ).toBeVisible()
  expect(put).not.toHaveBeenCalled()
})

test('switching to CPR clears the previous provider credential and address', async () => {
  const user = userEvent.setup()
  render(<ConfigurationHarness />)
  await user.click(screen.getByRole('option', { name: /^OpenAI / }))
  fireEvent.change(screen.getByLabelText('API Key *'), {
    target: { value: 'old-key' },
  })
  fireEvent.change(screen.getByLabelText(/Base URL/), {
    target: { value: 'https://old.example' },
  })
  await user.click(screen.getByRole('button', { name: 'Change provider' }))
  await user.click(screen.getByRole('option', { name: /^Codex Proxy RS / }))
  expect(screen.getByLabelText('API Key *')).toHaveValue('')
  expect(screen.getByLabelText(/Base URL/)).toHaveValue('')
  expect(screen.getByRole('combobox', { name: 'Transport mode' })).toHaveValue(
    'Direct over Mesh'
  )
  await user.click(screen.getByRole('button', { name: 'Configure routes' }))
  const routes = within(
    await screen.findByRole('dialog', { name: 'Advanced Custom Routes' })
  )
  expect(routes.getByText('/v1/alpha/search')).toBeVisible()
  expect(routes.getByText('/v1/chat/completions')).toBeVisible()
  expect(routes.getByText('/v1/responses')).toBeVisible()
  expect(routes.queryByRole('tab', { name: /Balance Query/ })).toBeNull()
  expect(routes.queryByRole('switch', { name: 'CPR protection' })).toBeNull()
  expect(
    routes.queryByRole('switch', { name: 'Zstd request compression' })
  ).toBeNull()
  expect(routes.queryByDisplayValue('Authorization')).toBeNull()
  await user.click(routes.getByRole('tab', { name: /Model List/ }))
  expect(routes.getByDisplayValue('/v1/models')).toBeVisible()
  expect(
    routes.queryByRole('region', { name: 'Codex model catalog' })
  ).toBeNull()
})

test('CPR rejects other origins, keeps edits when a warning is cancelled and only applies confirmed routes', async () => {
  const save = vi.fn()
  const user = userEvent.setup()
  render(
    <AdvancedCustomEditorDialog
      open
      cprOrigin='https://saved.example'
      value={CPR_DEFAULT_ROUTES}
      onOpenChange={vi.fn()}
      onSave={save}
    />
  )
  const path = await screen.findByDisplayValue('/v1/responses')
  const submit = screen.getByRole('button', { name: 'Save changes' })
  fireEvent.change(path, { target: { value: 'https://other.example/forward' } })
  await user.click(submit)
  expect(screen.queryByRole('alertdialog')).toBeNull()
  expect(save).not.toHaveBeenCalled()
  fireEvent.change(path, { target: { value: '/custom/forward' } })
  await user.click(submit)
  const warning = await screen.findByRole('alertdialog', {
    name: 'Change CPR routes?',
  })
  expect(save).not.toHaveBeenCalled()
  await user.click(within(warning).getByRole('button', { name: 'Cancel' }))
  expect(path).toHaveValue('/custom/forward')
  expect(save).not.toHaveBeenCalled()
  await user.click(submit)
  await user.click(
    within(await screen.findByRole('alertdialog')).getByRole('button', {
      name: 'Apply changes',
    })
  )
  expect(save).toHaveBeenCalledTimes(1)
  expect(JSON.parse(save.mock.calls[0][0]).advanced_routes[0]).toEqual({
    incoming_path: '/v1/responses',
    upstream_path: '/custom/forward',
    converter: 'none',
    auth: { type: 'header', name: 'Authorization', value: 'Bearer {api_key}' },
  })
})

test('removing the model list route disables discovery and upstream checks for this CPR channel', async () => {
  fixture.channel = {
    ...fixture.channel,
    type: 65,
    settings:
      '{"cpr":{"profile":"east"},"upstream_model_update_check_enabled":true}',
  }
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('east')
  await user.click(screen.getByRole('button', { name: 'Configure routes' }))
  const routes = within(
    await screen.findByRole('dialog', { name: 'Advanced Custom Routes' })
  )
  await user.click(routes.getByRole('tab', { name: /Model List/ }))
  await user.click(
    within(routes.getByRole('region', { name: 'OpenAI Models' })).getByRole(
      'button',
      { name: 'Delete' }
    )
  )
  await user.click(routes.getByRole('button', { name: 'Save changes' }))
  await user.click(
    within(await screen.findByRole('alertdialog')).getByRole('button', {
      name: 'Apply changes',
    })
  )
  expect(
    screen.queryByRole('button', { name: 'Fetch from Upstream' })
  ).toBeNull()
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  const payload = put.mock.calls[0]?.[1] as { settings: string }
  const settings = JSON.parse(payload.settings)
  expect(settings.advanced_custom.advanced_routes).toHaveLength(3)
  expect(settings.upstream_model_update_check_enabled).toBe(false)
})

test('advanced custom edits preview draft connection settings with the saved key', async () => {
  fixture.channel = {
    ...fixture.channel,
    type: 58,
    settings: JSON.stringify({
      advanced_custom: {
        advanced_routes: [
          {
            incoming_path: '/v1/models',
            upstream_path: '/v1/models',
            converter: 'none',
          },
        ],
      },
    }),
  }
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true, data: ['preview-model'] } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  fireEvent.change(screen.getByDisplayValue('https://saved.example'), {
    target: { value: 'https://draft.example' },
  })
  fireEvent.change(screen.getByLabelText('API Key *'), {
    target: { value: 'unsaved-key' },
  })
  await user.click(screen.getByRole('button', { name: 'Fetch from Upstream' }))
  expect(
    await screen.findByRole('checkbox', { name: 'preview-model' })
  ).toBeVisible()
  expect(post).toHaveBeenCalledWith(
    '/api/channel/fetch_models',
    expect.objectContaining({
      type: 58,
      channel_id: 42,
      base_url: 'https://draft.example',
      key: undefined,
    }),
    expect.anything()
  )
  expect(api.get).not.toHaveBeenCalledWith(
    '/api/channel/fetch_models/42',
    expect.anything()
  )
})

function setOperatorWithoutSensitiveWrite() {
  useAuthStore.setState({
    auth: {
      ...originalAuth,
      user: {
        id: 10,
        username: 'operator',
        role: ROLE.ADMIN,
        permissions: {
          admin_permissions: {
            channel: { read: true, write: true, operate: true },
          },
        },
      },
    },
  })
}

test('editing CPR loads the saved headers and saves only the selected names', async () => {
  fixture.channel = {
    ...fixture.channel,
    type: 65,
    settings: JSON.stringify({
      cpr: { profile: 'east', forward_headers: ['thread-id', 'user-agent'] },
    }),
  }
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('east')
  const headers = within(
    screen.getByRole('group', { name: 'Forward selected request headers' })
  )
  const thread = headers.getByRole('checkbox', { name: 'Thread-Id' })
  expect(thread).toBeChecked()
  expect(headers.getByRole('checkbox', { name: 'User-Agent' })).toBeChecked()
  await user.click(thread)
  await user.click(headers.getByRole('checkbox', { name: 'Session-Id' }))
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalledOnce())
  const payload = put.mock.calls[0]?.[1] as {
    settings: string
    header_override: string
  }
  expect(JSON.parse(payload.settings).cpr).toMatchObject({
    profile: 'east',
    forward_headers: ['session-id', 'user-agent'],
  })
  expect(payload.header_override).toBe('')
})

test('editing CPR headers requires sensitive write permission', async () => {
  setOperatorWithoutSensitiveWrite()
  fixture.channel = {
    ...fixture.channel,
    type: 65,
    settings: JSON.stringify({
      cpr: { profile: 'east', forward_headers: ['x-session-id'] },
    }),
  }
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('east')
  const headers = within(
    screen.getByRole('group', { name: 'Forward selected request headers' })
  )
  for (const checkbox of headers.getAllByRole('checkbox')) {
    expect(checkbox).toHaveAttribute('aria-disabled', 'true')
  }
  await user.click(headers.getByRole('checkbox', { name: 'User-Agent' }))
  await user.click(headers.getByText('X-Session-Id'))
  expect(
    headers.getByRole('checkbox', { name: 'User-Agent' })
  ).not.toBeChecked()
  expect(headers.getByRole('checkbox', { name: 'X-Session-Id' })).toBeChecked()
})

test('an operator without sensitive write permission can discover saved models and update routing', async () => {
  setOperatorWithoutSensitiveWrite()
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  expect(screen.getByRole('button', { name: 'Change provider' })).toBeDisabled()
  expect(screen.getByLabelText('API Key *')).toBeDisabled()
  const quick = within(screen.getByRole('group', { name: 'Quick options' }))
  for (const name of [
    'Pass Through Body',
    'Detect model updates',
    'Responses WebSocket',
  ]) {
    const toggle = quick.getByRole('switch', { name })
    expect(toggle).toHaveAttribute('aria-disabled', 'true')
    await user.click(toggle)
    expect(toggle).not.toBeChecked()
  }
  expect(
    quick.getByRole('switch', { name: 'Auto-disable channel' })
  ).not.toHaveAttribute('aria-disabled', 'true')
  await user.click(screen.getByRole('button', { name: 'Fetch from Upstream' }))
  expect(
    await screen.findByRole('checkbox', { name: 'upstream-model' })
  ).toBeVisible()
  await user.click(screen.getByRole('tab', { name: /Request & Response/ }))
  await user.click(screen.getByRole('button', { name: 'Request processing' }))
  await user.click(screen.getByRole('button', { name: 'Force service tier' }))
  const thinking = screen.getByRole('switch', { name: 'Thinking to Content' })
  expect(thinking).toHaveAttribute('aria-disabled', 'true')
  const sse = screen.getByRole('checkbox', { name: 'Streaming (SSE)' })
  await user.click(sse)
  expect(sse).not.toBeChecked()
  const allowlist = screen.getByRole('radio', { name: 'Whitelist' })
  await user.click(allowlist)
  expect(allowlist).not.toBeChecked()
  const scope = screen.getByRole('radio', { name: 'All models' })
  await user.click(scope)
  expect(scope).not.toBeChecked()
  expect(
    screen.queryByRole('combobox', { name: 'Service Tier' })
  ).not.toBeInTheDocument()
  await user.click(thinking)
  expect(thinking).not.toBeChecked()
  await user.click(screen.getByRole('tab', { name: /Other Settings/ }))
  expect(screen.getByLabelText('Proxy Address')).toBeDisabled()
  await user.click(screen.getByRole('tab', { name: /Routing & Mapping/ }))
  fireEvent.change(screen.getByLabelText('Priority'), {
    target: { value: '8' },
  })
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  expect(put.mock.calls[0]?.[1]).toMatchObject({ id: 42, priority: 8 })
  expect(put.mock.calls[0]?.[1]).not.toHaveProperty('setting')
  expect(put.mock.calls[0]?.[1]).not.toHaveProperty('key')
})

test('native HTTPS routes save, reload and disable CPR protection', async () => {
  const save = vi.fn()
  const user = userEvent.setup()
  const editor = (value: string) => (
    <AdvancedCustomEditorDialog
      open
      value={value}
      onOpenChange={vi.fn()}
      onSave={save}
    />
  )
  const initial = JSON.stringify({
    advanced_routes: [
      {
        incoming_path: '/v1/responses',
        upstream_path: 'https://example.invalid/v1/responses',
        converter: 'none',
      },
    ],
  })
  const first = render(editor(initial))
  const toggle = () => screen.getByRole('switch', { name: 'CPR protection' })
  const zstd = () =>
    screen.getByRole('switch', { name: 'Zstd request compression' })
  expect(zstd()).toHaveAttribute('aria-disabled', 'true')
  expect(toggle()).not.toBeChecked()
  toggle().focus()
  await user.keyboard(' ')
  expect(zstd()).not.toBeChecked()
  await user.click(zstd())
  await user.click(screen.getByRole('button', { name: 'Save changes' }))
  const saved = save.mock.calls[0][0]
  expect(JSON.parse(saved).cpr_zstd).toBe(true)
  expect(JSON.parse(saved).advanced_routes[0]).toMatchObject({
    cpr_transport: true,
  })
  first.unmount()
  render(editor(saved))
  expect(toggle()).toBeChecked()
  expect(zstd()).toBeChecked()
  await user.click(zstd())
  expect(toggle()).toBeChecked()
  await user.click(zstd())
  await user.click(toggle())
  expect(zstd()).not.toBeChecked()
  expect(zstd()).toHaveAttribute('aria-disabled', 'true')
  await user.click(screen.getByRole('button', { name: 'Save changes' }))
  expect(JSON.parse(save.mock.calls[1][0])).toEqual(JSON.parse(initial))
  await user.click(toggle())
  await user.clear(
    screen.getByDisplayValue('https://example.invalid/v1/responses')
  )
  expect(toggle()).not.toBeChecked()
  expect(toggle()).toHaveAttribute('aria-disabled', 'true')
  await user.click(toggle())
  expect(toggle()).not.toBeChecked()
})

test('Alpha Search protection saves independently and never enables Zstd', async () => {
  const save = vi.fn()
  const user = userEvent.setup()
  const route = {
    incoming_path: '/v1/alpha/search',
    upstream_path: 'https://example.invalid/v1/alpha/search',
    converter: 'none',
  }
  render(
    <AdvancedCustomEditorDialog
      open
      value={JSON.stringify({ advanced_routes: [route] })}
      onOpenChange={vi.fn()}
      onSave={save}
    />
  )
  await user.click(screen.getByRole('switch', { name: 'CPR protection' }))
  expect(
    screen.getByRole('switch', { name: 'Zstd request compression' })
  ).toHaveAttribute('aria-disabled', 'true')
  await user.click(screen.getByRole('button', { name: 'Save changes' }))
  expect(JSON.parse(save.mock.calls[0][0])).toEqual({
    advanced_routes: [{ ...route, cpr_transport: true }],
  })
})
