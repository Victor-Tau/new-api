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

import type { RequestPluginInstance } from '@/features/task-plugins/types'
import { api } from '@/lib/api'
import * as selectedSite from '@/lib/site'

import type { TaskPluginOption } from '../../api'
import { channelSchema } from '../../types'
import { plugins, fixture } from './channel-configuration-fixture'
import { ConfigurationHarness } from './channel-configuration-harness'

test('channel request processing plugins save in their order and a deleted instance stays removable', async () => {
  const instance = (id: string, name: string): RequestPluginInstance => ({
    id,
    name,
    plugin: 'request-filter',
    enabled: true,
    global: false,
    groups: [],
    models: [],
    config: {},
  })
  fixture.requestPluginInstances = [
    instance('rp_aaaa1111', 'Block secrets'),
    instance('rp_bbbb2222', 'VIP filter'),
  ]
  fixture.channel = {
    ...fixture.channel,
    setting: JSON.stringify({
      request_plugins: ['rp_gone0000', 'rp_aaaa1111'],
    }),
  }
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('tab', { name: /Request & Response/ }))
  await user.click(screen.getByRole('button', { name: 'Override Rules' }))

  expect(
    screen.getByText(
      'Rules for all channels are set on the Request processing page'
    )
  ).toBeVisible()
  expect(screen.queryByRole('link', { name: /Request processing/ })).toBeNull()
  const field = screen.getByRole('group', {
    name: 'Request processing plugins',
  })
  expect(await within(field).findByText('Deleted')).toBeVisible()
  const items = within(field).getAllByRole('listitem')
  expect(items[0]).toHaveTextContent('rp_gone0000')
  expect(items[0]).toHaveTextContent('Deleted')
  expect(items[1]).toHaveTextContent('Block secrets')
  expect(
    within(screen.getByRole('group', { name: 'Override Rules' })).getByRole(
      'img',
      { name: 'Configured' }
    )
  ).toBeVisible()

  await user.click(
    within(field).getByRole('button', { name: 'Remove rp_gone0000' })
  )
  await user.click(
    within(field).getByRole('combobox', { name: 'Add an instance' })
  )
  await user.click(await screen.findByRole('option', { name: /VIP filter/ }))
  await user.click(
    within(field).getByRole('button', { name: 'Move VIP filter up' })
  )
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))

  await waitFor(() => expect(put).toHaveBeenCalled())
  const payload = put.mock.calls[0]?.[1] as { setting: string }
  expect(JSON.parse(payload.setting).request_plugins).toEqual([
    'rp_bbbb2222',
    'rp_aaaa1111',
  ])
})

test('a New API channel binds upstream task plugins and publishes their models', async () => {
  const channel = channelSchema.parse({
    ...fixture.channel,
    type: 60,
    base_url: 'https://gateway.example',
    models: 'gpt-5',
    setting: JSON.stringify({ task_extend_plugin_keys: ['video-a'] }),
  })
  const originalGet = vi.mocked(api.get).getMockImplementation()
  vi.mocked(api.get).mockImplementation(async (url, config) => {
    if (url === '/api/channel/42') {
      return { data: { success: true, data: channel } }
    }
    return originalGet?.(url, config)
  })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={channel} />)
  const extensions = within(
    await screen.findByRole('group', { name: 'Plugin extensions' })
  )
  expect(
    extensions.getByRole('button', { name: 'Video A Selected 0 / 1' })
  ).toBeVisible()
  expect(
    extensions.queryByRole('button', { name: /^Video B/ })
  ).not.toBeInTheDocument()

  const selector = screen.getByRole('combobox', {
    name: 'Select the task plugins installed on the upstream gateway',
  })
  await user.click(selector)
  expect(
    screen.queryByRole('option', { name: /^No Address/ })
  ).not.toBeInTheDocument()
  await user.click(screen.getByRole('option', { name: /^Video B/ }))
  await user.keyboard('{Escape}')
  expect(
    extensions.getByRole('button', { name: 'Video B Selected 1 / 1' })
  ).toBeVisible()
  expect(screen.getByRole('button', { name: 'video-b-1' })).toBeVisible()

  await user.click(selector)
  await user.click(screen.getByRole('option', { name: /^Video A/ }))
  await user.keyboard('{Escape}')
  expect(
    extensions.queryByRole('button', { name: /^Video A/ })
  ).not.toBeInTheDocument()
  expect(screen.getByRole('button', { name: 'gpt-5' })).toBeVisible()

  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  const payload = put.mock.calls[0]?.[1] as {
    setting?: string
    models?: string
  }
  const setting = JSON.parse(payload.setting ?? '{}')
  expect(setting).toMatchObject({ task_extend_plugin_keys: ['video-b'] })
  expect(setting).not.toHaveProperty('task_plugin_key')
  expect(payload.models?.split(',').sort()).toEqual(['gpt-5', 'video-b-1'])
})

