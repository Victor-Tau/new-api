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
import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18next from 'i18next'
import { expect, test } from 'vitest'

import zh from '@/i18n/locales/zh.json'

import { TokenMetricsCell } from '../token-metrics-cell'

test('opens grouped counts from the keyboard, keeps exact totals and follows language changes', async () => {
  const user = userEvent.setup()
  i18next.addResourceBundle('zhCN', 'translation', zh.translation, true, true)
  try {
    render(
      <TokenMetricsCell
        log={{ prompt_tokens: 2, completion_tokens: 1130 }}
        other={{ claude: true, cache_tokens: 70145, cache_write_tokens: 1240 }}
      />
    )
    const trigger = screen.getByRole('button', { name: /Token Breakdown/ })
    expect(trigger).toHaveAccessibleName(/Cache Read Tokens 70,145/)
    expect(within(trigger).getByText('70.1k')).toBeVisible()
    expect(within(trigger).getByText('1.2k')).toBeVisible()
    await user.tab()
    await user.keyboard('{Enter}')
    const details = within(
      await screen.findByRole('dialog', { name: 'Token Breakdown' })
    )
    expect(trigger).toHaveAttribute('aria-expanded', 'true')
    expect(details.getByText('Total tokens')).toBeVisible()
    expect(details.getByTitle('72,517')).toHaveTextContent('72.5k')
    await act(async () => {
      await i18next.changeLanguage('zhCN')
    })
    expect(details.getByText('缓存写入 Token')).toBeVisible()
    expect(details.getByTitle('1,130')).toHaveTextContent('1.1k')
    await user.keyboard('{Escape}')
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    )
    expect(trigger).toHaveFocus()
  } finally {
    await act(async () => {
      await i18next.changeLanguage('en')
    })
    i18next.removeResourceBundle('zhCN', 'translation')
  }
})

test('keeps mobile counts tappable, omits unused cache rows and hides empty usage', async () => {
  const user = userEvent.setup()
  const view = render(
    <TokenMetricsCell
      compact
      log={{ prompt_tokens: 96736, completion_tokens: 45 }}
      other={null}
    />
  )
  const trigger = screen.getByRole('button', { name: /Token Breakdown/ })
  expect(within(trigger).getByText('96.7k')).toBeVisible()
  await user.click(trigger)
  const details = within(await screen.findByRole('dialog'))
  expect(details.getByTitle('96,736')).toBeVisible()
  expect(details.queryByText('Cache Read Tokens')).not.toBeInTheDocument()
  expect(details.queryByText('Cache Write Tokens')).not.toBeInTheDocument()
  view.rerender(
    <TokenMetricsCell
      compact
      log={{ prompt_tokens: 0, completion_tokens: 0 }}
      other={null}
    />
  )
  expect(screen.queryByRole('button')).not.toBeInTheDocument()
})
