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
import { useState } from 'react'
import { Controller, useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { DateTimePicker } from '@/components/datetime-picker'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Field, FieldError } from '@/components/ui/field'
import { formatNumber } from '@/lib/format'

import { useOrganizationAmounts, useOrganizationData } from './lib/organization'
import { OrganizationData, OrganizationMetric } from './organization-ui'

type Summary = {
  balanced: boolean
  opening: number
  closing: number
  opening_reserved: number
  closing_reserved: number
  credits: number
  reversals: number
  refunds: number
  consumption: number
  reserved_delta: number
}

export function Reconciliation(props: { path: string }) {
  const { t } = useTranslation()
  const { quota, locale } = useOrganizationAmounts()
  const [filters, setFilters] = useState<Record<string, number>>({})
  const schema = z
    .object({ start: z.date().optional(), end: z.date().optional() })
    .refine((v) => !v.start || !v.end || v.end > v.start, {
      path: ['end'],
      message: t('End time must be after start time'),
    })
  const form = useForm({ resolver: zodResolver(schema) })
  const result = useOrganizationData<Summary>(
    props.path + '/reconciliation',
    filters
  )
  return (
    <div className='grid min-w-0 gap-4'>
      <form
        className='flex flex-wrap items-end gap-3'
        onSubmit={form.handleSubmit((values) => {
          const next: Record<string, number> = {}
          if (values.start)
            next.start = Math.floor(values.start.getTime() / 1000)
          if (values.end) next.end = Math.floor(values.end.getTime() / 1000)
          if (filters.start === next.start && filters.end === next.end)
            void result.refetch()
          else setFilters(next)
        })}
      >
        {(['start', 'end'] as const).map((name) => {
          const label =
            name === 'start' ? t('Start time') : t('End time (exclusive)')
          return (
            <Controller
              key={name}
              name={name}
              control={form.control}
              render={({ field, fieldState }) => (
                <Field aria-label={label} className='w-auto'>
                  <span>{label}</span>
                  <DateTimePicker
                    value={field.value}
                    onChange={field.onChange}
                  />
                  <FieldError>{fieldState.error?.message}</FieldError>
                </Field>
              )}
            />
          )
        })}
        <Button type='submit' disabled={result.isFetching}>
          {t('Reconcile balances')}
        </Button>
        <Button
          type='button'
          variant='outline'
          onClick={() => {
            form.reset()
            setFilters({})
          }}
        >
          {t('Reset')}
        </Button>
      </form>
      <OrganizationData query={result}>
        {(data) => {
          const totals: [string, number][] = [
            [t('Opening balance'), data.opening],
            [t('Credits'), data.credits],
            [t('Reversals'), data.reversals],
            [t('Refunds'), data.refunds],
            [t('Consumption'), data.consumption],
            [t('Closing balance'), data.closing],
            [t('Opening reservations'), data.opening_reserved],
            [t('Reservation change'), data.reserved_delta],
            [t('Closing reservations'), data.closing_reserved],
          ]
          return (
            <>
              <div className='flex flex-wrap items-center gap-3' role='status'>
                <Badge variant={data.balanced ? 'secondary' : 'destructive'}>
                  {data.balanced ? t('Balanced') : t('Balance mismatch')}
                </Badge>
                <p className='text-muted-foreground'>
                  {t(
                    'Opening balance + credits − reversals + refunds − consumption = closing balance'
                  )}
                </p>
              </div>
              <div className='grid gap-3 sm:grid-cols-2 xl:grid-cols-3'>
                {totals.map(([label, amount]) => (
                  <OrganizationMetric
                    key={label}
                    label={label}
                    amount={quota(amount)}
                  >
                    {t('{{amount}} quota units', {
                      amount: formatNumber(amount, locale),
                    })}
                  </OrganizationMetric>
                ))}
              </div>
            </>
          )
        }}
      </OrganizationData>
    </div>
  )
}
