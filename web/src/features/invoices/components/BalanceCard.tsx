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
import { useTranslation } from 'react-i18next'

import { Card, CardContent, CardFooter } from '@/components/ui/card'
import { toIntlLocale } from '@/i18n/languages'

import { cny } from '../lib/invoice'
import type { Balance } from '../types'

export function BalanceCard(props: { balance: Balance }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const balance = props.balance
  const entries = [
    { label: t('Verified payments'), amount: balance.paid_cents },
    { label: t('Refunds'), amount: balance.refunded_cents },
    { label: t('Invoiced'), amount: balance.issued_cents },
    { label: t('Pending review'), amount: balance.pending_cents },
  ]
  return (
    <Card>
      <CardContent className='flex flex-col gap-4 lg:flex-row lg:items-center'>
        <div className='lg:min-w-48 lg:border-r lg:pr-4'>
          <p className='font-medium'>{t('Available for invoicing')}</p>
          <p className='my-1 text-2xl font-semibold break-all tabular-nums'>
            {cny(balance.available_cents, locale)}
          </p>
          <p className='text-muted-foreground text-xs'>
            {t('Minimum per invoice {{minimum}}', {
              minimum: cny(balance.minimum_cents, locale),
            })}
          </p>
        </div>
        <dl className='grid flex-1 grid-cols-2 gap-3 sm:grid-cols-4'>
          {entries.map(({ label, amount }) => (
            <div key={label} className='min-w-0'>
              <dt className='text-muted-foreground text-xs'>{label}</dt>
              <dd className='mt-1 font-medium break-all tabular-nums'>
                {cny(amount, locale)}
              </dd>
            </div>
          ))}
        </dl>
      </CardContent>
      <CardFooter className='text-muted-foreground text-xs leading-relaxed'>
        {t(
          'Only verified Stripe top-ups paid in CNY on this account qualify. Refunds, issued invoices and pending requests reduce the available amount.'
        )}
      </CardFooter>
    </Card>
  )
}
