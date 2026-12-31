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
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { StaticDataTable } from '@/components/data-table'
import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import type { TokenAutoGroupsConfig } from '@/features/keys/types'
import { DynamicPricingBreakdown } from '@/features/pricing/components/dynamic-pricing-breakdown'
import { formatNumber } from '@/lib/format'

import {
  pageSize,
  useOrganizationAmounts,
  useOrganizationData,
} from './lib/organization'
import { OrganizationData, OrganizationPage } from './organization-ui'

type Candidate = {
  group: string
  mode: 'locked' | 'floating'
  version: number
  ratio: number
  ratio_source: string
  billing_mode: 'per_call' | 'tiered_expr' | 'ratio'
  model_price: number
  expression?: string
  model_ratio: number
  completion_ratio: number
  cache_ratio: number
  create_cache_ratio: number
  quota_per_unit: number
  image_ratio: number
  audio_ratio: number
  audio_completion_ratio: number
  audio_input_price: number
  tools?: { name: string; price_per_thousand: number }[]
  image_rules?: { condition: string; multiplier: number }[]
}
type Offering = {
  model_name: string
  vendor_id?: number
  vendor_name?: string
  prices: Candidate[]
}
type Quote = Candidate & { model: string }

function PriceSummary(props: { value: Quote }) {
  const { t } = useTranslation()
  const { price } = useOrganizationAmounts()
  const q = props.value
  if (q.ratio === 0) return <span>{t('Free')}</span>
  if (q.billing_mode === 'per_call') {
    return (
      <span>
        {price(q.model_price * q.ratio)} / {t('request')}
      </span>
    )
  }
  if (q.billing_mode === 'ratio') {
    const input = ((q.model_ratio * 1_000_000) / q.quota_per_unit) * q.ratio
    return (
      <div className='flex flex-col gap-1'>
        <span>
          {t('Input')} {price(input)}
        </span>
        <span>
          {t('Output')} {price(input * q.completion_ratio)}
        </span>
        <span className='text-muted-foreground'>{t('Per million tokens')}</span>
      </div>
    )
  }
  return <code className='block max-w-64 truncate'>{q.expression}</code>
}

function PriceDetails(props: { value: Quote; onClose: () => void }) {
  const { t } = useTranslation()
  const { price } = useOrganizationAmounts()
  const q = props.value
  const base = (q.model_ratio * 1_000_000) / q.quota_per_unit
  const rates: [string, number][] = [
    [t('Input'), base],
    [t('Output'), base * q.completion_ratio],
    [t('Cache read'), base * q.cache_ratio],
    [t('Cache write'), base * q.create_cache_ratio],
    [t('Image input'), base * q.image_ratio],
    [t('Audio input'), base * q.audio_ratio],
    [t('Audio output'), base * q.audio_ratio * q.audio_completion_ratio],
  ]
  if (q.audio_input_price > 0) {
    rates.push([t('Separate audio input price'), q.audio_input_price])
  }
  return (
    <Dialog
      open
      title={q.model}
      onOpenChange={(open) => {
        if (!open) props.onClose()
      }}
      description={`${q.group} · ${t('Effective ratio')} ${q.ratio}× · ${t(
        'Contract version'
      )} ${q.version}`}
    >
      <div className='flex flex-col gap-4 text-sm'>
        {q.billing_mode === 'tiered_expr' && (
          <>
            <p>
              {t(
                'Base prices below are multiplied once by the effective ratio.'
              )}
            </p>
            <DynamicPricingBreakdown
              billingExpr={q.expression}
              modelName={q.model}
              compact
            />
            <code className='bg-muted rounded-lg p-3 break-all whitespace-pre-wrap'>
              {q.expression}
            </code>
          </>
        )}
        {q.billing_mode === 'ratio' && (
          <StaticDataTable
            data={rates}
            columns={[
              { id: 'unit', header: t('Usage'), cell: (row) => row[0] },
              {
                id: 'price',
                header: t('Per million tokens'),
                cell: (row) => price(row[1] * q.ratio),
              },
            ]}
          />
        )}
        {q.billing_mode === 'per_call' && <PriceSummary value={q} />}
        {q.image_rules?.map((rule) => (
          <p key={rule.condition}>
            {rule.condition} · {rule.multiplier}×
          </p>
        ))}
        {!!q.tools?.length && (
          <StaticDataTable
            data={q.tools}
            getRowKey={(tool) => tool.name}
            columns={[
              { id: 'tool', header: t('Tool'), cell: (tool) => tool.name },
              {
                id: 'price',
                header: t('Per 1,000 calls'),
                cell: (tool) => price(tool.price_per_thousand * q.ratio),
              },
            ]}
          />
        )}
      </div>
    </Dialog>
  )
}

function catalogGroups(models: Offering[], noVendor: string, locale?: string) {
  const offerings = new Map<string, Offering>()
  for (const item of models) {
    if (!item.prices?.length) continue
    const existing = offerings.get(item.model_name)
    if (existing) existing.prices.push(...item.prices)
    else offerings.set(item.model_name, { ...item, prices: [...item.prices] })
  }
  // Only use the vendor assigned by the server, including for renamed models.
  const ordered = [...offerings.values()]
    .map((item) => ({
      ...item,
      vendorID: String(item.vendor_id ?? 0),
      vendor: item.vendor_name || noVendor,
    }))
    .sort((a, b) => a.vendor.localeCompare(b.vendor, locale))
  return {
    ordered,
    vendors: new Map(ordered.map((item) => [item.vendorID, item.vendor])),
  }
}

