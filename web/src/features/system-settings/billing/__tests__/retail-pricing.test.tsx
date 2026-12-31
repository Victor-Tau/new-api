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
import userEvent from '@testing-library/user-event'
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
  used_prices: ['sale'],
  used_discounts: [],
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
  const { rerender } = render(<Fixture>{children}</Fixture>)
  return {
    put,
    rerender: (child: ReactNode) => rerender(<Fixture>{child}</Fixture>),
  }
}
afterEach(() => vi.restoreAllMocks())

function card(name: string) {
  return screen.getByRole('button', { name: new RegExp(name) })
}

it('sends only the price rules and version when adding model and vendor overrides', async () => {
  const { put } = setup(<RetailPricingSection raw={JSON.stringify(sample)} />)
  expect(screen.queryByLabelText('User ID')).toBeNull()
  expect(card('sale')).toHaveAttribute('aria-expanded', 'false')
  expect(card('sale')).toHaveTextContent('×0.1')
  fireEvent.click(card('sale'))
  const sale = within(screen.getByRole('group', { name: 'sale' }))
  expect(sale.queryByRole('button', { name: 'Remove group' })).toBeNull()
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
    version: sample.version,
    prices: [
      sample.prices[0],
      { ...sample.prices[1], vendors: { 77: 0.25 }, models: { opus: 0.2 } },
    ],
  })
})

it('keeps discounts in application order until explicitly moved and saves only global rules', async () => {
  const { put } = setup(
    <RetailPricingSection
      raw={JSON.stringify({ ...sample, used_discounts: ['VIP1'] })}
      discounts
    />
  )
  expect(screen.queryByLabelText('User ID')).toBeNull()
  fireEvent.click(card('student'))
  fireEvent.click(card('VIP1'))
  expect(card('student')).toHaveAttribute('aria-expanded', 'true')
  const vip = within(screen.getByRole('group', { name: 'VIP1' }))
  expect(vip.queryByRole('button', { name: 'Remove group' })).toBeNull()
  expect(vip.getByRole('button', { name: 'Move up' })).toBeDisabled()
  const student = within(screen.getByRole('group', { name: 'student' }))
  fireEvent.change(student.getByLabelText('Global multiplier'), {
    target: { value: '0.7' },
  })
  fireEvent.click(student.getByRole('button', { name: 'Move up' }))
  expect(student.getByRole('button', { name: 'Move up' })).toBeDisabled()
  expect(student.getByLabelText('Global multiplier')).toHaveValue(0.7)
  fireEvent.click(screen.getByRole('button', { name: 'Save Changes' }))
  await waitFor(() => expect(put).toHaveBeenCalledOnce())
  const body = put.mock.calls[0][1] as { value: string }
  expect(JSON.parse(body.value)).toEqual({
    version: sample.version,
    discounts: [{ name: 'student', global: 0.7 }, sample.discounts[0]],
  })
})

it('protects automatic email discounts against removal', () => {
  setup(
    <RetailPricingSection
      raw={JSON.stringify(sample)}
      emailRules='{"enabled":true,"rules":[{"suffix":"edu","group":"student"}]}'
      discounts
    />
  )
  expect(card('student')).toHaveTextContent('Automatic')
  fireEvent.click(card('student'))
  expect(screen.queryByRole('button', { name: 'Remove group' })).toBeNull()
})

it.each([
  [false, 'Add price group'],
  [true, 'Add discount group'],
] as const)(
  'creates a focused draft only after confirming the name (discounts = %s)',
  async (discounts, label) => {
    const user = userEvent.setup()
    const { put } = setup(
      <RetailPricingSection
        raw={JSON.stringify({ ...sample, discounts: [] })}
        discounts={discounts}
      />
    )
    const add = screen.getByRole('button', { name: label })
    await user.click(add)
    expect(screen.getByLabelText('Group name')).toHaveFocus()
    await user.type(screen.getByLabelText('Group name'), 'trial')
    await user.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(add).toHaveFocus()
    expect(screen.queryByText('trial')).toBeNull()
    expect(screen.getByRole('button', { name: 'Save Changes' })).toBeDisabled()
    await user.click(add)
    const input = screen.getByLabelText('Group name')
    await user.type(input, discounts ? 'vip1' : 'default')
    expect(input).toHaveAttribute('aria-invalid', 'true')
    expect(screen.getByRole('button', { name: 'Add group' })).toBeDisabled()
    await user.clear(input)
    await user.type(input, 'trial{Enter}')
    expect(card('trial')).toHaveAttribute('aria-expanded', 'true')
    const global = screen.getByLabelText('Global multiplier')
    expect(global).toHaveFocus()
    expect(global).toHaveValue(1)
    expect(put).not.toHaveBeenCalled()
  }
)

