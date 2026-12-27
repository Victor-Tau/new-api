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
import { useId } from 'react'
import { useFormContext, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { Combobox } from '@/components/ui/combobox'
import {
  FieldDescription,
  FieldGroup,
  FieldLegend,
  FieldSet,
} from '@/components/ui/field'
import {
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { SettingsSwitchField } from '@/features/system-settings/components/settings-form-layout'

import type { ChannelFormValues } from '../../lib/channel-form'

export function CPRChannelSettings(props: { disabled?: boolean }) {
  const { t } = useTranslation()
  const { control, setValue } = useFormContext<ChannelFormValues>()
  const id = useId()
  const [mode, cache, ws] = useWatch({
    control,
    name: ['cpr.mode', 'cpr.cache_requests', 'responses_websocket_enabled'],
  })
  const modes = [
    { value: 'direct', label: t('Direct over Mesh') },
    { value: 'observe', label: t('Observe only') },
    { value: 'private', label: t('Private transfer') },
  ]
  const fallback = [
    { value: 'reject', label: t('Reject request') },
    { value: 'direct_mesh', label: t('Direct over Mesh') },
  ]
  const toggles = [
    { name: 'cpr.direct_zstd', label: t('Compress direct requests with Zstd') },
    {
      name: 'cpr.cache_requests',
      label: t('Allow short-term request caching'),
      show: mode !== 'direct',
      description: t(
        'Requires server approval. Observation keeps digests. Private transfer may keep the full request, including images, on the US gateway.'
      ),
    },
    {
      name: 'cpr.sync_responses',
      label: t('Synchronous Responses'),
      show: mode === 'private',
    },
    {
      name: 'cpr.chat_json',
      label: t('Chat Completions JSON'),
      show: mode === 'private',
    },
    {
      name: 'cpr.chat_sse',
      label: t('Chat Completions SSE'),
      show: mode === 'private',
    },
    {
      name: 'cpr.multi_copy',
      label: t('Copy multiple matching ranges'),
      show: mode === 'private' && cache,
    },
    {
      name: 'cpr.moved_images',
      label: t('Reuse images moved within a request'),
      show: mode === 'private' && cache,
    },
    {
      name: 'cpr.private_ws',
      label: t('Private WSS'),
      show: mode === 'private',
      disabled: !ws,
      description: t(
        'Requires Responses WebSocket. Leave this off for direct WSS over Mesh.'
      ),
    },
  ] as const

  return (
    <FieldSet disabled={props.disabled} className='border-y py-4'>
      <FieldLegend>{t('CPR transport')}</FieldLegend>
      <FieldGroup className='grid gap-4 sm:grid-cols-2'>
        <FormField
          control={control}
          name='cpr.profile'
          render={({ field }) => (
            <FormItem>
              <FormLabel required>{t('Trusted CPR profile')}</FormLabel>
              <FormControl>
                <Input {...field} maxLength={64} autoComplete='off' />
              </FormControl>
              <FormMessage />
            </FormItem>
          )}
        />
        <FormField
          control={control}
          name='cpr.mode'
          render={({ field }) => (
            <FormItem>
              <FormLabel>{t('Transport mode')}</FormLabel>
              <FormControl>
                <Combobox
                  disabled={props.disabled}
                  options={modes}
                  value={field.value}
                  onValueChange={(next: string | null) => {
                    if (!next || next === field.value) return
                    // Consent to retain digests never authorizes retaining
                    // the original request when switching to private mode.
                    setValue('cpr.cache_requests', false, { shouldDirty: true })
                    field.onChange(next)
                  }}
                />
              </FormControl>
              <FormMessage />
            </FormItem>
          )}
        />
      </FieldGroup>
      {mode === 'observe' && (
        <FieldDescription>
          {t('Allow caching to measure reuse on sampled requests. Each request goes directly to CPR once.')}
        </FieldDescription>
      )}
      {mode === 'private' && (
        <FieldDescription>
          {t('Accelerate eligible streaming Responses. Enable other formats individually.')}
        </FieldDescription>
      )}
      {mode !== 'direct' && (
        <FieldGroup className='grid items-start gap-4 sm:grid-cols-2'>
          <FormField
            control={control}
            name='cpr.sample_permyriad'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Sessions per 10,000')}</FormLabel>
                <FormControl>
                  <Input
                    {...field}
                    type='number'
                    min={0}
                    max={10000}
                    step={1}
                    onChange={(event) => field.onChange(Number(event.target.value))}
                  />
                </FormControl>
                <FormDescription>
                  {t('0 keeps all sessions on direct transfer. 100 selects 1%.')}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )}
          />
          {mode === 'private' && (
            <FormField
              control={control}
              name='cpr.on_unavailable'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Gateway unavailable before sending')}</FormLabel>
                  <FormControl>
                    <Combobox
                      disabled={props.disabled}
                      options={fallback}
                      value={field.value}
                      onValueChange={field.onChange}
                    />
                  </FormControl>
                  <FormDescription>
                    {t('Certificate or identity errors always stop delivery.')}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
          )}
        </FieldGroup>
      )}
      <FieldGroup className='divide-y gap-0'>
        {toggles.map((toggle) => {
          if ('show' in toggle && !toggle.show) return null
          return (
            <FormField
              key={toggle.name}
              control={control}
              name={toggle.name}
              render={({ field }) => (
                <SettingsSwitchField
                  controlId={`${id}-${toggle.name}`}
                  label={toggle.label}
                  description={'description' in toggle && toggle.description}
                  disabled={props.disabled || ('disabled' in toggle && toggle.disabled)}
                  checked={field.value === true}
                  onCheckedChange={field.onChange}
                />
              )}
            />
          )
        })}
      </FieldGroup>
    </FieldSet>
  )
}
