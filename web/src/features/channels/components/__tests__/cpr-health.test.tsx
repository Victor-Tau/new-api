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
import { act, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { expect, test, vi } from 'vitest'

import zh from '@/i18n/locales/zh.json'
import { api } from '@/lib/api'

import { CPRHealth } from '../dialogs/cpr-health'

test('a failed probe can be retried and transfer metrics follow the selected language', async () => {
  const language = createInstance()
  await language.init({
    lng: 'en',
    fallbackLng: 'en',
    resources: { en: { translation: {} }, zhCN: zh },
  })
  const user = userEvent.setup()
  const probe = vi.spyOn(api, 'get')
    .mockResolvedValueOnce({ data: { success: false } })
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: {
          requests: 1024,
          sessions: 20,
          hits: 80,
          reusable_bytes: 120000,
          raw_bytes: 200000,
          wire_bytes: 40000,
          first_output_ms: 500,
          refills: 1,
          failures: 3,
        },
      },
    })
  render(
    <I18nextProvider i18n={language}>
      <QueryClientProvider client={new QueryClient()}>
        <CPRHealth channelId={4} />
      </QueryClientProvider>
    </I18nextProvider>
  )
  const check = screen.getByRole('button', { name: 'Check CPR transport' })
  await user.click(check)
  expect(await screen.findByText('CPR transport unavailable')).toBeVisible()
  await user.click(check)
  expect(await screen.findByText('160 KB')).toBeVisible()
  expect(probe).toHaveBeenCalledTimes(2)
  expect(screen.getByText('1,024')).toBeVisible()
  await act(() => language.changeLanguage('zhCN'))
  expect(screen.getByRole('button', { name: '检查 CPR 传输服务' })).toBeEnabled()
  expect(screen.getByText('1,024')).toBeVisible()
  await act(() => language.changeLanguage('invalid_locale'))
  expect(screen.getByText('160 KB')).toBeVisible()
  probe.mockRestore()
})
