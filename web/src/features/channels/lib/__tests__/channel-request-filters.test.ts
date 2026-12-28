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
import { expect, test } from 'vitest'

import { channelSchema } from '../../types'
import {
  buildSettingJSON,
  CHANNEL_FORM_DEFAULT_VALUES,
  channelFormSchema,
  transformChannelToFormDefaults,
  transformFormDataToCreatePayload,
  transformFormDataToUpdatePayload,
} from '../channel-form'

const draft = {
  ...CHANNEL_FORM_DEFAULT_VALUES,
  name: 'Filtered channel',
  models: 'model-a',
  key: 'synthetic',
}

test('new and existing unrestricted channels omit both filters', () => {
  const settings = JSON.parse(buildSettingJSON(draft))
  expect(settings).not.toHaveProperty('request_types')
  expect(settings).not.toHaveProperty('ua_filter_mode')
  expect(settings).not.toHaveProperty('ua_keywords')
  const cleared = buildSettingJSON({
    ...draft,
    setting:
      '{"request_types":["sse"],"ua_filter_mode":"allowlist","ua_keywords":["old"]}',
    request_types: [],
    ua_filter_mode: '',
    ua_keywords: ['old'],
  })
  expect(JSON.parse(cleared)).toEqual(settings)
})

test.each([1, 58, 61, 65])(
  'channel %s keeps both filters across edits, copies and provider changes',
  (type) => {
    const filters = {
      request_types: ['sync', 'websocket'],
      ua_filter_mode: 'denylist',
      ua_keywords: ['Client/1.0', 'Demo, Agent'],
    }
    const channel = channelSchema.parse({
      ...draft,
      id: 2,
      type,
      base_url: 'https://origin.test',
      group: 'default',
      created_time: 0,
      test_time: 0,
      response_time: 0,
      balance_updated_time: 0,
      setting: JSON.stringify({
        ...filters,
        request_plugins: ['plugin-a'],
        task_plugin_key: type === 61 ? 'test-provider' : undefined,
      }),
      settings: JSON.stringify({
        cpr: type === 65 ? { profile: 'test' } : undefined,
        advanced_custom:
          type === 58
            ? {
                advanced_routes: [
                  {
                    incoming_path: '/v1/responses',
                    upstream_path: '/v1/responses',
                  },
                ],
              }
            : undefined,
      }),
    })
    const values = transformChannelToFormDefaults(channel)
    expect(values).toMatchObject(filters)
    const update = transformFormDataToUpdatePayload(values, channel.id)
    const copy = transformFormDataToCreatePayload({ ...values, key: draft.key })
    for (const payload of [update, copy.channel]) {
      expect(JSON.parse(payload.setting ?? '')).toMatchObject({
        ...filters,
        request_plugins: ['plugin-a'],
      })
      const other = JSON.parse(payload.settings ?? '')
      expect(other).not.toHaveProperty('ua_keywords')
      expect(other).not.toHaveProperty('request_types')
      if (type === 65) expect(other.cpr.profile).toBe('test')
      if (type === 58) {
        expect(other.advanced_custom.advanced_routes).toHaveLength(1)
      }
    }
    expect(JSON.parse(buildSettingJSON({ ...values, type: 1 }))).toMatchObject(
      filters
    )
  }
)

test('SSE alone and 64 trimmed Unicode keywords fit without enabling WebSocket', () => {
  const keywords = Array.from({ length: 63 }, (_, index) => `Agent ${index}`)
  const last = '🚀'.repeat(128)
  const form = channelFormSchema.parse({
    ...draft,
    request_types: ['sse'],
    ua_filter_mode: 'allowlist',
    ua_keywords: [' ', ...keywords, `\u3000${last}  `, ''],
  })
  expect(JSON.parse(buildSettingJSON(form))).toMatchObject({
    request_types: ['sse'],
    responses_websocket_enabled: false,
    ua_filter_mode: 'allowlist',
    ua_keywords: [...keywords, last],
  })
})

test.each([
  { request_types: ['stream'] },
  { request_types: ['sync', 'sync'] },
  { ua_filter_mode: 'other' },
  { ua_filter_mode: 'allowlist', ua_keywords: ['   '] },
  {
    ua_filter_mode: 'denylist',
    ua_keywords: Array.from({ length: 65 }, () => 'abc'),
  },
  { ua_filter_mode: 'denylist', ua_keywords: ['🚀'.repeat(129)] },
  { ua_filter_mode: 'allowlist', ua_keywords: ['\tinvalid'] },
  { ua_filter_mode: 'allowlist', ua_keywords: ['bad\u0085value'] },
])('rejects invalid channel request filters %o', (changes) => {
  expect(channelFormSchema.safeParse({ ...draft, ...changes }).success).toBe(
    false
  )
})
