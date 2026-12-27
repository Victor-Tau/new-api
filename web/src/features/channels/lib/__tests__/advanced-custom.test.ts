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
  ADVANCED_CUSTOM_CODEX_MODELS_PATH,
  CHANNEL_TYPE_ADVANCED_CUSTOM,
  ADVANCED_CUSTOM_CONVERTER_OPTIONS,
  ADVANCED_CUSTOM_INCOMING_PATH_OPTIONS,
  createAdvancedCustomManagementRoute,
  getAdvancedCustomConverterDefaults,
  getAdvancedCustomConverterOptions,
  getAdvancedCustomIncomingPathLabel,
  getAdvancedCustomIncomingPathOptions,
  isAdvancedCustomIncomingPathAllowed,
  replaceAdvancedCustomForwardingRoutes,
  replaceAdvancedCustomManagementRoute,
  parseAdvancedCustomConfig,
  validateAdvancedCustomConfig,
} from '../advanced-custom'
import {
  CHANNEL_FORM_DEFAULT_VALUES,
  channelFormSchema,
  routingFormSchema,
} from '../channel-form'

test('routing edits validate visible fields without requiring private routes', () => {
  const redacted = {
    ...CHANNEL_FORM_DEFAULT_VALUES,
    name: 'Gateway',
    type: CHANNEL_TYPE_ADVANCED_CUSTOM,
    models: 'model-a',
    group: ['default'],
    priority: 8,
  }
  expect(channelFormSchema.safeParse(redacted).success).toBe(false)
  expect(routingFormSchema.parse(redacted).priority).toBe(8)
  expect(routingFormSchema.safeParse({ ...redacted, models: '' }).success).toBe(
    false
  )
})

test('the Codex catalog is preserved when forwarding routes are replaced', () => {
  const catalog = {
    ...createAdvancedCustomManagementRoute(ADVANCED_CUSTOM_CODEX_MODELS_PATH),
    upstream_path: '/v1/models',
  }
  const forwarding = {
    incoming_path: '/v1/responses',
    upstream_path: '/v1/responses',
    converter: 'none' as const,
  }
  const config = replaceAdvancedCustomForwardingRoutes(
    { advanced_routes: [catalog] },
    [forwarding]
  )
  expect(config.advanced_routes).toEqual([
    {
      incoming_path: ADVANCED_CUSTOM_CODEX_MODELS_PATH,
      upstream_path: '/v1/models',
      converter: 'none',
    },
    forwarding,
  ])
  expect(validateAdvancedCustomConfig(config)).toBeNull()
  expect(
    validateAdvancedCustomConfig({
      advanced_routes: [catalog, { ...catalog, upstream_path: '/other' }],
    })
  ).toMatchObject({
    message: 'Only one Codex model catalog route is allowed',
  })
})

describe('advanced custom incoming path options', () => {
  test('the web search and web fetch paths are selectable with native forwarding', () => {
    const values = ADVANCED_CUSTOM_INCOMING_PATH_OPTIONS.map(
      (option) => option.value
    )

    expect(values).toContain('/v1/tools/search')
    expect(values).toContain('/v1/tools/fetch')
    expect(
      isAdvancedCustomIncomingPathAllowed('/v1/tools/search', 'none')
    ).toBe(true)
    expect(isAdvancedCustomIncomingPathAllowed('/v1/tools/fetch', 'none')).toBe(
      true
    )
  })

  test('the web search and web fetch paths are labelled after DeepSeek', () => {
    expect(getAdvancedCustomIncomingPathLabel('/v1/tools/search')).toBe(
      'DeepSeek Search'
    )
    expect(getAdvancedCustomIncomingPathLabel('/v1/tools/fetch')).toBe(
      'DeepSeek Fetch'
    )
  })

  test('the web search and web fetch paths reject every converting converter', () => {
    const convertingConverters = ADVANCED_CUSTOM_CONVERTER_OPTIONS.map(
      (option) => option.value
    ).filter((value) => value !== 'none')

    expect(convertingConverters.length).toBeGreaterThan(0)
    for (const converter of convertingConverters) {
      expect(
        isAdvancedCustomIncomingPathAllowed('/v1/tools/search', converter)
      ).toBe(false)
      expect(
        isAdvancedCustomIncomingPathAllowed('/v1/tools/fetch', converter)
      ).toBe(false)
    }
  })

  test('the web search path only offers native forwarding as its converter', () => {
    expect(
      getAdvancedCustomConverterOptions('/v1/tools/search').map(
        (option) => option.value
      )
    ).toEqual(['none'])
    expect(
      getAdvancedCustomConverterOptions('/v1/tools/fetch').map(
        (option) => option.value
      )
    ).toEqual(['none'])
  })

  test('native forwarding keeps the web search path as its own upstream path', () => {
    expect(
      getAdvancedCustomConverterDefaults('none', '/v1/tools/search')
    ).toEqual({
      upstream_path: '/v1/tools/search',
      auth: {
        type: 'header',
        name: 'Authorization',
        value: 'Bearer {api_key}',
      },
    })
  })

  test('the web search and web fetch paths are offered for native forwarding only', () => {
    const nativePaths = getAdvancedCustomIncomingPathOptions('none').map(
      (option) => option.value
    )
    const convertedPaths = getAdvancedCustomIncomingPathOptions(
      'openai_chat_completions_to_openai_responses'
    ).map((option) => option.value)

    expect(nativePaths).toContain('/v1/tools/search')
    expect(nativePaths).toContain('/v1/tools/fetch')
    expect(convertedPaths).not.toContain('/v1/tools/search')
    expect(convertedPaths).not.toContain('/v1/tools/fetch')
  })
})

