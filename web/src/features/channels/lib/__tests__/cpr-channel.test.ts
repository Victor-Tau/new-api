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
import { describe, expect, test } from 'vitest'

import {
  CHANNEL_TYPE_CPR,
  CHANNEL_TYPE_OPTIONS,
  MODEL_FETCHABLE_TYPES,
} from '../../constants'
import { channelSchema } from '../../types'
import { CPR_DEFAULT_ROUTES } from '../advanced-custom'
import {
  CHANNEL_FORM_DEFAULT_VALUES,
  CPR_DEFAULTS,
  channelFormSchema,
  transformChannelToFormDefaults,
  transformFormDataToCreatePayload,
  transformFormDataToUpdatePayload,
} from '../channel-form'
import { getChannelPluginExtensions } from '../channel-plugin-extensions'

const draft = {
  ...CHANNEL_FORM_DEFAULT_VALUES,
  name: 'CPR East',
  type: CHANNEL_TYPE_CPR,
  base_url: 'https://cpr.example.test',
  key: 'synthetic-client',
  models: 'model-a',
  cpr: { ...CPR_DEFAULTS, profile: 'east' },
}

describe('CPR channel', () => {
  test('selecting CPR allows model discovery with private transfer disabled', () => {
    expect(CHANNEL_TYPE_OPTIONS).toContainEqual({
      label: 'Codex Proxy RS (CPR)',
      value: 65,
    })
    expect(MODEL_FETCHABLE_TYPES.has(65)).toBe(true)
    const created = transformFormDataToCreatePayload(
      channelFormSchema.parse(draft)
    ).channel
    expect(JSON.parse(created.settings ?? '').cpr).not.toHaveProperty(
      'forward_headers'
    )
    expect(JSON.parse(created.settings ?? '')).toMatchObject({
      cpr: {
        profile: 'east',
        mode: 'direct',
        direct_zstd: true,
        cache_requests: false,
        sample_permyriad: 0,
        on_unavailable: 'reject',
        private_ws: false,
      },
    })
  })

  test('CPR model suggestions exclude task extensions', () => {
    const task = {
      key: 'task-x',
      name: 'Task',
      channelTypes: [65],
      models: ['video-x'],
    }
    expect(getChannelPluginExtensions(65, [task])).toEqual([])
  })

  test.each([
    '',
    'http://cpr.example.test',
    'https://cpr.example.test/v1',
    'https://cpr.example.test?',
    'https://cpr.example.test/#',
    'https://admin@cpr.example.test',
  ])('rejects an invalid HTTPS origin %s', (url) => {
    expect(
      channelFormSchema.safeParse({ ...draft, base_url: url }).success
    ).toBe(false)
  })

  test.each([
    { profile: '   ' },
    { profile: 'a'.repeat(65) },
    { mode: 'automatic' },
    { sample_permyriad: 0.5 },
    { sample_permyriad: -1 },
    { sample_permyriad: 10001 },
    { forward_headers: ['*'] },
    { forward_headers: ['authorization'] },
    { forward_headers: ['session_id'] },
    { forward_headers: ['Session-Id'] },
    { forward_headers: ['conversation-id'] },
  ])('rejects invalid CPR configuration %o', (changes) => {
    const invalid = { ...draft, cpr: { ...draft.cpr, ...changes } }
    expect(channelFormSchema.safeParse(invalid).success).toBe(false)
  })

  test('editing or copying preserves disabled Zstd, zero rollout and feature switches', () => {
    const cpr = {
      ...draft.cpr,
      mode: 'private',
      direct_zstd: false,
      sample_permyriad: 0,
      on_unavailable: 'direct_mesh',
      cache_requests: true,
      sync_responses: true,
      chat_json: true,
      chat_sse: true,
      multi_copy: true,
      moved_images: true,
      private_ws: true,
      forward_headers: ['session-id', 'x-conversation-id', 'user-agent'],
    }
    const channel = channelSchema.parse({
      ...draft,
      group: 'VIP0',
      id: 3,
      created_time: 0,
      test_time: 0,
      response_time: 0,
      balance_updated_time: 0,
      setting: '{"responses_websocket_enabled":true}',
      settings: JSON.stringify({
        cpr,
        upstream_model_update_check_enabled: true,
      }),
    })
    const values = transformChannelToFormDefaults(channel)
    expect(values.key).toBe('')
    expect(values.cpr).toEqual(cpr)
    const update = transformFormDataToUpdatePayload(values, channel.id)
    expect(update).not.toHaveProperty('key')
    for (const payload of [
      update,
      transformFormDataToCreatePayload(values).channel,
    ]) {
      expect(JSON.parse(payload.settings ?? '')).toMatchObject({
        cpr,
        upstream_model_update_check_enabled: true,
      })
    }
    const other = transformFormDataToUpdatePayload({ ...values, type: 1 }, 3)
    expect(JSON.parse(other.settings ?? '')).not.toHaveProperty('cpr')
    const cleared = transformFormDataToUpdatePayload(
      {
        ...values,
        cpr: { ...CPR_DEFAULTS, ...values.cpr, forward_headers: [] },
      },
      channel.id
    )
    expect(JSON.parse(cleared.settings ?? '').cpr).not.toHaveProperty(
      'forward_headers'
    )
  })

  test('a CPR draft starts with protected native routes and ignores stale provider settings', () => {
    const payload = transformFormDataToUpdatePayload(
      {
        ...draft,
        settings: '{"advanced_custom":{"advanced_routes":[]}}',
        header_override: '{"Authorization":"custom"}',
        proxy: 'http://proxy.example.test',
        http_protocol: 'http1',
        http2_connection_shards: 2,
        tls_insecure_skip_verify: true,
      },
      3
    )
    expect(payload.header_override).toBe('')
    const routes = JSON.parse(payload.settings ?? '').advanced_custom
    expect(routes).toEqual(JSON.parse(CPR_DEFAULT_ROUTES))
    expect(routes.advanced_routes).toEqual(
      [
        '/v1/responses',
        '/v1/chat/completions',
        '/v1/alpha/search',
        '/v1/models',
      ].map((path) => ({
        incoming_path: path,
        upstream_path: path,
        converter: 'none',
        auth: {
          type: 'header',
          name: 'Authorization',
          value: 'Bearer {api_key}',
        },
      }))
    )
    const setting = JSON.parse(payload.setting ?? '')
    expect(setting.proxy).toBe('')
    expect(setting).not.toHaveProperty('tls_insecure_skip_verify')
    expect(setting).not.toHaveProperty('http_protocol')
    expect(setting).not.toHaveProperty('http2_connection_shards')
  })

  test('custom model splits and conversions survive creating, editing and copying a CPR channel', () => {
    const routes = [
      {
        incoming_path: '/v1/messages',
        upstream_path: '/v1/responses',
        models: ['model-a'],
        converter: 'claude_messages_to_openai_responses',
      },
      {
        incoming_path: '/v1/messages',
        upstream_path: 'https://cpr.example.test/other',
        converter: 'none',
      },
    ]
    const input = {
      ...draft,
      advanced_custom: JSON.stringify({ advanced_routes: routes }),
    }
    const created = transformFormDataToCreatePayload(
      channelFormSchema.parse(input)
    ).channel
    const channel = channelSchema.parse({
      ...draft,
      settings: created.settings,
      id: 3,
      group: 'VIP0',
      created_time: 0,
      test_time: 0,
      response_time: 0,
      balance_updated_time: 0,
    })
    const values = transformChannelToFormDefaults(channel)
    for (const payload of [
      created,
      transformFormDataToUpdatePayload(values, 3),
      transformFormDataToCreatePayload(values).channel,
    ]) {
      const config = JSON.parse(payload.settings ?? '').advanced_custom
      expect(config.advanced_routes).toMatchObject(routes)
      expect(config.advanced_routes[0].auth.value).toBe('Bearer {api_key}')
    }
    expect(
      channelFormSchema.safeParse({
        ...input,
        upstream_model_update_check_enabled: true,
      }).success
    ).toBe(false)
  })

  test.each([
    { upstream_path: 'https://other.test/v1/responses' },
    { upstream_path: '//other.test/v1/responses' },
    { upstream_path: '/v1/../unsafe' },
    { upstream_path: '/v1/chat?other=1' },
    { upstream_path: '/v1/%2e%2e/other' },
    { incoming_path: '/v1/realtime' },
    { incoming_path: '/v1/codex/models' },
    { auth: { type: 'none' } },
    { auth: { type: 'header', name: 'X-Secret', value: '{api_key}' } },
    { cpr_transport: true },
  ])('rejects incompatible CPR routes %o', (changes) => {
    const config = JSON.parse(CPR_DEFAULT_ROUTES)
    Object.assign(config.advanced_routes[0], changes)
    expect(
      channelFormSchema.safeParse({
        ...draft,
        advanced_custom: JSON.stringify(config),
      }).success
    ).toBe(false)
  })
})
