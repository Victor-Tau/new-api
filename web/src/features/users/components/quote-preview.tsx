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
import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { formatBillingCurrencyFromUSD } from '@/lib/currency'

import { getAccessDetail } from '../api'

export function QuotePreview(props: { id: number }) {
  const [query, setQuery] = useState('prompt=1000&completion=0&tier=')
  const detail = useQuery({
    queryKey: ['user-access', 'quote', props.id, query],
    queryFn: () => getAccessDetail(props.id, query),
    gcTime: 0,
  })
  const { t } = useTranslation()
  const [prompt, setPrompt] = useState('1000')
  const [completion, setCompletion] = useState('0')
  const [tier, setTier] = useState('')
  const money = (n: number) =>
    formatBillingCurrencyFromUSD(n, { digitsSmall: 9, digitsLarge: 6 })
  const source: Record<string, string> = {
    model: t('Model'),
    vendor: t('Vendor'),
    global: t('Global'),
  }
  const params = new URLSearchParams({ prompt, completion, tier })
  return (
    <div className='grid gap-3'>
      <div className='bg-muted/50 grid grid-cols-2 items-end gap-3 rounded-xl p-3 sm:grid-cols-4'>
        <Label className='grid'>
          {t('Input tokens')}
          <Input
            type='number'
            min={0}
            max={1000000}
            value={prompt}
            onChange={(e) => setPrompt(e.target.value)}
          />
        </Label>
        <Label className='grid'>
          {t('Output tokens')}
          <Input
            type='number'
            min={0}
            max={1000000}
            value={completion}
            onChange={(e) => setCompletion(e.target.value)}
          />
        </Label>
        <NativeSelect
          aria-label={t('Service tier')}
          value={tier}
          onChange={(e) => setTier(e.target.value)}
        >
          <NativeSelectOption value=''>{t('Unspecified')}</NativeSelectOption>
          {['default', 'priority', 'flex'].map((item) => (
            <NativeSelectOption key={item} value={item}>
              {item}
            </NativeSelectOption>
          ))}
        </NativeSelect>
        <Button
          type='button'
          disabled={
            detail.isFetching ||
            ![prompt, completion].every(
              (n) => /^\d+$/.test(n) && Number(n) <= 1000000
            )
          }
          onClick={() => {
            if (query === params.toString()) void detail.refetch()
            else setQuery(params.toString())
          }}
        >
          {t('Preview')}
        </Button>
      </div>
      <p className='text-muted-foreground text-xs'>
        {t('One text request per route, without cache or tools.')}
      </p>
      {detail.isPending && <LoadingState />}
      {detail.isError && <ErrorState onRetry={() => void detail.refetch()} />}
      {detail.data?.preview?.length === 0 && <p>{t('No available models')}</p>}
      {query === params.toString() &&
        detail.data?.preview?.map((row) => (
          <article
            key={`${row.model}:${row.channel_id}`}
            className='grid gap-2 rounded-xl border p-4 text-sm tabular-nums'
          >
            <h4 className='font-medium break-all'>
              {row.model} · #{row.channel_id}
            </h4>
            <p className='text-muted-foreground'>{row.groups.join(' · ')}</p>
            <div className='flex justify-between'>
              <span>{t('Base price')}</span>
              {money(row.base)}
            </div>
            {row.steps.map((step, i) => (
              <div
                key={(i === 0 ? 'price-' : 'discount-') + step.name}
                className='flex justify-between gap-2'
              >
                <span>
                  {step.name} · {source[step.source]}
                </span>
                ×{step.ratio}
              </div>
            ))}
            <strong className='flex justify-between border-t pt-2'>
              <span>{t('Final price')}</span>
              {money(row.final)}
            </strong>
          </article>
        ))}
    </div>
  )
}