describe('advanced custom Responses to Anthropic Messages converter', () => {
  const converter = 'openai_responses_to_claude_messages'

  test('is offered on the Responses path only', () => {
    expect(
      getAdvancedCustomConverterOptions('/v1/responses').map(
        (option) => option.value
      )
    ).toContain(converter)
    expect(
      isAdvancedCustomIncomingPathAllowed('/v1/responses', converter)
    ).toBe(true)
    for (const path of ['/v1/messages', '/v1/chat/completions']) {
      expect(isAdvancedCustomIncomingPathAllowed(path, converter)).toBe(false)
    }
  })

  test('defaults to the Anthropic Messages upstream with the x-api-key header', () => {
    expect(
      getAdvancedCustomConverterDefaults(converter, '/v1/responses')
    ).toEqual({
      upstream_path: '/v1/messages',
      auth: { type: 'header', name: 'x-api-key', value: '{api_key}' },
    })
  })
})

describe('CPR protection', () => {
  const route = {
    incoming_path: '/v1/responses',
    upstream_path: 'https://example.invalid/v1/responses',
    cpr_transport: true,
  }

  test.each([
    '/v1/responses',
    'http://example.invalid/v1/responses',
    'https://example.invalid/v1/chat/completions',
    'https://example.invalid/v1/responses?next=1',
    'https://{model}.invalid/v1/responses',
    'https://example.invalid/path/../v1/responses',
  ])('rejects an ambiguous or insecure target %s', (target) => {
    expect(
      validateAdvancedCustomConfig({
        advanced_routes: [{ ...route, upstream_path: target }],
      })
    ).toMatchObject({ routeIndex: 0 })
  })

  test('channel compression survives management edits and requires a protected generation route', () => {
    const config = { advanced_routes: [route], cpr_zstd: true }
    const edited = replaceAdvancedCustomManagementRoute(
      config,
      '/v1/models',
      createAdvancedCustomManagementRoute('/v1/models')
    )
    expect(edited.cpr_zstd).toBe(true)
    expect(validateAdvancedCustomConfig(edited)).toBeNull()
    expect(
      validateAdvancedCustomConfig({
        ...config,
        advanced_routes: [{ ...route, cpr_transport: false }],
      })
    ).toMatchObject({
      message: 'CPR Zstd requires a protected Responses or Chat route',
    })
    expect(
      parseAdvancedCustomConfig(
        JSON.stringify({ ...config, cpr_zstd: 'false' })
      )
    ).toBeNull()
  })

  test('accepts native HTTPS routes for generation and Alpha Search', () => {
    for (const path of [
      '/v1/responses',
      '/v1/chat/completions',
      '/v1/alpha/search',
    ]) {
      expect(
        validateAdvancedCustomConfig({
          advanced_routes: [
            {
              ...route,
              incoming_path: path,
              upstream_path: `https://example.invalid${path}`,
            },
          ],
        })
      ).toBeNull()
    }
  })
})
