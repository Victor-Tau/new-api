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
import { useId } from 'react'
import { useForm } from 'react-hook-form'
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
import { Textarea } from '@/components/ui/textarea'
import { toIntlLocale } from '@/i18n/languages'

import { cny, reviewSchema } from '../lib/invoice'
import type { Invoice, InvoiceChange, Review } from '../types'

export function ReviewDialog(props: {
  invoice: Invoice
  action: Review
  pending: boolean
  submit: (change: InvoiceChange) => void
  close: () => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const id = useId()
  const invoice = props.invoice
  const form = useForm({
    resolver: zodResolver(reviewSchema(props.action)),
    defaultValues: { invoice_number: '', reason: '' },
  })
  const titles = {
    issue: t('Mark as issued'),
    reject: t('Return request'),
    pdf: t('Attach PDF'),
  }

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !props.pending) props.close()
      }}
      title={titles[props.action]}
      description={t('Request #{{id}} · User #{{user}} · {{amount}}', {
        id: invoice.id,
        user: invoice.user_id,
        amount: cny(invoice.amount_cents, locale),
      })}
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
          <Button
            type='submit'
            form={id}
            disabled={props.pending}
            variant={props.action === 'reject' ? 'destructive' : 'default'}
          >
            {titles[props.action]}
          </Button>
        </>
      }
    >
      <Form {...form}>
        <form
          id={id}
          noValidate
          onSubmit={form.handleSubmit((values) => {
            if (!props.pending) {
              props.submit({ kind: props.action, invoice, ...values })
            }
          })}
        >
          <FieldGroup>
            <div className='bg-muted rounded-lg p-3 text-sm break-all'>
              <p className='font-medium'>{invoice.title}</p>
              {invoice.tax_id && (
                <p>
                  {t('Tax ID')} · {invoice.tax_id}
                </p>
              )}
              {invoice.email && <p>{invoice.email}</p>}
              {invoice.invoice_number && (
                <p>
                  {t('Invoice number')} · {invoice.invoice_number}
                </p>
              )}
            </div>
            {props.action === 'reject' && (
              <FormField
                control={form.control}
                name='reason'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Reason for return')}</FormLabel>
                    <FormControl>
                      <Textarea {...field} rows={3} required />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
            )}
            {props.action === 'issue' && (
              <FormField
                control={form.control}
                name='invoice_number'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Invoice number (optional)')}</FormLabel>
                    <FormControl>
                      <Input
                        {...field}
                        inputMode='numeric'
                        autoComplete='off'
                      />
                    </FormControl>
                    <FormDescription>
                      {t(
                        'Enter 8 or 20 digits or leave the invoice number blank.'
                      )}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
            )}
            {props.action !== 'reject' && (
              <FormField
                control={form.control}
                name='pdf'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>
                      {props.action === 'pdf'
                        ? t('Invoice PDF')
                        : t('Invoice PDF (optional)')}
                    </FormLabel>
                    <FormControl>
                      <Input
                        type='file'
                        accept='.pdf,application/pdf'
                        name={field.name}
                        ref={field.ref}
                        onBlur={field.onBlur}
                        required={props.action === 'pdf'}
                        onChange={(e) => field.onChange(e.target.files?.[0])}
                      />
                    </FormControl>
                    <FormDescription>
                      {t(
                        'One PDF up to 5 MiB. Only the applicant can download it. You cannot replace it after upload.'
                      )}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
            )}
          </FieldGroup>
        </form>
      </Form>
    </Dialog>
  )
}
