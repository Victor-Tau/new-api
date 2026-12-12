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
import { useMemo } from 'react'
import { useFormContext, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { MultiSelect } from '@/components/multi-select'
import { ComboboxInput } from '@/components/ui/combobox-input'
import { Field, FieldGroup, FieldLabel } from '@/components/ui/field'
import {
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'

import type { ChannelFormValues } from '../lib/channel-form'

const tierOptions = [
  { value: 'priority', label: 'priority' },
  { value: 'fast', label: 'fast' },
]

export function ServiceTierSetting(props: {
  models: string[]
  disabled: boolean
}) {
  const { t } = useTranslation()
  const form = useFormContext<ChannelFormValues>()
  const scope = useWatch({ control: form.control, name: 'service_tier_scope' })
  const options = useMemo(
    () =>
      props.models
        .filter((model) => model !== '*')
        .map((model) => ({ label: model, value: model })),
    [props.models]
  )

  return (
    <FieldGroup className='gap-4'>
      <FormField
        control={form.control}
        name='service_tier_scope'
        render={({ field }) => (
          <FormItem>
            <FormControl>
              <RadioGroup
                aria-label={t('Model scope')}
                className='flex flex-wrap gap-x-6 gap-y-3'
                value={field.value}
                disabled={props.disabled}
                onValueChange={(value) => {
                  field.onChange(value)
                  if (value !== 'selected') {
                    form.clearErrors('service_tier_models')
                  }
                  if (value === 'off') form.clearErrors('service_tier_value')
                }}
              >
                <FieldLabel>
                  <RadioGroupItem value='off' />
                  {t('Off')}
                </FieldLabel>
                <FieldLabel>
                  <RadioGroupItem value='all' />
                  {t('All models')}
                </FieldLabel>
                <FieldLabel>
                  <RadioGroupItem value='selected' />
                  {t('Specific models')}
                </FieldLabel>
              </RadioGroup>
            </FormControl>
            <FormDescription>
              {t(
                'Service tiers match upstream models after mapping. All aliases for the same upstream model share this rule.'
              )}
            </FormDescription>
          </FormItem>
        )}
      />
      {scope === 'selected' && (
        <FormField
          control={form.control}
          name='service_tier_models'
          render={({ field }) => (
            <FormItem className='min-w-0'>
              <FormLabel>{t('Upstream models')}</FormLabel>
              <FormControl>
                <MultiSelect
                  options={options}
                  selected={field.value ?? []}
                  onChange={field.onChange}
                  placeholder={t('Select models')}
                  emptyText={t('No models found')}
                  maxVisibleChips={6}
                  disabled={props.disabled}
                />
              </FormControl>
              {field.value?.some((model) => !props.models.includes(model)) && (
                <FormDescription className='text-warning'>
                  {t(
                    'Some selected models are no longer upstream targets. Review them before saving.'
                  )}
                </FormDescription>
              )}
              <FormMessage />
            </FormItem>
          )}
        />
      )}
      {(scope === 'all' || scope === 'selected') && (
        <>
          <FormField
            control={form.control}
            name='service_tier_value'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Service Tier')}</FormLabel>
                <FormControl>
                  <ComboboxInput
                    options={tierOptions}
                    value={field.value}
                    onValueChange={field.onChange}
                    placeholder={t('Select or enter a service tier')}
                    allowCustomValue
                    disabled={props.disabled}
                  />
                </FormControl>
                <FormMessage />
              </FormItem>
            )}
          />
          <FormField
            control={form.control}
            name='service_tier_billing'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Billing')}</FormLabel>
                <FormControl>
                  <RadioGroup
                    aria-label={t('Billing')}
                    className='sm:grid-cols-2'
                    value={field.value}
                    disabled={props.disabled}
                    onValueChange={field.onChange}
                  >
                    <FieldLabel>
                      <Field orientation='horizontal'>
                        <RadioGroupItem value='free' />
                        {t('Free upgrade')}
                      </Field>
                    </FieldLabel>
                    <FieldLabel>
                      <Field orientation='horizontal'>
                        <RadioGroupItem value='paid' />
                        {t('Use model pricing')}
                      </Field>
                    </FieldLabel>
                  </RadioGroup>
                </FormControl>
                <FormDescription>
                  {field.value === 'paid'
                    ? t(
                        'A surcharge applies only if the model pricing rules match the forced service tier.'
                      )
                    : t(
                        'Base charges still apply. The service tier adds no extra charge.'
                      )}
                </FormDescription>
              </FormItem>
            )}
          />
        </>
      )}
    </FieldGroup>
  )
}
