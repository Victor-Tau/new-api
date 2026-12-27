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
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useForm } from 'react-hook-form'
import { expect, test } from 'vitest'

import { Button } from '@/components/ui/button'
import { Form } from '@/components/ui/form'

import {
  CHANNEL_FORM_DEFAULT_VALUES,
  transformFormDataToCreatePayload,
  type ChannelFormValues,
} from '../../lib/channel-form'
import { CPRChannelSettings } from '../drawers/cpr-settings'

function CPRForm(props: { onSave: (settings: string) => void }) {
  const form = useForm<ChannelFormValues>({
    defaultValues: {
      ...CHANNEL_FORM_DEFAULT_VALUES,
      type: 65,
    },
  })
  return (
    <Form {...form}>
      <form
        onSubmit={form.handleSubmit((values) => {
          const result = transformFormDataToCreatePayload(values)
          props.onSave(result.channel.settings ?? '')
        })}
      >
        <CPRChannelSettings />
        <Button type='submit'>Save</Button>
      </form>
    </Form>
  )
}

test('private mode exposes optional paths and requires caching for image reuse', async () => {
  const user = userEvent.setup()
  const saved: string[] = []
  render(<CPRForm onSave={(settings) => saved.push(settings)} />)
  const mode = screen.getByRole('combobox', { name: 'Transport mode' })
  expect(mode).toHaveValue('Direct over Mesh')
  expect(screen.queryByRole('spinbutton')).not.toBeInTheDocument()
  await user.type(screen.getByRole('textbox', { name: /Trusted CPR profile/ }), 'east')
  await user.click(mode)
  await user.click(await screen.findByRole('option', { name: 'Private transfer' }))
  const sample = screen.getByRole('spinbutton', { name: 'Sessions per 10,000' })
  expect(sample).toHaveValue(0)
  await user.clear(sample)
  await user.type(sample, '100')
  const privateWS = screen.getByRole('switch', { name: 'Private WSS' })
  expect(privateWS).toHaveAttribute('aria-disabled', 'true')
  await user.click(privateWS)
  expect(privateWS).not.toBeChecked()
  const images = { name: 'Reuse images moved within a request' }
  expect(screen.queryByRole('switch', images)).not.toBeInTheDocument()
  const cache = screen.getByRole('switch', { name: 'Allow short-term request caching' })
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
  const caching = { name: 'Allow short-term request caching' }
  await user.click(mode)
  await user.click(await screen.findByRole('option', { name: 'Observe only' }))
  await user.click(screen.getByRole('switch', caching))
  expect(screen.getByRole('switch', caching)).toBeChecked()
  await user.click(mode)
  await user.click(await screen.findByRole('option', { name: 'Private transfer' }))
  expect(screen.getByRole('switch', caching)).not.toBeChecked()
})