function Catalog() {
  const { t } = useTranslation()
  const query = useOrganizationData<Offering[]>('/api/pricing')
  const [filter, setFilter] = useState('')
  const [page, setPage] = useState(1)
  const [selected, setSelected] = useState<string>()
  const [vendor, setVendor] = useState('')
  const [choices, setChoices] = useState(new Map<string, number>())
  const { locale } = useOrganizationAmounts()
  const noVendor = t('No vendor')
  const { ordered, vendors } = useMemo(
    () => catalogGroups(query.data ?? [], noVendor, locale),
    [query.data, noVendor, locale]
  )
  return (
    <OrganizationData query={query}>
      {() => {
        const keyword = filter.trim().toLowerCase()
        const currentVendor = vendors.has(vendor) ? vendor : ''
        const rows = ordered.flatMap((item) => {
          if (currentVendor && item.vendorID !== currentVendor) return []
          const name = item.model_name
          const match =
            name.toLowerCase().includes(keyword) ||
            item.vendor.toLowerCase().includes(keyword)
          const prices = item.prices
            .map((quote, index) => ({ ...quote, index }))
            .filter(
              (quote) => match || quote.group.toLowerCase().includes(keyword)
            )
          if (!prices.length) return []
          const current =
            prices.find((quote) => quote.index === choices.get(name)) ??
            prices[0]
          return [{ ...current, model: name, vendor: item.vendor, prices }]
        })
        const currentPage = Math.min(
          page,
          Math.max(1, Math.ceil(rows.length / pageSize))
        )
        const details = rows.find((row) => row.model === selected)
        return (
          <div className='flex min-w-0 flex-col gap-4'>
            <div className='flex flex-wrap gap-2'>
              <NativeSelect
                aria-label={t('Vendor')}
                value={currentVendor}
                className='max-w-full'
                onChange={(event) => {
                  setVendor(event.target.value)
                  setPage(1)
                }}
              >
                <NativeSelectOption value=''>
                  {t('All Vendors')}
                </NativeSelectOption>
                {[...vendors].map(([id, label]) => (
                  <NativeSelectOption key={id} value={id}>
                    {label}
                  </NativeSelectOption>
                ))}
              </NativeSelect>
              <Input
                className='max-w-md'
                type='search'
                aria-label={t('Search models or groups')}
                placeholder={t('Search models or groups')}
                value={filter}
                onChange={(e) => {
                  setFilter(e.target.value)
                  setPage(1)
                }}
              />
            </div>
            <StaticDataTable
              data={rows.slice(
                (currentPage - 1) * pageSize,
                currentPage * pageSize
              )}
              getRowKey={(row) => row.model}
              emptyContent={t('No matching models')}
              columns={[
                {
                  id: 'model',
                  header: t('Model'),
                  cell: (q) => (
                    <div className='flex items-center gap-2'>
                      <span className='max-w-72 truncate'>{q.model}</span>
                      <CopyButton
                        value={q.model}
                        aria-label={t('Copy model name')}
                      />
                    </div>
                  ),
                },
                { id: 'vendor', header: t('Vendor'), cell: (q) => q.vendor },
                {
                  id: 'group',
                  header: t('Model group'),
                  cell: (q) =>
                    q.prices.length === 1 ? (
                      q.group
                    ) : (
                      <NativeSelect
                        aria-label={t('Quote for {{model}}', {
                          model: q.model,
                        })}
                        value={q.index}
                        className='max-w-64'
                        onChange={(event) => {
                          const index = Number(event.target.value)
                          setChoices((prev) =>
                            new Map(prev).set(q.model, index)
                          )
                        }}
                      >
                        {q.prices.map((entry) => (
                          <NativeSelectOption
                            key={entry.index}
                            value={entry.index}
                          >
                            {entry.group} ·{' '}
                            {t('Quote {{number}}', {
                              number: formatNumber(entry.index + 1, locale),
                            })}
                          </NativeSelectOption>
                        ))}
                      </NativeSelect>
                    ),
                },
                {
                  id: 'contract',
                  header: t('Contract'),
                  cell: (q) =>
                    q.mode === 'locked'
                      ? t('Locked price')
                      : t('Floating price'),
                },
                {
                  id: 'ratio',
                  header: t('Effective ratio'),
                  cell: (q) => `${q.ratio}×`,
                },
                {
                  id: 'price',
                  header: t('Price'),
                  cell: (q) => <PriceSummary value={q} />,
                },
                {
                  id: 'details',
                  header: t('Actions'),
                  cell: (q) => (
                    <Button
                      size='sm'
                      variant='outline'
                      onClick={() => setSelected(q.model)}
                    >
                      {t('Price details')}
                    </Button>
                  ),
                },
              ]}
            />
            <OrganizationPage
              page={currentPage}
              rows={rows.length}
              total={rows.length}
              onChange={setPage}
            />
            {details && (
              <PriceDetails
                value={details}
                onClose={() => setSelected(undefined)}
              />
            )}
          </div>
        )
      }}
    </OrganizationData>
  )
}

export function OrganizationPrices() {
  const { t } = useTranslation()
  const groups = useOrganizationData<TokenAutoGroupsConfig>(
    '/api/token/auto-groups'
  )
  return (
    <OrganizationData query={groups}>
      {(config) =>
        config.groups.length ? (
          <Catalog />
        ) : (
          <EmptyState title={t('No authorized model groups are available.')} />
        )
      }
    </OrganizationData>
  )
}
