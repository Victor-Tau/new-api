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
import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { FieldError } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { getVendors } from '@/features/models/api'
import { vendorsQueryKeys } from '@/features/models/lib'
import { requireServerSuccess } from '@/lib/server-error-message'

import { validMultiplier, type Rate } from './retail-policy'

export function RateInput(props: {
  label: string
  value: number
  max?: number
  onChange: (value: number) => void
}) {
  const { t } = useTranslation()
  const id = useId()
  const invalid =
    props.max !== undefined && !validMultiplier(props.value, props.max)
  return (
    <div className='grid min-w-0 gap-2'>
      <Label htmlFor={id} className='break-all'>
        {props.label}
      </Label>
      <Input
        id={id}
        aria-invalid={invalid}
        aria-describedby={invalid ? `${id}-error` : undefined}
        type='number'
        min={props.max === 1 ? 0.000001 : 0}
        max={props.max}
        step='any'
        value={Number.isFinite(props.value) ? props.value : ''}
        required
        onChange={(e) => props.onChange(e.target.valueAsNumber)}
      />
      {invalid && (
        <FieldError id={`${id}-error`}>
          {props.max === 1
            ? t('Use a multiplier from 0.000001 to 1.')
            : t('Use zero or a multiplier from 0.000001 to 10,000.')}
        </FieldError>
      )}
    </div>
  )
}

export function RetailRates(props: {
  rate: Rate
  discounts?: boolean
  onChange: (rate: Rate) => void
  onRemove?: () => void
  onMoveUp?: () => void
  onMoveDown?: () => void
}) {
  const { t } = useTranslation()
  const [vendor, setVendor] = useState('')
  const [model, setModel] = useState('')
  const vendorsQuery = useQuery({
    queryKey: vendorsQueryKeys.list({ page_size: 1000 }),
    staleTime: 60_000,
    queryFn: async () =>
      requireServerSuccess(await getVendors({ page_size: 1000 })),
  })
  const vendors = vendorsQuery.data?.data?.items ?? []
  const rate = props.rate
  const max = props.discounts ? 1 : 10000
  const change = (field: 'models' | 'vendors', key: string, value?: number) => {
    const map = { ...rate[field] }
    if (value === undefined) delete map[key]
    else map[key] = value
    props.onChange({ ...rate, [field]: map })
  }
  return (
    <fieldset className='grid min-w-0 gap-3'>
      <legend className='sr-only'>{rate.name}</legend>
      <div className='flex flex-wrap items-end justify-between gap-2'>
        <RateInput
          label={t('Global multiplier')}
          max={max}
          value={rate.global}
          onChange={(global) => props.onChange({ ...rate, global })}
        />
        <div className='flex flex-wrap gap-2'>
          {props.discounts && (
            <>
              <Button
                type='button'
                variant='outline'
                disabled={!props.onMoveUp}
                onClick={props.onMoveUp}
              >
                {t('Move up')}
              </Button>
              <Button
                type='button'
                variant='outline'
                disabled={!props.onMoveDown}
                onClick={props.onMoveDown}
              >
                {t('Move down')}
              </Button>
            </>
          )}
          {props.onRemove && (
            <Button type='button' variant='outline' onClick={props.onRemove}>
              {t('Remove group')}
            </Button>
          )}
        </div>
      </div>
      {(['vendors', 'models'] as const).map((field) => (
        <div key={field} className='grid gap-3 sm:grid-cols-2'>
          {Object.entries(rate[field] ?? {}).map(([name, value]) => {
            let label = name
            if (field === 'vendors') {
              label =
                vendors.find((v) => String(v.id) === name)?.name ?? `#${name}`
            }
            return (
              <div key={name} className='flex min-w-0 items-end gap-2'>
                <RateInput
                  label={label}
                  max={max}
                  value={value}
                  onChange={(next) => change(field, name, next)}
                />
                <Button
                  type='button'
                  variant='outline'
                  onClick={() => change(field, name)}
                >
                  {t('Remove')}
                </Button>
              </div>
            )
          })}
        </div>
      ))}
      <div className='grid gap-3 sm:grid-cols-2'>
        <div className='flex min-w-0 items-center gap-2'>
          <NativeSelect
            aria-label={t('Vendor')}
            value={vendor}
            onChange={(e) => setVendor(e.target.value)}
            className='w-full min-w-0'
          >
            <NativeSelectOption value=''>{t('Vendor')}</NativeSelectOption>
            {vendors.map((v) => (
              <NativeSelectOption
                key={v.id}
                value={v.id}
                disabled={Object.hasOwn(rate.vendors ?? {}, v.id)}
              >
                {v.name}
              </NativeSelectOption>
            ))}
          </NativeSelect>
          <Button
            type='button'
            variant='outline'
            disabled={!vendor || Object.hasOwn(rate.vendors ?? {}, vendor)}
            onClick={() => {
              change('vendors', vendor, rate.global)
              setVendor('')
            }}
          >
            {t('Add vendor')}
          </Button>
        </div>
        <div className='flex min-w-0 items-center gap-2'>
          <Input
            aria-label={t('Model name')}
            placeholder={t('Model name')}
            value={model}
            maxLength={128}
            onChange={(e) => setModel(e.target.value)}
          />
          <Button
            type='button'
            variant='outline'
            disabled={
              !model.trim() || Object.hasOwn(rate.models ?? {}, model.trim())
            }
            onClick={() => {
              change('models', model.trim(), rate.global)
              setModel('')
            }}
          >
            {t('Add model')}
          </Button>
        </div>
      </div>
      {vendorsQuery.isError && (
        <p role='alert'>{t('Failed to load vendors')}</p>
      )}
    </fieldset>
  )
}
