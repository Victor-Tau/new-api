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
import { useQuery } from '@tanstack/react-query'
import { useId } from 'react'
import { useFormContext, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Combobox } from '@/components/ui/combobox'
import {
  FieldDescription,
  FieldGroup,
  FieldLabel,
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
import { useDebounce } from '@/hooks/use-debounce'

import { getCPRCapabilities } from '../../api'
import type { ChannelFormValues } from '../../lib/channel-form'
import { CPR_FORWARD_HEADERS } from '../../types'

const headerOptions = CPR_FORWARD_HEADERS.map((value) => ({
  value,
  label: value.replaceAll(/\b[a-z]/g, (letter) => letter.toUpperCase()),
}))

export function CPRChannelSettings(props: {
  disabled?: boolean
  editing?: boolean
}) {
  const { t } = useTranslation()
  const { control, setValue, getValues, getFieldState } =
    useFormContext<ChannelFormValues>()
  const id = useId()
  const [mode, cache, ws, profileValue, originValue] = useWatch({
    control,
    name: [
      'cpr.mode',
      'cpr.cache_requests',
      'responses_websocket_enabled',
      'cpr.profile',
      'base_url',
    ],
  })
  const profile = profileValue?.trim() ?? ''
  const origin = (originValue?.trim() ?? '').replace(/\/+$/, '')
  const name = useDebounce(profile, 300)
  const base = useDebounce(origin, 300)
  const resolved = !!profile && !!origin && profile === name && origin === base
  const probe = useQuery({
    queryKey: ['cpr-capabilities', name, base],
    queryFn: ({ signal }) => getCPRCapabilities(name, base, signal),
    enabled: resolved && !props.disabled && mode !== 'direct',
    retry: false,
    gcTime: 0,
    refetchOnWindowFocus: false,
    meta: { errorToast: false },
  })
  const caps = resolved && probe.isSuccess ? probe.data : undefined
  const messages = {
    unknown_profile: t('CPR profile not found in the server inventory'),
    origin_mismatch: t('Base URL does not match the selected CPR profile'),
    invalid_profile: t(
      'Check the CPR profile, private addresses and TLS files'
    ),
    unavailable: t(
      'Cannot read transport settings. Check the gateway connection and TLS certificates.'
    ),
    out_of_sync: t('Sync the transport settings in Rust gateways.'),
    ready: t('CPR transport ready'),
  }
  function status() {
    if (!profile || !origin) {
      return t('Enter a profile and base URL to check gateway capabilities.')
    }
    if (probe.isError && resolved) return messages.unavailable
    if (!caps) return t('Checking configuration')
    return messages[caps.status]
  }
  const disabledHint = t('Enable this option in Rust gateways first.')
  const canCache = mode === 'observe' ? caps?.observe : caps?.cache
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
      disabled: !canCache,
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
      disabled: !caps?.chat,
      show: mode === 'private',
    },
    {
      name: 'cpr.chat_sse',
      label: t('Chat Completions SSE'),
      disabled: !caps?.chat,
      show: mode === 'private',
    },
    {
      name: 'cpr.multi_copy',
      label: t('Copy multiple matching ranges'),
      disabled: !caps?.multi_copy,
      show: mode === 'private' && cache,
    },
    {
      name: 'cpr.moved_images',
      label: t('Reuse images moved within a request'),
      disabled: !caps?.moved_images,
      show: mode === 'private' && cache,
    },
    {
      name: 'cpr.private_ws',
      label: t('Private WSS'),
      show: mode === 'private',
      disabled: !ws || !caps?.private_ws,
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
                    if (
                      next === 'private' &&
                      !props.editing &&
                      getValues('cpr.sample_permyriad') === 0 &&
                      !getFieldState('cpr.sample_permyriad').isDirty
                    ) {
                      // Selecting private transfer on a new channel should
                      // actually enable it. Preserve existing rollout choices.
                      setValue('cpr.sample_permyriad', 10000, {
                        shouldDirty: true,
                      })
                    }
                    field.onChange(next)
                  }}
                />
              </FormControl>
              <FormMessage />
            </FormItem>
          )}
        />
      </FieldGroup>
      {mode !== 'direct' && !props.disabled && (
        <div className='flex items-center justify-between gap-2'>
          <FieldDescription role='status'>{status()}</FieldDescription>
          <Button
            type='button'
            size='sm'
            variant='outline'
            disabled={!resolved || probe.isFetching}
            onClick={() => void probe.refetch()}
          >
            {t('Refresh')}
          </Button>
        </div>
      )}
      {mode === 'observe' && (
        <FieldDescription>
          {t(
            'Allow caching to measure reuse on sampled requests. Each request goes directly to CPR once.'
          )}
        </FieldDescription>
      )}
      {mode === 'private' && (
        <FieldDescription>
          {t(
            'Accelerate eligible streaming Responses. Enable other formats individually.'
          )}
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
                    onChange={(event) =>
                      field.onChange(Number(event.target.value))
                    }
                  />
                </FormControl>
                <FormDescription>
                  {t(
                    '0 keeps all sessions on direct transfer. 100 selects 1%.'
                  )}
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
                  <FormLabel>
                    {t('Gateway unavailable before sending')}
                  </FormLabel>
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
      <FormField
        control={control}
        name='cpr.forward_headers'
        render={({ field }) => (
          <FormItem>
            <FormControl>
              <FieldSet className='gap-2'>
                <FieldLegend variant='label'>
                  {t('Forward selected request headers')}
                </FieldLegend>
                <div className='grid gap-x-4 gap-y-3 sm:grid-cols-2 lg:grid-cols-3'>
                  {headerOptions.map(({ value, label }) => (
                    <div key={value} className='flex items-center gap-2'>
                      <Checkbox
                        id={`${id}-${value}`}
                        disabled={props.disabled}
                        checked={field.value?.includes(value) ?? false}
                        onBlur={field.onBlur}
                        onCheckedChange={(checked) => {
                          const headers = field.value ?? []
                          field.onChange(
                            checked
                              ? [...headers, value]
                              : headers.filter((header) => header !== value)
                          )
                        }}
                      />
                      <FieldLabel htmlFor={`${id}-${value}`}>
                        {label}
                      </FieldLabel>
                    </div>
                  ))}
                </div>
              </FieldSet>
            </FormControl>
            <FormDescription>
              {t(
                'CPR receives selected headers with HTTP requests and WebSocket handshakes. Session-Id also includes session_id.'
              )}{' '}
              {t(
                'User-Agent identifies the client software but cannot identify a session on its own. Enable account affinity in CPR to keep a session on the same account.'
              )}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />
      <FieldGroup className='gap-0 divide-y'>
        {toggles.map((toggle) => {
          if ('show' in toggle && !toggle.show) return null
          const unsupported = 'disabled' in toggle && toggle.disabled
          let description =
            'description' in toggle ? toggle.description : undefined
          if (
            unsupported &&
            caps?.status === 'ready' &&
            (toggle.name !== 'cpr.private_ws' || ws)
          ) {
            description = disabledHint
          }
          if (
            toggle.name === 'cpr.private_ws' &&
            cache &&
            caps?.ws_delta &&
            ws
          ) {
            description = t(
              'Cross-turn reuse is available for private WebSocket requests.'
            )
          }
          return (
            <FormField
              key={toggle.name}
              control={control}
              name={toggle.name}
              render={({ field }) => (
                <SettingsSwitchField
                  controlId={`${id}-${toggle.name}`}
                  label={toggle.label}
                  description={description}
                  disabled={props.disabled || (unsupported && !field.value)}
                  checked={field.value === true}
                  onCheckedChange={(next) => {
                    if (!next && toggle.name === 'cpr.cache_requests') {
                      setValue('cpr.multi_copy', false, { shouldDirty: true })
                      setValue('cpr.moved_images', false, { shouldDirty: true })
                    }
                    field.onChange(next)
                  }}
                />
              )}
            />
          )
        })}
      </FieldGroup>
    </FieldSet>
  )
}
