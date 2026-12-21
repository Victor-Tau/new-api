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
  INTERFACE_LANGUAGE_OPTIONS,
  normalizeInterfaceLanguage,
  toIntlLocale,
} from './languages'

describe('interface languages', () => {
  test('offers Simplified Chinese and English with valid Intl locales', () => {
    expect(INTERFACE_LANGUAGE_OPTIONS.map(({ code }) => code)).toEqual([
      'zhCN',
      'en',
    ])
    expect(toIntlLocale('zhCN')).toBe('zh-CN')
    expect(toIntlLocale('en')).toBe('en')
    expect(toIntlLocale('invalid_locale!')).toBeUndefined()
  })

  test.each(['zh', 'zh-CN', 'zhCN', 'zhTW', 'zh_HK', 'zh-Hant-TW'])(
    'maps browser or saved language %s to Simplified Chinese',
    (language) => expect(normalizeInterfaceLanguage(language)).toBe('zhCN')
  )

  test.each(['en', 'en-US', 'fr', 'ja', 'ru', 'vi', null])(
    'uses English for %s',
    (language) => expect(normalizeInterfaceLanguage(language)).toBe('en')
  )
})