it('returns to an invalid override inside a collapsed discount group on save', async () => {
  const { put } = setup(
    <RetailPricingSection raw={JSON.stringify(sample)} discounts />
  )
  fireEvent.click(card('VIP1'))
  fireEvent.change(screen.getByLabelText('Model name'), {
    target: { value: 'opus' },
  })
  fireEvent.click(screen.getByRole('button', { name: 'Add model' }))
  const input = screen.getByLabelText('opus')
  fireEvent.change(input, { target: { value: '0' } })
  expect(input).toHaveAttribute('aria-invalid', 'true')
  fireEvent.click(card('VIP1'))
  expect(card('VIP1')).toHaveTextContent('Invalid multiplier')
  await waitFor(() => expect(input).not.toBeVisible())
  fireEvent.click(screen.getByRole('button', { name: 'Save Changes' }))
  expect(card('VIP1')).toHaveAttribute('aria-expanded', 'true')
  await waitFor(() => expect(input).toHaveFocus())
  expect(input).toBeVisible()
  expect(put).not.toHaveBeenCalled()
})

it('does not overwrite an unsaved draft or submit it against a newer version', () => {
  const { put, rerender } = setup(
    <RetailPricingSection raw={JSON.stringify(sample)} />
  )
  fireEvent.click(card('sale'))
  fireEvent.change(screen.getByLabelText('Global multiplier'), {
    target: { value: '0.25' },
  })
  rerender(
    <RetailPricingSection raw={JSON.stringify({ ...sample, version: 6 })} />
  )
  expect(screen.getByLabelText('Global multiplier')).toHaveValue(0.25)
  expect(screen.getByRole('alert')).toHaveTextContent(/changed/)
  expect(screen.getByRole('button', { name: 'Save Changes' })).toBeDisabled()
  fireEvent.click(screen.getByRole('button', { name: 'Reset' }))
  expect(card('sale')).toHaveTextContent('×0.1')
  expect(put).not.toHaveBeenCalled()
})

it('keeps invalid saved policy read-only and sends no update', () => {
  const { put } = setup(<RetailPricingSection raw='{}' />)
  expect(screen.getByRole('alert')).toHaveTextContent('Failed to load settings')
  expect(screen.queryByRole('button', { name: 'Save Changes' })).toBeNull()
  expect(put).not.toHaveBeenCalled()
})

it('saves stacking and amount discounts independently of consumption pricing', async () => {
  const { put } = setup(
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
  const { put } = setup(<RetailPricingSection raw={JSON.stringify(sample)} />)
  const user = userEvent.setup()
  card('sale').focus()
  await user.keyboard('{Enter}')
  expect(await screen.findByText('Compare price lists')).toBeVisible()
  fireEvent.change(screen.getByLabelText('Model name'), {
    target: { value: 'opus' },
  })
  fireEvent.click(screen.getByRole('button', { name: 'Add model' }))
  fireEvent.change(screen.getByLabelText('opus'), { target: { value: '0' } })
  expect(screen.getByText(/^Model override ·/)).toHaveTextContent('×0')
  fireEvent.change(screen.getByLabelText('Model name'), {
    target: { value: 'draft' },
  })
  fireEvent.click(card('default'))
  expect(card('sale')).toHaveAttribute('aria-expanded', 'true')
  fireEvent.click(card('sale'))
  expect(card('sale')).toHaveAttribute('aria-expanded', 'false')
  expect(card('default')).toHaveAttribute('aria-expanded', 'true')
  fireEvent.click(card('sale'))
  const sale = within(screen.getByRole('group', { name: 'sale' }))
  expect(sale.getByLabelText('opus')).toHaveValue(0)
  expect(sale.getByLabelText('Model name')).toHaveValue('draft')
  fireEvent.click(screen.getByRole('button', { name: 'Save Changes' }))
  await waitFor(() => expect(put).toHaveBeenCalledOnce())
  const body = put.mock.calls[0][1] as { value: string }
  expect(JSON.parse(body.value).prices).toEqual([
    sample.prices[0],
    { ...sample.prices[1], models: { opus: 0 } },
  ])
})

it('retains a batch selection on collapse and restores inheritance for only that group', async () => {
  const user = userEvent.setup()
  setup(<RetailPricingSection raw={JSON.stringify(sample)} />)
  fireEvent.click(card('sale'))
  const models = await screen.findByLabelText('Models')
  await user.click(models)
  await user.click(await screen.findByRole('option', { name: /opus/ }))
  await user.keyboard('{Escape}')
  fireEvent.change(screen.getByLabelText('Multiplier'), {
    target: { value: '0.23' },
  })
  fireEvent.click(card('sale'))
  fireEvent.click(card('default'))
  fireEvent.click(card('sale'))
  const sale = within(screen.getByRole('region', { name: /sale/ }))
  expect(sale.getByLabelText('Multiplier')).toHaveValue(0.23)
  fireEvent.click(sale.getByRole('button', { name: 'Apply to selection' }))
  expect(screen.getByText(/^Model override ·/)).toHaveTextContent('×0.23')
  expect(screen.getByText(/^Inherited global rate ·/)).toHaveTextContent('×1')
  await user.click(models)
  await user.click(await screen.findByRole('option', { name: /opus/ }))
  await user.keyboard('{Escape}')
  fireEvent.click(sale.getByRole('button', { name: 'Restore inheritance' }))
  expect(screen.queryByText(/^Model override ·/)).toBeNull()
  expect(screen.getAllByText(/^Inherited global rate ·/)).toHaveLength(2)
})
