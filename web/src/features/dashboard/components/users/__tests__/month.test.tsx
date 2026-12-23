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
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { afterEach, expect, test, vi } from 'vitest'

import type { UserChartsFilters } from '@/features/dashboard/types'
import { api } from '@/lib/api'

import { UserCharts } from '../user-charts'

vi.mock('@visactor/react-vchart', () => ({ VChart: () => null }))
vi.mock('@visactor/vchart', () => ({
  ThemeManager: { setCurrentTheme: () => {} },
}))

function DashboardUsers() {
  const [filters, setFilters] = useState<UserChartsFilters>({
    selectedRange: 29,
    timeGranularity: 'week',
    topUserLimit: 10,
  })
  return <UserCharts filters={filters} onFiltersChange={setFilters} />
}

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.restoreAllMocks()
})

test.each([
  '2024-02-29T23:59:59',
  '2026-01-01T00:02:00',
  '2026-03-31T15:00:00',
])(
  'selecting Month at %s queries the local month to date and allows returning to rolling days',
  async (date) => {
    vi.useFakeTimers({ toFake: ['Date'] })
    const now = new Date(date)
    vi.setSystemTime(now)
    const get = vi
      .spyOn(api, 'get')
      .mockResolvedValue({ data: { success: true, data: [] } })
    const user = userEvent.setup()
    const client = new QueryClient({
      defaultOptions: { queries: { gcTime: 0 } },
    })
    render(
      <QueryClientProvider client={client}>
        <DashboardUsers />
      </QueryClientProvider>
    )
    const week = screen.getByRole('tab', { name: 'Week' })
    const month = screen.getByRole('tab', { name: 'Month' })
    const tabs = screen.getAllByRole('tab')
    expect(tabs[tabs.indexOf(week) + 1]).toBe(month)
    await user.click(month)
    expect(month.getAttribute('aria-selected')).toBe('true')
    const end = now.getTime() / 1000
    const first = new Date(`${date.slice(0, 7)}-01T00:00:00`)
    await waitFor(() =>
      expect(get).toHaveBeenLastCalledWith('/api/data/users', {
        params: { start_timestamp: first.getTime() / 1000, end_timestamp: end },
      })
    )
    await user.click(screen.getByRole('tab', { name: '7 Days' }))
    expect(month.getAttribute('aria-selected')).toBe('false')
    await waitFor(() =>
      expect(get).toHaveBeenLastCalledWith('/api/data/users', {
        params: { start_timestamp: end - 604800, end_timestamp: end },
      })
    )
  }
)
