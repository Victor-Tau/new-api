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
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { useState, type ReactNode } from 'react'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { SettingsPageProvider } from '../../components/settings-page-context'
import { RetailPricingSection } from '../retail-pricing-section'
import { TopUpDiscountSection } from '../topup-discount-section'

const sample = {
  version: 5,
  prices: [
    { name: 'default', global: 1 },
    { name: 'sale', global: 0.1 },
  ],
  discounts: [
    { name: 'VIP1', global: 0.95 },
    { name: 'student', global: 0.8 },
  ],
  customers: { '41': { price: 'sale' }, '42': { price: 'sale' } },
}
function Fixture(props: { children: ReactNode }) {
  const [container, setContainer] = useState<HTMLDivElement | null>(null)
  const [client] = useState(
    () =>
      new QueryClient({
        defaultOptions: { queries: { retry: false, gcTime: 0 } },
      })
  )
  return (
    <QueryClientProvider client={client}>
      <SettingsPageProvider actionsContainer={container}>
        <div ref={setContainer} />
        {props.children}
      </SettingsPageProvider>
    </QueryClientProvider>
  )
}
function setup(children: ReactNode) {
  vi.spyOn(api, 'get').mockImplementation(async (url) => ({
    data: {
      success: true,
      data: url.endsWith('/matrix')
        ? [
            {
              vendor_id: 77,
              vendor: 'Claude',
              model: 'opus',
              base: 0.01,
              unit: 'token',
            },
          ]
        : { items: [{ id: 77, name: 'Claude' }] },
    },
  }))
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  render(<Fixture>{children}</Fixture>)
  return put
}
afterEach(() => vi.restoreAllMocks())

it('preserves assignment when adding model and vendor overrides', async () => {
  const put = setup(<RetailPricingSection raw={JSON.stringify(sample)} />)
  fireEvent.change(screen.getByLabelText('Price group'), {
    target: { value: 'sale' },
  })
  const sale = within(screen.getByRole('group', { name: 'sale' }))
  await sale.findByRole('option', { name: 'Claude' })
  fireEvent.change(sale.getByLabelText('Vendor'), { target: { value: '77' } })
  fireEvent.click(sale.getByRole('button', { name: 'Add vendor' }))
  fireEvent.change(sale.getByLabelText('Claude'), { target: { value: '0.25' } })
  fireEvent.change(sale.getByLabelText('Model name'), {
    target: { value: 'opus' },
  })
  fireEvent.click(sale.getByRole('button', { name: 'Add model' }))
  fireEvent.change(sale.getByLabelText('opus'), { target: { value: '0.2' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save Changes' }))
  await waitFor(() => expect(put).toHaveBeenCalledOnce())
  expect(put.mock.calls[0][0]).toBe('/api/option/')
  const body = put.mock.calls[0][1] as { key: string; value: string }
  expect(body.key).toBe('RetailPricing')
  expect(JSON.parse(body.value)).toEqual({
    ...sample,
    prices: [
      sample.prices[0],
      { ...sample.prices[1], vendors: { 77: 0.25 }, models: { opus: 0.2 } },
    ],
  })
})

it('changes one customer order without changing global order or granting membership', async () => {
  const put = setup(
    <RetailPricingSection raw={JSON.stringify(sample)} discounts />
  )
  fireEvent.change(screen.getByLabelText('User ID'), {
    target: { value: '41' },
  })
  expect(screen.getByRole('switch', { name: 'student' })).not.toBeChecked()
  const moves = screen.getAllByRole('button', { name: 'Move up' })
  const last = moves.at(-1)
  if (!last) throw new Error('Missing order controls')
  fireEvent.click(last)
  expect(screen.getByText('Custom order')).toBeVisible()
  fireEvent.change(screen.getByLabelText('User ID'), {
    target: { value: '42' },
  })
  expect(screen.getByText('Global order')).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: 'Save Changes' }))
  await waitFor(() => expect(put).toHaveBeenCalledOnce())
  const body = put.mock.calls[0][1] as { value: string }
  expect(JSON.parse(body.value)).toEqual({
    ...sample,
    customers: {
      ...sample.customers,
      41: { price: 'sale', order: ['student', 'VIP1'] },
    },
  })
})

it('keeps student eligibility automatic, including when customizing order', () => {
  setup(
    <RetailPricingSection
      raw={JSON.stringify(sample)}
      emailRules='{"enabled":true,"rules":[{"suffix":"edu","group":"student"}]}'
      discounts
    />
  )
  fireEvent.change(screen.getByLabelText('User ID'), {
    target: { value: '41' },
  })
  expect(screen.getByText('student · Automatic')).toBeVisible()
  expect(screen.queryByRole('switch', { name: 'student' })).toBeNull()
})

it('keeps invalid saved policy read-only and sends no update', () => {
  const put = setup(<RetailPricingSection raw='{}' />)
  expect(screen.getByRole('alert')).toHaveTextContent('Failed to load settings')
  expect(screen.queryByRole('button', { name: 'Save Changes' })).toBeNull()
  expect(put).not.toHaveBeenCalled()
})

it('saves stacking and amount discounts independently of consumption pricing', async () => {
  const put = setup(
    <TopUpDiscountSection
      settings={{
        TopupGroupRatio: '{"VIP1":0.99}',
        'payment_setting.amount_options': '[100]',
        'payment_setting.amount_discount': '{"100":0.9}',
        'payment_setting.stack_discounts': true,
      }}
    />
  )
  const toggle = screen.getByRole('switch', {
    name: 'Stack group and amount discounts',
  })
  expect(toggle).toBeChecked()
  fireEvent.click(toggle)
  expect(screen.getByText('Apply the lower checkout price.')).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: 'Save Changes' }))
  await waitFor(() => expect(put).toHaveBeenCalledOnce())
  const body = put.mock.calls[0][1] as { key: string; value: string }
  expect(body.key).toBe('TopUpDiscounts')
  expect(JSON.parse(body.value)).toEqual({
    stack: false,
    ratios: { VIP1: 0.99 },
    options: [100],
    discounts: { 100: 0.9 },
  })
})

it('applies a zero override to one list without affecting another list', async () => {
  const put = setup(<RetailPricingSection raw={JSON.stringify(sample)} />)
  const group = screen.getByLabelText('Price group')
  fireEvent.change(group, { target: { value: 'sale' } })
  expect(await screen.findByText('Compare price lists')).toBeVisible()
  fireEvent.change(screen.getByLabelText('Model name'), {
    target: { value: 'opus' },
  })
  fireEvent.click(screen.getByRole('button', { name: 'Add model' }))
  fireEvent.change(screen.getByLabelText('opus'), { target: { value: '0' } })
  expect(screen.getByText(/^Model override ·/)).toHaveTextContent('×0')
  fireEvent.change(group, { target: { value: 'default' } })
  expect(screen.queryByLabelText('opus')).toBeNull()
  fireEvent.change(group, { target: { value: 'sale' } })
  expect(screen.getByLabelText('opus')).toHaveValue(0)
  fireEvent.click(screen.getByRole('button', { name: 'Save Changes' }))
  await waitFor(() => expect(put).toHaveBeenCalledOnce())
  const body = put.mock.calls[0][1] as { value: string }
  expect(JSON.parse(body.value).prices).toEqual([
    sample.prices[0],
    { ...sample.prices[1], models: { opus: 0 } },
  ])
})
