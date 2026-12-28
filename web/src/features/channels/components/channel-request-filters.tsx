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
import { useFormContext, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { FieldGroup, FieldLabel } from '@/components/ui/field'
import {
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'
import { Textarea } from '@/components/ui/textarea'
import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group'

import type { ChannelFormValues } from '../lib/channel-form'

export function ChannelRequestFilters(props: { disabled: boolean }) {
  const { t } = useTranslation()
  const form = useFormContext<ChannelFormValues>()
  const mode = useWatch({ control: form.control, name: 'ua_filter_mode' })

  return (
    <FieldGroup className='gap-4'>
      <FormField
        control={form.control}
        name='request_types'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Allowed request types')}</FormLabel>
            <FormControl>
              <ToggleGroup
                multiple
                aria-label={t('Allowed request types')}
                variant='outline'
                spacing={2}
                className='w-full flex-wrap gap-2'
                value={field.value ?? []}
                onValueChange={field.onChange}
                disabled={props.disabled}
              >
                <ToggleGroupItem value='sync'>{t('Sync')}</ToggleGroupItem>
                <ToggleGroupItem value='sse'>
                  {t('Streaming (SSE)')}
                </ToggleGroupItem>
                <ToggleGroupItem value='websocket'>
                  {t('WebSocket')}
                </ToggleGroupItem>
              </ToggleGroup>
            </FormControl>
            <FormDescription>
              {t(
                'Select one or more types, or leave all unselected to allow every type this channel supports.'
              )}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />
      <FormField
        control={form.control}
        name='ua_filter_mode'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('User-Agent filter')}</FormLabel>
            <FormControl>
              <RadioGroup
                aria-label={t('User-Agent filter')}
                className='flex flex-wrap gap-x-6 gap-y-3'
                value={field.value || 'off'}
                disabled={props.disabled}
                onValueChange={(value) => {
                  field.onChange(value === 'off' ? '' : value)
                  if (value === 'off') {
                    form.setValue('ua_keywords', [], { shouldDirty: true })
                    form.clearErrors('ua_keywords')
                  }
                }}
              >
                <FieldLabel>
                  <RadioGroupItem value='off' />
                  {t('No filter')}
                </FieldLabel>
                <FieldLabel>
                  <RadioGroupItem value='allowlist' />
                  {t('Whitelist')}
                </FieldLabel>
                <FieldLabel>
                  <RadioGroupItem value='denylist' />
                  {t('Blacklist')}
                </FieldLabel>
              </RadioGroup>
            </FormControl>
            {mode && (
              <FormDescription>
                {mode === 'allowlist'
                  ? t(
                      'Allow requests only when the User-Agent contains a listed keyword. An empty User-Agent is blocked.'
                    )
                  : t(
                      'Block requests when the User-Agent contains a listed keyword. An empty User-Agent is allowed.'
                    )}
              </FormDescription>
            )}
            <FormMessage />
          </FormItem>
        )}
      />
      {mode && (
        <FormField
          control={form.control}
          name='ua_keywords'
          render={({ field }) => (
            <FormItem>
              <FormLabel>{t('User-Agent keywords')}</FormLabel>
              <FormControl>
                <Textarea
                  {...field}
                  rows={3}
                  value={field.value?.join('\n') ?? ''}
                  onChange={(event) =>
                    field.onChange(event.target.value.split(/\r?\n/))
                  }
                  disabled={props.disabled}
                  aria-required
                />
              </FormControl>
              <FormDescription>
                {t(
                  'Enter up to 64 keywords, one per line and up to 128 characters each. Matching ignores case.'
                )}
              </FormDescription>
              <FormMessage />
            </FormItem>
          )}
        />
      )}
    </FieldGroup>
  )
}