const loginPlugin: TaskPluginOption = {
  key: 'acct',
  name: 'Account Plugin',
  icon: 'text:AP',
  baseUrl: 'https://acct.example',
  models: ['acct-model'],
  task: false,
  provider: true,
  login: true,
  refresh: true,
}

const redirectStart = {
  data: {
    success: true,
    data: {
      flow: 'flow-1',
      step: { type: 'redirect', url: 'https://vendor.example/authorize' },
    },
  },
}

test('a login plugin saves without a key, then logs in on the new channel', async () => {
  fixture.pluginOptions = [...plugins, loginPlugin]
  const post = vi.spyOn(api, 'post').mockImplementation(async (url) => {
    if (url === '/api/channel') {
      return { data: { success: true, message: '', data: { ids: [77] } } }
    }
    if (url === '/api/channel/77/plugin_login') return redirectStart
    throw new Error(`Unexpected POST ${url}`)
  })
  const user = userEvent.setup()
  render(<ConfigurationHarness />)
  // A key and batch mode left over from another provider must not be sent.
  await user.click(await screen.findByRole('option', { name: /Video A/ }))
  await user.click(screen.getByRole('combobox', { name: 'Add Mode' }))
  await user.click(
    screen.getByRole('option', { name: 'Batch Add (one key per line)' })
  )
  fireEvent.change(screen.getByLabelText('API Key *'), {
    target: { value: 'left-over' },
  })
  await user.click(screen.getByRole('button', { name: 'Change provider' }))
  await user.click(
    screen.getByRole('option', { name: /^Account Plugin Plugin/ })
  )

  expect(screen.queryByLabelText('API Key *')).not.toBeInTheDocument()
  expect(
    screen.getByText(
      'This channel signs in with a provider account. Save the channel, then log in.'
    )
  ).toBeVisible()
  const addMode = screen.getByRole('combobox', { name: 'Add Mode' })
  expect(addMode).toHaveTextContent('Single Key')
  await user.click(addMode)
  expect(
    screen.queryByRole('option', { name: 'Batch Add (one key per line)' })
  ).not.toBeInTheDocument()
  expect(
    screen.getByRole('option', {
      name: 'Multi-Key Mode (multiple keys, one channel)',
    })
  ).toBeVisible()
  await user.keyboard('{Escape}')

  await user.click(screen.getByRole('button', { name: 'Save and log in' }))
  const dialog = await screen.findByRole('dialog', {
    name: 'Log in to Account Plugin',
  })
  expect(post).toHaveBeenNthCalledWith(
    1,
    '/api/channel',
    expect.objectContaining({
      mode: 'single',
      channel: expect.objectContaining({ type: 61, key: null }),
    }),
    expect.anything()
  )
  const payload = post.mock.calls[0]?.[1] as { channel: { setting: string } }
  expect(JSON.parse(payload.channel.setting).task_plugin_key).toBe('acct')
  expect(
    await within(dialog).findByRole('link', { name: 'Open sign-in page' })
  ).toBeVisible()
  expect(post).toHaveBeenNthCalledWith(
    2,
    '/api/channel/77/plugin_login',
    { key_index: null },
    expect.anything()
  )
  expect(
    screen.queryByRole('button', { name: 'Save and log in' })
  ).not.toBeInTheDocument()
  await waitFor(() =>
    expect(dialog.contains(document.activeElement)).toBe(true)
  )
})

