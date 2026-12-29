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
import { useId, useState } from 'react'
import { useForm, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { FieldGroup } from '@/components/ui/field'
import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import {
  amountInput,
  cny,
  parseAmount,
  recipientSchema,
  requestSchema,
  requestValues,
} from '../lib/invoice'
import type { Balance, Invoice, InvoiceChange } from '../types'
import { SavedRecipients } from './SavedRecipients'

export function RequestDialog(props: {
  userId: number
  balance: Balance
  previous?: Invoice
  pending: boolean
  submit: (change: InvoiceChange) => void
  close: () => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const id = useId()
  const [balance, setBalance] = useState(props.balance)
  const changed = balance.version !== props.balance.version
  const form = useForm({
    resolver: zodResolver(requestSchema(balance)),
    defaultValues: requestValues(props.previous),
  })
  const company =
    useWatch({ control: form.control, name: 'title_type' }) === 'company'
  const disabled =
    changed || props.pending || balance.available_cents < balance.minimum_cents

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !props.pending) props.close()
      }}
      title={props.previous ? t('Reapply') : t('Request invoice')}
      description={t(
        'Pending requests reserve your invoice allowance. Your wallet balance stays the same.'
      )}
      contentClassName='sm:max-w-lg'
      footer={
        <>
          <Button
            variant='outline'
            disabled={props.pending}
            onClick={props.close}
          >
            {t('Cancel')}
          </Button>
          <Button type='submit' form={id} disabled={disabled}>
            {t('Submit request')}
          </Button>
        </>
      }
    >
      <Form {...form}>
        <form
          id={id}
          noValidate
          onSubmit={form.handleSubmit(({ amount, ...recipient }) => {
            if (disabled) return
            props.submit({
              kind: 'apply',
              request: {
                ...recipient,
                amount_cents: parseAmount(amount),
                version: balance.version,
              },
            })
          })}
        >
          <FieldGroup>
            {changed && (
              <div className='bg-muted flex flex-col items-start gap-2 rounded-lg p-3'>
                <p role='alert' className='text-sm'>
                  {t(
                    'Your invoice allowance changed. Available now {{available}} · Minimum {{minimum}}',
                    {
                      available: cny(props.balance.available_cents, locale),
                      minimum: cny(props.balance.minimum_cents, locale),
                    }
                  )}
                </p>
                <Button
                  type='button'
                  variant='outline'
                  onClick={() => {
                    setBalance(props.balance)
                    form.clearErrors('amount')
                  }}
                >
                  {t('Use updated allowance')}
                </Button>
              </div>
            )}
            {props.previous && (
              <p className='text-destructive text-sm break-all'>
                {props.previous.reason}
              </p>
            )}
            <FormField
              control={form.control}
              name='amount'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Invoice amount (CNY)')}</FormLabel>
                  <FormControl>
                    <Input inputMode='decimal' autoComplete='off' {...field} />
                  </FormControl>
                  <FormDescription>
                    {t('Minimum {{minimum}} · Available {{available}}', {
                      minimum: cny(balance.minimum_cents, locale),
                      available: cny(balance.available_cents, locale),
                    })}
                  </FormDescription>
                  <div className='flex flex-wrap gap-2'>
                    {[500, 2000, 5000].map((yuan) => (
                      <Button
                        key={yuan}
                        type='button'
                        variant='outline'
                        size='sm'
                        disabled={
                          yuan * 100 < balance.minimum_cents ||
                          yuan * 100 > balance.available_cents
                        }
                        onClick={() => field.onChange(String(yuan))}
                      >
                        {formatNumber(yuan, locale)}
                      </Button>
                    ))}
                    <Button
                      type='button'
                      variant='outline'
                      size='sm'
                      disabled={disabled}
                      onClick={() =>
                        field.onChange(amountInput(balance.available_cents))
                      }
                    >
                      {t('All available')}
                    </Button>
                  </div>
                  <FormMessage />
                </FormItem>
              )}
            />
            <SavedRecipients
              userId={props.userId}
              readRecipient={async () => {
                if (
                  !(await form.trigger(
                    ['title_type', 'title', 'tax_id', 'email'],
                    { shouldFocus: true }
                  ))
                ) {
                  return
                }
                return recipientSchema.safeParse(form.getValues()).data
              }}
              fill={(r) =>
                form.reset({ ...r, amount: form.getValues('amount') })
              }
            />
            <FormField
              control={form.control}
              name='title_type'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Title type')}</FormLabel>
                  <FormControl>
                    <NativeSelect {...field} className='w-full'>
                      <NativeSelectOption value='individual'>
                        {t('Individual')}
                      </NativeSelectOption>
                      <NativeSelectOption value='company'>
                        {t('Company')}
                      </NativeSelectOption>
                      <NativeSelectOption value='organization'>
                        {t('Organization')}
                      </NativeSelectOption>
                    </NativeSelect>
                  </FormControl>
                </FormItem>
              )}
            />
            {(
              [
                ['title', t('Invoice title')],
                ['tax_id', company ? t('Tax ID') : t('Tax ID (optional)')],
                ['email', t('Email (optional)')],
              ] as const
            ).map(([name, label]) => (
              <FormField
                key={name}
                control={form.control}
                name={name}
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{label}</FormLabel>
                    <FormControl>
                      <Input
                        {...field}
                        type={name === 'email' ? 'email' : 'text'}
                        autoComplete='off'
                        required={
                          name === 'title' || (name === 'tax_id' && company)
                        }
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
            ))}
          </FieldGroup>
        </form>
      </Form>
    </Dialog>
  )
}
