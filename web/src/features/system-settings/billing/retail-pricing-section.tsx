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
import { SettingsPageFormActions } from '../components/settings-page-context'
import { useUpdateOption } from '../hooks/use-update-option'
import { RetailComparison } from './retail-comparison'
import { RetailCustomers } from './retail-customers'
import {
  moveRate,
  parsePolicy,
  type Rate,
  studentDiscountGroups,
} from './retail-policy'
import { RetailRates } from './retail-rates'

export function RetailPricingSection(props: {
  raw: string
  discounts?: boolean
  emailRules?: string
}) {
  const { t } = useTranslation()
  const [initial] = useState(() => parsePolicy(props.raw))
  const [policy, setPolicy] = useState(initial)
  const [name, setName] = useState('')
  const [selected, select] = useState('default')
  const mutation = useUpdateOption()
  if (!policy) return <p role='alert'>{t('Failed to load settings')}</p>
  const studentGroups = studentDiscountGroups(props.emailRules)
  const list = props.discounts ? 'discounts' : 'prices'
  const rates = policy[list]
  const active = rates.find((r) => r.name === selected) ?? rates[0]
  const value = JSON.stringify(policy)
  const update = (next: Rate[]) => setPolicy({ ...policy, [list]: next })
  const nameUsed = rates.some((rate) => rate.name === name.trim())
  const add = () => {
    update([...rates, { name: name.trim(), global: 1 }])
    select(name.trim())
    setName('')
  }
  const canRemove = (key: string) =>
    props.discounts
      ? !studentGroups.includes(key)
      : key !== 'default' &&
        !Object.values(policy.customers).some((c) => c.price === key)
  const remove = (key: string) => {
    const next = rates.filter((r) => r.name !== key)
    if (!props.discounts) {
      update(next)
      return
    }
    const customers = Object.fromEntries(
      Object.entries(policy.customers).map(([id, c]) => [
        id,
        {
          ...c,
          discounts: c.discounts?.filter((n) => n !== key),
          order: c.order?.filter((n) => n !== key),
        },
      ])
    )
    setPolicy({ ...policy, discounts: next, customers })
  }
  return (
    <fieldset className='space-y-4' disabled={mutation.isPending}>
      <SettingsPageFormActions
        onSave={() => mutation.mutate({ key: 'RetailPricing', value })}
        onReset={() => setPolicy(initial)}
        isSaving={mutation.isPending}
        isSaveDisabled={
          value === JSON.stringify(initial) || !parsePolicy(value)
        }
      />
      <SettingsCard
        title={
          props.discounts
            ? t('Consumption discounts')
            : t('Retail price groups')
        }
        description={
          props.discounts
            ? t(
                'Apply discounts from top to bottom. VIP0 to VIP5 follow the current tier. Link student discounts in VIP Management.'
              )
            : t(
                'All keys share one retail price group. New customers use default. Model overrides take priority over vendor overrides and the global rate.'
              )
        }
      >
        <div className='space-y-4'>
          {!props.discounts && (
            <div className='grid gap-2'>
              <Label htmlFor='retail-price-group'>{t('Price group')}</Label>
              <NativeSelect
                id='retail-price-group'
                value={active.name}
                onChange={(e) => select(e.target.value)}
                className='w-full'
              >
                {rates.map((rate) => (
                  <NativeSelectOption key={rate.name} value={rate.name}>
                    {rate.name}
                  </NativeSelectOption>
                ))}
              </NativeSelect>
            </div>
          )}
          {rates.map(
            (rate, index) =>
              (props.discounts || active === rate) && (
                <RetailRates
                  key={rate.name}
                  rate={rate}
                  discounts={props.discounts}
                  onChange={(next) =>
                    update(rates.map((r, i) => (i === index ? next : r)))
                  }
                  onRemove={
                    canRemove(rate.name) ? () => remove(rate.name) : undefined
                  }
                  onMoveUp={
                    props.discounts && index > 0
                      ? () => update(moveRate(rates, index, -1))
                      : undefined
                  }
                  onMoveDown={
                    props.discounts && index < rates.length - 1
                      ? () => update(moveRate(rates, index, 1))
                      : undefined
                  }
                />
              )
          )}
          <div className='flex flex-wrap items-end gap-2'>
            <div className='grid gap-2'>
              <Label htmlFor='new-rate-name'>{t('Group name')}</Label>
              <Input
                id='new-rate-name'
                value={name}
                maxLength={128}
                onChange={(e) => setName(e.target.value)}
              />
            </div>
            <Button
              type='button'
              variant='outline'
              onClick={add}
              disabled={
                nameUsed ||
                !name.trim() ||
                (props.discounts && rates.length >= 48)
              }
            >
              {t('Add group')}
            </Button>
          </div>
          {!props.discounts && (
            <RetailComparison
              key={active.name}
              rate={active}
              rates={rates}
              onChange={(next) =>
                update(rates.map((r) => (r === active ? next : r)))
              }
            />
          )}
        </div>
      </SettingsCard>
      <RetailCustomers
        policy={policy}
        studentGroups={studentGroups}
        onChange={setPolicy}
        discounts={props.discounts}
      />
    </fieldset>
  )
}