test('editing a login plugin channel lists its credentials and logs in again on one line', async () => {
  fixture.pluginOptions = [...plugins, loginPlugin]
  fixture.channel = {
    ...fixture.channel,
    type: 61,
    setting: '{"task_plugin_key":"acct"}',
  }
  const originalGet = vi.mocked(api.get).getMockImplementation()
  vi.mocked(api.get).mockImplementation(async (url, config) => {
    if (url === '/api/channel/42/plugin_credentials') {
      return {
        data: {
          success: true,
          data: {
            items: [
              {
                index: 0,
                label: 'user@example.com',
                account_id: 'acct_1',
                expires_at: 1_900_000_000,
                needs_login: true,
              },
            ],
          },
        },
      }
    }
    return originalGet?.(url, config)
  })
  const post = vi.spyOn(api, 'post').mockResolvedValue(redirectStart)
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)

  expect(await screen.findByText('user@example.com')).toBeVisible()
  expect(screen.getByText('Needs login')).toBeVisible()
  expect(screen.getByText(/^Account ID: acct_1/)).toBeVisible()
  expect(screen.queryByLabelText('API Key *')).not.toBeInTheDocument()
  expect(screen.getByRole('button', { name: 'Switch account' })).toBeVisible()

  await user.click(screen.getByRole('button', { name: 'Log in again' }))
  expect(
    await screen.findByRole('dialog', {
      name: 'Log in again to Account Plugin',
    })
  ).toBeVisible()
  expect(post).toHaveBeenCalledWith(
    '/api/channel/42/plugin_login',
    { key_index: 0 },
    expect.anything()
  )
})

const firstAccount = {
  index: 0,
  label: 'first@example.com',
  account_id: 'acct_1',
}
const secondAccount = {
  index: 1,
  label: 'second@example.com',
  account_id: 'acct_2',
}

/** Serves the channel's credential list as it is when the panel asks. */
function servePluginCredentials(items: () => (typeof firstAccount)[]) {
  const originalGet = vi.mocked(api.get).getMockImplementation()
  vi.mocked(api.get).mockImplementation(async (url, config) => {
    if (url === '/api/channel/42/plugin_credentials') {
      return { data: { success: true, data: { items: items() } } }
    }
    return originalGet?.(url, config)
  })
}

test('adding an account to a single-key login channel shows it as a multi-key channel', async () => {
  fixture.pluginOptions = [...plugins, loginPlugin]
  fixture.channel = {
    ...fixture.channel,
    type: 61,
    setting: '{"task_plugin_key":"acct"}',
  }
  let credentials = [firstAccount]
  servePluginCredentials(() => credentials)
  const post = vi.spyOn(api, 'post').mockImplementation(async (url) => {
    if (url !== '/api/channel/42/plugin_login') {
      throw new Error(`Unexpected POST ${url}`)
    }
    // The server keeps the first account and turns the channel multi-key.
    credentials = [firstAccount, secondAccount]
    fixture.channel = {
      ...fixture.channel,
      channel_info: {
        ...fixture.channel.channel_info,
        is_multi_key: true,
        multi_key_size: 2,
        multi_key_mode: 'random',
      },
    }
    return {
      data: {
        success: true,
        data: {
          flow: 'flow-1',
          step: { type: 'done', credential: secondAccount },
        },
      },
    }
  })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  expect(await screen.findByText('first@example.com')).toBeVisible()
  expect(screen.getByRole('button', { name: 'Switch account' })).toBeVisible()
  expect(
    screen.queryByRole('combobox', { name: 'Multi-Key Strategy' })
  ).not.toBeInTheDocument()

  await user.click(screen.getByRole('button', { name: 'Add account' }))
  const dialog = await screen.findByRole('dialog', {
    name: 'Log in to Account Plugin',
  })
  expect(await within(dialog).findByText('Logged in')).toBeVisible()
  expect(post).toHaveBeenCalledWith(
    '/api/channel/42/plugin_login',
    { add: true },
    expect.anything()
  )
  await user.click(within(dialog).getByRole('button', { name: 'Done' }))

  await waitFor(() =>
    expect(
      screen.getAllByRole('button', { name: 'Log in again' })
    ).toHaveLength(2)
  )
  expect(screen.getByText('second@example.com')).toBeVisible()
  expect(
    screen.getByRole('combobox', { name: 'Multi-Key Strategy' })
  ).toHaveTextContent('Random')
  expect(
    screen.queryByRole('button', { name: 'Switch account' })
  ).not.toBeInTheDocument()
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Add account' })).toHaveFocus()
  )
})

