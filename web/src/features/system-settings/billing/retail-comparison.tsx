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

import { StaticDataTable } from '@/components/data-table'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { MultiSelect } from '@/components/multi-select'
import { Button } from '@/components/ui/button'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { useMatrix, type MatrixRow } from '@/features/enterprise/lib/use-matrix'
import { formatBillingCurrencyFromUSD } from '@/lib/currency'

import type { Rate } from './retail-policy'
import { RateInput } from './retail-rates'

export function RetailComparison(props: {
  rates: Rate[]
  rate: Rate
  onChange: (rate: Rate) => void
}) {
  const { t } = useTranslation()
  const [level, setLevel] = useState<'vendors' | 'models'>('models')
  const [targets, setTargets] = useState<string[]>([])
  const [value, setValue] = useState(1)
  const matrix = useMatrix()
  if (matrix.isPending) return <LoadingState />
  if (matrix.isError) {
    return <ErrorState onRetry={() => void matrix.refetch()} />
  }
  const vendors = new Map(
    matrix.data.map((row) => [String(row.vendor_id), row.vendor])
  )
  const options =
    level === 'vendors'
      ? Array.from(vendors, ([value, label]) => ({ value, label }))
      : matrix.data.map((row) => ({
          value: row.model,
          label: row.model,
          hint: row.vendor,
        }))
  function apply(remove: boolean) {
    const next = { ...props.rate[level] }
    for (const key of targets) {
      if (remove) delete next[key]
      else next[key] = value
    }
    props.onChange({ ...props.rate, [level]: next })
    setTargets([])
  }
  const money = (value: number) =>
    formatBillingCurrencyFromUSD(value, { digitsSmall: 10, digitsLarge: 6 })
  const quote = (row: MatrixRow, rate: Rate) => {
    const model = Object.hasOwn(rate.models ?? {}, row.model)
      ? rate.models?.[row.model]
      : undefined
    const vendor = rate.vendors?.[row.vendor_id]
    const ratio = model ?? vendor ?? rate.global
    let rule = t('Inherited global rate')
    if (model !== undefined) rule = t('Model override')
    else if (vendor !== undefined) rule = t('Inherited vendor rate')
    return (
      <div className='grid gap-1 tabular-nums'>
        <strong>{row.base === null ? '—' : money(row.base * ratio)}</strong>
        <span className='text-muted-foreground text-xs'>
          {rule} · ×{ratio}
        </span>
      </div>
    )
  }
  return (
    <div className='grid min-w-0 gap-4'>
      <div className='bg-muted/50 grid gap-3 rounded-xl p-4'>
        <h3 className='text-sm font-medium'>
          {t('Batch overrides')} · {props.rate.name}
        </h3>
        <div className='grid min-w-0 gap-2 sm:grid-cols-[auto_1fr]'>
          <NativeSelect
            aria-label={t('Override level')}
            value={level}
            onChange={(e) => {
              setLevel(e.target.value === 'vendors' ? 'vendors' : 'models')
              setTargets([])
            }}
          >
            <NativeSelectOption value='models'>
              {t('Models')}
            </NativeSelectOption>
            <NativeSelectOption value='vendors'>
              {t('Vendors')}
            </NativeSelectOption>
          </NativeSelect>
          <MultiSelect
            selected={targets}
            onChange={setTargets}
            options={options}
            allowCreate={false}
            maxVisibleChips={4}
          />
        </div>
        <div className='flex flex-wrap items-end gap-2'>
          <RateInput
            value={value}
            onChange={setValue}
            label={t('Multiplier')}
            max={10000}
          />
          <Button
            type='button'
            disabled={
              !targets.length ||
              !(value === 0 || (value >= 0.000001 && value <= 10000))
            }
            onClick={() => apply(false)}
          >
            {t('Apply to selection')}
          </Button>
          <Button
            type='button'
            variant='outline'
            disabled={!targets.length}
            onClick={() => apply(true)}
          >
            {t('Restore inheritance')}
          </Button>
        </div>
      </div>
      <h3 className='font-medium'>{t('Compare price lists')}</h3>
      <p className='text-muted-foreground text-sm'>
        {t(
          'Draft prices per 1,000 input tokens or one request, before discounts.'
        )}
      </p>
      <StaticDataTable
        data={matrix.data}
        getRowKey={(r) => r.model}
        emptyContent={<EmptyState title={t('No models')} />}
        columns={[
          {
            id: 'model',
            header: t('Model'),
            cell: (r) => (
              <div className='grid gap-1'>
                <span className='text-muted-foreground text-xs'>
                  {r.vendor}
                </span>
                {r.model}
              </div>
            ),
          },
          {
            id: 'base',
            header: t('Base price'),
            cell: (r) =>
              r.base === null ? (
                t('Missing base price')
              ) : (
                <div className='grid gap-1'>
                  {money(r.base)}
                  <span className='text-muted-foreground text-xs'>
                    {r.unit === 'request'
                      ? t('Per request')
                      : t('Per 1K tokens')}
                  </span>
                </div>
              ),
          },
          ...props.rates.map((rate) => ({
            id: `price-${rate.name}`,
            header: rate.name,
            cell: (row: MatrixRow) => quote(row, rate),
          })),
        ]}
      />
    </div>
  )
}
