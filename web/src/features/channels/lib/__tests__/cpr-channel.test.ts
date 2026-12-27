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
    expect(channelFormSchema.safeParse({ ...draft, base_url: url }).success).toBe(false)
  })

  test.each([
    { profile: '   ' },
    { profile: 'a'.repeat(65) },
    { mode: 'automatic' },
    { sample_permyriad: 0.5 },
    { sample_permyriad: -1 },
    { sample_permyriad: 10001 },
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
      settings: JSON.stringify({ cpr, upstream_model_update_check_enabled: true }),
    })
    const values = transformChannelToFormDefaults(channel)
    expect(values.key).toBe('')
    expect(values.cpr).toEqual(cpr)
    const update = transformFormDataToUpdatePayload(values, channel.id)
    expect(update).not.toHaveProperty('key')
    for (const payload of [update, transformFormDataToCreatePayload(values).channel]) {
      expect(JSON.parse(payload.settings ?? '')).toMatchObject({
        cpr,
        upstream_model_update_check_enabled: true,
      })
    }
    const other = transformFormDataToUpdatePayload({ ...values, type: 1 }, 3)
    expect(JSON.parse(other.settings ?? '')).not.toHaveProperty('cpr')
  })

  test('a CPR draft never serializes custom routes, header or TLS overrides', () => {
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
    expect(JSON.parse(payload.settings ?? '')).not.toHaveProperty('advanced_custom')
    const setting = JSON.parse(payload.setting ?? '')
    expect(setting.proxy).toBe('')
    expect(setting).not.toHaveProperty('tls_insecure_skip_verify')
    expect(setting).not.toHaveProperty('http_protocol')
    expect(setting).not.toHaveProperty('http2_connection_shards')
  })
})