test.each([
  {
    channel: 'a multi-key channel',
    multiKey: true,
    items: [firstAccount, secondAccount],
    action: 'Add account',
  },
  {
    channel: 'a channel without a credential',
    multiKey: false,
    items: [],
    action: 'Log in',
  },
])('$channel offers only $action and logs in a new credential', async (row) => {
  fixture.pluginOptions = [...plugins, loginPlugin]
  fixture.channel = {
    ...fixture.channel,
    type: 61,
    setting: '{"task_plugin_key":"acct"}',
    channel_info: {
      ...fixture.channel.channel_info,
      is_multi_key: row.multiKey,
      multi_key_size: row.items.length,
    },
  }
  servePluginCredentials(() => row.items)
  const post = vi.spyOn(api, 'post').mockResolvedValue(redirectStart)
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)

  const action = await screen.findByRole('button', { name: row.action })
  await waitFor(() => expect(action).toBeEnabled())
  for (const other of ['Log in', 'Switch account', 'Add account']) {
    if (other === row.action) continue
    expect(
      screen.queryByRole('button', { name: other })
    ).not.toBeInTheDocument()
  }
  await user.click(action)
  expect(
    await screen.findByRole('dialog', { name: 'Log in to Account Plugin' })
  ).toBeVisible()
  expect(post).toHaveBeenCalledWith(
    '/api/channel/42/plugin_login',
    { key_index: null },
    expect.anything()
  )
})

test('a login plugin picked while editing waits for the save before logging in', async () => {
  fixture.pluginOptions = [...plugins, loginPlugin]
  fixture.channel = {
    ...fixture.channel,
    type: 61,
    setting: '{"task_plugin_key":"video-a"}',
  }
  const post = vi.spyOn(api, 'post')
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  const providerControl = await screen.findByRole('button', {
    name: 'Change provider',
  })
  await user.click(await within(providerControl).findByText('Video A'))
  await user.click(
    screen.getByRole('option', { name: /^Account Plugin Plugin/ })
  )
  expect(
    screen.getByText(
      'This channel signs in with a provider account. Save the channel, then log in.'
    )
  ).toBeVisible()
  expect(
    screen.queryByRole('button', { name: 'Log in' })
  ).not.toBeInTheDocument()
  expect(post).not.toHaveBeenCalled()
})

test('a task-only plugin that exports login logs in instead of taking a key', async () => {
  fixture.pluginOptions = [
    ...plugins,
    { ...loginPlugin, task: true, provider: false },
  ]
  const user = userEvent.setup()
  render(<ConfigurationHarness />)
  await user.click(
    await screen.findByRole('option', { name: /^Account Plugin Plugin/ })
  )

  expect(screen.queryByLabelText('API Key *')).not.toBeInTheDocument()
  expect(
    screen.getByText(
      'This channel signs in with a provider account. Save the channel, then log in.'
    )
  ).toBeVisible()
  expect(screen.getByRole('button', { name: 'Save and log in' })).toBeVisible()
})

test('a provider plugin without login keeps the API key input', async () => {
  fixture.pluginOptions = [...plugins, { ...loginPlugin, login: false }]
  const user = userEvent.setup()
  render(<ConfigurationHarness />)
  await user.click(
    await screen.findByRole('option', { name: /^Account Plugin Plugin/ })
  )

  expect(screen.getByLabelText('API Key *')).toBeVisible()
  expect(screen.getByRole('button', { name: 'Create Channel' })).toBeVisible()
  expect(
    screen.queryByRole('button', { name: 'Save and log in' })
  ).not.toBeInTheDocument()
})

test('a provider plugin channel fetches its models through the plugin', async () => {
  fixture.pluginOptions = [...plugins, { ...loginPlugin, login: false }]
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true, data: ['acct-upstream'] } })
  const user = userEvent.setup()
  render(<ConfigurationHarness />)
  await user.click(
    await screen.findByRole('option', { name: /^Account Plugin Plugin/ })
  )
  fireEvent.change(screen.getByLabelText('API Key *'), {
    target: { value: 'sk-draft' },
  })
  await user.click(screen.getByRole('button', { name: 'Fetch from Upstream' }))

  expect(
    await screen.findByRole('checkbox', { name: 'acct-upstream' })
  ).toBeVisible()
  expect(post).toHaveBeenCalledWith(
    '/api/channel/fetch_models',
    expect.objectContaining({
      type: 61,
      task_plugin_key: 'acct',
      key: 'sk-draft',
    }),
    expect.anything()
  )
})

test('a login plugin channel fetches models once it is saved', async () => {
  fixture.pluginOptions = [...plugins, loginPlugin]
  const user = userEvent.setup()
  const view = render(<ConfigurationHarness />)
  await user.click(
    await screen.findByRole('option', { name: /^Account Plugin Plugin/ })
  )
  expect(
    screen.queryByRole('button', { name: 'Fetch from Upstream' })
  ).not.toBeInTheDocument()
  view.unmount()

  fixture.channel = {
    ...fixture.channel,
    type: 61,
    setting: '{"task_plugin_key":"acct"}',
  }
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(
    await screen.findByRole('button', { name: 'Fetch from Upstream' })
  )
  expect(
    await screen.findByRole('checkbox', { name: 'upstream-model' })
  ).toBeVisible()
  expect(api.get).toHaveBeenCalledWith(
    '/api/channel/fetch_models/42',
    expect.anything()
  )
})

