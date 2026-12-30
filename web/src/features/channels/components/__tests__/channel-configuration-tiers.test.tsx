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
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { fixture } from './channel-configuration-fixture'
import { ConfigurationHarness } from './channel-configuration-harness'

test('a new channel can force priority for all models with no surcharge', async () => {
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness />)
  await user.click(screen.getByRole('option', { name: /^OpenAI / }))
  fireEvent.change(screen.getByLabelText('API Key *'), {
    target: { value: 'test-key' },
  })
  await user.type(
    screen.getByRole('combobox', { name: 'Select models or add custom ones' }),
    'model-a,'
  )
  await user.keyboard('{Escape}')
  await user.click(screen.getByRole('tab', { name: /Request & Response/ }))
  await user.click(screen.getByRole('button', { name: 'Force service tier' }))
  await user.click(screen.getByRole('radio', { name: 'All models' }))
  await user.click(screen.getByRole('button', { name: 'Create Channel' }))
  await waitFor(() => expect(post).toHaveBeenCalledOnce())
  const payload = post.mock.calls[0]?.[1] as { channel: { settings: string } }
  expect(JSON.parse(payload.channel.settings).force_service_tier).toEqual({
    value: 'priority',
    billing: 'free',
    models: ['*'],
  })
})

test('a forced tier validates model selection and custom values before saving the paid rule', async () => {
  fixture.channel.models = 'custom-model,second-model'
  fixture.channel.settings = '{"allow_service_tier":true,"custom_setting":42}'
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('tab', { name: /Request & Response/ }))
  await user.click(screen.getByRole('button', { name: 'Force service tier' }))
  const panel = within(
    screen.getByRole('group', { name: 'Force service tier' })
  )
  expect(panel.getByRole('radio', { name: 'Off' })).toBeChecked()
  expect(panel.queryByRole('combobox')).not.toBeInTheDocument()
  await user.click(panel.getByRole('radio', { name: 'Specific models' }))
  const tier = panel.getByRole('combobox', { name: 'Service Tier' })
  expect(tier).toHaveValue('priority')
  expect(panel.getByRole('radio', { name: 'Free upgrade' })).toBeChecked()
  fireEvent.change(tier, { target: { value: '模'.repeat(22) } })
  const save = screen.getByRole('button', { name: 'Update Channel' })
  await user.click(save)
  expect(
    await panel.findByText('Please select at least one model')
  ).toBeVisible()
  expect(tier).toHaveAttribute('aria-invalid', 'true')
  expect(put).not.toHaveBeenCalled()
  const models = panel.getByRole('combobox', { name: 'Select models' })
  expect(models).toHaveAttribute('aria-invalid', 'true')
  await user.click(models)
  await user.click(await screen.findByRole('option', { name: 'second-model' }))
  await user.keyboard('{Escape}')
  await user.clear(tier)
  await user.type(tier, 'custom-fast{Enter}')
  await user.click(panel.getByRole('radio', { name: 'Use model pricing' }))
  await user.click(save)
  await waitFor(() => expect(put).toHaveBeenCalledOnce())
  const payload = put.mock.calls[0]?.[1] as { settings: string }
  expect(JSON.parse(payload.settings)).toMatchObject({
    custom_setting: 42,
    allow_service_tier: true,
    force_service_tier: {
      models: ['second-model'],
      value: 'custom-fast',
      billing: 'paid',
    },
  })
})

test('tier choices use final upstream names without publishing them to clients', async () => {
  fixture.channel.models = '6.2astra,second,unchanged,alias@effort:high'
  fixture.channel.model_mapping =
    '{"6.2astra":"6.3astra","second":"6.2astra","alias":"middle","middle":"final"}'
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('tab', { name: /Routing & Mapping/ }))
  expect(
    screen.queryByRole('button', { name: 'Add missing models' })
  ).not.toBeInTheDocument()
  await user.click(screen.getByRole('tab', { name: /Request & Response/ }))
  await user.click(screen.getByRole('button', { name: 'Force service tier' }))
  const panel = within(
    screen.getByRole('group', { name: 'Force service tier' })
  )
  await user.click(panel.getByRole('radio', { name: 'Specific models' }))
  await user.click(panel.getByRole('combobox', { name: 'Select models' }))
  const target = await screen.findByRole('option', { name: '6.3astra' })
  expect(
    screen.queryByRole('option', { name: '6.2astra' })
  ).not.toBeInTheDocument()
  expect(
    screen.queryByRole('option', { name: 'second' })
  ).not.toBeInTheDocument()
  expect(screen.getByRole('option', { name: 'unchanged' })).toBeVisible()
  expect(screen.getByRole('option', { name: 'final' })).toBeVisible()
  expect(
    screen.queryByRole('option', { name: 'middle' })
  ).not.toBeInTheDocument()
  await user.click(target)
  await user.keyboard('{Escape}')
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalledOnce())
  const payload = put.mock.calls[0]?.[1] as { models: string; settings: string }
  expect(payload.models).toBe('6.2astra,second,unchanged,alias@effort:high')
  expect(JSON.parse(payload.settings).force_service_tier).toEqual({
    models: ['6.3astra'],
    value: 'priority',
    billing: 'free',
  })
})

test('a saved paid tier on a former alias is flagged and can be disabled without changing passthrough', async () => {
  fixture.channel.model_mapping = '{"custom-model":"new-upstream"}'
  fixture.channel.settings = JSON.stringify({
    force_service_tier: {
      value: 'fast',
      billing: 'paid',
      models: ['custom-model'],
    },
  })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  const tab = screen.getByRole('tab', { name: /Request & Response/ })
  expect(tab).toHaveAccessibleName(/Configured/)
  await user.click(tab)
  await user.click(screen.getByRole('button', { name: 'Force service tier' }))
  const panel = within(
    screen.getByRole('group', { name: 'Force service tier' })
  )
  expect(panel.getByRole('radio', { name: 'Specific models' })).toBeChecked()
  expect(panel.getByText('custom-model')).toBeVisible()
  expect(
    panel.getByText(
      'Some selected models are no longer upstream targets. Review them before saving.'
    )
  ).toBeVisible()
  expect(panel.getByRole('combobox', { name: 'Service Tier' })).toHaveValue(
    'fast'
  )
  expect(panel.getByRole('radio', { name: 'Use model pricing' })).toBeChecked()
  await user.click(panel.getByRole('radio', { name: 'Off' }))
  expect(tab).not.toHaveAccessibleName(/Configured/)
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalledOnce())
  const payload = put.mock.calls[0]?.[1] as { settings: string }
  const settings = JSON.parse(payload.settings)
  expect(settings).not.toHaveProperty('force_service_tier')
  expect(settings.allow_service_tier).toBe(false)
})

test('a tier without a model list targets all models and supports keyboard selection', async () => {
  fixture.channel.settings =
    '{"force_service_tier":{"value":"priority","billing":"free"}}'
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('tab', { name: /Request & Response/ }))
  await user.click(screen.getByRole('button', { name: 'Force service tier' }))
  const panel = within(
    screen.getByRole('group', { name: 'Force service tier' })
  )
  expect(panel.getByRole('radio', { name: 'All models' })).toBeChecked()
  const tier = panel.getByRole('combobox', { name: 'Service Tier' })
  await user.click(tier)
  await user.keyboard('{ArrowDown}{ArrowDown}{Enter}')
  expect(tier).toHaveValue('fast')
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalledOnce())
  const payload = put.mock.calls[0]?.[1] as { settings: string }
  expect(JSON.parse(payload.settings).force_service_tier).toEqual({
    value: 'fast',
    billing: 'free',
    models: ['*'],
  })
})
