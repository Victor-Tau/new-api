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

import { Badge } from '@/components/ui/badge'

import type { DiscountSource, User } from '../types'

export function DiscountGroups(props: {
  account: Pick<User, 'active_discounts' | 'discount_sources'>
}) {
  const { t } = useTranslation()
  const names = props.account.active_discounts
  if (!names?.length) {
    return <span className='text-muted-foreground'>{t('None')}</span>
  }
  const sources: Record<DiscountSource, string> = {
    manual: t('Manual assignment'),
    VIP: t('Automatic VIP'),
    student: t('Automatic student discount'),
  }
  return (
    <ol
      aria-label={t('Discount groups')}
      className='grid max-w-xs gap-1.5 whitespace-normal'
    >
      {names.map((name) => {
        const source = props.account.discount_sources?.[name]
        return (
          <li key={name} className='flex min-w-0 flex-wrap items-center gap-1'>
            <span className='wrap-anywhere'>{name}</span>
            {source && (
              <Badge
                variant={source === 'manual' ? 'outline' : 'secondary'}
                className='h-auto max-w-full wrap-anywhere whitespace-normal'
              >
                {sources[source]}
              </Badge>
            )}
          </li>
        )
      })}
    </ol>
  )
}