test('a plugin channel edits the settings its plugin declares, shows its key format and saves only valid settings', async () => {
  fixture.pluginOptions = [
    ...plugins,
    {
      key: 'cloud-x',
      name: 'Cloud X',
      icon: 'text:CX',
      baseUrl: 'https://cloud-x.example',
      models: ['custom-model'],
      keyHint: 'AccessKey|SecretKey|Region',
      channelConfig: {
        type: 'object',
        properties: {
          upload_url: {
            type: 'string',
            format: 'url',
            title: 'Upload address',
            default: 'https://upload.cloud-x.example',
          },
        },
      },
    },
  ]
  fixture.channel = {
    ...fixture.channel,
    type: 61,
    setting: '{"task_plugin_key":"cloud-x"}',
    settings: '{"plugin_config":{"upload_url":"https://saved-upload.example"}}',
  }
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  const settings = await screen.findByRole('group', { name: 'Plugin settings' })
  const address = within(settings).getByRole('textbox', {
    name: 'Upload address',
  })
  expect(address).toHaveValue('https://saved-upload.example')
  expect(screen.getByText('AccessKey|SecretKey|Region')).toBeVisible()

  await user.clear(address)
  await user.type(address, 'upload.example')
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  expect(
    within(settings).getByText(
      'Enter a full address starting with http:// or https://'
    )
  ).toBeVisible()
  expect(put).not.toHaveBeenCalled()

  await user.clear(address)
  await user.type(address, 'https://eu-upload.example')
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  const payload = put.mock.calls[0]?.[1] as { settings: string }
  expect(JSON.parse(payload.settings).plugin_config).toEqual({
    upload_url: 'https://eu-upload.example',
  })
})

test.each([true, false])(
  'a plugin channel offers field pass-through and Responses WebSocket only when its plugin relays them (%s)',
  async (relays) => {
    fixture.pluginOptions = [
      ...plugins,
      {
        key: 'relay-x',
        name: 'Relay X',
        icon: 'text:RX',
        baseUrl: 'https://relay-x.example',
        models: ['custom-model'],
        provider: relays,
        responsesWebsocket: relays,
      },
    ]
    fixture.channel = {
      ...fixture.channel,
      type: 61,
      setting:
        '{"task_plugin_key":"relay-x","responses_websocket_enabled":true}',
      settings: '{"allow_service_tier":true}',
    }
    const user = userEvent.setup()
    render(<ConfigurationHarness currentRow={fixture.channel} />)
    await within(
      await screen.findByRole('button', { name: 'Change provider' })
    ).findByText('Relay X')
    const requestTab = screen.getByRole('tab', { name: /Request & Response/ })
    if (relays) {
      expect(requestTab).toHaveAccessibleName(/Configured/)
    } else {
      expect(requestTab).not.toHaveAccessibleName(/Configured/)
    }

    await user.click(requestTab)
    await user.click(screen.getByRole('button', { name: 'Request processing' }))
    const websocket = screen.queryByRole('switch', {
      name: 'Enable Responses WebSocket',
    })
    const passthrough = screen.queryByRole('group', {
      name: 'Field passthrough controls',
    })
    if (relays) {
      expect(websocket).toBeChecked()
      expect(passthrough).toBeVisible()
    } else {
      expect(websocket).not.toBeInTheDocument()
      expect(passthrough).not.toBeInTheDocument()
    }
  }
)

test('the split platform offers all providers and keeps upstream keys on the relay', async () => {
  vi.spyOn(selectedSite, 'splitPlatform', 'get').mockReturnValue(true)
  const user = userEvent.setup()
  render(<ConfigurationHarness />)
  const openai = await screen.findByRole('option', { name: /^OpenAI / })
  expect(
    screen.getByRole('option', { name: /^Anthropic / })
  ).toBeInTheDocument()
  expect(
    screen.getByRole('option', { name: /^Codex Proxy RS / })
  ).toBeInTheDocument()
  await user.click(openai)
  expect(
    await screen.findByText(
      'Configure upstream credentials on the relay service using the saved channel ID.'
    )
  ).toBeInTheDocument()
  expect(screen.queryByLabelText('API Key *')).toBeNull()
  expect(
    screen.queryByRole('button', { name: 'Paste Connection Info' })
  ).toBeNull()
})
