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
import { z } from 'zod'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'

import { SettingsCard } from '../components/settings-card'
import { SettingsSwitchField } from '../components/settings-form-layout'
import { SettingsPageFormActions } from '../components/settings-page-context'
import { useUpdateOption } from '../hooks/use-update-option'
import { AmountDiscountVisualEditor } from '../integrations/amount-discount-visual-editor'
import { AmountOptionsVisualEditor } from '../integrations/amount-options-visual-editor'
import type { BillingSettings } from '../types'
import { RateInput } from './retail-rates'

type DiscountSettings = Pick<
  BillingSettings,
  | 'TopupGroupRatio'
  | 'payment_setting.amount_options'
  | 'payment_setting.amount_discount'
  | 'payment_setting.stack_discounts'
>
function defaults(settings: DiscountSettings) {
  try {
    return {
      ratios: z
        .record(z.string(), z.number())
        .parse(JSON.parse(settings.TopupGroupRatio)),
      options: z
        .array(z.number())
        .parse(JSON.parse(settings['payment_setting.amount_options'])),
      discounts: z
        .record(z.string(), z.number())
        .parse(JSON.parse(settings['payment_setting.amount_discount'])),
      stack: settings['payment_setting.stack_discounts'],
    }
  } catch {
    return null
  }
}

export function TopUpDiscountSection(props: { settings: DiscountSettings }) {
  const { t } = useTranslation()
  const [settings, setSettings] = useState(() => defaults(props.settings))
  const [name, setName] = useState('')
  const mutation = useUpdateOption()
  if (!settings) return <p role='alert'>{t('Failed to load settings')}</p>
  const { ratios, options, discounts, stack } = settings
  const save = () =>
    mutation.mutate({ key: 'TopUpDiscounts', value: JSON.stringify(settings) })
  return (
    <fieldset className='space-y-4' disabled={mutation.isPending}>
      <SettingsPageFormActions
        onSave={save}
        isSaving={mutation.isPending}
        isSaveDisabled={
          Object.values(ratios).some(
            (ratio) => !Number.isFinite(ratio) || ratio < 0
          ) ||
          JSON.stringify(settings) === JSON.stringify(defaults(props.settings))
        }
      />
      <SettingsCard title={t('Top-up discounts')}>
        <SettingsSwitchField
          controlId='stack-discounts'
          label={t('Stack group and amount discounts')}
          checked={stack}
          onCheckedChange={(enabled) =>
            setSettings({ ...settings, stack: enabled })
          }
          description={
            stack
              ? t('Apply both discounts in sequence.')
              : t('Apply the lower checkout price.')
          }
        />
        <div className='grid gap-4 pt-4 sm:grid-cols-2 lg:grid-cols-3'>
          {Object.entries(ratios).map(([key, rate]) => (
            <div key={key} className='flex items-end gap-2'>
              <RateInput
                label={key}
                value={rate}
                onChange={(v) =>
                  setSettings({ ...settings, ratios: { ...ratios, [key]: v } })
                }
              />
              {!/^VIP[0-5]$/.test(key) && (
                <Button
                  variant='outline'
                  type='button'
                  onClick={() => {
                    const next = { ...ratios }
                    delete next[key]
                    setSettings({ ...settings, ratios: next })
                  }}
                >
                  {t('Remove')}
                </Button>
              )}
            </div>
          ))}
        </div>
        <div className='mt-4 flex gap-2'>
          <Input
            aria-label={t('Group name')}
            placeholder={t('Group name')}
            value={name}
            onChange={(e) => setName(e.target.value)}
          />
          <Button
            type='button'
            variant='outline'
            disabled={!name.trim() || Object.hasOwn(ratios, name.trim())}
            onClick={() => {
              setSettings({
                ...settings,
                ratios: { ...ratios, [name.trim()]: 1 },
              })
              setName('')
            }}
          >
            {t('Add group')}
          </Button>
        </div>
      </SettingsCard>
      <SettingsCard title={t('Top-up amounts')}>
        <AmountOptionsVisualEditor
          value={JSON.stringify(options)}
          onChange={(v) => setSettings({ ...settings, options: JSON.parse(v) })}
        />
      </SettingsCard>
      <SettingsCard title={t('Amount discounts')}>
        <AmountDiscountVisualEditor
          value={JSON.stringify(discounts)}
          onChange={(v) =>
            setSettings({ ...settings, discounts: JSON.parse(v) })
          }
        />
      </SettingsCard>
    </fieldset>
  )
}
