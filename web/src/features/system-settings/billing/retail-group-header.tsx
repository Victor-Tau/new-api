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
import { zodResolver } from '@hookform/resolvers/zod'
import { useEffect, useId } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { FieldError } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import {
  isVipName,
  validDiscountName,
  validRate,
  type Rate,
} from './retail-policy'

export function RetailGroupSummary(props: {
  rate: Rate
  order?: number
  student: boolean
  used: boolean
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const rate = props.rate
  return (
    <span className='text-muted-foreground flex flex-wrap items-center gap-x-3 gap-y-1 text-sm font-normal tabular-nums'>
      {props.order && (
        <Badge variant='secondary'>#{formatNumber(props.order, locale)}</Badge>
      )}
      {props.order && (isVipName(rate.name) || props.student) && (
        <Badge variant='outline'>{t('Automatic')}</Badge>
      )}
      {props.used && <Badge variant='outline'>{t('In use')}</Badge>}
      <span>
        {t('Global multiplier')} ×
        {Number.isFinite(rate.global) ? rate.global : '—'}
      </span>
      <span>
        {t('Vendors')}{' '}
        {formatNumber(Object.keys(rate.vendors ?? {}).length, locale)}
      </span>
      <span>
        {t('Models')}{' '}
        {formatNumber(Object.keys(rate.models ?? {}).length, locale)}
      </span>
      {!validRate(rate, !!props.order) && (
        <Badge variant='destructive'>{t('Invalid multiplier')}</Badge>
      )}
    </span>
  )
}

export function NewRetailGroup(props: {
  rates: Rate[]
  discounts: boolean
  onCreate: (name: string) => void
  onCancel: () => void
}) {
  const { t } = useTranslation()
  const id = useId()
  const schema = z.object({
    name: z
      .string()
      .trim()
      .min(1, t('Enter a group name'))
      .refine(
        (name) => !props.rates.some((rate) => rate.name === name),
        t('Group name already exists')
      )
      .refine(
        (name) => !props.discounts || validDiscountName(name),
        t('Use VIP0 to VIP5 for automatic tier discounts.')
      ),
  })
  const {
    register,
    handleSubmit,
    setFocus,
    formState: { errors, isValid },
  } = useForm({
    resolver: zodResolver(schema),
    defaultValues: { name: '' },
    mode: 'onChange',
  })
  useEffect(() => {
    setFocus('name')
  }, [setFocus])
  return (
    <form
      className='bg-card grid min-w-0 items-start gap-3 rounded-xl border p-4 sm:grid-cols-[1fr_auto]'
      onSubmit={handleSubmit(({ name }) => props.onCreate(name))}
      onKeyDown={(event) => {
        if (event.key === 'Escape' && !event.nativeEvent.isComposing) {
          props.onCancel()
        }
      }}
    >
      <div className='grid min-w-0 gap-2'>
        <Label htmlFor={id}>{t('Group name')}</Label>
        <Input
          id={id}
          maxLength={128}
          aria-invalid={!!errors.name}
          aria-describedby={errors.name ? `${id}-error` : undefined}
          {...register('name')}
        />
        <FieldError id={`${id}-error`}>{errors.name?.message}</FieldError>
      </div>
      <div className='flex justify-end gap-2 sm:pt-6'>
        <Button type='button' variant='outline' onClick={props.onCancel}>
          {t('Cancel')}
        </Button>
        <Button type='submit' disabled={!isValid}>
          {t('Add group')}
        </Button>
      </div>
    </form>
  )
}
