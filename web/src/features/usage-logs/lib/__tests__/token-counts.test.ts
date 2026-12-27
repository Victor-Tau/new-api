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

import { toIntlLocale } from '@/i18n/languages'

import { formatUsageCount, usageTokenCounts } from '../format'

test.each(['en', 'zhCN', 'invalid_locale'])(
  'uses a fixed k suffix and one decimal only above 1000 for %s',
  (language) => {
    const locale = toIntlLocale(language)
    expect(formatUsageCount(0, locale)).toBe('0')
    expect(formatUsageCount(1000, locale)).toBe('1,000')
    expect(formatUsageCount(1001, locale)).toBe('1.0k')
    expect(formatUsageCount(96736, locale)).toBe('96.7k')
    expect(formatUsageCount(96750, locale)).toBe('96.8k')
    expect(formatUsageCount(2000000, locale)).toBe('2000.0k')
    expect(formatUsageCount(null, locale)).toBe('-')
    expect(formatUsageCount(Number.POSITIVE_INFINITY, locale)).toBe('-')
  }
)

test('counts native Claude prompt, cache reads and normalized writes separately', () => {
  const counts = usageTokenCounts(
    { prompt_tokens: 2, completion_tokens: 1130 },
    {
      usage_semantic: 'anthropic',
      cache_tokens: 70145,
      cache_write_tokens: 1240,
      cache_creation_tokens: 1240,
      cache_creation_tokens_5m: 1010,
      cache_creation_tokens_1h: 220,
    }
  )
  expect(counts).toEqual({
    input: 2,
    output: 1130,
    cacheRead: 70145,
    cacheWrite: 1240,
    total: 72517,
  })
})

test('keeps legacy Claude split writes and cache-only requests visible', () => {
  const counts = usageTokenCounts(
    { prompt_tokens: 0, completion_tokens: 0 },
    {
      cache_tokens: 300,
      cache_creation_tokens_5m: 240,
      cache_creation_tokens_1h: 60,
    }
  )
  expect(counts.cacheWrite).toBe(300)
  expect(counts.total).toBe(600)
})

test('deducts GPT cache once using the explicit input total, including image and 12h subsets', () => {
  const counts = usageTokenCounts(
    { prompt_tokens: 1000, completion_tokens: 600 },
    {
      input_tokens_total: 12000,
      cache_tokens: 4000,
      image_cache_tokens: 500,
      cache_creation_tokens: 7000,
      cache_creation_tokens_12h: 4000,
    }
  )
  expect(counts).toEqual({
    input: 1000,
    output: 600,
    cacheRead: 4000,
    cacheWrite: 7000,
    total: 12600,
  })
})

test('clamps overlapping GPT prefix counts without inflating the total', () => {
  const counts = usageTokenCounts(
    { prompt_tokens: 1500, completion_tokens: 42 },
    { cache_tokens: 1400, cache_write_tokens: 300 }
  )
  expect(counts.input).toBe(0)
  expect(counts.total).toBe(1542)
})
