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
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useForm } from 'react-hook-form'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { Button } from '@/components/ui/button'
import { Form } from '@/components/ui/form'
import { api } from '@/lib/api'

import {
  CHANNEL_FORM_DEFAULT_VALUES,
  transformFormDataToCreatePayload,
  type ChannelFormValues,
} from '../../lib/channel-form'
import { CPRChannelSettings } from '../drawers/cpr-settings'

beforeEach(() => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        status: 'ready',
        cache: true,
        observe: true,
        moved_images: true,
        chat: false,
        private_ws: true,
      },
    },
  })
})
afterEach(() => {
  vi.restoreAllMocks()
})

function CPRForm(props: {
  editing?: boolean
  onSave: (settings: string) => void
}) {
  const form = useForm<ChannelFormValues>({
    defaultValues: {
      ...CHANNEL_FORM_DEFAULT_VALUES,
      type: 65,
      base_url: 'https://example.test',
    },
  })
  return (
    <QueryClientProvider client={new QueryClient()}>
      <Form {...form}>
        <form
          onSubmit={form.handleSubmit((values) => {
            const result = transformFormDataToCreatePayload(values)
            props.onSave(result.channel.settings ?? '')
          })}
        >
          <CPRChannelSettings editing={props.editing} />
          <Button type='submit'>Save</Button>
        </form>
      </Form>
    </QueryClientProvider>
  )
}

test('request headers are opt-in and stay selected across transport modes', async () => {
  const user = userEvent.setup()
  const saved: string[] = []
  render(<CPRForm onSave={(settings) => saved.push(settings)} />)
  const header = (name: string) => screen.getByRole('checkbox', { name })
  expect(screen.getAllByRole('checkbox')).toHaveLength(5)
  for (const name of [
    'Session-Id',
    'Thread-Id',
    'X-Session-Id',
    'X-Conversation-Id',
    'User-Agent',
  ]) {
    expect(header(name)).not.toBeChecked()
  }
  await user.click(screen.getByText('Session-Id'))
  expect(header('Session-Id')).toBeChecked()
  expect(header('X-Session-Id')).not.toBeChecked()
  const mode = screen.getByRole('combobox', { name: 'Transport mode' })
  await user.click(mode)
  await user.click(await screen.findByRole('option', { name: 'Observe only' }))
  await user.click(header('Thread-Id'))
  await user.click(mode)
  await user.click(
    await screen.findByRole('option', { name: 'Private transfer' })
  )
  header('User-Agent').focus()
  await user.keyboard(' ')
  await user.click(header('X-Session-Id'))
  await user.click(header('X-Conversation-Id'))
  await user.click(header('Session-Id'))
  await user.click(screen.getByRole('button', { name: 'Save' }))
  expect(JSON.parse(saved[0]).cpr.forward_headers).toEqual([
    'thread-id',
    'x-session-id',
    'x-conversation-id',
    'user-agent',
  ])
})

test('private mode exposes optional paths and requires caching for image reuse', async () => {
  const user = userEvent.setup()
  const saved: string[] = []
  render(<CPRForm onSave={(settings) => saved.push(settings)} />)
  const mode = screen.getByRole('combobox', { name: 'Transport mode' })
  expect(mode).toHaveValue('Direct over Mesh')
  expect(screen.queryByRole('spinbutton')).not.toBeInTheDocument()
  await user.type(
    screen.getByRole('textbox', { name: /Trusted CPR profile/ }),
    'east'
  )
  await user.click(mode)
  await user.click(
    await screen.findByRole('option', { name: 'Private transfer' })
  )
  const sample = screen.getByRole('spinbutton', { name: 'Sessions per 10,000' })
  expect(sample).toHaveValue(10000)
  await user.clear(sample)
  await user.type(sample, '100')
  const privateWS = screen.getByRole('switch', { name: 'Private WSS' })
  expect(privateWS).toHaveAttribute('aria-disabled', 'true')
  await user.click(privateWS)
  expect(privateWS).not.toBeChecked()
  const images = { name: 'Reuse images moved within a request' }
  expect(screen.queryByRole('switch', images)).not.toBeInTheDocument()
  const cache = screen.getByRole('switch', {
    name: 'Allow short-term request caching',
  })
  await screen.findByText('CPR transport ready')
  expect(
    screen.getByRole('switch', { name: 'Chat Completions SSE' })
  ).toHaveAttribute('aria-disabled', 'true')
  cache.focus()
  await user.keyboard(' ')
  await user.click(screen.getByRole('switch', images))
  await user.click(screen.getByRole('button', { name: 'Save' }))
  expect(JSON.parse(saved[0]).cpr).toMatchObject({
    profile: 'east',
    mode: 'private',
    sample_permyriad: 100,
    cache_requests: true,
    moved_images: true,
    multi_copy: false,
    private_ws: false,
  })
})

test('allowing observation never opts private transfers into body retention', async () => {
  const user = userEvent.setup()
  render(<CPRForm onSave={() => {}} />)
  const mode = screen.getByRole('combobox', { name: 'Transport mode' })
  await user.type(
    screen.getByRole('textbox', { name: /Trusted CPR profile/ }),
    'east'
  )
  const caching = { name: 'Allow short-term request caching' }
  await user.click(mode)
  await user.click(await screen.findByRole('option', { name: 'Observe only' }))
  await screen.findByText('CPR transport ready')
  await user.click(screen.getByRole('switch', caching))
  expect(screen.getByRole('switch', caching)).toBeChecked()
  await user.click(mode)
  await user.click(
    await screen.findByRole('option', { name: 'Private transfer' })
  )
  expect(screen.getByRole('switch', caching)).not.toBeChecked()
})

test('a profile mismatch prevents enabling gateway options and is explained inline', async () => {
  vi.mocked(api.get).mockResolvedValue({
    data: { success: true, data: { status: 'origin_mismatch' } },
  })
  const user = userEvent.setup()
  render(<CPRForm onSave={() => {}} />)
  await user.type(
    screen.getByRole('textbox', { name: /Trusted CPR profile/ }),
    'west'
  )
  await user.click(screen.getByRole('combobox', { name: 'Transport mode' }))
  await user.click(
    await screen.findByRole('option', { name: 'Private transfer' })
  )
  await waitFor(() =>
    expect(
      screen.getByText('Base URL does not match the selected CPR profile')
    ).toBeVisible()
  )
  expect(
    screen.getByRole('switch', { name: 'Allow short-term request caching' })
  ).toHaveAttribute('aria-disabled', 'true')
})

test('changing modes on existing channels preserves an explicit zero rollout', async () => {
  const user = userEvent.setup()
  render(<CPRForm editing onSave={() => {}} />)
  await user.click(screen.getByRole('combobox', { name: 'Transport mode' }))
  await user.click(
    await screen.findByRole('option', { name: 'Private transfer' })
  )
  expect(
    screen.getByRole('spinbutton', { name: 'Sessions per 10,000' })
  ).toHaveValue(0)
})
