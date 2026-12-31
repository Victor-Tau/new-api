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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'

import { SettingsCard } from '../components/settings-card'
import { SettingsSwitchField } from '../components/settings-form-layout'
import { moveRate, type Policy } from './retail-policy'

export function RetailCustomers(props: {
  policy: Policy
  studentGroups: string[]
  onChange: (policy: Policy) => void
  discounts?: boolean
}) {
  const { t } = useTranslation()
  const [id, setId] = useState('')
  const customers = props.policy.customers
  const current = customers[id] ?? { price: 'default' }
  const assigned = current.discounts ?? []
  const names = props.policy.discounts.map((r) => r.name)
  const preferred = current.order ?? []
  const order = [
    ...preferred,
    ...names.filter((name) => !preferred.includes(name)),
  ]
  const update = (changes: Partial<typeof current>) => {
    props.onChange({
      ...props.policy,
      customers: { ...customers, [id]: { ...current, ...changes } },
    })
  }
  return (
    <SettingsCard
      title={t('Customer assignments')}
      description={
        props.discounts
          ? t(
              'Custom order applies to eligible groups only. Reset it to follow the global order.'
            )
          : t(
              'Choose a personal user ID and set the price for all their API keys.'
            )
      }
    >
      <div className='grid gap-4'>
        <div className='grid gap-3 sm:grid-cols-2'>
          <div className='grid gap-2'>
            <Label htmlFor='customer-id'>{t('User ID')}</Label>
            <Input
              id='customer-id'
              type='number'
              min={1}
              step={1}
              value={id}
              onChange={(e) => setId(e.target.value)}
            />
          </div>
          <div className='grid gap-2'>
            <Label htmlFor='assigned-users'>{t('Configured users')}</Label>
            <NativeSelect
              id='assigned-users'
              value={customers[id] ? id : ''}
              onChange={(e) => setId(e.target.value)}
            >
              <NativeSelectOption value=''>
                {t('Select a user')}
              </NativeSelectOption>
              {Object.keys(customers).map((key) => (
                <NativeSelectOption key={key} value={key}>
                  #{key}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          </div>
        </div>
        {/^[1-9]\d*$/.test(id) && Number.isSafeInteger(Number(id)) && (
          <>
            {!props.discounts && (
              <div className='grid gap-2'>
                <Label htmlFor='customer-price'>{t('Retail pricing')}</Label>
                <NativeSelect
                  id='customer-price'
                  value={current.price}
                  onChange={(e) => update({ price: e.target.value })}
                >
                  {props.policy.prices.map((r) => (
                    <NativeSelectOption key={r.name} value={r.name}>
                      {r.name}
                    </NativeSelectOption>
                  ))}
                </NativeSelect>
              </div>
            )}
            {props.discounts && (
              <>
                <div className='flex items-center justify-between gap-3'>
                  <span>
                    {preferred.length ? t('Custom order') : t('Global order')}
                  </span>
                  <Button
                    type='button'
                    variant='outline'
                    disabled={!preferred.length}
                    onClick={() => update({ order: [] })}
                  >
                    {t('Reset order')}
                  </Button>
                </div>
                {order.map((name, i) => (
                  <div
                    key={name}
                    className='flex flex-wrap items-center justify-between gap-3 rounded-md border px-3 py-2'
                  >
                    {/^VIP[0-5]$/.test(name) ||
                    props.studentGroups.includes(name) ? (
                      <span>
                        {name} · {t('Automatic')}
                      </span>
                    ) : (
                      <SettingsSwitchField
                        controlId={`manual-discount-${i}`}
                        label={name}
                        className='gap-3'
                        checked={assigned.includes(name)}
                        onCheckedChange={(enabled) =>
                          update({
                            discounts: enabled
                              ? [...assigned, name]
                              : assigned.filter((n) => n !== name),
                          })
                        }
                      />
                    )}
                    <div className='flex gap-2'>
                      <Button
                        type='button'
                        variant='outline'
                        disabled={!i}
                        onClick={() =>
                          update({ order: moveRate(order, i, -1) })
                        }
                      >
                        {t('Move up')}
                      </Button>
                      <Button
                        type='button'
                        variant='outline'
                        disabled={i === order.length - 1}
                        onClick={() => update({ order: moveRate(order, i, 1) })}
                      >
                        {t('Move down')}
                      </Button>
                    </div>
                  </div>
                ))}
              </>
            )}
          </>
        )}
      </div>
    </SettingsCard>
  )
}
